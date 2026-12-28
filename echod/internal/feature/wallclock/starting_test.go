package wallclock

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// logBuffer is a log the loop writes while the test reads it.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// startingClock is a paired clock on a device whose Bluetooth the boot is still setting up, until
// starting is cleared. asked counts the looks at it.
func startingClock(t *testing.T) (f *Feature, starting *atomic.Bool, asked *atomic.Int32) {
	t.Helper()
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().WallClock().Set(true, "AA:BB:CC:DD:EE:44"); err != nil {
		t.Fatalf("saving the wall clock: %v", err)
	}
	starting, asked = new(atomic.Bool), new(atomic.Int32)
	starting.Store(true)
	f = build()
	f.startingPoll = time.Millisecond
	f.btStarting = func() bool { asked.Add(1); return starting.Load() }
	return f, starting, asked
}

// A clock is not dialed while the boot has the controller, and that wait is no failed try: no warning is
// logged, the status stays "Connecting" and the back-off is where it was.
func TestNoDialWhileBluetoothStarts(t *testing.T) {
	f, starting, asked := startingClock(t)
	logged := &logBuffer{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logged, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(old) })

	// The back-off doubles from a millisecond and is all but uncapped: were the looks below counted as
	// misses, the next dial would be minutes away.
	put(t, &reconnectDelay, time.Millisecond)
	put(t, &reconnectDelayMax, time.Hour)
	var dials atomic.Int32
	put(t, &dialClock, func(context.Context, string, time.Duration, time.Duration) (*conn, error) {
		if starting.Load() {
			t.Error("dialed while Bluetooth was starting")
		}
		dials.Add(1)
		return nil, errors.New("host is down")
	})

	run(t, f)

	waitFor(t, "the loop to look at Bluetooth a while", func() bool { return asked.Load() >= 20 })
	if s := f.Status(); s != "Connecting" {
		t.Errorf("status %q while Bluetooth starts, want Connecting", s)
	}
	if s := logged.String(); s != "" {
		t.Errorf("logged while Bluetooth starts:\n%s", s)
	}
	starting.Store(false)
	waitFor(t, "the clock to be dialed again and again", func() bool { return dials.Load() >= 3 })
}

func TestWaitingForBluetoothEndsWithTheContext(t *testing.T) {
	f, _, asked := startingClock(t)
	f.startingPoll = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- f.Run(ctx) }()
	waitFor(t, "the loop to wait for Bluetooth", func() bool { return asked.Load() > 0 })
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return")
	}
}

// Pair wall clock pressed while Bluetooth starts searches once it is up.
func TestPairingWaitsForBluetooth(t *testing.T) {
	f, starting, asked := startingClock(t)
	searched := make(chan bool, 1)
	put(t, &pairClock, func(f *Feature) {
		searched <- starting.Load()
		f.failed("No clock found in pairing mode")
	})
	if err := f.Pair(); err != nil {
		t.Fatalf("Pair: %v", err)
	}
	waitFor(t, "the pairing to look at Bluetooth", func() bool { return asked.Load() >= 5 })
	if s := f.Status(); s != "Pairing" || !f.Pairing() {
		t.Errorf("status %q, pairing %v while Bluetooth starts", s, f.Pairing())
	}
	starting.Store(false)
	select {
	case early := <-searched:
		if early {
			t.Error("searched while Bluetooth was starting")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the search never started")
	}
	waitFor(t, "the pairing to end", func() bool { return !f.Pairing() })
}

func TestPairingWaitEndsWhenTheClockIsTurnedOff(t *testing.T) {
	f, _, _ := startingClock(t)
	put(t, &pairClock, func(*Feature) { t.Error("searched with the clock turned off") })
	if err := f.Pair(); err != nil {
		t.Fatalf("Pair: %v", err)
	}
	f.SetOn(false)
	waitFor(t, "the pairing to be given up", func() bool { return !f.Pairing() && f.Status() == "Off" })
}

func TestNoSniffRequestWhileBluetoothStarts(t *testing.T) {
	f, starting, asked := startingClock(t)
	f.sniffAfter, f.sniffEvery = time.Millisecond, time.Millisecond
	sniffed := make(chan bool, 1)
	f.requestSniff = func(context.Context, string) error {
		select {
		case sniffed <- starting.Load():
		default:
		}
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f.keepSniffing(ctx, "AA:BB:CC:DD:EE:44", nil) }()
	t.Cleanup(func() { cancel(); <-done })
	waitFor(t, "sniff mode to be due a few times", func() bool { return asked.Load() >= 5 })
	starting.Store(false)
	select {
	case early := <-sniffed:
		if early {
			t.Error("asked the controller while Bluetooth was starting")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("sniff mode was never asked for")
	}
}
