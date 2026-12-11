package core

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"strings"
	"sync"
	"time"
)

// Server answers discovery broadcasts over UDP and serves the shared folder over TCP.
//
// TCP protocol (one request per line, terminated by "\r\n"). Paths are slash-separated
// and relative to the shared folder; an empty path means the shared folder itself.
//
//	GETDIR            -> "DIR:<absolute shared folder>\n"
//	GETFILES:<path>   -> "FILES:<json []FileData>\n"
//	REQUEST:<path>    -> "SIZE:<bytes>\n" followed by the raw file contents
//	UPLOAD:<size>:<path> -> "READY\n"; the client then sends exactly <size> raw bytes and
//	                     the server answers "OK:<saved path>\n" (never overwrites)
//	PAIR:<code>       -> "OK\n"; required before anything else when the server needs a
//	                     pairing code (other requests get "ERROR:pairing required\n")
//
// Any request may instead be answered with "ERROR:<message>\n". Lines longer than
// maxRequestLine are answered with an error and the connection is closed.
type Server struct {
	dirs DirProvider

	mu           sync.Mutex
	activity     ActivityHandler
	allowUploads bool
	pairingCode  string // "" when pairing isn't required
	requirePair  bool
	pairGen      uint64 // bumped whenever the code changes; older pairings stop counting
	pairFailures int    // wrong codes since the code last changed, across connections
	udp          *net.UDPConn
	tcp          net.Listener
	conns        map[net.Conn]struct{} // open client connections, closed by Stop

	commandIdle, uploadIdle time.Duration // see commandIdleTimeout; tests shorten them
}

// maxRequestLine caps a request line so a client can't make the server buffer without limit.
const maxRequestLine = 64 << 10

// DirProvider supplies the folder to share; it is asked on every request so changes apply at once.
type DirProvider interface {
	SharedDir() string
}

// ActivityHandler is told when a client connects, disconnects or downloads a file.
type ActivityHandler interface {
	OnActivity(a *Activity)
}

// NewServer returns a stopped server sharing dirs.SharedDir().
func NewServer(dirs DirProvider) *Server {
	return &Server{dirs: dirs, commandIdle: commandIdleTimeout, uploadIdle: uploadIdleTimeout}
}

// SetActivityHandler sets (or, with nil, clears) the handler for client activity.
func (s *Server) SetActivityHandler(h ActivityHandler) {
	s.mu.Lock()
	s.activity = h
	s.mu.Unlock()
}

// SetAllowUploads turns accepting uploads from clients on or off (off by default).
func (s *Server) SetAllowUploads(on bool) {
	s.mu.Lock()
	s.allowUploads = on
	s.mu.Unlock()
}

func (s *Server) AllowUploads() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.allowUploads
}

// Start listens on TCPPort and answers discovery on UDPPort. Starting a running server does nothing.
// If pairing is required, a fresh pairing code is generated.
func (s *Server) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tcp != nil {
		return nil
	}
	s.resetPairingLocked()

	tcp, err := net.Listen("tcp", fmt.Sprintf(":%d", TCPPort))
	if err != nil {
		return fmt.Errorf("port %d is unavailable (is another server running?): %w", TCPPort, err)
	}
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{Port: UDPPort})
	if err != nil {
		tcp.Close()
		return fmt.Errorf("discovery port %d is unavailable: %w", UDPPort, err)
	}

	s.tcp, s.udp = tcp, udp
	go s.serveDiscovery(udp)
	go s.serveTCP(tcp)
	log.Printf("server listening on tcp :%d, udp :%d", TCPPort, UDPPort)
	return nil
}

// Stop closes both listeners and every open client connection.
func (s *Server) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.conns {
		c.Close() // also aborts uploads in progress; their temp files are removed
	}
	if s.tcp != nil {
		s.tcp.Close()
		s.tcp = nil
	}
	if s.udp != nil {
		s.udp.Close()
		s.udp = nil
	}
}

func (s *Server) serveDiscovery(conn *net.UDPConn) {
	buf := make([]byte, 1024)
	for {
		n, addr, err := conn.ReadFromUDP(buf)
		if err != nil {
			return // connection closed by stop()
		}
		if string(buf[:n]) == discoveryMessage {
			reply := fmt.Sprintf("%s:%d", discoveryReply, TCPPort)
			conn.WriteToUDP([]byte(reply), addr)
		}
	}
}

func (s *Server) serveTCP(listener net.Listener) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return // listener closed by stop()
		}
		go s.handleConn(conn)
	}
}

// Activity describes something a client did, for display in the UI.
type Activity struct {
	Kind   string `json:"kind"` // "connected", "disconnected", "download", "upload" or "pairing-code" (the code changed)
	Client string `json:"client"`
	Path   string `json:"path,omitempty"`
	Size   int64  `json:"size,omitempty"`
}

func (s *Server) report(a Activity) {
	s.mu.Lock()
	h := s.activity
	s.mu.Unlock()
	if h != nil {
		h.OnActivity(&a)
	}
}

