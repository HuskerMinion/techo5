package addonapi

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestValidLibraryPath(t *testing.T) {
	for _, ok := range []string{
		"",
		"snes",
		"snes/zelda.sfc",
		"psx/Final Fantasy VII (Disc 1).chd",
		"a/b/c/d",
		"a/..b",
		".hidden",
		strings.Repeat("a", MaxLibraryPath),
	} {
		if err := ValidLibraryPath(ok); err != nil {
			t.Errorf("ValidLibraryPath(%q): %v", ok, err)
		}
	}
	for _, bad := range []string{
		"/",
		"/snes",
		"snes/",
		"snes//zelda.sfc",
		".",
		"./snes",
		"snes/.",
		"snes/./zelda.sfc",
		"..",
		"../secret",
		"snes/zelda.sfc:hidden",
		"c:secret",
		"snes/..",
		"snes/../secret",
		`snes\zelda.sfc`,
		`\snes`,
		"snes\x00zelda",
		"snes\nzelda",
		"snes\tzelda",
		"snes\x7fzelda",
		"snes\u0085zelda",
		string([]byte{0xff, 0xfe}),
		strings.Repeat("a", MaxLibraryPath+1),
	} {
		err := ValidLibraryPath(bad)
		if err == nil {
			t.Errorf("ValidLibraryPath(%q) succeeded, want error", bad)
		} else if CodeOf(err) != CodeBadRequest {
			t.Errorf("ValidLibraryPath(%q) code = %q, want %q", bad, CodeOf(err), CodeBadRequest)
		}
	}
}

func TestValidLibraryUses(t *testing.T) {
	for _, ok := range [][]LibraryUse{
		nil,
		{},
		{{ID: "roms", For: "Your game collection"}},
		{
			{ID: "roms", For: "Your game collection (.nes, .gba, .chd)"},
			{ID: "bios", For: strings.Repeat("x", MaxLabel)},
		},
	} {
		if err := ValidLibraryUses(ok); err != nil {
			t.Errorf("ValidLibraryUses(%+v): %v", ok, err)
		}
	}
	for name, bad := range map[string][]LibraryUse{
		"too many": {
			{ID: "a", For: "One"},
			{ID: "b", For: "Two"},
			{ID: "c", For: "Three"},
		},
		"empty id":     {{ID: "", For: "Games"}},
		"capital id":   {{ID: "Roms", For: "Games"}},
		"dash id":      {{ID: "my-roms", For: "Games"}},
		"duplicate id": {{ID: "roms", For: "One"}, {ID: "roms", For: "Two"}},
		"empty for":    {{ID: "roms", For: ""}},
		"blank for":    {{ID: "roms", For: "   "}},
		"long for":     {{ID: "roms", For: strings.Repeat("a", MaxLabel+1)}},
		"control for":  {{ID: "roms", For: "Games\nmore"}},
		"bidi for":     {{ID: "roms", For: "Games\u202e"}},
		"write true":   {{ID: "saves", For: "Saved games", Write: true}},
	} {
		if err := ValidLibraryUses(bad); err == nil {
			t.Errorf("%s: ValidLibraryUses succeeded, want error", name)
		}
	}
}

func TestLibraryStateOf(t *testing.T) {
	ev := Event{Event: EventLibraryState, Data: []byte(`{"use":"roms","state":"ok","name":"NAS"}`)}
	st, ok := LibraryStateOf(ev)
	if !ok || st.Use != "roms" || st.State != LibraryOK || st.Name != "NAS" {
		t.Fatalf("LibraryStateOf = %+v %v", st, ok)
	}
	if _, ok := LibraryStateOf(Event{Event: EventTimer, Data: ev.Data}); ok {
		t.Error("matched non-library event")
	}
	if _, ok := LibraryStateOf(Event{Event: EventLibraryState, Data: []byte(`{`)}); ok {
		t.Error("matched invalid JSON")
	}
}

