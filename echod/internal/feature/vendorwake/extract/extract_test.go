package extract

import (
	"bytes"
	"errors"
	"io"
	"math"
	"sync"
	"sync/atomic"
	"testing"
)

func TestCountingReaderAtOverflowAndNil(t *testing.T) {
	var nilCR *CountingReaderAt
	if _, err := nilCR.ReadAt(make([]byte, 4), 0); !errors.Is(err, ErrFormat) {
		t.Fatalf("nil receiver err = %v, want ErrFormat", err)
	}
	emptyCR := &CountingReaderAt{Max: 16}
	if _, err := emptyCR.ReadAt(make([]byte, 4), 0); !errors.Is(err, ErrFormat) {
		t.Fatalf("nil reader err = %v, want ErrFormat", err)
	}

	src := bytes.NewReader([]byte("0123456789abcdef"))

	for _, tc := range []struct {
		name string
		max  int64
		read int64
	}{
		{name: "negative-max", max: -1, read: 0},
		{name: "negative-read", max: 16, read: -1},
		{name: "read-exceeds-max", max: 8, read: 9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cr := &CountingReaderAt{R: src, Max: tc.max, Read: tc.read}
			if _, err := cr.ReadAt(make([]byte, 4), 0); !errors.Is(err, ErrLimit) {
				t.Fatalf("ReadAt err = %v, want ErrLimit", err)
			}
		})
	}

	// Overflow guard: Max = MaxInt64, Read = MaxInt64 - 4, reading 8 bytes must not wrap.
	crOverflow := &CountingReaderAt{
		R:    src,
		Max:  math.MaxInt64,
		Read: math.MaxInt64 - 4,
	}
	if _, err := crOverflow.ReadAt(make([]byte, 8), 0); !errors.Is(err, ErrLimit) {
		t.Fatalf("overflow ReadAt(8) err = %v, want ErrLimit", err)
	}
	if crOverflow.Read != math.MaxInt64-4 {
		t.Fatalf("overflow Read = %d, want %d", crOverflow.Read, int64(math.MaxInt64-4))
	}
	buf4 := make([]byte, 4)
	if n, err := crOverflow.ReadAt(buf4, 0); err != nil || n != 4 || string(buf4) != "0123" {
		t.Fatalf("ReadAt(4) = (%d, %q, %v), want (4, %q, nil)", n, string(buf4), err, "0123")
	}
	if crOverflow.Read != math.MaxInt64 {
		t.Fatalf("Read after exact fill = %d, want MaxInt64", crOverflow.Read)
	}
	if _, err := crOverflow.ReadAt(make([]byte, 1), 0); !errors.Is(err, ErrLimit) {
		t.Fatalf("ReadAt(1) at MaxInt64 err = %v, want ErrLimit", err)
	}
	if n, err := crOverflow.ReadAt(nil, 0); err != nil || n != 0 {
		t.Fatalf("zero-length ReadAt at limit = (%d, %v), want (0, nil)", n, err)
	}

	// Short read refunds unconsumed reservation.
	shortSrc := bytes.NewReader([]byte("abcd"))
	crShort := &CountingReaderAt{R: shortSrc, Max: 10}
	buf8 := make([]byte, 8)
	n, err := crShort.ReadAt(buf8, 0)
	if n != 4 || !errors.Is(err, io.EOF) {
		t.Fatalf("short ReadAt = (%d, %v), want (4, io.EOF)", n, err)
	}
	if crShort.Read != 4 {
		t.Fatalf("Read after short read = %d, want 4", crShort.Read)
	}
	n, err = crShort.ReadAt(buf4, 0)
	if n != 4 || err != nil {
		t.Fatalf("second ReadAt = (%d, %v), want (4, nil)", n, err)
	}
	if crShort.Read != 8 {
		t.Fatalf("Read after second read = %d, want 8", crShort.Read)
	}
	if _, err := crShort.ReadAt(buf4, 0); !errors.Is(err, ErrLimit) {
		t.Fatalf("third ReadAt err = %v, want ErrLimit", err)
	}
}

func TestCountingReaderAtConcurrentRace(t *testing.T) {
	data := bytes.Repeat([]byte("A"), 64)
	cr := &CountingReaderAt{
		R:   bytes.NewReader(data),
		Max: 1024,
	}

	const (
		workers = 8
		iters   = 200
		chunk   = 16
	)
	var totalRead atomic.Int64
	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			buf := make([]byte, chunk)
			for i := 0; i < iters; i++ {
				n, err := cr.ReadAt(buf, 0)
				if err == nil {
					totalRead.Add(int64(n))
					continue
				}
				if !errors.Is(err, ErrLimit) {
					t.Errorf("unexpected ReadAt error: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()

	if cr.Read > cr.Max {
		t.Fatalf("Read %d exceeds Max %d", cr.Read, cr.Max)
	}
	if cr.Read != totalRead.Load() {
		t.Fatalf("Read %d != accounted reads %d", cr.Read, totalRead.Load())
	}
	if cr.Read != 1024 {
		t.Fatalf("Read = %d, want 1024", cr.Read)
	}
}

func TestNormalizeExtractLimits(t *testing.T) {
	got, err := normalizeExtractLimits(Limits{})
	if err != nil {
		t.Fatalf("normalizeExtractLimits(zero): %v", err)
	}
	if got != DefaultLimits() {
		t.Fatalf("normalizeExtractLimits(zero) = %+v, want %+v", got, DefaultLimits())
	}

	negCases := []struct {
		name string
		mod  func(*Limits)
	}{
		{"MaxFileSize", func(l *Limits) { l.MaxFileSize = -1 }},
		{"MaxDirEntries", func(l *Limits) { l.MaxDirEntries = -1 }},
		{"MaxDepth", func(l *Limits) { l.MaxDepth = -1 }},
		{"MaxSymlinks", func(l *Limits) { l.MaxSymlinks = -1 }},
		{"MaxMetadata", func(l *Limits) { l.MaxMetadata = -1 }},
		{"MaxReadBytes", func(l *Limits) { l.MaxReadBytes = -1 }},
	}
	for _, tc := range negCases {
		t.Run("negative-"+tc.name, func(t *testing.T) {
			lim := DefaultLimits()
			tc.mod(&lim)
			if _, err := normalizeExtractLimits(lim); !errors.Is(err, ErrLimit) {
				t.Fatalf("normalizeExtractLimits(%s=-1) err = %v, want ErrLimit", tc.name, err)
			}
		})
	}

	// Non-zero Limits preserves explicit zeros.
	lim := DefaultLimits()
	lim.MaxSymlinks = 0
	lim.MaxDirEntries = 0
	lim.MaxFileSize = 0
	got, err = normalizeExtractLimits(lim)
	if err != nil {
		t.Fatalf("normalizeExtractLimits(explicit zeros): %v", err)
	}
	if got.MaxSymlinks != 0 || got.MaxDirEntries != 0 || got.MaxFileSize != 0 {
		t.Fatalf("explicit zeros were overwritten: %+v", got)
	}
	if got.MaxMetadata != DefaultLimits().MaxMetadata || got.MaxReadBytes != DefaultLimits().MaxReadBytes {
		t.Fatalf("non-zero fields changed unexpectedly: %+v", got)
	}
}
