//go:build dot && lidar

package zigbee

import (
	"context"
	"errors"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"
)

func TestCheckSerialMissingDevice(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no-ttyS2")
	problem, detail := checkSerial(context.Background(), missing)
	if problem != sayNoSerial {
		t.Errorf("problem = %q, want %q (detail: %q)", problem, sayNoSerial, detail)
	}
}

func TestRelayStreamCopiesBothWaysAndStopsCleanly(t *testing.T) {
	client, srvConn := net.Pipe()
	defer client.Close()
	portHost, portDev := net.Pipe()
	defer portDev.Close()

	// Echo everything sent to the mock radio back to the client.
	go func() {
		defer portDev.Close()
		_, _ = io.Copy(portDev, portDev)
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan ending, 1)
	go func() {
		done <- relayStream(ctx, srvConn, portHost)
	}()

	const msg = "hello efr32"
	if _, err := io.WriteString(client, msg); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(msg))
	if _, err := io.ReadFull(client, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != msg {
		t.Fatalf("got %q, want %q", got, msg)
	}

	_ = client.Close()
	select {
	case e := <-done:
		if e.program || e.silent || e.problem != "" {
			t.Errorf("unexpected ending: %+v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("relayStream did not return after client closed")
	}
}

// brokenPort is a radio that takes nothing and says nothing.
type brokenPort struct{ closed chan struct{} }

func (p *brokenPort) Read([]byte) (int, error)  { <-p.closed; return 0, io.EOF }
func (p *brokenPort) Write([]byte) (int, error) { return 0, errors.New("input/output error") }
func (p *brokenPort) Close() error {
	select {
	case <-p.closed:
	default:
		close(p.closed)
	}
	return nil
}

func TestAPortThatTakesNothingIsTheRadiosFailure(t *testing.T) {
	client, srvConn := net.Pipe()
	defer client.Close()
	done := make(chan ending, 1)
	go func() { done <- relayStream(context.Background(), srvConn, &brokenPort{closed: make(chan struct{})}) }()
	go func() { _, _ = io.WriteString(client, "hello") }()
	select {
	case e := <-done:
		if !e.program || e.detail != "input/output error" {
			t.Errorf("ending: %+v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("relayStream did not return")
	}
}
