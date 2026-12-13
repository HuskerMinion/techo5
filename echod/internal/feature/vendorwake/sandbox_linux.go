//go:build linux

package vendorwake

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	startupTimeout    = 15 * time.Second
	closeTimeout      = 3 * time.Second
	stderrLogCapBytes = 64 * 1024
	stderrTailCap     = 4 * 1024
	stdoutLineMax     = 8 * 1024
	stderrLineMax     = 4 * 1024
	linesChanBuffer   = 64
)

// Helper represents a running, sandboxed pryon_stream child process.
// Callers feed 16 kHz mono s16le audio via Write, read keyword detections from
// Lines, and shut the process down cleanly via Close.
type Helper struct {
	cmd    *exec.Cmd
	logger *slog.Logger

	writeMu     sync.Mutex
	stdin       io.WriteCloser
	stdinClosed bool
	writeBuf    []byte

	lines   chan Detection
	readyCh chan struct{}
	killCh  chan struct{}
	doneCh  chan struct{}

	errMu   sync.Mutex
	waitErr error

	stderrMu   sync.Mutex
	stderrTail []string
	stderrLen  int

	closeOnce sync.Once
	killOnce  sync.Once
}

// Spawn validates cfg, prepares the sandbox mount point, and launches the
// sandboxed pryon_stream helper by re-executing /proc/self/exe as the hidden
// subcommand `echod tools vendor-wake-exec`. It waits until the helper reports
// READY on stdout or exits with an error.
func Spawn(ctx context.Context, cfg Config) (*Helper, error) {
	if os.Geteuid() != 0 {
		return nil, errors.New("vendor-wake sandbox requires root privileges")
	}

	cc, err := cfg.toChildConfig()
	if err != nil {
		return nil, err
	}
	if err := verifyHostInputs(cfg.Store, cc); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cc.RootDir, 0o755); err != nil {
		return nil, fmt.Errorf("create sandbox root directory %s: %w", cc.RootDir, err)
	}

	payload, err := encodeChildConfig(cc)
	if err != nil {
		return nil, err
	}

	cfgR, cfgW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("create config pipe: %w", err)
	}

	cmd := exec.Command("/proc/self/exe", "tools", "vendor-wake-exec")
	cmd.Env = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"}
	cmd.ExtraFiles = []*os.File{cfgR}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = cfgR.Close()
		_ = cfgW.Close()
		return nil, fmt.Errorf("create stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = cfgR.Close()
		_ = cfgW.Close()
		return nil, fmt.Errorf("create stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = cfgR.Close()
		_ = cfgW.Close()
		return nil, fmt.Errorf("create stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		_ = cfgR.Close()
		_ = cfgW.Close()
		return nil, fmt.Errorf("start vendor-wake-exec: %w", err)
	}
	// Close the read end in the parent so the child sees EOF after cfgW closes.
	_ = cfgR.Close()

	// Write the JSON config asynchronously so startup never blocks even on small pipe buffers.
	go func() {
		_, _ = cfgW.Write(payload)
		_ = cfgW.Close()
	}()

	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	h := &Helper{
		cmd:     cmd,
		logger:  logger,
		stdin:   stdin,
		lines:   make(chan Detection, linesChanBuffer),
		readyCh: make(chan struct{}),
		killCh:  make(chan struct{}),
		doneCh:  make(chan struct{}),
	}

	var ioWG sync.WaitGroup
	ioWG.Add(2)
	go func() {
		defer ioWG.Done()
		h.readStdout(stdout)
	}()
	go func() {
		defer ioWG.Done()
		h.readStderr(stderr)
	}()
	go func() {
		ioWG.Wait()
		h.setWaitErr(cmd.Wait())
		close(h.doneCh)
	}()

	timer := time.NewTimer(startupTimeout)
	defer timer.Stop()

	select {
	case <-h.readyCh:
		if ctx.Done() != nil {
			go func() {
				select {
				case <-ctx.Done():
					_ = h.Close()
				case <-h.doneCh:
				}
			}()
		}
		return h, nil
	case <-h.doneCh:
		return nil, h.startupError("helper exited before READY")
	case <-ctx.Done():
		_ = h.Close()
		return nil, fmt.Errorf("vendor-wake startup canceled: %w", ctx.Err())
	case <-timer.C:
		_ = h.Close()
		return nil, h.startupError("timed out waiting for READY")
	}
}

func verifyHostInputs(store string, cc childConfig) error {
	st, err := os.Stat(cc.StoreSystem)
	if err != nil {
		return fmt.Errorf("adopted system directory %s: %w", cc.StoreSystem, err)
	}
	if !st.IsDir() {
		return fmt.Errorf("adopted system path %s is not a directory", cc.StoreSystem)
	}
	for _, rel := range []string{"bin/linker", "lib/libpryon.so"} {
		p := filepath.Join(cc.StoreSystem, filepath.FromSlash(rel))
		fst, err := os.Stat(p)
		if err != nil {
			return fmt.Errorf("adopted %s: %w", rel, err)
		}
		if !fst.Mode().IsRegular() {
			return fmt.Errorf("adopted %s is not a regular file", rel)
		}
	}

	hst, err := os.Stat(cc.HelperPath)
	if err != nil {
		return fmt.Errorf("helper binary %s: %w", cc.HelperPath, err)
	}
	if !hst.Mode().IsRegular() {
		return fmt.Errorf("helper binary %s is not a regular file", cc.HelperPath)
	}

	hostManifest := filepath.Join(filepath.Clean(store), DirName, filepath.FromSlash(strings.TrimPrefix(cc.Manifest, "/")))
	mst, err := os.Stat(hostManifest)
	if err != nil {
		return fmt.Errorf("manifest %s (host %s): %w", cc.Manifest, hostManifest, err)
	}
	if !mst.Mode().IsRegular() {
		return fmt.Errorf("manifest %s is not a regular file", cc.Manifest)
	}
	return nil
}

// Write encodes 16 kHz mono s16le PCM samples and writes them to the helper's stdin.
func (h *Helper) Write(pcm []int16) error {
	if len(pcm) == 0 {
		return nil
	}
	h.writeMu.Lock()
	defer h.writeMu.Unlock()

	if h.stdinClosed {
		return errors.New("vendor-wake helper is closed")
	}

	need := len(pcm) * 2
	if cap(h.writeBuf) < need {
		h.writeBuf = make([]byte, need)
	}
	buf := h.writeBuf[:need]
	for i, s := range pcm {
		binary.LittleEndian.PutUint16(buf[i*2:i*2+2], uint16(s))
	}

	_, err := h.stdin.Write(buf)
	return err
}

// Lines returns the channel of parsed KW detections from the helper.
// The channel closes once the helper's stdout reaches EOF.
func (h *Helper) Lines() <-chan Detection {
	return h.lines
}

// Err returns the child process exit error once the helper has exited.
func (h *Helper) Err() error {
	h.errMu.Lock()
	defer h.errMu.Unlock()
	return h.waitErr
}

// Close closes the helper's stdin to request a clean exit, waits briefly for
// pryon_stream to flush and exit, and kills the process if it does not stop in time.
func (h *Helper) Close() error {
	h.closeOnce.Do(func() {
		h.writeMu.Lock()
		if !h.stdinClosed {
			h.stdinClosed = true
			_ = h.stdin.Close()
		}
		h.writeMu.Unlock()

		timer := time.NewTimer(closeTimeout)
		defer timer.Stop()

		select {
		case <-h.doneCh:
		case <-timer.C:
			h.forceKill()
			<-h.doneCh
		}
	})
	return h.Err()
}

func (h *Helper) forceKill() {
	h.killOnce.Do(func() {
		close(h.killCh)
		if h.cmd.Process != nil {
			_ = h.cmd.Process.Kill()
		}
	})
}

func (h *Helper) setWaitErr(err error) {
	h.errMu.Lock()
	h.waitErr = err
	h.errMu.Unlock()
}

func (h *Helper) readStdout(r io.Reader) {
	defer close(h.lines)

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 1024), stdoutLineMax)
	ready := false

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if line == "READY" {
			h.logger.Debug("vendor-wake helper ready")
			if !ready {
				ready = true
				close(h.readyCh)
			}
			continue
		}

		det, isKW, err := ParseKWLine(line)
		if err != nil {
			h.logger.Warn("vendor-wake protocol parse error", "line", line, "err", err)
			continue
		}
		if !isKW {
			h.logger.Debug("vendor-wake helper", "line", line)
			continue
		}

		select {
		case h.lines <- det:
		case <-h.killCh:
			return
		}
	}
	if err := scanner.Err(); err != nil {
		h.logger.Debug("vendor-wake stdout read ended", "err", err)
	}
}