func (s *Server) handleConn(conn net.Conn) {
	client, _, _ := net.SplitHostPort(conn.RemoteAddr().String())
	s.report(Activity{Kind: "connected", Client: client})
	defer s.report(Activity{Kind: "disconnected", Client: client})
	defer conn.Close()
	s.track(conn, true)
	defer s.track(conn, false)

	idle := &idleReader{conn: conn, timeout: s.commandIdle}
	reader := bufio.NewReaderSize(idle, maxRequestLine)
	var pairedGen uint64 // 0: not paired (generations start at 1)
	attempts := 0
	for {
		line, err := reader.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			sendError(conn, "request too long")
			return
		}
		if err != nil {
			return
		}
		msg := strings.TrimRight(string(line), messageDelim)
		cmd, arg, _ := strings.Cut(msg, ":")
		writeLog("requests.log", fmt.Sprintf("%s: %s", client, redact(cmd, msg)))
		if cmd == "PAIR" {
			if !s.pair(conn, arg, &pairedGen, &attempts) {
				return
			}
			continue
		}
		if !s.pairedFor(pairedGen) {
			sendError(conn, errPairingRequiredMsg)
			continue
		}
		switch cmd {
		case "GETDIR":
			fmt.Fprintf(conn, "DIR:%s\n", s.dirs.SharedDir())
		case "GETFILES":
			s.sendFileList(conn, arg)
		case "REQUEST":
			if size, ok := s.sendFile(conn, arg); ok {
				s.report(Activity{Kind: "download", Client: client, Path: arg, Size: size})
			}
		case "FETCH":
			if size, ok := s.sendFileFrom(conn, arg, 0, -1, 0, true); ok {
				s.report(Activity{Kind: "download", Client: client, Path: arg, Size: size})
			}
		case "RESUME":
			if sent, ok := s.sendResume(conn, arg); ok {
				s.report(Activity{Kind: "download", Client: client, Path: resumePath(arg), Size: sent})
			}
		case "UPLOAD":
			if !s.receiveFile(conn, reader, idle, arg, client) {
				return
			}
		default:
			sendError(conn, "unknown request")
		}
	}
}

func (s *Server) sendFileList(conn net.Conn, rel string) {
	dir, err := ResolveInside(s.dirs.SharedDir(), rel)
	if err != nil {
		sendError(conn, err.Error())
		return
	}
	files, err := ListDir(dir)
	if err != nil {
		sendError(conn, "cannot read folder")
		return
	}
	data, err := json.Marshal(files)
	if err != nil {
		sendError(conn, "cannot encode file list")
		return
	}
	fmt.Fprintf(conn, "FILES:%s\n", data)
}

// sendFile streams the file at rel and reports whether the whole file was sent.
func (s *Server) sendFile(conn net.Conn, rel string) (int64, bool) {
	return s.sendFileFrom(conn, rel, 0, -1, 0, false)
}

// sendFileFrom sends SIZE:<size> (SIZE:<size>:<mtime> with withMtime) and the file's bytes
// from offset, returning how many bytes it sent. With want >= 0 the file must still be want
// bytes long and modified at wantMtime (Unix nanoseconds), otherwise it answers ERROR:file changed.
func (s *Server) sendFileFrom(conn net.Conn, rel string, offset, want, wantMtime int64, withMtime bool) (int64, bool) {
	path, err := ResolveInside(s.dirs.SharedDir(), rel)
	if err != nil || rel == "" {
		sendError(conn, "invalid file path")
		return 0, false
	}
	file, err := os.Open(path)
	if err != nil {
		sendError(conn, "file not found")
		return 0, false
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		sendError(conn, "cannot read file")
		return 0, false
	}
	if info.IsDir() {
		sendError(conn, "folders can't be downloaded yet")
		return 0, false
	}
	mtime := info.ModTime().UnixNano()
	if want >= 0 && (info.Size() != want || mtime != wantMtime) {
		sendError(conn, "file changed")
		return 0, false
	}

	if withMtime {
		fmt.Fprintf(conn, "SIZE:%d:%d\n", info.Size(), mtime)
	} else {
		fmt.Fprintf(conn, "SIZE:%d\n", info.Size()) // v0.1.0 clients parse only a number here
	}
	if err := copyFrom(conn, file, offset); err != nil {
		log.Printf("sending %s failed: %v", rel, err)
		return 0, false
	}
	return info.Size() - offset, true
}

// Idle limits: how long a client may stay silent between requests, and in the middle of an
// upload, before the server hangs up.
const (
	commandIdleTimeout = 10 * time.Minute
	uploadIdleTimeout  = 60 * time.Second
)

// idleReader pushes the read deadline forward before every read, so a connection is only
// dropped when it sends nothing for timeout (slow but steady clients are fine).
type idleReader struct {
	conn    net.Conn
	timeout time.Duration
}

func (r *idleReader) Read(b []byte) (int, error) {
	r.conn.SetReadDeadline(time.Now().Add(r.timeout))
	return r.conn.Read(b)
}

func (s *Server) track(conn net.Conn, open bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !open {
		delete(s.conns, conn)
		return
	}
	if s.conns == nil {
		s.conns = map[net.Conn]struct{}{}
	}
	s.conns[conn] = struct{}{}
}

// redact hides secrets (pairing codes) before a request is logged.
func redact(cmd, msg string) string {
	if cmd == "PAIR" {
		return "PAIR:***"
	}
	return msg
}

func sendError(conn net.Conn, msg string) {
	fmt.Fprintf(conn, "ERROR:%s\n", msg)
}
