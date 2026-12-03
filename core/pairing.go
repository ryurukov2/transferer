package core

import (
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
)

const (
	errPairingRequiredMsg = "pairing required"
	// maxPairAttempts is how many wrong codes a connection may send before it is dropped.
	maxPairAttempts = 5
)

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
	s.pairingCode = ""
	if on {
		s.pairingCode = newPairingCode()
	}
}

// PairingCode returns the code clients must send, or "" if pairing isn't required.
func (s *Server) PairingCode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pairingCode
}

// pair handles "PAIR:<code>" and reports whether the connection may stay open.
func (s *Server) pair(conn net.Conn, code string, paired *bool, attempts *int) bool {
	want := s.PairingCode()
	if want == "" || subtle.ConstantTimeCompare([]byte(code), []byte(want)) == 1 {
		*paired = true
		io.WriteString(conn, "OK\n")
		return true
	}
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
