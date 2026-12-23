//go:build panel

package addons

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// The wasm host end to end: a real module, the real supervisor's start (runWasm), the real
// serve.Server behind the bridge. The module is assembled here rather than committed as a binary:
// it is small enough to describe in bytes, and what it does is exactly what an add-on's first
// seconds are — say hello on stdout, read the answer, put it on stderr (the log), and exit.

// miniHelloWasm builds a wasip1 module that writes one hello frame to stdout, reads what the API
// answers, echoes it to stderr, and exits 0. Memory: one page; the data segment carries two iovecs
// and the frame.
func miniHelloWasm(t *testing.T) []byte {
	t.Helper()
	frame, err := addonapi.Marshal(addonapi.Request{ID: 1, Op: addonapi.OpHello, Args: []byte(`{"api":1}`)})
	if err != nil {
		t.Fatal(err)
	}
	framed := make([]byte, 4+len(frame))
	binary.BigEndian.PutUint32(framed, uint32(len(frame)))
	copy(framed[4:], frame)
	// memory layout: 1024 iovec{1152,len(frame)}; 1032 iovec{3072,4096}; 1152 the frame;
	// 2048/2052/2056 the counts the wasi calls write; 3072 the read buffer.
	data := make([]byte, 1152-1024+len(framed))
	binary.LittleEndian.PutUint32(data[0:], 1152)
	binary.LittleEndian.PutUint32(data[4:], uint32(len(framed)))
	binary.LittleEndian.PutUint32(data[8:], 3072)
	binary.LittleEndian.PutUint32(data[12:], 4096)
	copy(data[1152-1024:], framed)

	var code bytes.Buffer
	call := func(fn uint32) { code.WriteByte(0x10); code.Write(uleb(fn)) }
	i32 := func(v int32) { code.WriteByte(0x41); code.Write(sleb(v)) }
	load := func(addr uint32) { i32(int32(addr)); code.Write([]byte{0x28, 0x02, 0x00}) } // i32.load align=2 offset=0
	store := func() { code.Write([]byte{0x36, 0x02, 0x00}) }                             // i32.store align=2 offset=0
	// fd_write(1, 1024, 1, 2048): the hello frame out.
	i32(1)
	i32(1024)
	i32(1)
	i32(2048)
	call(0)
	code.WriteByte(0x1a) // drop the errno
	// fd_read(0, 1032, 1, 2052): the answer in.
	i32(0)
	i32(1032)
	i32(1)
	i32(2052)
	call(1)
	code.WriteByte(0x1a)
	// iovec at 1040 = {3072, nread}; fd_write(2, 1040, 1, 2056) echoes the answer to the log.
	i32(1040)
	i32(3072)
	store()
	i32(1044)
	load(2052)
	store()
	i32(2)
	i32(1040)
	i32(1)
	i32(2056)
	call(0)
	code.WriteByte(0x1a)
	// proc_exit(0)
	i32(0)
	call(2)
	code.WriteByte(0x0b) // end

	var m bytes.Buffer
	m.Write([]byte{0x00, 'a', 's', 'm', 1, 0, 0, 0})
	// types: (i32,i32,i32,i32)->i32, (i32)->(), ()->()
	ft := func(params, results []byte) []byte {
		out := []byte{0x60}
		out = append(out, uleb(uint32(len(params)))...)
		out = append(out, params...)
		out = append(out, uleb(uint32(len(results)))...)
		return append(out, results...)
	}
	i32t := []byte{0x7f}
	four := []byte{0x7f, 0x7f, 0x7f, 0x7f}
	m.Write(section(1, vec(ft(four, i32t), ft(i32t, nil), ft(nil, nil))))
	imp := func(field string, typeIdx uint32) []byte {
		out := name("wasi_snapshot_preview1")
		out = append(out, name(field)...)
		out = append(out, 0x00)
		return append(out, uleb(typeIdx)...)
	}
	m.Write(section(2, vec(imp("fd_write", 0), imp("fd_read", 0), imp("proc_exit", 1))))
	m.Write(section(3, vec([]byte{2}))) // _start: ()->()
	m.Write(section(5, vec([]byte{0x00, 1})))
	m.Write(section(7, vec(append(name("_start"), 0x00, 3), append(name("memory"), 0x02, 0))))
	codeBody := append([]byte{0x00}, code.Bytes()...) // no locals
	m.Write(section(10, vec(append(uleb(uint32(len(codeBody))), codeBody...))))
	seg := []byte{0x00, 0x41, 0x80, 0x08, 0x0b} // memory 0, offset i32.const 1024, end of the expression
	seg = append(seg, uleb(uint32(len(data)))...)
	seg = append(seg, data...)
	m.Write(section(11, vec(seg)))
	return m.Bytes()
}

