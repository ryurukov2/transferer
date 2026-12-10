package core

import (
	"bufio"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// rawConn starts a Server on dir and returns the client end of the connection,
// for sending hand-written requests.
func rawConn(t *testing.T, dir string) (net.Conn, *bufio.Reader) {
	t.Helper()
	return rawConnTo(t, NewServer(staticDir(dir)))
}

func rawConnTo(t *testing.T, srv *Server) (net.Conn, *bufio.Reader) {
	t.Helper()
	serverConn, clientConn := net.Pipe()
	go srv.handleConn(serverConn)
	t.Cleanup(func() { clientConn.Close() })
	clientConn.SetDeadline(time.Now().Add(5 * time.Second))
	return clientConn, bufio.NewReader(clientConn)
}

func roundTrip(t *testing.T, conn net.Conn, r *bufio.Reader, req string) string {
	t.Helper()
	go io.WriteString(conn, req)
	line, err := r.ReadString('\n')
	if err != nil {
		t.Fatalf("%q: no reply: %v", req, err)
	}
	return strings.TrimRight(line, "\n")
}

func TestUnknownAndMalformedRequests(t *testing.T) {
	dir := t.TempDir()
	conn, r := rawConn(t, dir)
	for _, req := range []string{"\r\n", "FOO\r\n", "getdir\r\n", "GETDIR:extra:stuff\n", ":\r\n", "REQUEST\r\n"} {
		got := roundTrip(t, conn, r, req)
		switch req {
		case "GETDIR:extra:stuff\n":
			if got != "DIR:"+dir {
				t.Errorf("%q -> %q", req, got)
			}
		default:
			if !strings.HasPrefix(got, "ERROR:") {
				t.Errorf("%q -> %q, want an error", req, got)
			}
		}
	}
	// The connection is still usable afterwards.
	if got := roundTrip(t, conn, r, "GETDIR\r\n"); got != "DIR:"+dir {
		t.Errorf("GETDIR after errors -> %q", got)
	}
}

func TestTraversalVariants(t *testing.T) {
	parent := t.TempDir()
	shared := filepath.Join(parent, "shared")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir(shared, 0o755))
	must(os.WriteFile(filepath.Join(parent, "secret.txt"), []byte("secret"), 0o644))
	must(os.Mkdir(filepath.Join(parent, "private"), 0o755))
	must(os.WriteFile(filepath.Join(shared, "ok.txt"), []byte("ok"), 0o644))
	must(os.Mkdir(filepath.Join(shared, "sub"), 0o755))
	if err := os.Symlink(filepath.Join(parent, "secret.txt"), filepath.Join(shared, "link.txt")); err != nil {
		t.Skip("symlinks unsupported:", err)
	}
	must(os.Symlink(filepath.Join(parent, "private"), filepath.Join(shared, "linkdir")))
	must(os.Symlink(filepath.Join(shared, "ok.txt"), filepath.Join(shared, "inside.txt")))

	conn, r := rawConn(t, shared)
	bad := []string{
		"..", "../secret.txt", "sub/../../secret.txt", "/etc/passwd", filepath.Join(parent, "secret.txt"),
		"link.txt", "linkdir", "linkdir/x",
	}
	backslashed := []string{`..\secret.txt`, `sub\..\..\secret.txt`}
	if runtime.GOOS == "windows" {
		// Backslashes are separators on Windows, so these must be refused as traversal.
		bad = append(bad, backslashed...)
	} else {
		// Elsewhere they are plain file names inside the shared folder and are served as such.
		for _, name := range backslashed {
			must(os.WriteFile(filepath.Join(shared, name), []byte("local"), 0o644))
			if got := roundTrip(t, conn, r, "REQUEST:"+name+"\r\n"); got != "SIZE:5" {
				t.Fatalf("REQUEST:%s -> %q, want the local file", name, got)
			}
			if body := make([]byte, 5); readFull(r, body) != nil || string(body) != "local" {
				t.Fatalf("REQUEST:%s served %q", name, body)
			}
		}
	}
	for _, p := range bad {
		if got := roundTrip(t, conn, r, "REQUEST:"+p+"\r\n"); !strings.HasPrefix(got, "ERROR:") {
			t.Fatalf("REQUEST:%s -> %q", p, got) // the stream is now out of sync
		}
		if got := roundTrip(t, conn, r, "GETFILES:"+p+"\r\n"); !strings.HasPrefix(got, "ERROR:") {
			t.Errorf("GETFILES:%s -> %q", p, got)
		}
	}
	// A symlink that stays inside the shared folder is fine.
	if got := roundTrip(t, conn, r, "REQUEST:inside.txt\r\n"); got != "SIZE:2" {
		t.Errorf("REQUEST:inside.txt -> %q", got)
	}
}

func readFull(r *bufio.Reader, b []byte) error {
	_, err := io.ReadFull(r, b)
	return err
}

// fakeServer answers the first request on a pipe with reply, then closes.
func fakeServer(t *testing.T, reply string) *Client {
	t.Helper()
	serverConn, clientConn := net.Pipe()
	go func() {
		defer serverConn.Close()
		bufio.NewReader(serverConn).ReadString('\n')
		io.WriteString(serverConn, reply)
	}()
	c := &Client{conn: clientConn, reader: bufio.NewReader(clientConn)}
	t.Cleanup(c.Close)
	return c
}

