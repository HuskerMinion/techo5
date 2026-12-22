//go:build panel

package addons

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

// The module's clock, sleep and randomness are the host's real ones: wazero defaults to a frozen
// wall clock (2022-01-01, plus a millisecond a reading), a sleep that returns at once and a fixed
// "random", and an add-on built on any of the three would misbehave quietly — a poll loop at full
// CPU, a schedule that never fires, a token that is never a different token. The tests below run
// real modules against the real host and check what the host answers: the time against the
// daemon's own clock, a sleep of 50 × 100 ms against the wall, and random_get across two runs.

// miniType is a wasm function type: parameter and result bytes (0x7f i32, 0x7e i64).
type miniType struct{ params, results []byte }

var (
	miniI32 = []byte{0x7f}
)

// miniImport is one wasip1 import; its index in the module is its index in the imports list.
type miniImport struct {
	field string
	typ   int
}

// miniWasm assembles a wasip1 module: types first (the wasi ones this file uses, then _start's),
// the imports (all from wasi_snapshot_preview1), _start's locals and body, and data segments by
// address. One page of memory: everything here lives under 64 KiB.
func miniWasm(types []miniType, imports []miniImport, locals []byte, body []byte, segs map[uint32][]byte) []byte {
	types = append(types, miniType{}) // _start: ()->()
	startTypeIdx := len(types) - 1

	var items [][]byte
	for _, t := range types {
		ft := append([]byte{0x60}, uleb(uint32(len(t.params)))...)
		ft = append(ft, t.params...)
		ft = append(ft, uleb(uint32(len(t.results)))...)
		items = append(items, append(ft, t.results...))
	}
	var m bytes.Buffer
	m.Write([]byte{0x00, 'a', 's', 'm', 1, 0, 0, 0})
	m.Write(section(1, vec(items...)))
	items = nil
	for _, imp := range imports {
		b := name("wasi_snapshot_preview1")
		b = append(b, name(imp.field)...)
		b = append(b, 0x00)
		items = append(items, append(b, uleb(uint32(imp.typ))...))
	}
	m.Write(section(2, vec(items...)))
	m.Write(section(3, vec(uleb(uint32(startTypeIdx)))))
	m.Write(section(5, vec([]byte{0x00, 0x01}))) // one memory, min one page
	start := append(name("_start"), 0x00)
	m.Write(section(7, vec(append(start, uleb(uint32(len(imports)))...), append(name("memory"), 0x02, 0x00))))
	if locals == nil {
		locals = []byte{0x00} // no locals
	}
	code := append(uleb(uint32(len(locals)+len(body)+1)), locals...)
	code = append(code, body...)
	code = append(code, 0x0b) // end of _start
	m.Write(section(10, vec(code)))
	var addrs []int
	for a := range segs {
		addrs = append(addrs, int(a))
	}
	sort.Ints(addrs)
	items = nil
	for _, a := range addrs {
		seg := []byte{0x00, 0x41}
		seg = append(seg, sleb(int32(a))...)
		seg = append(seg, 0x0b) // end of the offset expression
		seg = append(seg, uleb(uint32(len(segs[uint32(a)])))...)
		items = append(items, append(seg, segs[uint32(a)]...))
	}
	m.Write(section(11, vec(items...)))
	return m.Bytes()
}

// The instruction shorthands the modules below are written with.
type miniCode struct{ bytes.Buffer }

func (c *miniCode) i32(v int32)    { c.WriteByte(0x41); c.Write(sleb(v)) }
func (c *miniCode) i64(v int64)    { c.WriteByte(0x42); c.Write(sleb64(v)) }
func (c *miniCode) call(fn int)    { c.WriteByte(0x10); c.Write(uleb(uint32(fn))) }
func (c *miniCode) drop()          { c.WriteByte(0x1a) }
func (c *miniCode) localGet(n int) { c.WriteByte(0x20); c.Write(uleb(uint32(n))) }
func (c *miniCode) localSet(n int) { c.WriteByte(0x21); c.Write(uleb(uint32(n))) }
func (c *miniCode) localTee(n int) { c.WriteByte(0x22); c.Write(uleb(uint32(n))) }
func (c *miniCode) sub()           { c.WriteByte(0x6b) }
func (c *miniCode) loop()          { c.WriteByte(0x03); c.WriteByte(0x40) }
func (c *miniCode) brIf(depth int) { c.WriteByte(0x0d); c.Write(uleb(uint32(depth))) }
func (c *miniCode) end()           { c.WriteByte(0x0b) }

