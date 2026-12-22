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
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"
)

// The Panel runs add-ons as wasm modules inside echod, under wazero. Android does not let the app
// run a file it downloaded, and there is no root to run a program as, so the containment the Echo
// gets from the kernel — its own user, its bounded address space, its firewall — has to come from
// the runtime that runs the add-on instead. wazero is pure Go; an Android app may not execute
// memory it wrote, so on a Panel wazero always runs its interpreter — never its compiler — and the
// one build serves every panel, arm64 and armeabi-v7a alike.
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

// runWasm starts one add-on: it compiles the module (or finds it already compiled from this
// add-on's last run) and runs it until it exits, Stop is asked, or ctx ends. It answers as soon as
// the module is running, as spawn does.
func runWasm(sp spec) (process, error) {
	img, err := compileWasm(sp)
	if err != nil {
		return nil, err
	}
	w := &wasmProc{done: make(chan struct{})}
	w.inR, w.inW = io.Pipe()   // host → module
	w.outR, w.outW = io.Pipe() // module → host
	w.ctx, w.cancel = context.WithCancel(context.Background())
	go w.run(img, sp)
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

func (w *wasmProc) run(img *wasmImage, sp spec) {
	defer close(w.done)
	defer releaseWasm(sp.Path) // this instance's hold on the compiled module goes when it is gone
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
	err := runInstance(w.ctx, img, sp, w.inR, stream)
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

// The compiled module is kept while the supervisor keeps the add-on: decoding a Go module under
// the interpreter is the expensive part — for a 6.75 MB module, about 165 MB of heap and the
// bulk of a start — so a restart, and a crash-loop, pay it once and not every time. finishWasm
// ends the keep: the runtime closes, the decode goes back to the Go heap, and FreeOSMemory
// hands it to the OS, which is what keeps a crash-looping add-on's plateau from staying there.

// interpreterFactor is what the interpreter costs beyond the module's own cap, in multiples of
// the module's size: measured on a Panel (Portal, Android 10), a 6.75 MB Go module took about
// 165 MB of heap to decode. The estimate is what the memory check before a start weighs; the
// size cap (maxModuleMB) is the hard bound.
const interpreterFactor = 24

// wasmNeedMB is what running the module at path is expected to cost the daemon: its cap plus
// the interpreter's decode of it. A module that cannot be measured is taken at its cap alone.
func wasmNeedMB(memoryMB int, path string) int {
	st, err := os.Stat(path)
	if err != nil {
		return memoryMB
	}
	return memoryMB + int((st.Size()+1<<20-1)>>20)*interpreterFactor
}

// wasmImage is one add-on's compiled module: its runtime (the memory cap is a runtime bound, so
// each cap is its own runtime), the decode, and who is still holding it — the running instances
// by their count, the supervisor by its absence of done.
type wasmImage struct {
	r    wazero.Runtime
	cm   wazero.CompiledModule
	size int64
	mod  time.Time
	refs int
	done bool // the supervisor is finished with this add-on
}

var (
	wasmImagesMu sync.Mutex
	wasmImages   = map[string]*wasmImage{} // by module path

	// wasmCompiles counts real compiles: a test checks a crash-looping add-on pays the
	// decode once, not once per restart.
	wasmCompiles atomic.Int64
)

// compileWasm reads the module and answers its compiled image, compiling it only if the folder
// has not changed since the one on hand: a restart of the same file reuses the decode. The size
// cap is checked here, so no path — catalog or dev folder — runs a module of any size.
func compileWasm(sp spec) (*wasmImage, error) {
	st, err := os.Stat(sp.Path)
	if err != nil {
		return nil, err
	}
	if st.Size() > int64(maxModuleMB)<<20 {
		return nil, fmt.Errorf("the module is %d MB, and the Panel runs none bigger than %d MB", st.Size()>>20, maxModuleMB)
	}
	wasmImagesMu.Lock()
	defer wasmImagesMu.Unlock()
	if img := wasmImages[sp.Path]; img != nil && img.size == st.Size() && img.mod.Equal(st.ModTime()) {
		img.refs++
		return img, nil
	}
	code, err := os.ReadFile(sp.Path)
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	r := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().
		WithMemoryLimitPages(wasmPages(sp.MemoryMB)).
		WithCloseOnContextDone(true))
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, r); err != nil {
		r.Close(ctx)
		return nil, fmt.Errorf("making wasi: %w", err)
	}
	cm, err := r.CompileModule(ctx, code)
	if err != nil {
		r.Close(ctx)
		return nil, err
	}
	wasmCompiles.Add(1)
	if old := wasmImages[sp.Path]; old != nil {
		// The file changed under us — an update, or a dev folder edited in place. The
		// supervisor never runs two instances of one path at once, so nothing waits on the
		// old decode any more.
		closeWasmImage(old)
	}
	img := &wasmImage{r: r, cm: cm, size: st.Size(), mod: st.ModTime(), refs: 1}
	wasmImages[sp.Path] = img
	return img, nil
}

