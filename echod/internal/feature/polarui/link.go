package polarui

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// The screen program connects to a socket here. Both ways the messages are JSON, one to a line.
const (
	socketPath = "/run/techo5/polar.sock"
	sendWait   = 500 * time.Millisecond
	restart    = time.Second
)

// programNames are where the screen program is looked for, after beside the daemon itself.
var programNames = []string{"/data/polar/polar-screen", "/usr/local/bin/polar-screen"}

type link struct {
	mu       sync.Mutex
	listener net.Listener
	conn     net.Conn
	sent     map[string]string // the last line of each type, so only changes are sent
}

// command is what the screen program says: something was tapped.
type command struct {
	Type    string  `json:"type"`
	Value   float64 `json:"value"`
	On      bool    `json:"on"`
	Seconds int     `json:"seconds"`
	ID      string  `json:"id"`
	Text    string  `json:"text"` // what was typed, with an entry's "ok"

	// A tap on the settings: where it landed.
	Target string `json:"target"`
	Cat    int    `json:"cat"`
	Part   int    `json:"part"`
	Opt    int    `json:"opt"`
}

func (u *UI) listen() error {
	if err := os.MkdirAll(filepath.Dir(socketPath), 0o755); err != nil {
		return fmt.Errorf("polar screen: %w", err)
	}
	if err := os.Remove(socketPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("polar screen: removing the old socket: %w", err)
	}
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		return fmt.Errorf("polar screen: %w", err)
	}
	if err := os.Chmod(socketPath, 0o600); err != nil {
		listener.Close()
		return fmt.Errorf("polar screen: closing the socket to others: %w", err)
	}
	u.link.mu.Lock()
	u.link.listener = listener
	u.link.mu.Unlock()
	safe.Go("polar screen socket", func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				slog.Info("polar screen: no longer listening", "err", err)
				return
			}
			u.serve(conn)
		}
	})
	return nil
}

// serve reads one connection's commands until it ends. One screen is served at a time.
func (u *UI) serve(conn net.Conn) {
	u.link.mu.Lock()
	u.link.conn, u.link.sent = conn, map[string]string{}
	u.link.mu.Unlock()
	slog.Info("polar screen: connected")
	u.wake()

	defer func() {
		u.link.mu.Lock()
		u.link.conn = nil
		u.link.mu.Unlock()
		conn.Close()
		slog.Info("polar screen: disconnected")
	}()

	lines := bufio.NewScanner(conn)
	for lines.Scan() {
		var c command
		if err := json.Unmarshal(lines.Bytes(), &c); err != nil {
			slog.Warn("polar screen: unreadable command", "err", err)
			continue
		}
		u.do(c)
		u.wake()
	}
}

// send writes a message, if it differs from the last of its kind. A screen that does not read is
// dropped, never waited for.
func (l *link) send(kind string, message any) {
	line, err := json.Marshal(message)
	if err != nil {
		slog.Error("polar screen: encoding failed", "kind", kind, "err", err)
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.conn == nil || l.sent[kind] == string(line) {
		return
	}
	err = l.conn.SetWriteDeadline(time.Now().Add(sendWait))
	if err == nil {
		_, err = l.conn.Write(append(line, '\n'))
	}
	if err != nil {
		slog.Warn("polar screen: sending failed", "err", err)
		l.conn.Close() // serve ends and forgets it
		return
	}
	l.sent[kind] = string(line)
}

func (l *link) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.listener != nil {
		l.listener.Close()
	}
	if l.conn != nil {
		l.conn.Close()
	}
}

func program() (string, bool) {
	names := programNames
	if self, err := os.Executable(); err == nil {
		names = append([]string{filepath.Join(filepath.Dir(self), "polar-screen")}, names...)
	}
	for _, name := range names {
		if info, err := os.Stat(name); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return name, true
		}
	}
	return "", false
}

// supervise runs the screen program, and runs it again when it ends.
func (u *UI) supervise(ctx context.Context) {
	missing := false
	for ctx.Err() == nil {
		path, ok := program()
		if !ok {
			if !missing {
				slog.Warn("polar screen: the screen program is not installed", "looked", programNames)
				missing = true
			}
		} else {
			cmd := exec.CommandContext(ctx, path)
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			if err := cmd.Run(); err != nil && ctx.Err() == nil {
				slog.Warn("polar screen: the screen program ended", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(restart):
		}
	}
}
