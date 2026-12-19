//go:build panel

package addons

import (
	"context"
	crand "crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"
)

// The Panel runs add-ons as wasm modules inside echod, under wazero. Android does not let the app
// run a file it downloaded, and there is no root to run a program as, so the containment the Echo
// gets from the kernel — its own user, its bounded address space, its firewall — has to come from
// the runtime that runs the add-on instead. wazero is pure Go; where a process may not map
// executable memory (no Android app may) it runs its interpreter instead of its compiler, chosen
// at runtime, so the one build serves every panel, arm64 and armeabi-v7a alike.
//
// What a module gets: its memory capped at its manifest's memory_mb — the Echo's address-space
// limit, as a hard wasm one it cannot grow past; no filesystem at all, no preopens, so it cannot
// read the app's folder or another add-on's settings; and the API over its standard input and
// output, bridged to the daemon's own serve.Server by spec.Serve. Its stderr is its log, as on an
// Echo. A trap, an out-of-memory, or a wedged module kills the module alone, and the supervisor
// restarts it with the same backoff it uses for a program that exits. docs/addons-panel.md.

// wasmPages is the wasm memory limit for a cap of mb megabytes: wasm pages are 64 KiB.
func wasmPages(mb int) uint32 {
	pages := uint32(mb) * 1024 / 64
	if pages < 2 {
		pages = 2
	}
	return pages
}

// runWasm starts one add-on: it reads the module and runs it until it exits, Stop is asked, or
// ctx ends. It answers as soon as the module is running, as spawn does.
func runWasm(sp spec) (process, error) {
	code, err := os.ReadFile(sp.Path)
	if err != nil {
		return nil, err
	}
	w := &wasmProc{done: make(chan struct{})}
	w.inR, w.inW = io.Pipe()   // host → module
	w.outR, w.outW = io.Pipe() // module → host
	w.ctx, w.cancel = context.WithCancel(context.Background())
	go w.run(code, sp)
	return w, nil
}

// wasmProc is a running module: its Wait says when it has exited and why, its Stop closes it.
type wasmProc struct {
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	// The two pipes that carry the stream: closing the host's ends is what ends a module that is
	// waiting on them, which no context cancellation can do on its own.
	inR, outR *io.PipeReader
	inW, outW *io.PipeWriter

	mu  sync.Mutex
	err error
}

func (w *wasmProc) Wait() error { <-w.done; return w.Err() }

// Err is why the module ended, once it has: nil for a clean exit, the exit's status otherwise, or
// the trap that took it down.
func (w *wasmProc) Err() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}

// Stop closes the module: the runtime's context ends, and the stream with it, so a module waiting
// on its standard input wakes to a closed pipe and goes. There is no grace period to wait out: a
// wasm module has no children of its own, nothing to reap, and nothing to kill.
func (w *wasmProc) Stop() {
	w.cancel()
	w.inW.Close()
	w.outR.Close()
}

// Pid is 0: the module is not a process, and the write meter that reads /proc has nothing to read.
func (w *wasmProc) Pid() int { return 0 }

// Wrote is unknown: a wasm module writes what its host hands it and nothing else, and the state
// folder it may write to is the app's own.
func (w *wasmProc) Wrote() (uint64, bool) { return 0, false }

// apiStream is a module's standard input and output as the one stream the API rides: reads come
// from what the module wrote, writes go to its standard input, and Close ends both ways — which is
// what ServePipe asks of the stream it serves: its Close is what wakes a later transfer, and it is
// also what a module waiting on its standard input wakes to.
type apiStream struct {
	in  *io.PipeWriter // host → module
	out *io.PipeReader // module → host
}

func (s apiStream) Read(p []byte) (int, error)  { return s.out.Read(p) }
func (s apiStream) Write(p []byte) (int, error) { return s.in.Write(p) }
func (s apiStream) Close() error {
	s.in.Close()
	s.out.Close()
	return nil
}

func (w *wasmProc) run(code []byte, sp spec) {
	defer close(w.done)
	// The module's standard input and output are the API when there is one: the host reads what the
	// module writes and writes what the module reads, and spec.Serve answers — the same frames, the
	// same server, that a socket carries on an Echo. Without an API, stdout is its log, as a
	// program's would be.
	var stream io.Writer = sp.Out
	served := make(chan struct{})
	var serveErr error
	if sp.Serve != nil {
		stream = w.outW
		go func() {
			serveErr = sp.Serve(apiStream{in: w.inW, out: w.outR})
			if serveErr != nil {
				// The grant was refused at the door (or the server failed): say why in the
				// add-on's log — a module that never gets an answer would otherwise show as
				// running with an empty log — and close the stream under it, so a module
				// waiting on its first write wakes to a closed pipe instead of hanging.
				fmt.Fprintf(sp.Out, "the add-on API refused this add-on: %v\n", serveErr)
				w.inW.Close()
				w.outW.Close()
			}
			close(served)
		}()
	} else {
		w.inR.Close() // nothing to read from
	}
	err := runModule(w.ctx, code, sp, w.inR, stream)
	// The module is gone: close the stream so the API connection ends and the serving returns.
	w.inW.Close()
	w.outW.Close()
	if sp.Serve != nil {
		<-served
	}
	w.mu.Lock()
	w.err = err
	if serveErr != nil {
		// A refusal at the door is the reason the add-on is gone: the module only died because
		// the stream it waited on was closed as refused. Say that, not the wake-up.
		w.err = serveErr
	}
	w.mu.Unlock()
}

// runModule instantiates the module and runs its _start, which is where a wasip1 program begins;
// it returns when the module has exited, been closed, or failed to start.
func runModule(ctx context.Context, code []byte, sp spec, stdin io.Reader, stdout io.Writer) error {
	r := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().
		WithMemoryLimitPages(wasmPages(sp.MemoryMB)).
		WithCloseOnContextDone(true))
	defer r.Close(ctx)
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, r); err != nil {
		return fmt.Errorf("making wasi: %w", err)
	}
	env := wazero.NewModuleConfig().
		WithName(sp.ID).
		WithStartFunctions("_start").
		WithStdin(stdin).
		WithStdout(stdout).
		WithStderr(sp.Out).
		// The module's clock and randomness are the host's real ones. wazero defaults to a
		// frozen wall clock, a nanotime that only advances a millisecond a reading, a sleep
		// that returns at once and a fixed "random": an add-on with a timer or a poll loop
		// would spin at full CPU, one that logs would write without limit, and one that draws
		// a token would draw the same token forever. docs/addons-panel.md.
		WithSysWalltime().
		WithSysNanotime().
		WithSysNanosleep().
		WithRandSource(crand.Reader).
		WithArgs(append([]string{filepath.Base(sp.Path)}, sp.Args...)...)
	for _, kv := range sp.Env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env = env.WithEnv(k, v)
		}
	}
	_, err := r.InstantiateWithConfig(ctx, code, env)
	var exit *sys.ExitError
	if errors.As(err, &exit) {
		if exit.ExitCode() == 0 {
			return nil
		}
		return fmt.Errorf("exit status %d", exit.ExitCode())
	}
	return err
}
