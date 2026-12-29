//go:build linux

package asp

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// shellProvider sends READY and two blocks, then runs a shell command.
func shellProvider(t *testing.T, then string) *exec.Cmd {
	t.Helper()
	f := filepath.Join(t.TempDir(), "wire")
	w := []byte{ReadyCaptureByte}
	for i := range 2 {
		w = append(w, bytes.Repeat([]byte{byte(i + 1)}, providerBytes)...)
	}
	if err := os.WriteFile(f, w, 0o600); err != nil {
		t.Fatal(err)
	}
	return exec.Command("/bin/sh", "-c", "cat \"$0\"; "+then, f)
}

func TestProviderSession(t *testing.T) {
	p, err := startProvider(context.Background(), shellProvider(t, "cat >/dev/null; exit 0"))
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		b, err := p.Read()
		if err != nil || len(b) != 10880 || b[0] != byte(i+1) || b[len(b)-1] != byte(i+1) {
			t.Fatalf("block %d: %d bytes, %v", i, len(b), err)
		}
	}
	if err := p.Close(); err != nil {
		t.Errorf("a provider that stops when asked: %v", err)
	}
	if err := p.Close(); err != nil {
		t.Errorf("closed twice: %v", err)
	}
	if _, err := p.Read(); err == nil {
		t.Error("read after the close")
	}
}

func TestProviderThatStalls(t *testing.T) {
	p, err := startProvider(context.Background(), shellProvider(t, "cat >/dev/null; exit 0"))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	for range 2 {
		if _, err := p.Read(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.Read(); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("no block in time: got %v", err)
	}
}

func TestProviderThatWillNotStop(t *testing.T) {
	defer func(d time.Duration) { providerStop = d }(providerStop)
	providerStop = 100 * time.Millisecond
	p, err := startProvider(context.Background(), shellProvider(t, "exec sleep 60"))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err == nil {
		t.Error("a killed provider passed for one that gave the hardware back")
	}
}

func TestProviderThatDiesAtTheStart(t *testing.T) {
	began := time.Now()
	if _, err := startProvider(context.Background(), exec.Command("/bin/sh", "-c", "exit 3")); err == nil {
		t.Error("started")
	}
	if took := time.Since(began); took > providerStartup/2 {
		t.Errorf("its exit was noticed after %v", took)
	}
}

func TestProviderWithTheWrongReady(t *testing.T) {
	if _, err := startProvider(context.Background(), exec.Command("/bin/sh", "-c", "printf '\\246'; cat >/dev/null")); err == nil {
		t.Error("the PCM helper's READY was taken")
	}
}

// The context ending as READY arrives must not leave a provider that is already closing.
func TestContextEndsWhileTheProviderStarts(t *testing.T) {
	for i := range 40 {
		ctx, cancel := context.WithCancel(context.Background())
		cmd := shellProvider(t, "cat >/dev/null; exit 0")
		time.AfterFunc(time.Duration(i)*200*time.Microsecond, cancel)
		p, err := startProvider(ctx, cmd)
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("context ended during the start: %v", err)
			}
			continue
		}
		if p.closing.Load() {
			t.Fatal("got a provider that is closing")
		}
		_ = p.Close()
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := startProvider(ctx, shellProvider(t, "cat >/dev/null; exit 0")); !errors.Is(err, context.Canceled) {
		t.Errorf("with a context that has ended: %v", err)
	}
}

// A late Read's deadline must not end the drain while the provider is still sending.
func TestReadBesideCloseDoesNotHoldUpTheStop(t *testing.T) {
	p, err := startProvider(context.Background(), shellProvider(t,
		"cat >/dev/null; sleep 0.5; dd if=/dev/zero bs=65536 count=40 2>/dev/null; exit 0"))
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- p.Close() }()
	for !p.closing.Load() {
		time.Sleep(time.Millisecond)
	}
	for range 5 {
		_, _ = p.Read()
	}
	if err := <-ended; err != nil {
		t.Errorf("a provider that stops when asked: %v", err)
	}
}

func TestProviderMark(t *testing.T) {
	defer func(p string) { providerMark = p }(providerMark)
	providerMark = filepath.Join(t.TempDir(), "run", "used")
	if ProviderLeft() {
		t.Error("left before one ran")
	}
	if err := markProvider(); err != nil || !ProviderLeft() {
		t.Errorf("not left after one ran (%v)", err)
	}
}