func TestClientErrorResponse(t *testing.T) {
	c := fakeServer(t, "ERROR:boom\n")
	if _, err := c.ListFiles(""); err == nil || err.Error() != "boom" {
		t.Errorf("err = %v, want boom", err)
	}
	c = fakeServer(t, "WHAT\n")
	if _, err := c.RemoteDir(); err == nil {
		t.Error("unexpected reply accepted")
	}
	c = fakeServer(t, "FILES:not json\n")
	if _, err := c.ListFiles(""); err == nil {
		t.Error("invalid json accepted")
	}
	c = fakeServer(t, "SIZE:abc\n")
	if _, err := c.Download("a.txt", t.TempDir(), nil); err == nil {
		t.Error("invalid size accepted")
	}
}

func TestServerClosesMidFile(t *testing.T) {
	save := t.TempDir()
	c := fakeServer(t, "SIZE:100\n0123456789")
	_, err := c.Download("a.txt", save, nil)
	if err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Fatalf("err = %v, want an interrupted transfer", err)
	}
	if entries, _ := os.ReadDir(save); len(entries) != 0 {
		t.Errorf("partial file left behind: %v", entries)
	}
	if _, err := c.RemoteDir(); err != ErrNotConnected {
		t.Errorf("after a broken transfer err = %v, want ErrNotConnected", err)
	}
}

func TestDiscoveryReply(t *testing.T) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(staticDir(""))
	srv.SetRequirePairing(true) // must not change the reply
	go srv.serveDiscovery(conn)
	defer conn.Close()

	client, err := net.DialUDP("udp4", nil, conn.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	client.SetDeadline(time.Now().Add(5 * time.Second))
	client.Write([]byte("NOT_DISCOVERY"))
	client.Write([]byte(discoveryMessage))
	buf := make([]byte, 1024)
	n, err := client.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	// The reply format is frozen: v0.1.0 clients append everything after the prefix to the IP.
	if string(buf[:n]) != "FILE_SERVER_RESPONSE::8888" {
		t.Errorf("discovery reply changed: %q", buf[:n])
	}
	addr, ok := parseDiscoveryReply(net.IPv4(10, 0, 0, 5), string(buf[:n]))
	if !ok || addr != "10.0.0.5:8888" {
		t.Errorf("reply %q parsed as %q, %v", buf[:n], addr, ok)
	}
}

func TestParseDiscoveryReply(t *testing.T) {
	ip := net.IPv4(192, 168, 1, 2)
	cases := map[string]string{
		discoveryReply + ":8888":  "192.168.1.2:8888",
		discoveryReply + ":1234":  "192.168.1.2:1234",
		discoveryReply + "8888":   "",
		discoveryReply + ":":      "",
		discoveryReply + ":abc":   "",
		discoveryReply + ":0":     "",
		discoveryReply + ":99999": "",
		discoveryReply + ":+80":   "",
		"HELLO:8888":              "",
		"":                        "",
	}
	for msg, want := range cases {
		got, ok := parseDiscoveryReply(ip, msg)
		if got != want || ok != (want != "") {
			t.Errorf("parseDiscoveryReply(%q) = %q, %v; want %q", msg, got, ok, want)
		}
	}
}

func TestVeryLongLine(t *testing.T) {
	conn, r := rawConn(t, t.TempDir())
	long := "GETFILES:" + strings.Repeat("a", 1<<20) + "\r\n"
	if got := roundTrip(t, conn, r, long); !strings.HasPrefix(got, "ERROR:") {
		t.Errorf("long line -> %.40q", got)
	}
	// The server drops a client that sends oversized requests.
	if _, err := r.ReadString('\n'); err != io.EOF {
		t.Errorf("connection still open after an oversized request: %v", err)
	}
}

func TestSetNetworks(t *testing.T) {
	t.Cleanup(func() { SetNetworks(nil) })
	SetNetworks([]string{"192.168.1.5/24", "bad", "fe80::1/64", "127.0.0.1/8", "10.0.0.7/8"})
	got := LocalAddresses()
	want := []string{"192.168.1.5:8888", "10.0.0.7:8888"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("LocalAddresses() = %v, want %v", got, want)
	}
	nets, _ := localNetworks()
	if b := broadcastAddr(nets[0]).String(); b != "192.168.1.255" {
		t.Fatalf("broadcast = %s, want 192.168.1.255", b)
	}
	SetNetworks(nil)
	if nets, err := localNetworks(); err == nil && len(nets) > 0 && nets[0].IP.Equal(net.ParseIP("192.168.1.5")) {
		t.Fatal("SetNetworks(nil) did not clear the override")
	}
}

func TestLimitedBroadcastFallback(t *testing.T) {
	n := &net.IPNet{IP: net.IPv4zero.To4(), Mask: net.CIDRMask(0, 32)}
	if b := broadcastAddr(n).String(); b != "255.255.255.255" {
		t.Fatalf("fallback broadcast = %s", b)
	}
}