func uleb(n uint32) []byte {
	var out []byte
	for {
		b := byte(n & 0x7f)
		n >>= 7
		if n != 0 {
			b |= 0x80
		}
		out = append(out, b)
		if n == 0 {
			return out
		}
	}
}

func sleb(v int32) []byte {
	var out []byte
	for {
		b := byte(v & 0x7f)
		v >>= 7
		if (v == 0 && b&0x40 == 0) || (v == -1 && b&0x40 != 0) {
			return append(out, b)
		}
		out = append(out, b|0x80)
	}
}

func section(id byte, body []byte) []byte {
	out := append([]byte{id}, uleb(uint32(len(body)))...)
	return append(out, body...)
}

func vec(items ...[]byte) []byte {
	out := uleb(uint32(len(items)))
	for _, it := range items {
		out = append(out, it...)
	}
	return out
}

func name(s string) []byte { return append(uleb(uint32(len(s))), s...) }

// quietDevice is a serve.Device that does nothing but answer hello: the round trip this tests is
// the stream, not the device.
type quietDevice struct{}

func (quietDevice) Info() addonapi.Device                         { return addonapi.Device{Family: "panel", Language: "en"} }
func (quietDevice) Settings(string) map[string]any                { return nil }
func (quietDevice) Connected() bool                               { return false }
func (quietDevice) Quiet() bool                                   { return false }
func (quietDevice) Say(context.Context, string, string) error     { return nil }
func (quietDevice) PlaySound(string, string, *addonapi.WAV) error { return nil }
func (quietDevice) StartTimer(string, string, time.Duration) (string, error) {
	return "", nil
}
func (quietDevice) CancelTimer(string, string) bool              { return false }
func (quietDevice) Timers(string) []addonapi.Timer               { return nil }
func (quietDevice) SetAwake(bool)                                {}
func (quietDevice) Fire(string, string, map[string]string) error { return nil }
func (quietDevice) SetEntity(string, addonapi.Entity, any) error { return nil }
func (quietDevice) NowPlaying(string, addonapi.NowPlaying) error { return nil }
func (quietDevice) Media(string, string, addonapi.MediaPlay) (string, error) {
	return "", nil
}
func (quietDevice) MediaStatus(string) addonapi.MediaState { return addonapi.MediaState{} }

// The whole seam at once: runWasm starts the module with its stdin and stdout bridged to a real
// serve.Server through the grant, exactly as keep wires it. The module says hello, the daemon
// answers with its welcome, the module echoes the answer to its log and exits — and the supervisor
// sees it exit cleanly.
func TestWasmHelloRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "meals.wasm")
	if err := os.WriteFile(path, miniHelloWasm(t), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { finishWasm(path) })
	srv := serve.New(filepath.Join(dir, "run"), quietDevice{}, nil)
	var log bytes.Buffer
	sp := spec{
		ID:       "meals",
		Path:     path,
		MemoryMB: 8,
		Out:      &log,
		Env:      []string{addonapi.EnvStdio + "=1", "TECHO5_ADDON=meals"},
		Serve: func(rw io.ReadWriteCloser) error {
			return srv.ServePipe(serve.Grant{ID: "meals", UID: 1001, Caps: []string{addonapi.CapCommands}}, rw)
		},
	}
	p, err := runWasm(sp)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- p.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the module: %v (log: %s)", err, log.String())
		}
	case <-ctx.Done():
		t.Fatalf("the module did not finish (log: %s)", log.String())
	}
	got := log.String()
	if !strings.Contains(got, `"ok":true`) || !strings.Contains(got, `"addon":"meals"`) {
		t.Fatalf("the module never echoed the welcome back: %q", got)
	}
	if srv.Connected("meals") != 0 {
		t.Error("the API connection outlived the module")
	}
}