// releaseWasm lets go of one instance's hold on the compiled module.
func releaseWasm(path string) {
	wasmImagesMu.Lock()
	defer wasmImagesMu.Unlock()
	img := wasmImages[path]
	if img == nil {
		return
	}
	img.refs--
	if img.refs <= 0 && img.done {
		closeWasmImage(img)
		delete(wasmImages, path)
	}
}

// finishWasm is the supervisor saying it is done with an add-on — stopped, given up on, or the
// daemon going down. The compiled module goes with it: what the decode held is most of the
// daemon's heap, and an add-on that is not running must not keep the panel paying for it. On
// Linux there is nothing compiled to free (start_other.go).
func finishWasm(path string) {
	wasmImagesMu.Lock()
	defer wasmImagesMu.Unlock()
	img := wasmImages[path]
	if img == nil {
		return
	}
	img.done = true
	if img.refs <= 0 {
		closeWasmImage(img)
		delete(wasmImages, path)
	}
}

func closeWasmImage(img *wasmImage) {
	img.r.Close(context.Background())
	// The decode was heap the interpreter took and Go keeps: measured on a Panel, what stayed
	// held after a crash-looping add-on until a debug.FreeOSMemory. The plateau was this.
	debug.FreeOSMemory()
}

// sleepUntilDone is a module's sleep: the time it asked for, or until ctx ends if that is sooner.
func sleepUntilDone(ctx context.Context) sys.Nanosleep {
	return func(ns int64) {
		if ns <= 0 {
			return
		}
		t := time.NewTimer(time.Duration(ns))
		defer t.Stop()
		select {
		case <-t.C:
		case <-ctx.Done():
		}
	}
}

// runInstance starts a fresh instance of the compiled module and returns when it has exited,
// been closed, or failed to start: _start is where a wasip1 program begins.
func runInstance(ctx context.Context, img *wasmImage, sp spec, stdin io.Reader, stdout io.Writer) error {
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
		// The sleep is the real one too, but one Stop can end: WithSysNanosleep is time.Sleep, and a
		// module asleep for an hour would hold Stop, and the daemon's own stop, for that hour.
		WithNanosleep(sleepUntilDone(ctx)).
		WithRandSource(crand.Reader).
		WithArgs(append([]string{filepath.Base(sp.Path)}, sp.Args...)...)
	for _, kv := range sp.Env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env = env.WithEnv(k, v)
		}
	}
	m, err := img.r.InstantiateModule(ctx, img.cm, env)
	if m != nil {
		defer m.Close(context.Background()) // not ctx: Stop has ended that one; the instance's memory goes with it; the decode stays for the next
	}
	var exit *sys.ExitError
	if errors.As(err, &exit) {
		if exit.ExitCode() == 0 {
			return nil
		}
		return fmt.Errorf("exit status %d", exit.ExitCode())
	}
	return err
}