func TestLibraryDataPipeliningAndErrors(t *testing.T) {
	dir, err := os.MkdirTemp("", "libdata")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, LibrarySocketName)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	// Build a file larger than MaxLibraryRead so multi-chunk ReadAt is exercised too.
	payload := make([]byte, MaxLibraryRead+1024)
	for i := range payload {
		payload[i] = byte(i*31 + 7)
	}

	var (
		inFlight    atomic.Int32
		maxInFlight atomic.Int32
		sawFirst    = make(chan struct{})
		holdFirst   = make(chan struct{})
	)

	go func() {
		nc, err := ln.Accept()
		if err != nil {
			return
		}
		defer nc.Close()
		var wmu sync.Mutex
		send := func(tag, status uint32, data []byte) {
			// The read leaves the count before its answer goes out: once the client has the answer it
			// may send the next request at once, and that must not be counted on top of this one.
			inFlight.Add(-1)
			var hdr [LibraryAnswerSize]byte
			binary.BigEndian.PutUint32(hdr[0:4], tag)
			binary.BigEndian.PutUint32(hdr[4:8], status)
			binary.BigEndian.PutUint32(hdr[8:12], uint32(len(data)))
			wmu.Lock()
			_, _ = nc.Write(hdr[:])
			if len(data) > 0 {
				_, _ = nc.Write(data)
			}
			wmu.Unlock()
		}
		var req [LibraryRequestSize]byte
		for {
			if _, err := io.ReadFull(nc, req[:]); err != nil {
				return
			}
			tag := binary.BigEndian.Uint32(req[0:4])
			handle := binary.BigEndian.Uint32(req[4:8])
			off := binary.BigEndian.Uint64(req[8:16])
			length := binary.BigEndian.Uint32(req[16:20])
			cur := inFlight.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			go func() {
				// Hold the read at offset 7 so a later read finishes first, proving out-of-order matching.
				if handle == 1 && off == 7 && length == 16 {
					close(sawFirst)
					<-holdFirst
				}
				switch handle {
				case 1:
					if int(off) >= len(payload) {
						send(tag, LibraryReadEOF, nil)
						return
					}
					end := int(off) + int(length)
					if end > len(payload) {
						send(tag, LibraryReadEOF, payload[off:])
						return
					}
					send(tag, LibraryReadOK, payload[off:end])
				case 99:
					send(tag, LibraryReadFailed, nil)
				default:
					send(tag, LibraryReadBadHandle, nil)
				}
			}()
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ld, err := DialLibraryData(ctx, sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ld.Close()

	// Out-of-order answers by tag: start read 1 (held at off 7), wait for the server to hold it,
	// complete read 2 ahead of it, then release read 1.
	buf1 := make([]byte, 16)
	err1 := make(chan error, 1)
	go func() {
		_, e := ld.ReadAt(1, buf1, 7)
		err1 <- e
	}()
	<-sawFirst
	buf2 := make([]byte, 16)
	if n, err := ld.ReadAt(1, buf2, 100); err != nil || n != 16 || !bytes.Equal(buf2, payload[100:116]) {
		t.Fatalf("read 2: n=%d err=%v", n, err)
	}
	close(holdFirst)
	if err := <-err1; err != nil || !bytes.Equal(buf1, payload[7:23]) {
		t.Fatalf("read 1: err=%v got=%x want=%x", err, buf1, payload[7:23])
	}

	// Concurrent pipelining past MaxLibraryInFlight goroutines stays capped at MaxLibraryInFlight on the wire.
	var wg sync.WaitGroup
	for i := range 24 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			off := int64(i * 64)
			buf := make([]byte, 64)
			n, err := ld.ReadAt(1, buf, off)
			if err != nil || n != 64 || !bytes.Equal(buf, payload[off:off+64]) {
				t.Errorf("concurrent read %d: n=%d err=%v", i, n, err)
			}
		}(i)
	}
	wg.Wait()
	if got := maxInFlight.Load(); got > MaxLibraryInFlight {
		t.Errorf("max in-flight = %d, exceeds MaxLibraryInFlight (%d)", got, MaxLibraryInFlight)
	}

	// Multi-chunk read larger than MaxLibraryRead.
	big := make([]byte, len(payload))
	if n, err := ld.ReadAt(1, big, 0); err != nil || n != len(payload) || !bytes.Equal(big, payload) {
		t.Fatalf("big read: n=%d err=%v", n, err)
	}

	// Short read at EOF.
	tail := make([]byte, 32)
	if n, err := ld.ReadAt(1, tail, int64(len(payload)-10)); !errors.Is(err, io.EOF) || n != 10 || !bytes.Equal(tail[:10], payload[len(payload)-10:]) {
		t.Fatalf("eof read: n=%d err=%v", n, err)
	}

	// Bad handle and failed statuses.
	if _, err := ld.ReadAt(7, make([]byte, 8), 0); !errors.Is(err, ErrLibraryBadHandle) {
		t.Errorf("bad handle err = %v, want ErrLibraryBadHandle", err)
	}
	if _, err := ld.ReadAt(99, make([]byte, 8), 0); !errors.Is(err, ErrLibraryFailed) {
		t.Errorf("failed err = %v, want ErrLibraryFailed", err)
	}
	if _, err := ld.ReadAt(1, make([]byte, 8), -1); CodeOf(err) != CodeBadRequest {
		t.Errorf("negative offset err = %v, want bad_request", err)
	}
}