func sleb64(v int64) []byte {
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

// miniOneLocal is _start's locals section: one i32.
var miniOneLocal = []byte{0x01, 0x01, 0x7f}

// runMiniModule runs a hand-built module through the real host and answers its log (stderr).
func runMiniModule(t *testing.T, code []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mini.wasm")
	if err := os.WriteFile(path, code, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { finishWasm(path) })
	var log bytes.Buffer
	p, err := runWasm(spec{ID: "mini", Path: path, MemoryMB: 8, Out: &log})
	if err != nil {
		t.Fatalf("the module would not start: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- p.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the module: %v (log: %q)", err, log.String())
		}
	case <-time.After(60 * time.Second):
		t.Fatal("the module did not finish")
	}
	return log.String()
}

// clock_time_get(realtime) and clock_time_get(monotonic), each written to the log as 8 bytes:
// the host must answer with the time it actually has, not wazero's frozen default.
func TestWasmRealClock(t *testing.T) {
	const (
		fdWrite, procExit, clockGet = 0, 1, 2
		realOut, monoOut            = 3072, 3080
	)
	var c miniCode
	c.i32(0) // CLOCK_REALTIME
	c.i64(int64(time.Millisecond))
	c.i32(realOut)
	c.call(clockGet)
	c.drop()
	c.i32(2) // stderr
	c.i32(1024)
	c.i32(1)
	c.i32(2048)
	c.call(fdWrite)
	c.drop()
	c.i32(1) // CLOCK_MONOTONIC
	c.i64(int64(time.Millisecond))
	c.i32(monoOut)
	c.call(clockGet)
	c.drop()
	c.i32(2)
	c.i32(1032)
	c.i32(1)
	c.i32(2048)
	c.call(fdWrite)
	c.drop()
	c.i32(0)
	c.call(procExit)

	iovec := func(addr uint32) []byte {
		b := make([]byte, 8)
		binary.LittleEndian.PutUint32(b, addr)
		binary.LittleEndian.PutUint32(b[4:], 8)
		return b
	}
	code := miniWasm([]miniType{
		{params: []byte{0x7f, 0x7f, 0x7f, 0x7f}, results: miniI32}, // fd_write
		{params: miniI32}, // proc_exit
		{params: []byte{0x7f, 0x7e, 0x7f}, results: miniI32}, // clock_time_get
	}, []miniImport{{"fd_write", 0}, {"proc_exit", 1}, {"clock_time_get", 2}},
		nil, c.Bytes(), map[uint32][]byte{1024: iovec(realOut), 1032: iovec(monoOut)})

	before := time.Now()
	lb := []byte(runMiniModule(t, code))
	if len(lb) != 16 {
		t.Fatalf("the module wrote %d bytes to its log, want two clocks", len(lb))
	}
	real := int64(binary.LittleEndian.Uint64(lb[:8]))
	mono := int64(binary.LittleEndian.Uint64(lb[8:16]))
	if d := time.Duration(real - before.UnixNano()); d < -10*time.Minute || d > 10*time.Minute {
		t.Errorf("the wall clock read %s, not the host's time (%s): the frozen default", time.Unix(0, real), before.Format(time.RFC3339))
	}
	if mono <= 0 || time.Duration(mono) > 365*24*time.Hour {
		t.Errorf("the monotonic clock read %d ns, which is no uptime", mono)
	}
}

