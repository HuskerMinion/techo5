package extractproto

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestInitRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	want := Init{
		FileSize:         123456789,
		Board:            "biscuit",
		Locales:          []string{"en-US", "de-DE"},
		RootDir:          "/run/techo5/vw-extract-root",
		UID:              1991,
		GID:              1991,
		ParentPID:        4242,
		MemoryLimitBytes: 512 << 20,
		Trace:            true,
	}
	if err := WriteInit(&buf, want); err != nil {
		t.Fatalf("WriteInit: %v", err)
	}
	got, err := ReadInit(&buf)
	if err != nil {
		t.Fatalf("ReadInit: %v", err)
	}
	if got.FileSize != want.FileSize || got.Board != want.Board || got.UID != want.UID || len(got.Locales) != 2 {
		t.Fatalf("Init mismatch: got %+v, want %+v", got, want)
	}

	// Negative file size rejected.
	if err := WriteInit(&buf, Init{FileSize: -1}); !errors.Is(err, ErrProtocol) {
		t.Fatalf("expected ErrProtocol for negative file size, got %v", err)
	}
}

// Init's locales follow the same rule as Header's and End's: one safe path segment each.
func TestInitLocalesAreSafeSegments(t *testing.T) {
	if err := (Init{FileSize: 1, Board: "cronos", Locales: []string{"en-US", "fr-FR", "mul-021"}}).Validate(); err != nil {
		t.Fatalf("valid locales refused: %v", err)
	}
	for _, bad := range []string{"", ".", "..", "../etc", "a/b", `a\b`, "en-US\x00", "en\nUS", "en\u202eSU", "\xff", strings.Repeat("x", 65)} {
		if err := (Init{FileSize: 1, Board: "cronos", Locales: []string{bad}}).Validate(); !errors.Is(err, ErrProtocol) {
			t.Errorf("Init locale %q: err = %v, want ErrProtocol", bad, err)
		}
		var buf bytes.Buffer
		if err := WriteInit(&buf, Init{FileSize: 1, Locales: []string{bad}}); err == nil {
			t.Errorf("WriteInit accepted locale %q", bad)
		}
	}
}

func TestRangeRoundTripAndConcurrency(t *testing.T) {
	const totalSize = (MaxRangeRequestBytes * 2) + 12345
	srcData := make([]byte, totalSize)
	for i := range srcData {
		srcData[i] = byte((i*31 + 17) & 0xff)
	}

	parentConn, childConn := net.Pipe()
	defer parentConn.Close()
	defer childConn.Close()

	var readBytes atomic.Int64
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	srvErrCh := make(chan error, 1)
	go func() {
		srvErrCh <- ServeRanges(ctx, parentConn, bytes.NewReader(srcData), int64(len(srcData)), func(n int64) {
			readBytes.Add(n)
		})
	}()

	client := NewRangeClient(childConn, int64(len(srcData)))

	// Single read larger than MaxRangeRequestBytes (verifies transparent chunking).
	bigBuf := make([]byte, MaxRangeRequestBytes+5000)
	n, err := client.ReadAt(bigBuf, 1000)
	if err != nil || n != len(bigBuf) {
		t.Fatalf("big ReadAt: n=%d err=%v", n, err)
	}
	if !bytes.Equal(bigBuf, srcData[1000:1000+len(bigBuf)]) {
		t.Fatalf("big ReadAt content mismatch")
	}

	// Read spanning EOF.
	tailBuf := make([]byte, 200)
	n, err = client.ReadAt(tailBuf, int64(len(srcData)-73))
	if !errors.Is(err, io.EOF) || n != 73 {
		t.Fatalf("tail ReadAt: n=%d err=%v (want 73, io.EOF)", n, err)
	}
	if !bytes.Equal(tailBuf[:n], srcData[len(srcData)-73:]) {
		t.Fatalf("tail ReadAt content mismatch")
	}

	// Concurrent reads exceeding MaxOutstanding goroutines (verifies semaphore + leader-follower).
	var wg sync.WaitGroup
	errCh := make(chan error, 24)
	for g := 0; g < 24; g++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			off := int64((idx * 9721) % (len(srcData) - 4096))
			buf := make([]byte, 4096)
			gotN, rErr := client.ReadAt(buf, off)
			if rErr != nil || gotN != len(buf) {
				errCh <- fmt.Errorf("goroutine %d: n=%d err=%v", idx, gotN, rErr)
				return
			}
			if !bytes.Equal(buf, srcData[off:off+int64(len(buf))]) {
				errCh <- fmt.Errorf("goroutine %d: data mismatch", idx)
			}
		}(g)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatalf("concurrent ReadAt: %v", e)
	}

	// Close child end -> ServeRanges exits cleanly.
	_ = childConn.Close()
	if err := <-srvErrCh; err != nil {
		t.Fatalf("ServeRanges returned error on clean close: %v", err)
	}
	if readBytes.Load() == 0 {
		t.Fatalf("expected onRead callback to record bytes")
	}
}

