package core

import (
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"time"
)

const (
	errPairingRequiredMsg = "pairing required"
	// maxPairAttempts is how many wrong codes a connection may send before it is dropped.
	maxPairAttempts = 5
	// maxPairFailures is how many wrong codes, across all connections, make the server
	// switch to a new code (reported as a "pairing-code" activity).
	maxPairFailures = 20
)

// pairFailDelay slows down each wrong-code reply as failures pile up, to make guessing slow.
// A variable so tests can turn it off.
var pairFailDelay = defaultPairFailDelay

func defaultPairFailDelay(failures int) time.Duration {
	return min(time.Duration(failures)*100*time.Millisecond, 2*time.Second)
}

var (
	ErrPairingRequired    = errors.New(errPairingRequiredMsg)
	ErrPairingUnsupported = errors.New("this server doesn't support pairing: update Transferer on the server")
)

// SetRequirePairing makes clients enter a pairing code before they can do anything.
// Turning it on generates a new code; Start generates a fresh one each time too.
func (s *Server) SetRequirePairing(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requirePair = on
	s.resetPairingLocked()
}

// resetPairingLocked starts a new pairing generation: a new code (if pairing is on), no
// failures counted, and every earlier pairing invalid. Callers must hold mu.
func (s *Server) resetPairingLocked() {
	s.pairGen++
	s.pairFailures = 0
	s.pairingCode = ""
	if s.requirePair {
		s.pairingCode = newPairingCode()
	}
}

// pairedFor reports whether a connection that paired in generation gen may make requests.
func (s *Server) pairedFor(gen uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.requirePair || gen == s.pairGen
}

// PairingCode returns the code clients must send, or "" if pairing isn't required.
func (s *Server) PairingCode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pairingCode
}

// pair handles "PAIR:<code>" and reports whether the connection may stay open.
// On success *pairedGen is set to the current pairing generation.
func (s *Server) pair(conn net.Conn, code string, pairedGen *uint64, attempts *int) bool {
	s.mu.Lock()
	if !s.requirePair {
		s.mu.Unlock()
		io.WriteString(conn, "OK\n") // nothing to pair with; don't remember it either
		return true
	}
	if subtle.ConstantTimeCompare([]byte(code), []byte(s.pairingCode)) == 1 {
		*pairedGen = s.pairGen
		s.mu.Unlock()
		io.WriteString(conn, "OK\n")
		return true
	}
	s.pairFailures++
	failures, rotated := s.pairFailures, false
	if s.pairFailures >= maxPairFailures {
		s.resetPairingLocked()
		rotated = true
	}
	s.mu.Unlock()
	if rotated {
		s.report(Activity{Kind: "pairing-code"})
	}
	time.Sleep(pairFailDelay(failures))

	*attempts++
	if *attempts >= maxPairAttempts {
		sendError(conn, "too many wrong pairing codes")
		return false
	}
	sendError(conn, "wrong pairing code")
	return true
}

// newPairingCode returns a random 6-digit code.
func newPairingCode() string {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		panic(err) // crypto/rand doesn't fail on supported platforms
	}
	return fmt.Sprintf("%06d", n.Int64())
}

// Pair sends the server's pairing code. Call it when a request fails with ErrPairingRequired;
// after it succeeds the connection can be used normally.
func (c *Client) Pair(code string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err := c.request("PAIR:"+code, "OK")
	if err != nil && err.Error() == "unknown request" {
		return ErrPairingUnsupported
	}
	return err
}
