//go:build linux

package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestSpawnRejectsNonRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root")
	}

	_, err := Spawn(context.Background(), Config{
		Store:      t.TempDir(),
		HelperPath: DefaultHelperPath,
		UID:        DefaultUID,
		GID:        DefaultGID,
	})
	if err == nil || !strings.Contains(err.Error(), "requires root") {
		t.Fatalf("Spawn as non-root err = %v, want root required error", err)
	}
}

func TestSpawnRefusesInvalidExecPath(t *testing.T) {
	origEUID := effectiveUID
	effectiveUID = func() int { return 0 }
	t.Cleanup(func() { effectiveUID = origEUID })

	dir := t.TempDir()
	baseCfg := Config{
		Store:      dir,
		HelperPath: DefaultHelperPath,
		UID:        DefaultUID,
		GID:        DefaultGID,
	}

	t.Run("missing ExecPath", func(t *testing.T) {
		cfg := baseCfg
		cfg.ExecPath = filepath.Join(dir, "does-not-exist")
		_, err := Spawn(context.Background(), cfg)
		if err == nil || !strings.Contains(err.Error(), "exec binary") {
			t.Fatalf("Spawn(missing ExecPath) err = %v, want exec binary error", err)
		}
	})

	t.Run("group-writable ExecPath", func(t *testing.T) {
		p := filepath.Join(dir, "vendorwake-exec-group-writable")
		if err := os.WriteFile(p, []byte("stub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, 0o775); err != nil {
			t.Fatal(err)
		}
		cfg := baseCfg
		cfg.ExecPath = p
		_, err := Spawn(context.Background(), cfg)
		if err == nil || !strings.Contains(err.Error(), "must not be writable by group or others") {
			t.Fatalf("Spawn(group-writable ExecPath) err = %v, want group/other-writable error", err)
		}
	})

	t.Run("world-writable ExecPath", func(t *testing.T) {
		p := filepath.Join(dir, "vendorwake-exec-world-writable")
		if err := os.WriteFile(p, []byte("stub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, 0o757); err != nil {
			t.Fatal(err)
		}
		cfg := baseCfg
		cfg.ExecPath = p
		_, err := Spawn(context.Background(), cfg)
		if err == nil || !strings.Contains(err.Error(), "must not be writable by group or others") {
			t.Fatalf("Spawn(world-writable ExecPath) err = %v, want group/other-writable error", err)
		}
	})

	t.Run("symlink ExecPath", func(t *testing.T) {
		realPath := filepath.Join(dir, "vendorwake-exec-real")
		if err := os.WriteFile(realPath, []byte("stub"), 0o755); err != nil {
			t.Fatal(err)
		}
		linkPath := filepath.Join(dir, "vendorwake-exec-link")
		if err := os.Symlink(realPath, linkPath); err != nil {
			t.Fatal(err)
		}
		cfg := baseCfg
		cfg.ExecPath = linkPath
		_, err := Spawn(context.Background(), cfg)
		if err == nil || !strings.Contains(err.Error(), "symlink not allowed") {
			t.Fatalf("Spawn(symlink ExecPath) err = %v, want symlink error", err)
		}
	})

	t.Run("directory ExecPath", func(t *testing.T) {
		subDir := filepath.Join(dir, "vendorwake-exec-dir")
		if err := os.Mkdir(subDir, 0o755); err != nil {
			t.Fatal(err)
		}
		cfg := baseCfg
		cfg.ExecPath = subDir
		_, err := Spawn(context.Background(), cfg)
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("Spawn(directory ExecPath) err = %v, want regular file error", err)
		}
	})

	if os.Geteuid() != 0 {
		t.Run("non-root-owned ExecPath", func(t *testing.T) {
			p := filepath.Join(dir, "vendorwake-exec-user-owned")
			if err := os.WriteFile(p, []byte("stub"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(p, 0o755); err != nil {
				t.Fatal(err)
			}
			cfg := baseCfg
			cfg.ExecPath = p
			_, err := Spawn(context.Background(), cfg)
			if err == nil || !strings.Contains(err.Error(), "must be owned by root") {
				t.Fatalf("Spawn(non-root-owned ExecPath) err = %v, want root ownership error", err)
			}
		})
	}
}

// TestHelperCloseUnblocksStuckWrite verifies that Close does not deadlock when
// a helper stops reading stdin and Write is blocked inside stdin.Write.
func TestHelperCloseUnblocksStuckWrite(t *testing.T) {
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdinR.Close()
	defer stdinW.Close()

	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdoutR.Close()
	defer stdoutW.Close()

	var killed atomic.Bool
	doneCh := make(chan struct{})
	h := &Helper{
		logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		stdin:     stdinW,
		lines:     make(chan Detection, linesChanBuffer),
		readyCh:   make(chan struct{}),
		killCh:    make(chan struct{}),
		doneCh:    doneCh,
		closeWait: 100 * time.Millisecond,
		killFn: func() {
			killed.Store(true)
			// Simulate killing the child: close the child's pipe ends and
			// complete doneCh.
			_ = stdinR.Close()
			_ = stdoutW.Close()
			close(doneCh)
		},
	}

	go h.readStdout(stdoutR)

	// Fill the OS pipe buffer in a goroutine until Write blocks holding writeMu.
	// A 1 MiB total write easily overflows the default 64 KiB Linux pipe buffer.
	chunk := make([]int16, 4096) // 8 KiB per Write
	writeReturned := make(chan error, 1)
	writeStarted := make(chan struct{})
	go func() {
		close(writeStarted)
		for i := 0; i < 128; i++ {
			if err := h.Write(chunk); err != nil {
				writeReturned <- err
				return
			}
		}
		writeReturned <- nil
	}()
	<-writeStarted
	// Give the writer a moment to fill the pipe and block in stdin.Write.
	time.Sleep(50 * time.Millisecond)

	start := time.Now()
	closeDone := make(chan error, 1)
	go func() {
		closeDone <- h.Close()
	}()

	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Close returned unexpected error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close deadlocked while Write was blocked on unread stdin")
	}
	elapsed := time.Since(start)
	if !killed.Load() {
		t.Fatalf("expected Close to invoke forceKill after closeWait")
	}
	if elapsed > time.Second {
		t.Fatalf("Close took %v, expected return near 100ms timeout", elapsed)
	}

	select {
	case err := <-writeReturned:
		if err == nil {
			t.Fatal("expected blocked Write to fail after Close/kill, got nil")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Write remained blocked after Close/kill")
	}
}

// TestHelperReadStdoutDrainsOversizedAndDropsUnread verifies that readStdout:
//   - never blocks when nobody drains Lines(), counting dropped detections;
//   - drops invalid keywords and counts them;
//   - drains stdout to io.Discard after a >8 KiB line scanner error.
func TestHelperReadStdoutDrainsOversizedAndDropsUnread(t *testing.T) {
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdoutR.Close()

	var stopped atomic.Bool
	doneCh := make(chan struct{})
	h := &Helper{
		logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		lines:     make(chan Detection, linesChanBuffer),
		readyCh:   make(chan struct{}),
		killCh:    make(chan struct{}),
		doneCh:    doneCh,
		closeWait: 10 * time.Millisecond,
		killFn:    func() { stopped.Store(true); close(doneCh) },
	}

	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		h.readStdout(stdoutR)
	}()

	writerDone := make(chan error, 1)
	go func() {
		defer stdoutW.Close()
		if _, err := fmt.Fprintln(stdoutW, "READY"); err != nil {
			writerDone <- err
			return
		}
		if _, err := fmt.Fprintln(stdoutW, "KW bad!word 2 10 20"); err != nil {
			writerDone <- err
			return
		}
		// Send more valid detections than linesChanBuffer without reading Lines().
		for i := 0; i < linesChanBuffer+16; i++ {
			if _, err := fmt.Fprintf(stdoutW, "KW ALEXA 2 %d %d\n", i*10, i*10+5); err != nil {
				writerDone <- err
				return
			}
		}
		// Emit a >8 KiB line to trigger bufio.ErrTooLong, followed by 128 KiB of
		// trailing data that would block the writer if stdout were not drained.
		oversized := strings.Repeat("X", stdoutLineMax+1024) + "\n"
		if _, err := io.WriteString(stdoutW, oversized); err != nil {
			writerDone <- err
			return
		}
		trailing := strings.Repeat("Y", 128*1024)
		_, err := io.WriteString(stdoutW, trailing)
		writerDone <- err
	}()

	select {
	case err := <-writerDone:
		if err != nil {
			t.Fatalf("fake stdout writer failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("fake stdout writer blocked; readStdout failed to drain or blocked on Lines()")
	}

	select {
	case <-readerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("readStdout did not finish after stdout EOF")
	}

	select {
	case <-h.readyCh:
	default:
		t.Fatal("readyCh was not closed on READY")
	}

	if got := h.DroppedInvalidKeywords(); got != 1 {
		t.Errorf("DroppedInvalidKeywords = %d, want 1", got)
	}
	if got := h.DroppedLines(); got != 16 {
		t.Errorf("DroppedLines = %d, want 16", got)
	}
	// The oversized line ended the scanner: the helper is stopped rather than left alive and deaf.
	deadline := time.Now().Add(2 * time.Second)
	for !stopped.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !stopped.Load() {
		t.Error("helper not stopped after an unreadable stdout line")
	}
}

// A helper that stops reading stdin costs the caller at most about writeTimeout per frame: Write
// returns ErrHelperStalled instead of blocking the audio path.
func TestHelperWriteStallReturns(t *testing.T) {
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdinR.Close()
	defer stdinW.Close()
	doneCh := make(chan struct{})
	var once sync.Once
	h := &Helper{
		logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		stdin:     stdinW,
		lines:     make(chan Detection, linesChanBuffer),
		readyCh:   make(chan struct{}),
		killCh:    make(chan struct{}),
		doneCh:    doneCh,
		closeWait: 10 * time.Millisecond,
		killFn:    func() { once.Do(func() { close(doneCh) }) },
	}
	frame := make([]int16, 160) // 10 ms of 16 kHz audio, 320 bytes: fills the pipe in whole frames
	for i := 0; i < 1000; i++ {
		start := time.Now()
		err := h.Write(frame)
		if took := time.Since(start); took > writeTimeout+300*time.Millisecond {
			t.Fatalf("Write blocked %v", took)
		}
		if err != nil {
			if !errors.Is(err, ErrHelperStalled) {
				t.Fatalf("Write err = %v, want ErrHelperStalled", err)
			}
			return
		}
	}
	t.Fatal("Write never reported the stall")
}

func TestRejectSymlinkPath(t *testing.T) {
	dir := t.TempDir()
	realSub := filepath.Join(dir, "real")
	if err := os.MkdirAll(realSub, 0o755); err != nil {
		t.Fatal(err)
	}
	realFile := filepath.Join(realSub, "file")
	if err := os.WriteFile(realFile, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := rejectSymlinkPath(realFile); err != nil {
		t.Fatalf("rejectSymlinkPath(%s) failed on clean path: %v", realFile, err)
	}

	leafLink := filepath.Join(realSub, "link")
	if err := os.Symlink(realFile, leafLink); err != nil {
		t.Fatal(err)
	}
	if err := rejectSymlinkPath(leafLink); err == nil || !strings.Contains(err.Error(), "symlink not allowed") {
		t.Fatalf("rejectSymlinkPath(leaf symlink) = %v, want symlink error", err)
	}

	dirLink := filepath.Join(dir, "dirlink")
	if err := os.Symlink(realSub, dirLink); err != nil {
		t.Fatal(err)
	}
	throughDirLink := filepath.Join(dirLink, "file")
	if err := rejectSymlinkPath(throughDirLink); err == nil || !strings.Contains(err.Error(), "symlink not allowed") {
		t.Fatalf("rejectSymlinkPath(intermediate symlink) = %v, want symlink error", err)
	}
}

func TestHelperForceKillSkipsAfterExit(t *testing.T) {
	t.Run("no signal after markExited", func(t *testing.T) {
		var procKills, groupKills atomic.Int32
		h := &Helper{
			killCh: make(chan struct{}),
			killProcFn: func() error {
				procKills.Add(1)
				return nil
			},
			killGroupFn: func(int) error {
				groupKills.Add(1)
				return nil
			},
		}
		h.markExited(nil)
		h.forceKill()

		if procKills.Load() != 0 {
			t.Errorf("killProcFn called %d times after exit, want 0", procKills.Load())
		}
		if groupKills.Load() != 0 {
			t.Errorf("killGroupFn called %d times after exit, want 0", groupKills.Load())
		}
	})

	t.Run("no custom killFn after markExited", func(t *testing.T) {
		var called atomic.Int32
		h := &Helper{
			killCh: make(chan struct{}),
			killFn: func() { called.Add(1) },
		}
		h.markExited(nil)
		h.forceKill()

		if called.Load() != 0 {
			t.Errorf("killFn called %d times after exit, want 0", called.Load())
		}
	})

	t.Run("without pidns kills process and group while running", func(t *testing.T) {
		var procKills, groupKills atomic.Int32
		h := &Helper{
			usePIDNS: false,
			killCh:   make(chan struct{}),
			killProcFn: func() error {
				procKills.Add(1)
				return nil
			},
			killGroupFn: func(int) error {
				groupKills.Add(1)
				return nil
			},
		}
		h.forceKill()

		if procKills.Load() != 1 || groupKills.Load() != 1 {
			t.Errorf("got procKills=%d groupKills=%d, want 1 and 1", procKills.Load(), groupKills.Load())
		}
	})

	t.Run("with pidns skips group kill", func(t *testing.T) {
		var procKills, groupKills atomic.Int32
		h := &Helper{
			usePIDNS: true,
			killCh:   make(chan struct{}),
			killProcFn: func() error {
				procKills.Add(1)
				return nil
			},
			killGroupFn: func(int) error {
				groupKills.Add(1)
				return nil
			},
		}
		h.forceKill()

		if procKills.Load() != 1 || groupKills.Load() != 0 {
			t.Errorf("got procKills=%d groupKills=%d, want 1 and 0", procKills.Load(), groupKills.Load())
		}
	})

	t.Run("exit during process kill suppresses group kill", func(t *testing.T) {
		var groupKills atomic.Int32
		var h *Helper
		h = &Helper{
			usePIDNS: false,
			killCh:   make(chan struct{}),
			killProcFn: func() error {
				h.markExited(nil)
				return nil
			},
			killGroupFn: func(int) error {
				groupKills.Add(1)
				return nil
			},
		}
		h.forceKill()

		if groupKills.Load() != 0 {
			t.Errorf("killGroupFn called %d times after exit during proc kill, want 0", groupKills.Load())
		}
	})
}

func TestHelperSpawnerUsesSingleLockedOSThread(t *testing.T) {
	// Pin the test goroutine to its own OS thread so the spawner thread is
	// guaranteed to have a distinct TID from the caller.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	callerTID := unix.Gettid()

	const calls = 8
	tids := make([]int, calls)
	var wg sync.WaitGroup
	wg.Add(calls)
	for i := 0; i < calls; i++ {
		i := i
		go func() {
			defer wg.Done()
			err := defaultHelperSpawner.start(func() error {
				tids[i] = unix.Gettid()
				return nil
			})
			if err != nil {
				t.Errorf("spawner call %d failed: %v", i, err)
			}
		}()
	}
	wg.Wait()

	wantTID := tids[0]
	if wantTID == 0 {
		t.Fatal("spawner reported TID 0")
	}
	if wantTID == callerTID {
		t.Fatalf("spawner ran on caller's locked thread %d, want dedicated thread", callerTID)
	}
	for i, tid := range tids {
		if tid != wantTID {
			t.Errorf("call %d ran on TID %d, want consistent spawner TID %d", i, tid, wantTID)
		}
	}

	// Verify errors propagate cleanly and the spawner stays alive on the same TID.
	wantErr := errors.New("simulated start failure")
	if err := defaultHelperSpawner.start(func() error { return wantErr }); !errors.Is(err, wantErr) {
		t.Fatalf("spawner error = %v, want %v", err, wantErr)
	}
	var afterTID int
	if err := defaultHelperSpawner.start(func() error {
		afterTID = unix.Gettid()
		return nil
	}); err != nil {
		t.Fatalf("spawner follow-up call failed: %v", err)
	}
	if afterTID != wantTID {
		t.Errorf("follow-up call ran on TID %d, want %d", afterTID, wantTID)
	}
}

func TestSpawnDeviceIntegration(t *testing.T) {
	if os.Geteuid() != 0 || os.Getenv("VENDORWAKE_DEVICE_TEST") == "" {
		t.Skip("device sandbox test requires root and VENDORWAKE_DEVICE_TEST=1")
	}

	store := os.Getenv("VENDORWAKE_TEST_STORE")
	helperPath := os.Getenv("VENDORWAKE_TEST_HELPER")
	if store == "" || helperPath == "" {
		t.Skip("set VENDORWAKE_TEST_STORE and VENDORWAKE_TEST_HELPER to run device integration test")
	}
	execPath := os.Getenv("VENDORWAKE_TEST_EXEC")

	h, err := Spawn(context.Background(), Config{
		Store:      store,
		HelperPath: helperPath,
		ExecPath:   execPath,
		UID:        DefaultUID,
		GID:        DefaultGID,
	})
	if err != nil {
		t.Fatalf("Spawn failed: %v", err)
	}

	// Stream 100 ms of silence (five 20 ms frames) and close cleanly.
	silence := make([]int16, FrameSamples)
	for i := 0; i < 5; i++ {
		if err := h.Write(silence); err != nil {
			_ = h.Close()
			t.Fatalf("Write frame %d failed: %v", i, err)
		}
	}
	if err := h.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
}

type recordedLog struct {
	level slog.Level
	msg   string
}

type captureHandler struct {
	mu      sync.Mutex
	records []recordedLog
}

func (c *captureHandler) Enabled(context.Context, slog.Level) bool { return true }
func (c *captureHandler) Handle(_ context.Context, r slog.Record) error {
	c.mu.Lock()
	c.records = append(c.records, recordedLog{level: r.Level, msg: r.Message})
	c.mu.Unlock()
	return nil
}
func (c *captureHandler) WithAttrs([]slog.Attr) slog.Handler { return c }
func (c *captureHandler) WithGroup(string) slog.Handler      { return c }

func (c *captureHandler) snapshot() []recordedLog {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]recordedLog, len(c.records))
	copy(out, c.records)
	return out
}

func resetOptionalNSLog() {
	optionalNSLog.mu.Lock()
	clear(optionalNSLog.seen)
	optionalNSLog.mu.Unlock()
}

// Expected-unavailable optional namespaces (pid via clone, net/ipc/uts via child stderr) log one
// calm Info line per namespace per process and drop to Debug on helper restarts, without Warn lines
// or stderrTail pollution, while unexpected errors still fail hard or warn.
func TestOptionalNamespaceLoggedOncePerProcess(t *testing.T) {
	resetOptionalNSLog()
	t.Cleanup(resetOptionalNSLog)

	rec := &captureHandler{}
	logger := slog.New(rec)

	// First start: CLONE_NEWPID rejected with EINVAL -> retries without flag, logs one Info line.
	var sawFlags []uintptr
	_, active, err := startWithOptionalCloneFlags(logger, func(flags uintptr) (startedCmd, error) {
		sawFlags = append(sawFlags, flags)
		if flags&unix.CLONE_NEWPID != 0 {
			return startedCmd{}, unix.EINVAL
		}
		return startedCmd{}, nil
	})
	if err != nil || active != 0 {
		t.Fatalf("first start: active=%#x err=%v, want 0 and nil", active, err)
	}
	if len(sawFlags) != 2 || sawFlags[0]&unix.CLONE_NEWPID == 0 || sawFlags[1] != 0 {
		t.Fatalf("first start flags = %#v, want [CLONE_NEWPID, 0]", sawFlags)
	}

	// Second start (restart) with EINVAL / ENOSYS: retries without flag, logs at Debug, not Info again.
	for _, restartErr := range []error{unix.EINVAL, unix.ENOSYS} {
		_, active, err = startWithOptionalCloneFlags(logger, func(flags uintptr) (startedCmd, error) {
			if flags&unix.CLONE_NEWPID != 0 {
				return startedCmd{}, restartErr
			}
			return startedCmd{}, nil
		})
		if err != nil || active != 0 {
			t.Fatalf("restart (%v): active=%#x err=%v, want 0 and nil", restartErr, active, err)
		}
	}

	// EPERM is a refusal, not a missing namespace: no retry without it.
	if _, _, err = startWithOptionalCloneFlags(logger, func(flags uintptr) (startedCmd, error) {
		if flags&unix.CLONE_NEWPID != 0 {
			return startedCmd{}, unix.EPERM
		}
		return startedCmd{}, nil
	}); err == nil {
		t.Fatal("EPERM on CLONE_NEWPID was retried without it, want a failure")
	}

	// Non-optional error (ENOMEM) must fail hard without retrying.
	calls := 0
	if _, _, err := startWithOptionalCloneFlags(logger, func(uintptr) (startedCmd, error) {
		calls++
		return startedCmd{}, unix.ENOMEM
	}); !errors.Is(err, unix.ENOMEM) || calls != 1 {
		t.Fatalf("ENOMEM start: calls=%d err=%v, want 1 and ENOMEM", calls, err)
	}

	wantPID := "vendor-wake: this kernel has no pid namespace; the helper runs without it"
	var pidInfo, pidDebug int
	for _, r := range rec.snapshot() {
		if r.msg != wantPID {
			t.Errorf("unexpected log record: %+v", r)
			continue
		}
		switch r.level {
		case slog.LevelInfo:
			pidInfo++
		case slog.LevelDebug:
			pidDebug++
		default:
			t.Errorf("unexpected level %v for %q", r.level, r.msg)
		}
	}
	if pidInfo != 1 || pidDebug != 2 {
		t.Fatalf("pid logs: info=%d debug=%d, want 1 and 2", pidInfo, pidDebug)
	}

	// Child stderr notices for net/ipc/uts: logged at Info once per process across two helper starts,
	// at Debug on the second start, never at Warn, and never added to stderrTail. Unknown namespace
	// names and real stderr lines still log at Warn and stay in stderrTail.
	rec2 := &captureHandler{}
	childLines := strings.Join([]string{
		optionalNSUnavailableLine("net"),
		optionalNSUnavailableLine("ipc"),
		optionalNSUnavailableLine("uts"),
	}, "\n") + "\n"

	h1 := &Helper{logger: slog.New(rec2)}
	h1.readStderr(strings.NewReader(childLines))
	if len(h1.stderrTail) != 0 {
		t.Fatalf("optional ns notices polluted stderrTail: %v", h1.stderrTail)
	}

	h2 := &Helper{logger: slog.New(rec2)}
	h2.readStderr(strings.NewReader(childLines +
		"vendor-wake: this kernel has no bogus namespace; the helper runs without it\n" +
		"real helper error\n"))
	if len(h2.stderrTail) != 2 {
		t.Fatalf("h2.stderrTail = %v, want 2 real/unrecognized lines", h2.stderrTail)
	}

	counts := map[recordedLog]int{}
	for _, r := range rec2.snapshot() {
		counts[r]++
	}
	for _, ns := range []string{"net", "ipc", "uts"} {
		msg := optionalNSUnavailableLine(ns)
		if got := counts[recordedLog{slog.LevelInfo, msg}]; got != 1 {
			t.Errorf("%s Info count = %d, want 1", ns, got)
		}
		if got := counts[recordedLog{slog.LevelDebug, msg}]; got != 1 {
			t.Errorf("%s Debug count = %d, want 1", ns, got)
		}
	}
	if got := counts[recordedLog{slog.LevelWarn, "vendor-wake helper"}]; got != 2 {
		t.Errorf("Warn count = %d, want 2 (unrecognized ns + real error)", got)
	}
}

// The helper's "RESTART n ok|failed" lines (a rebuilt decoder) are warnings, at most one per
// restartLogInterval, each saying how many came since the last (#866).
func TestHelperReadStdoutWarnsOnRestartRateLimited(t *testing.T) {
	var buf strings.Builder
	var mu sync.Mutex
	h := &Helper{
		logger:  slog.New(slog.NewTextHandler(writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return buf.Write(p) }), nil)),
		lines:   make(chan Detection, linesChanBuffer),
		readyCh: make(chan struct{}),
	}
	in := "READY\nRESTART 1 ok\nRESTART 2 ok\nRESTART 3 failed\nKW ALEXA 2 10 20\n"
	h.readStdout(strings.NewReader(in))
	mu.Lock()
	out := buf.String()
	mu.Unlock()
	if n := strings.Count(out, "level=WARN msg=\"vendor-wake helper rebuilt its decoder\""); n != 1 {
		t.Fatalf("restart warnings = %d, want 1:\n%s", n, out)
	}
	if !strings.Contains(out, "since_last_warning=1") {
		t.Errorf("first warning does not count itself:\n%s", out)
	}
	if got := len(h.lines); got != 1 {
		t.Errorf("detections = %d, want 1", got)
	}

	// Once the interval has passed, the next RESTART warns again with the count since the last.
	swapRestartLogInterval(t, 0)
	buf.Reset()
	h2 := &Helper{logger: h.logger, lines: make(chan Detection, linesChanBuffer), readyCh: make(chan struct{})}
	h2.readStdout(strings.NewReader("RESTART 1 ok\nRESTART 2 ok\n"))
	mu.Lock()
	out = buf.String()
	mu.Unlock()
	if n := strings.Count(out, "rebuilt its decoder"); n != 2 {
		t.Fatalf("restart warnings with no interval = %d, want 2:\n%s", n, out)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func swapRestartLogInterval(t *testing.T, d time.Duration) {
	old := restartLogInterval
	restartLogInterval = d
	t.Cleanup(func() { restartLogInterval = old })
}
