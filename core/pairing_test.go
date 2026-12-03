package core

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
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

func TestMain(m *testing.M) {
	pairFailDelay = func(int) time.Duration { return 0 } // keep wrong-code tests fast
	logDir = filepath.Join(os.TempDir(), fmt.Sprintf("transferer-test-logs-%d", os.Getpid()))
	code := m.Run()
	os.RemoveAll(logDir)
	os.Exit(code)
}

func TestPairFailDelay(t *testing.T) {
	if d := defaultPairFailDelay(1); d != 100*time.Millisecond {
		t.Errorf("first delay = %v", d)
	}
	if d := defaultPairFailDelay(1000); d != 2*time.Second {
		t.Errorf("delay not capped: %v", d)
	}
}

func TestPairingCodeNotLogged(t *testing.T) {
	srv, code := pairingServer(t, t.TempDir())
	if err := connectTo(t, srv).Pair(code); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(logDir, "requests.log"))
	if strings.Contains(string(data), code) || !strings.Contains(string(data), "PAIR:***") {
		t.Errorf("requests.log doesn't redact the code:\n%s", data)
	}
}

func TestPairingGoesStaleWhenCodeChanges(t *testing.T) {
	srv, code := pairingServer(t, t.TempDir())
	c := connectTo(t, srv)
	if err := c.Pair(code); err != nil {
		t.Fatal(err)
	}
	srv.SetRequirePairing(true) // new code
	if _, err := c.RemoteDir(); !errors.Is(err, ErrPairingRequired) {
		t.Errorf("old pairing still accepted: %v", err)
	}
	if err := c.Pair(srv.PairingCode()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RemoteDir(); err != nil {
		t.Error(err)
	}
}

func TestPairWhileOffDoesNotCount(t *testing.T) {
	srv := NewServer(staticDir(t.TempDir()))
	c := connectTo(t, srv)
	if err := c.Pair("whatever"); err != nil {
		t.Fatal(err)
	}
	srv.SetRequirePairing(true)
	if _, err := c.RemoteDir(); !errors.Is(err, ErrPairingRequired) {
		t.Errorf("PAIR sent while pairing was off still counts: %v", err)
	}
}

func TestGlobalPairFailuresRotateCode(t *testing.T) {
	srv, code := pairingServer(t, t.TempDir())
	rec := &recorder{}
	srv.SetActivityHandler(rec)
	for i := 0; i < maxPairFailures; i++ {
		c := connectTo(t, srv) // a fresh connection each time dodges the per-connection limit
		if err := c.Pair("bad"); err == nil {
			t.Fatal("wrong code accepted")
		}
		c.Close()
	}
	if srv.PairingCode() == code {
		t.Error("code not changed after many failures")
	}
	if !rec.has("pairing-code", "") {
		t.Error("code change not reported")
	}
	if err := connectTo(t, srv).Pair(code); err == nil {
		t.Error("old code still accepted")
	}
}
