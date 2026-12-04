package core

import (
	"io"
	"testing"
	"time"
)

func TestIdleConnectionDropped(t *testing.T) {
	srv := NewServer(staticDir(t.TempDir()))
	srv.commandIdle = 50 * time.Millisecond
	conn, r := rawConnTo(t, srv)
	// Steady requests keep it open past the timeout...
	for i := 0; i < 4; i++ {
		time.Sleep(20 * time.Millisecond)
		if got := roundTrip(t, conn, r, "GETDIR\r\n"); got[:4] != "DIR:" {
			t.Fatalf("got %q", got)
		}
	}
	// ...silence doesn't.
	if _, err := r.ReadString('\n'); err != io.EOF {
		t.Errorf("idle connection not closed: %v", err)
	}
}

func TestStalledUploadDropped(t *testing.T) {
	shared := t.TempDir()
	srv := uploadServer(shared, true)
	srv.uploadIdle = 50 * time.Millisecond
	conn, r := rawConnTo(t, srv)
	if got := roundTrip(t, conn, r, "UPLOAD:100:a.txt\r\n"); got != "READY" {
		t.Fatalf("got %q", got)
	}
	io.WriteString(conn, "partial")
	waitFor(t, func() bool { return len(entries(t, shared)) == 0 })
	if _, err := r.ReadString('\n'); err != io.EOF {
		t.Errorf("stalled upload not dropped: %v", err)
	}
}

func TestStopClosesConnections(t *testing.T) {
	shared := t.TempDir()
	srv := uploadServer(shared, true)
	conn, r := rawConnTo(t, srv)
	if got := roundTrip(t, conn, r, "UPLOAD:100:a.txt\r\n"); got != "READY" {
		t.Fatalf("got %q", got)
	}
	io.WriteString(conn, "partial")
	srv.Stop()
	if _, err := r.ReadString('\n'); err != io.EOF {
		t.Errorf("connection survived Stop: %v", err)
	}
	waitFor(t, func() bool { return len(entries(t, shared)) == 0 })
}
