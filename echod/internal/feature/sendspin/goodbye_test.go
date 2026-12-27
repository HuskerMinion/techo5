package sendspin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// The switch turned off, or the daemon stopping, ends the sessions and closes the port, once. The port is
// closed by a stand-in: the real one runs iptables.
func TestStopEndsTheSessions(t *testing.T) {
	was := closePort
	closed := 0
	closePort = func(string) error { closed++; return nil }
	t.Cleanup(func() { closePort = was })

	ctx, cancel := context.WithCancel(context.Background())
	p := &Player{state: &esphome.TextSensor{}, running: cancel}
	p.stop()
	p.stop()
	if ctx.Err() == nil || closed != 1 {
		t.Errorf("sessions ended: %v, the port closed %d times, want once", ctx.Err() != nil, closed)
	}
}

// A running session that is ended says "restart", read off a real socket as the server reads it: after any
// other goodbye Music Assistant never dials the device again.
func TestARunningSessionSaysGoodbye(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))

	greeted := make(chan struct{})
	heard := make(chan string, 1)
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil { // client/hello
			return
		}
		hello := `{"type":"server/hello","payload":{"server_id":"test","name":"Test",` +
			`"version":1,"active_roles":["player@v1"]}}`
		if conn.WriteMessage(websocket.TextMessage, []byte(hello)) != nil {
			return
		}
		close(greeted)
		for {
			_, b, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var msg struct {
				Type    string `json:"type"`
				Payload struct {
					Reason string `json:"reason"`
				} `json:"payload"`
			}
			if json.Unmarshal(b, &msg) == nil && msg.Type == "client/goodbye" {
				heard <- msg.Payload.Reason
				return
			}
		}
	}))
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	s := newSession(conn, newOut(speaker.New()), nil, "Test", func(string) {})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.run(ctx) }()

	select {
	case <-greeted:
	case <-time.After(5 * time.Second):
		t.Fatal("the session never said hello")
	}
	cancel()

	select {
	case reason := <-heard:
		if reason != "restart" {
			t.Errorf("the server heard goodbye %q, want restart", reason)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the server heard no goodbye")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the session did not end")
	}
}