// cancelBlockingReaderAt blocks every read until the server cancels its own context, which it
// does only after it has recorded the error that ends it.
type cancelBlockingReaderAt struct {
	started chan struct{}
}

func (b *cancelBlockingReaderAt) ReadAt(p []byte, off int64) (int, error) {
	return b.ReadAtContext(context.Background(), p, off)
}

func (b *cancelBlockingReaderAt) ReadAtContext(ctx context.Context, p []byte, off int64) (int, error) {
	b.started <- struct{}{}
	<-ctx.Done()
	return 0, ctx.Err()
}

func TestServeRangesRejectsHostileRequests(t *testing.T) {
	encodeReq := func(id uint64, off int64, length uint32) []byte {
		var buf [frameHeaderSize + rangeReqSize]byte
		buf[0] = frameRangeReq
		binary.BigEndian.PutUint32(buf[1:5], rangeReqSize)
		binary.BigEndian.PutUint64(buf[5:13], id)
		binary.BigEndian.PutUint64(buf[13:21], uint64(off))
		binary.BigEndian.PutUint32(buf[21:25], length)
		return buf[:]
	}

	t.Run("oversize_request", func(t *testing.T) {
		pConn, cConn := net.Pipe()
		defer pConn.Close()
		defer cConn.Close()

		done := make(chan error, 1)
		go func() {
			done <- ServeRanges(context.Background(), pConn, bytes.NewReader(make([]byte, 64)), 64, nil)
		}()
		_, _ = cConn.Write(encodeReq(1, 0, MaxRangeRequestBytes+1))
		err := <-done
		if !errors.Is(err, ErrLimit) {
			t.Fatalf("expected ErrLimit for oversize request, got %v", err)
		}
	})

	t.Run("high_bit_uint32_request_length", func(t *testing.T) {
		// On 32-bit ARM, int(uint32(0x80000000)) overflows to negative int32.
		// Verify ServeRanges rejects high-bit uint32 lengths with ErrLimit
		// without allocating or attempting to read.
		for _, badLen := range []uint32{0x80000000, 0xffffffff} {
			pConn, cConn := net.Pipe()
			done := make(chan error, 1)
			go func() {
				// Declare a 1 GiB virtual size so clamping to size-off alone would
				// still leave a huge allocation if the maxReqBytes check were bypassed.
				done <- ServeRanges(context.Background(), pConn, bytes.NewReader(make([]byte, 64)), 1<<30, nil)
			}()
			_, _ = cConn.Write(encodeReq(1, 0, badLen))
			err := <-done
			_ = pConn.Close()
			_ = cConn.Close()
			if !errors.Is(err, ErrLimit) {
				t.Fatalf("reqLen=0x%x: expected ErrLimit, got %v", badLen, err)
			}
		}
	})

	t.Run("negative_offset", func(t *testing.T) {
		pConn, cConn := net.Pipe()
		defer pConn.Close()
		defer cConn.Close()

		done := make(chan error, 1)
		go func() {
			done <- ServeRanges(context.Background(), pConn, bytes.NewReader(make([]byte, 64)), 64, nil)
		}()
		_, _ = cConn.Write(encodeReq(1, -4, 16))
		err := <-done
		if !errors.Is(err, ErrProtocol) {
			t.Fatalf("expected ErrProtocol for negative offset, got %v", err)
		}
	})

	t.Run("too_many_outstanding", func(t *testing.T) {
		pConn, cConn := net.Pipe()
		defer pConn.Close()
		defer cConn.Close()

		// The blocked reads end only when the server cancels after recording the limit error, so no
		// worker's error (a canceled read, a write to a closed pipe) can come before it.
		blk := &cancelBlockingReaderAt{started: make(chan struct{}, MaxOutstanding+2)}
		done := make(chan error, 1)
		go func() {
			done <- ServeRanges(context.Background(), pConn, blk, 1024, nil)
		}()

		for i := uint64(1); i <= MaxOutstanding; i++ {
			if _, err := cConn.Write(encodeReq(i, 0, 16)); err != nil {
				t.Fatalf("write req %d: %v", i, err)
			}
			<-blk.started
		}
		// The workers' replies are read and dropped so their writes never block.
		go func() { _, _ = io.Copy(io.Discard, cConn) }()
		// 9th concurrent request must be rejected.
		if _, err := cConn.Write(encodeReq(MaxOutstanding+1, 0, 16)); err != nil {
			t.Fatalf("write 9th req: %v", err)
		}

		err := <-done
		if !errors.Is(err, ErrLimit) {
			t.Fatalf("expected ErrLimit for >MaxOutstanding requests, got %v", err)
		}
	})

	t.Run("zero_length_request", func(t *testing.T) {
		pConn, cConn := net.Pipe()
		defer pConn.Close()
		defer cConn.Close()

		done := make(chan error, 1)
		go func() {
			done <- ServeRanges(context.Background(), pConn, bytes.NewReader(make([]byte, 64)), 64, nil)
		}()
		_, _ = cConn.Write(encodeReq(1, 0, 0))
		err := <-done
		if !errors.Is(err, ErrProtocol) {
			t.Fatalf("expected ErrProtocol for zero-length request, got %v", err)
		}
	})

	t.Run("total_request_and_byte_caps", func(t *testing.T) {
		pConn, cConn := net.Pipe()
		defer pConn.Close()
		defer cConn.Close()

		done := make(chan error, 1)
		go func() {
			done <- ServeRangesWithOptions(context.Background(), pConn, bytes.NewReader(make([]byte, 4096)), 4096, nil, ServeRangesOptions{
				MaxRequestBytes:     256,
				MaxOutstanding:      2,
				MaxTotalRequests:    2,
				MaxTotalServedBytes: 1024,
			})
		}()

		client := NewRangeClientWithLimits(cConn, 4096, 256, 2)
		if _, err := client.ReadAt(make([]byte, 128), 0); err != nil {
			t.Fatalf("req 1: %v", err)
		}
		if _, err := client.ReadAt(make([]byte, 128), 0); err != nil {
			t.Fatalf("req 2: %v", err)
		}
		_, _ = cConn.Write(encodeReq(99, 0, 16))
		err := <-done
		if !errors.Is(err, ErrLimit) {
			t.Fatalf("expected ErrLimit when total requests cap exceeded, got %v", err)
		}

		// Total served bytes cap.
		pConn2, cConn2 := net.Pipe()
		defer pConn2.Close()
		defer cConn2.Close()

		done2 := make(chan error, 1)
		go func() {
			done2 <- ServeRangesWithOptions(context.Background(), pConn2, bytes.NewReader(make([]byte, 4096)), 4096, nil, ServeRangesOptions{
				MaxRequestBytes:     256,
				MaxOutstanding:      2,
				MaxTotalRequests:    100,
				MaxTotalServedBytes: 200,
			})
		}()

		client2 := NewRangeClientWithLimits(cConn2, 4096, 256, 2)
		if _, err := client2.ReadAt(make([]byte, 150), 0); err != nil {
			t.Fatalf("bytes req 1: %v", err)
		}
		_, _ = cConn2.Write(encodeReq(99, 0, 100))
		err = <-done2
		if !errors.Is(err, ErrLimit) {
			t.Fatalf("expected ErrLimit when total served bytes cap exceeded, got %v", err)
		}
	})
}

