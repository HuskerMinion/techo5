package libraries

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/netguard"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

func TestDialLANRefusesNonLAN(t *testing.T) {
	savedOwn := netguard.OwnIP
	t.Cleanup(func() { netguard.OwnIP = savedOwn })
	netguard.OwnIP = func(ip net.IP) bool { return ip.Equal(net.ParseIP("192.168.1.50")) }

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	for _, host := range []string{
		"127.0.0.1",
		"::1",
		"169.254.1.1",
		"fe80::1",
		"224.0.0.1",
		"0.0.0.0",
		"192.168.1.50", // device's own LAN address
		"8.8.8.8",
		"1.1.1.1",
		"2001:4860:4860::8888",
	} {
		c, err := dialLAN(ctx, host, time.Second)
		if err == nil {
			_ = c.Close()
			t.Errorf("dialLAN(%s) unexpectedly connected", host)
			continue
		}
		if !errors.Is(err, errLANRefused) {
			t.Errorf("dialLAN(%s) failed with %v, want errLANRefused", host, err)
		}
	}
}

func TestPoolReuseIdleAndOpenFilePin(t *testing.T) {
	shareDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(shareDir, "rom.bin"), []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	base := NewDirConnector(shareDir)

	var connects, closes atomic.Int32
	conn := fakeConnector{
		connect: func(ctx context.Context, lib Library) (Share, error) {
			connects.Add(1)
			sh, err := base.Connect(ctx, lib)
			if err != nil {
				return nil, err
			}
			return &closeHookShare{
				Share: sh,
				onClose: func() error {
					closes.Add(1)
					return sh.Close()
				},
			}, nil
		},
	}

	m := newTestManager(t, conn, func(o *Options) {
		o.IdleTimeout = 40 * time.Millisecond
	})
	ctx := context.Background()

	v, err := m.Add(ctx, Library{Name: "Games", Host: "198.51.100.10", Share: "games"})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := m.Assign("emu", "roms", v.ID, ""); err != nil {
		t.Fatalf("Assign: %v", err)
	}
	// Reset counts after Add's Test connection.
	connects.Store(0)
	closes.Store(0)

	// Two ops reuse one pooled connection.
	if _, _, err := m.List(ctx, "emu", "roms", "", "", 10); err != nil {
		t.Fatalf("List 1: %v", err)
	}
	if _, err := m.Stat(ctx, "emu", "roms", "rom.bin"); err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if got := connects.Load(); got != 1 {
		t.Fatalf("connects = %d, want 1", got)
	}

	// An open uncached file pins the pooled connection open past IdleTimeout.
	f, err := m.Open(ctx, "emu", "roms", "rom.bin", false)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	time.Sleep(80 * time.Millisecond)
	if got := closes.Load(); got != 0 {
		t.Fatalf("connection closed while file was still open (closes=%d)", got)
	}
	buf := make([]byte, 4)
	if n, err := f.ReadAt(buf, 2); err != nil || n != 4 || string(buf) != "2345" {
		t.Fatalf("ReadAt = (%d, %q, %v)", n, string(buf), err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Once idle after Close, the connection closes automatically.
	deadline := time.Now().Add(time.Second)
	for closes.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := closes.Load(); got != 1 {
		t.Fatalf("idle connection did not close (closes=%d)", got)
	}

	// Next op opens a fresh connection.
	if _, err := m.Stat(ctx, "emu", "roms", "rom.bin"); err != nil {
		t.Fatalf("Stat after idle close: %v", err)
	}
	if got := connects.Load(); got != 2 {
		t.Fatalf("connects after reconnect = %d, want 2", got)
	}
}

func TestPoolReconnectOnceAndStatus(t *testing.T) {
	var (
		connects atomic.Int32
		failNext atomic.Int32
		offline  atomic.Bool
		stateLog []string
	)
	conn := fakeConnector{
		connect: func(ctx context.Context, lib Library) (Share, error) {
			connects.Add(1)
			if offline.Load() {
				return nil, &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}
			}
			return &fakeShare{
				readDir: func(context.Context, string) ([]Entry, error) {
					if failNext.Add(-1) >= 0 {
						return nil, io.EOF
					}
					return []Entry{{Name: "ok.rom", Size: 4}}, nil
				},
			}, nil
		},
	}

	m := newTestManager(t, conn, func(o *Options) {
		o.OnStateChange = func(_ string, st addonapi.LibraryStatus) {
			stateLog = append(stateLog, st.State)
		}
	})
	ctx := context.Background()

	v, err := m.Add(ctx, Library{Name: "NAS", Host: "198.51.100.10", Share: "games"})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := m.Assign("emu", "roms", v.ID, ""); err != nil {
		t.Fatalf("Assign: %v", err)
	}
	connects.Store(0)
	stateLog = nil

	// Prime the pooled connection.
	if _, _, err := m.List(ctx, "emu", "roms", "", "", 10); err != nil {
		t.Fatalf("initial List: %v", err)
	}
	if connects.Load() != 1 {
		t.Fatalf("connects = %d, want 1", connects.Load())
	}

	// Fail one op with io.EOF: pool reconnects once and succeeds.
	failNext.Store(1)
	entries, _, err := m.List(ctx, "emu", "roms", "", "", 10)
	if err != nil || len(entries) != 1 || entries[0].Name != "ok.rom" {
		t.Fatalf("List after single drop = (%+v, %v)", entries, err)
	}
	if connects.Load() != 2 {
		t.Fatalf("connects after reconnect = %d, want 2", connects.Load())
	}
	uses := []addonapi.LibraryUse{{ID: "roms"}}
	if st := m.Status("emu", uses); st[0].State != addonapi.LibraryOK {
		t.Fatalf("Status = %+v, want ok", st)
	}

	// Take the share offline: op fails with ErrLibraryUnreachable and Status flips to unreachable.
	offline.Store(true)
	failNext.Store(1)
	_, _, err = m.List(ctx, "emu", "roms", "", "", 10)
	if !errors.Is(err, serve.ErrLibraryUnreachable) {
		t.Fatalf("offline List err = %v, want ErrLibraryUnreachable", err)
	}
	if st := m.Status("emu", uses); st[0].State != addonapi.LibraryUnreachable {
		t.Fatalf("Status offline = %+v, want unreachable", st)
	}

	// Bring the share back: op succeeds and Status flips back to ok.
	offline.Store(false)
	failNext.Store(0)
	if _, _, err := m.List(ctx, "emu", "roms", "", "", 10); err != nil {
		t.Fatalf("List after recovery: %v", err)
	}
	if st := m.Status("emu", uses); st[0].State != addonapi.LibraryOK {
		t.Fatalf("Status recovered = %+v, want ok", st)
	}
	if len(stateLog) != 2 || stateLog[0] != addonapi.LibraryUnreachable || stateLog[1] != addonapi.LibraryOK {
		t.Errorf("state transitions = %v, want [unreachable ok]", stateLog)
	}
}

type closeHookShare struct {
	Share
	onClose func() error
}

func (c *closeHookShare) Close() error { return c.onClose() }