func (h *Helper) readStderr(r io.Reader) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 1024), stderrLineMax)
	var logged int
	capped := false

	for scanner.Scan() {
		line := scanner.Text()
		h.appendStderrTail(line)

		if capped {
			continue
		}
		logged += len(line) + 1
		if logged > stderrLogCapBytes {
			capped = true
			h.logger.Warn("vendor-wake helper stderr log cap reached; suppressing further lines")
			continue
		}
		h.logger.Warn("vendor-wake helper", "stderr", line)
	}
	// Drain any remaining bytes so a noisy child never blocks on a full stderr pipe.
	_, _ = io.Copy(io.Discard, r)
}

func (h *Helper) appendStderrTail(line string) {
	h.stderrMu.Lock()
	defer h.stderrMu.Unlock()

	h.stderrTail = append(h.stderrTail, line)
	h.stderrLen += len(line) + 1
	for h.stderrLen > stderrTailCap && len(h.stderrTail) > 1 {
		h.stderrLen -= len(h.stderrTail[0]) + 1
		h.stderrTail = h.stderrTail[1:]
	}
}

func (h *Helper) startupError(reason string) error {
	h.stderrMu.Lock()
	tail := strings.Join(h.stderrTail, "; ")
	h.stderrMu.Unlock()

	waitErr := h.Err()
	switch {
	case tail != "" && waitErr != nil:
		return fmt.Errorf("vendor-wake: %s (%v): %s", reason, waitErr, tail)
	case tail != "":
		return fmt.Errorf("vendor-wake: %s: %s", reason, tail)
	case waitErr != nil:
		return fmt.Errorf("vendor-wake: %s: %w", reason, waitErr)
	default:
		return fmt.Errorf("vendor-wake: %s", reason)
	}
}