func buildValidStream(t testing.TB) []byte {
	t.Helper()
	var buf bytes.Buffer
	sw := NewStreamWriter(&buf)
	if err := sw.WriteHeader(Header{
		Kind:   "ext4",
		Device: "biscuit",
		Build:  "561179520",
	}); err != nil {
		t.Fatalf("WriteHeader: %v", err)
	}
	if err := sw.WriteFile("build.prop", ModeFile, 12, strings.NewReader("ro.a=biscuit")); err != nil {
		t.Fatalf("WriteFile build.prop: %v", err)
	}
	if err := sw.Mkdir("bin", ModeDir); err != nil {
		t.Fatalf("Mkdir bin: %v", err)
	}
	if err := sw.WriteFile("bin/linker", ModeFile, 4, strings.NewReader("LINK")); err != nil {
		t.Fatalf("WriteFile linker: %v", err)
	}
	if err := sw.Mkdir("lib", ModeDir); err != nil {
		t.Fatalf("Mkdir lib: %v", err)
	}
	if err := sw.WriteFile("lib/libpryon.so", ModeFile, 5, strings.NewReader("PRYON")); err != nil {
		t.Fatalf("WriteFile libpryon: %v", err)
	}
	for _, dir := range []string{
		"local",
		"local/models",
		"local/models/keyword",
		"local/models/keyword/en-US",
		"local/models/keyword/en-US/ALEXA",
	} {
		if err := sw.Mkdir(dir, ModeDir); err != nil {
			t.Fatalf("Mkdir %s: %v", dir, err)
		}
	}
	if err := sw.WriteFile("local/models/keyword/en-US/ALEXA/model.bin", ModeFile, 6, strings.NewReader("MODELS")); err != nil {
		t.Fatalf("WriteFile model: %v", err)
	}
	if err := sw.WriteEnd(End{
		ErrKind:    ErrKindOK,
		Files:      4,
		Libs:       1,
		ModelFiles: 1,
		Bytes:      12 + 4 + 5 + 6,
		Locales:    []string{"en-US"},
	}); err != nil {
		t.Fatalf("WriteEnd: %v", err)
	}
	return buf.Bytes()
}