// fifty sleeps of 100 ms through poll_oneoff: with wazero's default nanosleep the whole module
// takes about half a second and an add-on's poll loop spins at full CPU; with the host's, it
// takes the fifty seconds it says it does.
func TestWasmRealSleep(t *testing.T) {
	const (
		pollOneoff, procExit = 0, 1
		nSleeps              = 50
		each                 = 100 * time.Millisecond
	)
	// A clock subscription (48 bytes, as wazero reads them): user data at 0, tag at 8, clock
	// id at 16, timeout at 24, precision at 32, flags at 40 — relative, so the timeout is a sleep.
	sub := make([]byte, 48)
	sub[8] = 0                                 // clock event
	binary.LittleEndian.PutUint32(sub[16:], 0) // CLOCK_REALTIME
	binary.LittleEndian.PutUint64(sub[24:], uint64(each))

	var c miniCode
	c.i32(nSleeps)
	c.localSet(0)
	c.loop()
	c.i32(1024) // subscription in (48 bytes)
	c.i32(2048) // events out (32 bytes)
	c.i32(1)    // one subscription
	c.i32(2100) // events written out
	c.call(pollOneoff)
	c.drop()
	c.localGet(0)
	c.i32(1)
	c.sub()
	c.localTee(0)
	c.brIf(0)
	c.end()
	c.i32(0)
	c.call(procExit)

	code := miniWasm([]miniType{
		{params: []byte{0x7f, 0x7f, 0x7f, 0x7f}, results: miniI32}, // poll_oneoff
		{params: miniI32}, // proc_exit
	}, []miniImport{{"poll_oneoff", 0}, {"proc_exit", 1}}, miniOneLocal, c.Bytes(),
		map[uint32][]byte{1024: sub})

	start := time.Now()
	runMiniModule(t, code)
	elapsed := time.Since(start)
	if elapsed < nSleeps*each*9/10 {
		t.Errorf("%d sleeps of %v took %v: the host's sleep is not the real one", nSleeps, each, elapsed)
	}
	if elapsed > time.Duration(nSleeps)*each*3 {
		t.Errorf("%d sleeps of %v took %v: far past the sleep it was asked for", nSleeps, each, elapsed)
	}
}

// A module asleep for a minute ends as soon as it is stopped, not when it would have woken.
func TestWasmStopEndsASleep(t *testing.T) {
	sub := make([]byte, 48) // as in TestWasmRealSleep
	binary.LittleEndian.PutUint64(sub[24:], uint64(time.Minute))
	var c miniCode
	c.i32(1024)
	c.i32(2048)
	c.i32(1)
	c.i32(2100)
	c.call(0)
	c.drop()
	c.i32(0)
	c.call(1)
	code := miniWasm([]miniType{
		{params: []byte{0x7f, 0x7f, 0x7f, 0x7f}, results: miniI32}, // poll_oneoff
		{params: miniI32}, // proc_exit
	}, []miniImport{{"poll_oneoff", 0}, {"proc_exit", 1}}, miniOneLocal, c.Bytes(),
		map[uint32][]byte{1024: sub})
	path := filepath.Join(t.TempDir(), "asleep.wasm")
	if err := os.WriteFile(path, code, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { finishWasm(path) })
	p, err := runWasm(spec{ID: "asleep", Path: path, MemoryMB: 8, Out: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = p.Wait(); close(done) }()
	select {
	case <-done:
		t.Fatal("the module was gone before it was stopped")
	case <-time.After(200 * time.Millisecond):
	}
	p.Stop()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stopping a sleeping module waited for its sleep")
	}
}

// random_get across two runs of the same module: wazero's default source is deterministic, so
// the same module twice gives the same bytes; over crypto/rand it does not, and the bytes are
// not the zeros a closed source gives.
func TestWasmRealRandom(t *testing.T) {
	const (
		fdWrite, procExit, randomGet = 0, 1, 2
		n                            = 32
	)
	var c miniCode
	c.i32(3072)
	c.i32(n)
	c.call(randomGet)
	c.drop()
	c.i32(2) // the bytes to the log
	c.i32(1024)
	c.i32(1)
	c.i32(2048)
	c.call(fdWrite)
	c.drop()
	c.i32(0)
	c.call(procExit)
	iovec := make([]byte, 8)
	binary.LittleEndian.PutUint32(iovec, 3072)
	binary.LittleEndian.PutUint32(iovec[4:], n)
	code := miniWasm([]miniType{
		{params: []byte{0x7f, 0x7f, 0x7f, 0x7f}, results: miniI32}, // fd_write
		{params: miniI32}, // proc_exit
		{params: []byte{0x7f, 0x7f}, results: miniI32}, // random_get
	}, []miniImport{{"fd_write", 0}, {"proc_exit", 1}, {"random_get", 2}},
		nil, c.Bytes(), map[uint32][]byte{1024: iovec})

	first := []byte(runMiniModule(t, code))
	second := []byte(runMiniModule(t, code))
	if len(first) != n || len(second) != n {
		t.Fatalf("the module wrote %d and %d bytes, want %d each", len(first), len(second), n)
	}
	if bytes.Equal(first, second) {
		t.Errorf("two runs drew the same %d bytes: the random source is the frozen default", n)
	}
	if bytes.Trim(first, "\x00") == nil || bytes.Trim(second, "\x00") == nil {
		t.Error("the random source gave only zeros")
	}
}
