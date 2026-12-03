package core

import (
	"errors"
	"io"
	"regexp"
	"strings"
	"testing"
)

func pairingServer(t *testing.T, dir string) (*Server, string) {
	t.Helper()
	srv := NewServer(staticDir(dir))
	srv.SetRequirePairing(true)
	code := srv.PairingCode()
	if !regexp.MustCompile(`^\d{6}$`).MatchString(code) {
		t.Fatalf("pairing code %q is not 6 digits", code)
	}
	return srv, code
}

func TestPairing(t *testing.T) {
	shared := t.TempDir()
	srv, code := pairingServer(t, shared)
	srv.SetAllowUploads(true)
	c := connectTo(t, srv)

	if _, err := c.RemoteDir(); !errors.Is(err, ErrPairingRequired) {
		t.Fatalf("before pairing: err = %v", err)
	}
	if _, err := c.ListFiles(""); !errors.Is(err, ErrPairingRequired) {
		t.Errorf("listing before pairing: err = %v", err)
	}
	if _, err := c.Upload(writeTemp(t, "a.txt", "x"), "", nil); !errors.Is(err, ErrPairingRequired) {
		t.Errorf("upload before pairing: err = %v", err)
	}
	if es := entries(t, shared); len(es) != 0 {
		t.Errorf("unpaired upload wrote %v", es)
	}
	if err := c.Pair("000000x"); err == nil || !strings.Contains(err.Error(), "wrong") {
		t.Errorf("wrong code: err = %v", err)
	}
	if err := c.Pair(code); err != nil {
		t.Fatal(err)
	}
	if dir, err := c.RemoteDir(); err != nil || dir != shared {
		t.Errorf("after pairing: %q, %v", dir, err)
	}

	// Another connection has to pair on its own.
	if _, err := connectTo(t, srv).RemoteDir(); !errors.Is(err, ErrPairingRequired) {
		t.Errorf("second connection: err = %v", err)
	}
}

func TestPairingAttemptLimit(t *testing.T) {
	srv, _ := pairingServer(t, t.TempDir())
	conn, r := rawConnTo(t, srv)
	for i := 1; i < maxPairAttempts; i++ {
		if got := roundTrip(t, conn, r, "PAIR:bad\r\n"); got != "ERROR:wrong pairing code" {
			t.Fatalf("attempt %d -> %q", i, got)
		}
	}
	if got := roundTrip(t, conn, r, "PAIR:bad\r\n"); got != "ERROR:too many wrong pairing codes" {
		t.Fatalf("last attempt -> %q", got)
	}
	if _, err := r.ReadString('\n'); err != io.EOF {
		t.Errorf("connection still open: %v", err)
	}
}

func TestPairingToggle(t *testing.T) {
	srv, _ := pairingServer(t, t.TempDir())
	srv.SetRequirePairing(true)
	if srv.PairingCode() == "" {
		t.Error("no code after re-enabling")
	}
	srv.SetRequirePairing(false)
	if srv.PairingCode() != "" {
		t.Error("code still set with pairing off")
	}
	c := connectTo(t, srv)
	if err := c.Pair("anything"); err != nil {
		t.Errorf("PAIR without pairing required: %v", err)
	}
	if _, err := c.RemoteDir(); err != nil {
		t.Error(err)
	}
}

func TestPairWithOldServer(t *testing.T) {
	c := fakeServer(t, "ERROR:unknown request\n")
	if err := c.Pair("123456"); !errors.Is(err, ErrPairingUnsupported) {
		t.Errorf("err = %v, want ErrPairingUnsupported", err)
	}
}