func TestStreamValidRoundTrip(t *testing.T) {
	raw := buildValidStream(t)
	stageDir := filepath.Join(t.TempDir(), "stage")

	var gotHeader Header
	res, err := ReceiveAndStage(bytes.NewReader(raw), stageDir, func(h Header) error {
		gotHeader = h
		return nil
	})
	if err != nil {
		t.Fatalf("ReceiveAndStage: %v", err)
	}
	if gotHeader.Device != "biscuit" || res.Header.Build != "561179520" {
		t.Fatalf("unexpected header: %+v", res.Header)
	}
	if res.Files != 4 || res.Libs != 1 || res.ModelFiles != 1 || res.Bytes != 27 {
		t.Fatalf("unexpected counts: %+v", res)
	}
	if len(res.Locales) != 1 || res.Locales[0] != "en-US" {
		t.Fatalf("unexpected locales: %v", res.Locales)
	}

	data, err := os.ReadFile(filepath.Join(stageDir, "lib", "libpryon.so"))
	if err != nil || string(data) != "PRYON" {
		t.Fatalf("read staged lib: data=%q err=%v", data, err)
	}
	st, err := os.Lstat(filepath.Join(stageDir, "lib", "libpryon.so"))
	if err != nil {
		t.Fatalf("lstat staged lib: %v", err)
	}
	if st.Mode().Perm() != ModeFile {
		t.Fatalf("staged file perm = %#o, want %#o", st.Mode().Perm(), ModeFile)
	}
}

func rawFrame(typ uint8, v any) []byte {
	var payload []byte
	if v != nil {
		var err error
		payload, err = json.Marshal(v)
		if err != nil {
			panic(err)
		}
	}
	var out bytes.Buffer
	_ = writeFrame(&out, typ, payload)
	return out.Bytes()
}