// Stop ends a module that is waiting for input that never comes: the stream closes under it and it
// goes. (A module spinning without ever calling the host cannot be interrupted — wazero says so —
// but every real add-on waits on the API between things to do, which is what this checks.)
func TestWasmStop(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "meals.wasm")
	if err := os.WriteFile(path, miniHelloWasm(t), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { finishWasm(path) })
	var log bytes.Buffer
	// A Serve that reads and never answers: the module says hello, then waits for the welcome that
	// only Stop will end. The stream ending is the stream's end, not a refusal: Serve answers nil.
	sp := spec{
		ID:   "meals",
		Path: path,
		Out:  &log,
		Serve: func(rw io.ReadWriteCloser) error {
			_, err := io.Copy(io.Discard, rw)
			if errors.Is(err, io.ErrClosedPipe) {
				return nil
			}
			return err
		},
	}
	p, err := runWasm(sp)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- p.Wait() }()
	select {
	case err := <-done:
		t.Fatalf("the module finished before it was stopped: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	p.Stop()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Stop did not end the module")
	}
}

// A module that is not there is a failure to start, said before the supervisor's loop: runWasm
// reads the file first, as spawn fails on a missing program.
func TestWasmMissing(t *testing.T) {
	if _, err := runWasm(spec{ID: "gone", Path: filepath.Join(t.TempDir(), "gone.wasm"), Out: io.Discard}); err == nil {
		t.Fatal("a missing module started")
	}
}

// A grant the API refuses at the door — one asking for panel, audio.play, video_stream, mic.listen
// or library.read, which a stream cannot carry — must not leave the module hung: ServePipe closes
// the stream as it refuses, the module wakes to a dead stream and goes, and the refusal is said in
// the add-on's log and as the reason it ended. Before, the module blocked on its first write and
// the card showed it running with an empty log forever.
func TestWasmRefusedGrantDoesNotHang(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "meals.wasm")
	if err := os.WriteFile(path, miniHelloWasm(t), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { finishWasm(path) })
	srv := serve.New(filepath.Join(dir, "run"), quietDevice{}, nil)
	// The module's stderr and the refusal note both land in the log, from different goroutines.
	var mu sync.Mutex
	var log bytes.Buffer
	sp := spec{
		ID:       "meals",
		Path:     path,
		MemoryMB: 8,
		Out:      writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return log.Write(p) }),
		Env:      []string{addonapi.EnvStdio + "=1", "TECHO5_ADDON=meals"},
		Serve: func(rw io.ReadWriteCloser) error {
			return srv.ServePipe(serve.Grant{ID: "meals", UID: 1001, Caps: []string{addonapi.CapPanel}}, rw)
		},
	}
	p, err := runWasm(sp)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- p.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a refused grant ended cleanly")
		}
		if !errors.Is(err, serve.ErrStreamCaps) {
			t.Errorf("the module ended with %v, want the refusal", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the module hung on its first write: the refused grant never closed its stream")
	}
	mu.Lock()
	got := log.String()
	mu.Unlock()
	if !strings.Contains(got, "refused this add-on") || !strings.Contains(got, addonapi.CapPanel) {
		t.Errorf("the log does not say the refusal and its reason: %q", got)
	}
	if srv.Connected("meals") != 0 {
		t.Error("the refused grant left a connection behind")
	}
}

// writerFunc is an io.Writer from a function, for the log above.
type writerFunc func(p []byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
