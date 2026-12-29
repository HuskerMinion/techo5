//go:build linux

package asp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/helperlog"
)

// A capture provider is a helper that takes the place of the board's capture device, for a front end
// that reads the microphones itself (an audio DSP). The protocol is in docs/external-asp.md, "Capture
// providers".
const (
	ReadyCaptureByte byte = 0xa7
	ProviderRelease       = "release"

	// A block is 20 ms: 320 frames of six microphones and two references in S32, then the finished speech in S16.
	ProviderFrames   = 320
	ProviderMics     = 6
	ProviderRefs     = 2
	ProviderStride   = 4 * (ProviderMics + ProviderRefs)
	ProviderSpeechAt = ProviderFrames * ProviderStride
	providerBytes    = ProviderSpeechAt + OutputBytes

	providerFile    = "external-capture"
	providerStartup = 12 * time.Second
	providerBlock   = 250 * time.Millisecond
	providerFree    = 12 * time.Second
)

var (
	providerStop = 5 * time.Second // shorter in the tests

	// providerMark says a provider may have left the hardware in use. Like that state, it outlives the
	// daemon but not a restart of the device.
	providerMark = "/run/techo5/external-capture.used"
)

// ProviderInstalled is whether there is a provider the launcher would run.
func ProviderInstalled() bool {
	if st, err := os.Lstat("/data/techo5-linux/external-asp/bin/" + providerFile); err != nil || !st.Mode().IsRegular() {
		return false
	}
	_, pin, err := providerCommand()
	if err != nil {
		slog.Warn("capture provider not used", "err", err)
		return false
	}
	pin.close()
	return true
}

// ProviderLeft is whether ReleaseProvider is due before anything else opens the microphones.
func ProviderLeft() bool {
	_, err := os.Lstat(providerMark)
	return !errors.Is(err, os.ErrNotExist)
}

func markProvider() error {
	if err := os.MkdirAll(filepath.Dir(providerMark), 0o700); err != nil {
		return err
	}
	return os.WriteFile(providerMark, nil, 0o600)
}

// Provider is a running capture provider.
type Provider struct {
	cmd     *exec.Cmd
	in, out *os.File
	block   []byte
	done    chan struct{}
	waitErr error
	once    sync.Once
	closing atomic.Bool
}

func providerCommand(args ...string) (*exec.Cmd, *pinnedLaunch, error) {
	root, err := os.Open("/")
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	p, err := openPinnedNamed(root, 0, providerFile)
	if err != nil {
		return nil, nil, fmt.Errorf("secure capture provider: %w", err)
	}
	cmd := exec.Command("/proc/self/fd/3", args...)
	cmd.ExtraFiles = []*os.File{p.executable, p.assets}
	helperlog.Attach(cmd)
	cmd.Env = []string{"LANG=C", "LC_ALL=C"}
	return cmd, p, nil
}

// StartProvider launches the provider and returns once it delivers.
func StartProvider(ctx context.Context) (*Provider, error) {
	cmd, pin, err := providerCommand()
	if err != nil {
		return nil, err
	}
	defer pin.close()
	if err := markProvider(); err != nil {
		return nil, fmt.Errorf("capture provider: %w", err)
	}
	return startProvider(ctx, cmd)
}

func startProvider(ctx context.Context, cmd *exec.Cmd) (*Provider, error) {
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		return nil, err
	}
	cmd.Stdin, cmd.Stdout = inR, outW
	// No parent-death signal: a killed provider cannot free its hardware. Its standard input ends with
	// the daemon instead.
	err = cmd.Start()
	// Held open here, these would hide the child's exit from the read of READY.
	_ = inR.Close()
	_ = outW.Close()
	if err != nil {
		_ = inW.Close()
		_ = outR.Close()
		return nil, fmt.Errorf("start capture provider: %w", err)
	}
	p := &Provider{cmd: cmd, in: inW, out: outR, block: make([]byte, providerBytes), done: make(chan struct{})}
	go func() { p.waitErr = cmd.Wait(); close(p.done) }()
	cancel := context.AfterFunc(ctx, func() { _ = p.Close() })
	_ = outR.SetReadDeadline(time.Now().Add(providerStartup))
	var ready [1]byte
	if _, err = io.ReadFull(outR, ready[:]); err == nil && ready[0] != ReadyCaptureByte {
		err = fmt.Errorf("byte %#x", ready[0])
	}
	if !cancel() { // it is being closed already, and the read may have failed only because of that
		err = context.Cause(ctx)
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("capture provider: READY: %w", err), p.Close())
	}
	return p, nil
}

// Read returns the next block, borrowed until the next Read.
func (p *Provider) Read() ([]byte, error) {
	_ = p.out.SetReadDeadline(time.Now().Add(providerBlock))
	if _, err := io.ReadFull(p.out, p.block); err != nil {
		return nil, fmt.Errorf("capture provider: %w", err)
	}
	if p.closing.Load() { // drain may have taken a part of the block
		return nil, os.ErrClosed
	}
	return p.block, nil
}

// Close asks the provider to stop and waits for it. After an error the hardware may still be in use.
func (p *Provider) Close() error {
	p.once.Do(func() {
		p.closing.Store(true)
		_ = p.in.Close()
		go p.drain() // or a full pipe could keep it from stopping
		select {
		case <-p.done:
		case <-time.After(providerStop):
			_ = p.cmd.Process.Kill()
			<-p.done
		}
		_ = p.out.Close()
	})
	<-p.done
	return p.waitErr
}

// drain empties the pipe until it ends, past any deadline a late Read still sets.
func (p *Provider) drain() {
	for {
		_ = p.out.SetReadDeadline(time.Time{})
		if _, err := io.Copy(io.Discard, p.out); !errors.Is(err, os.ErrDeadlineExceeded) {
			return
		}
	}
}

// ReleaseProvider has the provider free the hardware after one that could not.
func ReleaseProvider() error {
	cmd, pin, err := providerCommand(ProviderRelease)
	if err != nil {
		return err
	}
	defer pin.close()
	if err := cmd.Start(); err != nil {
		return err
	}
	t := time.AfterFunc(providerFree, func() { _ = cmd.Process.Kill() })
	defer t.Stop()
	if err := cmd.Wait(); err != nil {
		return err
	}
	if err := os.Remove(providerMark); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