func TestStreamHostileInputs(t *testing.T) {
	hdrFrame := rawFrame(recHeader, Header{Kind: "ext4", Device: "biscuit", Build: "1"})

	cases := []struct {
		name    string
		stream  []byte
		wantErr error
	}{
		{
			name:    "traversal_dotdot",
			stream:  append(append([]byte{}, hdrFrame...), rawFrame(recEntry, EntryMeta{Path: "../escape", Mode: ModeFile, Size: 0})...),
			wantErr: ErrProtocol,
		},
		{
			name:    "absolute_path",
			stream:  append(append([]byte{}, hdrFrame...), rawFrame(recEntry, EntryMeta{Path: "/build.prop", Mode: ModeFile, Size: 0})...),
			wantErr: ErrProtocol,
		},
		{
			name:    "nul_in_path",
			stream:  append(append([]byte{}, hdrFrame...), rawFrame(recEntry, EntryMeta{Path: "lib/a\x00b.so", Mode: ModeFile, Size: 0})...),
			wantErr: ErrProtocol,
		},
		{
			name:    "path_over_256",
			stream:  append(append([]byte{}, hdrFrame...), rawFrame(recEntry, EntryMeta{Path: "lib/" + strings.Repeat("a", MaxPathLen), Mode: ModeFile, Size: 0})...),
			wantErr: ErrLimit,
		},
		{
			name:    "model_depth_over_8",
			stream:  append(append([]byte{}, hdrFrame...), rawFrame(recEntry, EntryMeta{Path: "local/models/keyword/en-US/ALEXA/1/2/3/4/5/6/7/8/9/f", Mode: ModeFile, Size: 0})...),
			wantErr: ErrLimit,
		},
		{
			name:    "disallowed_path",
			stream:  append(append([]byte{}, hdrFrame...), rawFrame(recEntry, EntryMeta{Path: "etc/passwd", Mode: ModeFile, Size: 0})...),
			wantErr: ErrProtocol,
		},
		{
			name:    "forbidden_mode_exec",
			stream:  append(append([]byte{}, hdrFrame...), rawFrame(recEntry, EntryMeta{Path: "bin/linker", Mode: 0o755, Size: 0})...),
			wantErr: ErrProtocol,
		},
		{
			name:    "forbidden_mode_setuid",
			stream:  append(append([]byte{}, hdrFrame...), rawFrame(recEntry, EntryMeta{Path: "build.prop", Mode: 0o4644, Size: 0})...),
			wantErr: ErrProtocol,
		},
		{
			name:    "dir_nonzero_size",
			stream:  append(append([]byte{}, hdrFrame...), rawFrame(recEntry, EntryMeta{Path: "lib", Mode: ModeDir, Size: 4})...),
			wantErr: ErrProtocol,
		},
		{
			name:    "oversize_file",
			stream:  append(append([]byte{}, hdrFrame...), rawFrame(recEntry, EntryMeta{Path: "build.prop", Mode: ModeFile, Size: MaxTotalBytes + 1})...),
			wantErr: ErrLimit,
		},
		{
			name:    "entry_before_header",
			stream:  rawFrame(recEntry, EntryMeta{Path: "build.prop", Mode: ModeFile, Size: 0}),
			wantErr: ErrProtocol,
		},
		{
			name:    "duplicate_header",
			stream:  append(append([]byte{}, hdrFrame...), hdrFrame...),
			wantErr: ErrProtocol,
		},
		{
			name:    "ok_end_without_header",
			stream:  rawFrame(recEnd, End{ErrKind: ErrKindOK}),
			wantErr: ErrProtocol,
		},
		{
			name:    "truncated_missing_end",
			stream:  hdrFrame,
			wantErr: ErrProtocol,
		},
		{
			name: "truncated_body",
			stream: func() []byte {
				var b bytes.Buffer
				b.Write(hdrFrame)
				b.Write(rawFrame(recEntry, EntryMeta{Path: "build.prop", Mode: ModeFile, Size: 10}))
				b.WriteString("short")
				return b.Bytes()
			}(),
			wantErr: ErrProtocol,
		},
		{
			name: "trailing_bytes_after_end",
			stream: func() []byte {
				b := buildValidStream(t)
				return append(b, 'X')
			}(),
			wantErr: ErrProtocol,
		},
		{
			name: "too_many_libs",
			stream: func() []byte {
				var b bytes.Buffer
				b.Write(hdrFrame)
				for i := 0; i <= MaxLibs; i++ {
					b.Write(rawFrame(recEntry, EntryMeta{Path: fmt.Sprintf("lib/lib%d.so", i), Mode: ModeFile, Size: 0}))
				}
				return b.Bytes()
			}(),
			wantErr: ErrLimit,
		},
		{
			name: "too_many_model_files",
			stream: func() []byte {
				var b bytes.Buffer
				b.Write(hdrFrame)
				for i := 0; i <= MaxModelFiles; i++ {
					b.Write(rawFrame(recEntry, EntryMeta{Path: fmt.Sprintf("local/models/keyword/en-US/ALEXA/m%d", i), Mode: ModeFile, Size: 0}))
				}
				return b.Bytes()
			}(),
			wantErr: ErrLimit,
		},
		{
			name: "duplicate_path",
			stream: func() []byte {
				var b bytes.Buffer
				b.Write(hdrFrame)
				b.Write(rawFrame(recEntry, EntryMeta{Path: "build.prop", Mode: ModeFile, Size: 0}))
				b.Write(rawFrame(recEntry, EntryMeta{Path: "build.prop", Mode: ModeFile, Size: 0}))
				return b.Bytes()
			}(),
			wantErr: ErrProtocol,
		},
		{
			name:    "oversize_build_prop",
			stream:  append(append([]byte{}, hdrFrame...), rawFrame(recEntry, EntryMeta{Path: "build.prop", Mode: ModeFile, Size: MaxBuildPropBytes + 1})...),
			wantErr: ErrLimit,
		},
		{
			name: "implicit_parent_dirs_exceed_limit",
			stream: func() []byte {
				var b bytes.Buffer
				b.Write(hdrFrame)
				// Each file under a distinct 6-deep directory chain under ALEXA creates
				// 6 new directories without emitting any explicit directory entry.
				// 90 files * 6 dirs = 540 > MaxDirEntries (512).
				for i := 0; i < 90; i++ {
					p := fmt.Sprintf("local/models/keyword/en-US/ALEXA/d%d/a/b/c/d/e/m.bin", i)
					b.Write(rawFrame(recEntry, EntryMeta{Path: p, Mode: ModeFile, Size: 0}))
				}
				return b.Bytes()
			}(),
			wantErr: ErrLimit,
		},
		{
			name: "mismatched_end_counts",
			stream: func() []byte {
				var b bytes.Buffer
				b.Write(hdrFrame)
				b.Write(rawFrame(recEntry, EntryMeta{Path: "build.prop", Mode: ModeFile, Size: 3}))
				b.WriteString("abc")
				b.Write(rawFrame(recEnd, End{ErrKind: ErrKindOK, Files: 0, Bytes: 0}))
				return b.Bytes()
			}(),
			wantErr: ErrProtocol,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stageDir := filepath.Join(t.TempDir(), "stage")
			_, err := ReceiveAndStage(bytes.NewReader(tc.stream), stageDir, nil)
			if err == nil {
				t.Fatalf("expected error %v, got nil", tc.wantErr)
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("got error %v, want %v", err, tc.wantErr)
			}
			if _, statErr := os.Stat(stageDir); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("stageDir was not cleaned up on error: stat=%v", statErr)
			}
		})
	}
}

