package extract

import (
	"fmt"
	"io"
	"math"
	"sync/atomic"
)

// otaNormalizeLimits validates lim for OTA readers. A zero-value Limits struct expands to
// DefaultLimits; any negative field fails closed with ErrLimit, and explicit zero fields on a
// non-zero Limits struct are preserved.
func otaNormalizeLimits(lim Limits) (Limits, error) {
	if lim == (Limits{}) {
		return DefaultLimits(), nil
	}
	if lim.MaxFileSize < 0 || lim.MaxDirEntries < 0 || lim.MaxDepth < 0 ||
		lim.MaxSymlinks < 0 || lim.MaxMetadata < 0 || lim.MaxReadBytes < 0 {
		return Limits{}, fmt.Errorf("%w: negative limit", ErrLimit)
	}
	return lim, nil
}

// otaAddInt64 adds two non-negative int64 values, returning false on negative input or overflow.
func otaAddInt64(a, b int64) (int64, bool) {
	if a < 0 || b < 0 || a > math.MaxInt64-b {
		return 0, false
	}
	return a + b, true
}

// otaMulInt64 multiplies two non-negative int64 values, returning false on negative input or overflow.
func otaMulInt64(a, b int64) (int64, bool) {
	if a < 0 || b < 0 {
		return 0, false
	}
	if a == 0 || b == 0 {
		return 0, true
	}
	if a > math.MaxInt64/b {
		return 0, false
	}
	return a * b, true
}

// otaLimitReader bounds total bytes read from r against max using a caller-owned counter.
// Once max bytes have been consumed, any additional byte from r fails with ErrLimit while EOF
// succeeds cleanly.
type otaLimitReader struct {
	r    io.Reader
	used *int64
	max  int64
	what string
}

func (l *otaLimitReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	rem := l.max - *l.used
	if rem <= 0 {
		var one [1]byte
		n, err := l.r.Read(one[:])
		if n > 0 {
			return 0, fmt.Errorf("%w: %s exceeds limit %d", ErrLimit, l.what, l.max)
		}
		return 0, err
	}
	if int64(len(p)) > rem {
		p = p[:int(rem)]
	}
	n, err := l.r.Read(p)
	*l.used += int64(n)
	return n, err
}

// otaAtomicLimitReader bounds total bytes read across streams sharing an atomic counter.
type otaAtomicLimitReader struct {
	r       io.Reader
	used    *atomic.Int64
	max     int64
	what    string
	tripped atomic.Bool
}

func (l *otaAtomicLimitReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		cur := l.used.Load()
		rem := l.max - cur
		if rem <= 0 {
			var one [1]byte
			n, err := l.r.Read(one[:])
			if n > 0 {
				l.tripped.Store(true)
				return 0, fmt.Errorf("%w: %s exceeds limit %d", ErrLimit, l.what, l.max)
			}
			return 0, err
		}
		want := int64(len(p))
		if want > rem {
			want = rem
		}
		if !l.used.CompareAndSwap(cur, cur+want) {
			continue
		}
		n, err := l.r.Read(p[:int(want)])
		if short := want - int64(n); short > 0 {
			l.used.Add(-short)
		}
		return n, err
	}
}