func FuzzReceiveAndStage(f *testing.F) {
	hdrFrame := rawFrame(recHeader, Header{Kind: "ext4", Device: "biscuit", Build: "1"})
	f.Add(buildValidStream(f))
	f.Add(append(append([]byte{}, hdrFrame...), rawFrame(recEntry, EntryMeta{Path: "../escape", Mode: ModeFile, Size: 1})...))
	f.Add(append(append([]byte{}, hdrFrame...), rawFrame(recEntry, EntryMeta{Path: "build.prop", Mode: ModeFile, Size: MaxTotalBytes + 1})...))
	f.Add(rawFrame(recEntry, EntryMeta{Path: "build.prop", Mode: ModeFile, Size: 0}))
	f.Add(rawFrame(recEnd, End{ErrKind: ErrKindFormat, ErrMsg: "bad image"}))
	f.Add(hdrFrame)

	f.Fuzz(func(t *testing.T, data []byte) {
		outer := t.TempDir()
		stageDir := filepath.Join(outer, "stage")

		res, err := ReceiveAndStage(bytes.NewReader(data), stageDir, nil)

		// Verify nothing escaped stageDir into outer.
		outerEntries, rErr := os.ReadDir(outer)
		if rErr != nil {
			t.Fatalf("ReadDir outer: %v", rErr)
		}
		for _, e := range outerEntries {
			if e.Name() != "stage" {
				t.Fatalf("unexpected entry %q outside staging directory", e.Name())
			}
		}

		if err != nil || res.End.ErrKind != ErrKindOK {
			if _, stErr := os.Stat(stageDir); !errors.Is(stErr, os.ErrNotExist) {
				t.Fatalf("stageDir should be removed on failure/error end, stat=%v", stErr)
			}
			return
		}

		// When staging succeeded, verify every file and cap invariant on disk.
		var diskBytes int64
		var diskFiles, diskLibs, diskModels, diskDirs int
		walkErr := filepath.WalkDir(stageDir, func(p string, d fs.DirEntry, wErr error) error {
			if wErr != nil {
				return wErr
			}
			if p == stageDir {
				return nil
			}
			info, lErr := os.Lstat(p)
			if lErr != nil {
				return lErr
			}
			if info.Mode()&os.ModeSymlink != 0 {
				t.Fatalf("symlink staged at %s", p)
			}
			rel, _ := filepath.Rel(stageDir, p)
			relSlash := filepath.ToSlash(rel)
			if info.IsDir() {
				if info.Mode().Perm() != ModeDir {
					t.Fatalf("dir %s perm %#o != %#o", relSlash, info.Mode().Perm(), ModeDir)
				}
				diskDirs++
				return nil
			}
			if info.Mode().Perm() != ModeFile {
				t.Fatalf("file %s perm %#o != %#o", relSlash, info.Mode().Perm(), ModeFile)
			}
			cat, _, vErr := ValidateEntryPath(relSlash, false)
			if vErr != nil {
				t.Fatalf("staged path %q failed ValidateEntryPath: %v", relSlash, vErr)
			}
			diskBytes += info.Size()
			diskFiles++
			if cat == CatLib {
				diskLibs++
			}
			if cat == CatModelFile {
				diskModels++
			}
			return nil
		})
		if walkErr != nil {
			t.Fatalf("walk staged dir: %v", walkErr)
		}
		if diskBytes > MaxTotalBytes || diskLibs > MaxLibs || diskModels > MaxModelFiles || diskDirs > MaxDirEntries {
			t.Fatalf("staged caps exceeded: bytes=%d libs=%d models=%d dirs=%d", diskBytes, diskLibs, diskModels, diskDirs)
		}
		if diskBytes != res.Bytes || diskFiles != res.Files || diskLibs != res.Libs || diskModels != res.ModelFiles || diskDirs != res.Dirs {
			t.Fatalf("disk counts mismatch StageResult: disk=(%d,%d,%d,%d,%d) res=%+v", diskFiles, diskLibs, diskModels, diskDirs, diskBytes, res)
		}
	})
}

func TestReceiveAndStageTimeouts(t *testing.T) {
	if StreamTrailingTimeout != 10*time.Second {
		t.Fatalf("StreamTrailingTimeout = %v, want 10s", StreamTrailingTimeout)
	}

	t.Run("idle_stall_before_end", func(t *testing.T) {
		rConn, wConn := net.Pipe()
		defer rConn.Close()
		defer wConn.Close()

		// Send Header then stall without sending End or closing.
		go func() {
			_, _ = wConn.Write(rawFrame(recHeader, Header{Kind: "ext4", Device: "biscuit", Build: "1"}))
		}()

		stageDir := filepath.Join(t.TempDir(), "stage")
		_, err := ReceiveAndStageWithTimeouts(rConn, stageDir, nil, 80*time.Millisecond, 80*time.Millisecond)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("idle stall: got %v, want context.DeadlineExceeded", err)
		}
	})

	t.Run("slow_drip_metadata_times_out", func(t *testing.T) {
		rConn, wConn := net.Pipe()
		defer rConn.Close()
		defer wConn.Close()

		hdr := rawFrame(recHeader, Header{Kind: "ext4", Device: "biscuit", Build: "1"})
		entry := rawFrame(recEntry, EntryMeta{Path: "build.prop", Mode: ModeFile, Size: 0})
		go func() {
			_, _ = wConn.Write(hdr)
			// Drip 1 byte every 25ms (< 90ms idleTimeout per byte, but > 90ms for
			// the complete frame). A per-Read deadline reset would let this run forever.
			for i := range entry {
				time.Sleep(25 * time.Millisecond)
				if _, err := wConn.Write(entry[i : i+1]); err != nil {
					return
				}
			}
		}()

		stageDir := filepath.Join(t.TempDir(), "stage")
		_, err := ReceiveAndStageWithTimeouts(rConn, stageDir, nil, 90*time.Millisecond, 90*time.Millisecond)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("slow-drip metadata: got %v, want context.DeadlineExceeded", err)
		}
	})

	t.Run("slow_drip_file_body_times_out", func(t *testing.T) {
		rConn, wConn := net.Pipe()
		defer rConn.Close()
		defer wConn.Close()

		hdr := rawFrame(recHeader, Header{Kind: "ext4", Device: "biscuit", Build: "1"})
		entry := rawFrame(recEntry, EntryMeta{Path: "build.prop", Mode: ModeFile, Size: 16})
		go func() {
			_, _ = wConn.Write(hdr)
			_, _ = wConn.Write(entry)
			for i := 0; i < 16; i++ {
				time.Sleep(25 * time.Millisecond)
				if _, err := wConn.Write([]byte{'A'}); err != nil {
					return
				}
			}
		}()

		stageDir := filepath.Join(t.TempDir(), "stage")
		_, err := ReceiveAndStageWithTimeouts(rConn, stageDir, nil, 90*time.Millisecond, 90*time.Millisecond)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("slow-drip file body: got %v, want context.DeadlineExceeded", err)
		}
	})

	t.Run("keepalive_keeps_stream_alive_across_idle_gap", func(t *testing.T) {
		rConn, wConn := net.Pipe()
		defer rConn.Close()

		writerErr := make(chan error, 1)
		go func() {
			defer wConn.Close()
			sw := NewStreamWriter(wConn)
			// Simulate slow OpenSystem (> 2x idleTimeout) before WriteHeader.
			for i := 0; i < 6; i++ {
				time.Sleep(35 * time.Millisecond)
				if err := sw.WriteKeepalive(); err != nil {
					writerErr <- err
					return
				}
			}
			if err := sw.WriteHeader(Header{Kind: "ext4", Device: "biscuit", Build: "561179520"}); err != nil {
				writerErr <- err
				return
			}
			// Simulate a gap between header and first entry.
			for i := 0; i < 4; i++ {
				time.Sleep(35 * time.Millisecond)
				if err := sw.WriteKeepalive(); err != nil {
					writerErr <- err
					return
				}
			}
			if err := sw.WriteFile("build.prop", ModeFile, 12, strings.NewReader("ro.a=biscuit")); err != nil {
				writerErr <- err
				return
			}
			if err := sw.WriteEnd(End{ErrKind: ErrKindOK, Files: 1, Bytes: 12}); err != nil {
				writerErr <- err
				return
			}
			// Keepalive after End is a no-op so it never emits trailing bytes.
			if err := sw.WriteKeepalive(); err != nil {
				writerErr <- err
				return
			}
			writerErr <- nil
		}()

		stageDir := filepath.Join(t.TempDir(), "stage")
		res, err := ReceiveAndStageWithTimeouts(rConn, stageDir, nil, 100*time.Millisecond, 200*time.Millisecond)
		if err != nil {
			t.Fatalf("keepalive stream failed: %v (writerErr=%v)", err, <-writerErr)
		}
		if wErr := <-writerErr; wErr != nil {
			t.Fatalf("writer error: %v", wErr)
		}
		if res.End.ErrKind != ErrKindOK || res.Files != 1 {
			t.Fatalf("unexpected stage result: %+v", res)
		}
	})

	t.Run("keepalive_nonzero_payload_and_limit_rejected", func(t *testing.T) {
		if MaxKeepalives != 96 {
			t.Fatalf("MaxKeepalives = %d, want 96", MaxKeepalives)
		}
		var badPayload bytes.Buffer
		var hdr [frameHeaderSize]byte
		hdr[0] = recKeepalive
		binary.BigEndian.PutUint32(hdr[1:5], 1)
		badPayload.Write(hdr[:])
		badPayload.WriteByte('x')
		if _, err := ReceiveAndStage(&badPayload, filepath.Join(t.TempDir(), "s1"), nil); !errors.Is(err, ErrProtocol) {
			t.Fatalf("nonzero keepalive payload: got %v, want ErrProtocol", err)
		}

		var tooMany bytes.Buffer
		hdr[0] = recKeepalive
		binary.BigEndian.PutUint32(hdr[1:5], 0)
		for i := 0; i <= MaxKeepalives; i++ {
			tooMany.Write(hdr[:])
		}
		if _, err := ReceiveAndStage(&tooMany, filepath.Join(t.TempDir(), "s2"), nil); !errors.Is(err, ErrLimit) {
			t.Fatalf("excessive keepalives: got %v, want ErrLimit", err)
		}
	})

	t.Run("stall_after_end_without_eof", func(t *testing.T) {
		rConn, wConn := net.Pipe()
		defer rConn.Close()
		defer wConn.Close()

		raw := buildValidStream(t)
		go func() {
			_, _ = wConn.Write(raw)
			// Keep wConn open without closing to simulate a hostile child
			// holding fd 4 open after writing End.
		}()

		stageDir := filepath.Join(t.TempDir(), "stage")
		start := time.Now()
		_, err := ReceiveAndStageWithTimeouts(rConn, stageDir, nil, 2*time.Second, 80*time.Millisecond)
		elapsed := time.Since(start)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("post-End stall: got %v, want context.DeadlineExceeded", err)
		}
		if elapsed > time.Second {
			t.Fatalf("post-End stall took %v, expected tight trailing timeout", elapsed)
		}
	})
}

func TestValidateEntryPathRejectsC1BidiAndInvalidUTF8(t *testing.T) {
	badPaths := []struct {
		name  string
		path  string
		isDir bool
	}{
		{"c1_control_csi_in_lib", "lib/libfoo\u009b.so", false},
		{"c1_control_nel_in_model", "local/models/keyword/en-US/ALEXA/a\u0085b", false},
		{"unicode_bidi_rlo_in_lib", "lib/lib\u202epryon.so", false},
		{"unicode_cf_lrm_in_locale", "local/models/keyword/en\u200e-US/ALEXA/m", false},
		{"invalid_utf8_in_lib", "lib/lib\xff.so", false},
		{"unicode_bidi_in_dir", "local/models/keyword/en\u202e-US", true},
	}
	for _, tc := range badPaths {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := ValidateEntryPath(tc.path, tc.isDir); !errors.Is(err, ErrProtocol) {
				t.Fatalf("ValidateEntryPath(%q, %v) = %v, want ErrProtocol", tc.path, tc.isDir, err)
			}
		})
	}

	for _, badLocale := range []string{"en\u009bUS", "en\u202eUS", "en\xffUS"} {
		if err := (Header{Kind: "ext4", Locales: []string{badLocale}}).Validate(); !errors.Is(err, ErrProtocol) {
			t.Fatalf("Header.Validate(%q) = %v, want ErrProtocol", badLocale, err)
		}
		if err := (End{ErrKind: ErrKindOK, Locales: []string{badLocale}}).Validate(); !errors.Is(err, ErrProtocol) {
			t.Fatalf("End.Validate(%q) = %v, want ErrProtocol", badLocale, err)
		}
	}
}
