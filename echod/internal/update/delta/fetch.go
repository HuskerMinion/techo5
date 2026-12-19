package delta

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ErrNoRanges is a server that will not send part of the pack: the build falls back to the tarball.
var ErrNoRanges = errors.New("delta: the server does not serve byte ranges of the pack")

// Fetcher downloads blobs of a pack with single HTTP range requests (GitHub serves one range per request
// and refuses several at once). Blobs close together are fetched in one request, gaps and all, when the
// gap is under MergeGap. The first request follows the release's redirect; later ones go straight to the
// address it led to, and back to the release's when that address is refused (403: GitHub's signed
// addresses last about an hour).
type Fetcher struct {
	Client *http.Client
	URL    string // the pack's address as the manifest gives it
	Size   int64  // the pack's size as the manifest gives it

	MergeGap int64         // default (0) 256 KiB; negative: every blob its own request
	Tries    int           // tries per range that fetch nothing new; default 3
	Stall    time.Duration // a request that receives nothing for this long is dropped; default 2 min
	Backoff  time.Duration // wait before a retry; default 5 s

	// Progress, when set, is called with the compressed bytes received so far.
	Progress func(int64)

	resolved string
	got      int64
}

// span is a run of blobs fetched in one request.
type span struct {
	from, to int64 // [from, to)
	blobs    []Step
}

func (f *Fetcher) spans(blobs []Step) []span {
	gap := f.MergeGap
	if gap == 0 {
		gap = 256 << 10
	}
	var out []span
	for _, b := range blobs {
		if n := len(out); n > 0 && gap >= 0 && b.Offset >= out[n-1].to && b.Offset-out[n-1].to <= gap {
			out[n-1].to = b.Offset + b.Length
			out[n-1].blobs = append(out[n-1].blobs, b)
			continue
		}
		out = append(out, span{b.Offset, b.Offset + b.Length, []Step{b}})
	}
	return out
}

// ErrMismatch is a blob or a file that is not what the index says: the pack is not the one the signed
// manifest names, and fetching it again would give the same.
var ErrMismatch = errors.New("delta: not what the index says")

// errLocal is a failure of the unit's own storage: no retry of the download fixes it.
type errLocal struct{ error }

func (e errLocal) Unwrap() error { return e.error }

// Local marks an error of the unit's own (a write that failed, no room), which stops a fetch at once.
func Local(err error) error {
	if err == nil {
		return nil
	}
	return errLocal{err}
}

// Fetch downloads the given blobs (in pack order, as Plan.Blobs gives them) and hands each to got with a
// reader of exactly its Length bytes. got must read it to the end or fail; its error stops the fetch. A
// request cut short is tried again from the first blob not yet handed over.
func (f *Fetcher) Fetch(ctx context.Context, blobs []Step, got func(Step, io.Reader) error) error {
	tries := f.Tries
	if tries <= 0 {
		tries = 3
	}
	backoff := f.Backoff
	if backoff == 0 {
		backoff = 5 * time.Second
	}
	for _, b := range blobs {
		if b.Offset < 0 || b.Length <= 0 || b.Offset+b.Length > f.Size {
			return fmt.Errorf("delta: blob of %q is outside the pack", b.Path)
		}
	}
	for _, sp := range f.spans(blobs) {
		failed := 0
		for len(sp.blobs) > 0 {
			done, err := f.one(ctx, sp, got)
			sp.blobs = sp.blobs[done:]
			if len(sp.blobs) > 0 {
				sp.from = sp.blobs[0].Offset
			}
			if err == nil {
				continue
			}
			var local errLocal
			if errors.As(err, &local) || errors.Is(err, ErrNoRanges) || errors.Is(err, ErrMismatch) || ctx.Err() != nil {
				return err
			}
			if done == 0 {
				failed++
			} else {
				failed = 1
			}
			if failed >= tries {
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(backoff):
			}
		}
	}
	return nil
}

// one is one request for sp: it returns how many of sp's blobs were handed over.
func (f *Fetcher) one(ctx context.Context, sp span, got func(Step, io.Reader) error) (int, error) {
	stall := f.Stall
	if stall <= 0 {
		stall = 2 * time.Minute
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	dog := time.AfterFunc(stall, func() { cancel(errors.New("delta: nothing arrived")) })
	defer dog.Stop()

	url := f.URL
	if f.resolved != "" {
		url = f.resolved
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", sp.from, sp.to-1))
	resp, err := f.Client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("delta: fetching the pack: %w", err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusPartialContent:
	case http.StatusOK:
		return 0, ErrNoRanges
	case http.StatusForbidden:
		if f.resolved != "" {
			f.resolved = "" // the signed address ran out: the release's address again
			return 0, fmt.Errorf("delta: fetching the pack: %s; asking the release's address again", resp.Status)
		}
		return 0, fmt.Errorf("delta: fetching the pack: %s", resp.Status)
	default:
		return 0, fmt.Errorf("delta: fetching the pack: %s", resp.Status)
	}
	from, to, total, ok := contentRange(resp.Header.Get("Content-Range"))
	if !ok || from != sp.from || to != sp.to-1 || (total >= 0 && total != f.Size) {
		return 0, fmt.Errorf("delta: asked for bytes %d-%d of the pack, sent %q: %w", sp.from, sp.to-1, resp.Header.Get("Content-Range"), ErrNoRanges)
	}
	if resp.Request != nil && resp.Request.URL != nil {
		f.resolved = resp.Request.URL.String()
	}
	body := &moving{r: io.LimitReader(resp.Body, sp.to-sp.from), moved: func(n int) {
		dog.Reset(stall)
		f.got += int64(n)
		if f.Progress != nil {
			f.Progress(f.got)
		}
	}}
	at := sp.from
	for i, b := range sp.blobs {
		if skip := b.Offset - at; skip > 0 {
			if _, err := io.CopyN(io.Discard, body, skip); err != nil {
				return i, cut(ctx, err)
			}
		}
		r := &counted{r: io.LimitReader(body, b.Length)}
		if err := got(b, r); err != nil {
			var local errLocal
			switch {
			case errors.As(err, &local):
				return i, err
			case r.err != nil:
				return i, cut(ctx, r.err) // the network failed under the handler
			case r.n < b.Length:
				return i, cut(ctx, io.ErrUnexpectedEOF)
			}
			return i, err
		}
		if r.n != b.Length {
			return i, cut(ctx, io.ErrUnexpectedEOF)
		}
		at = b.Offset + b.Length
	}
	return len(sp.blobs), nil
}

func cut(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
		return cause
	}
	if errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF
	}
	return fmt.Errorf("delta: reading the pack: %w", err)
}

// moving tells its caller every time bytes arrive.
type moving struct {
	r     io.Reader
	moved func(int)
}

func (m *moving) Read(p []byte) (int, error) {
	n, err := m.r.Read(p)
	if n > 0 {
		m.moved(n)
	}
	return n, err
}

// counted remembers how much was read and a read error, so a network failure can be told from the
// handler's own.
type counted struct {
	r   io.Reader
	n   int64
	err error
}

func (c *counted) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	if err != nil && err != io.EOF {
		c.err = err
	}
	return n, err
}

// contentRange reads "bytes 100-199/200".
func contentRange(h string) (from, to, total int64, ok bool) {
	total = -1
	rest, found := strings.CutPrefix(h, "bytes ")
	if !found {
		return 0, 0, total, false
	}
	span, size, found := strings.Cut(rest, "/")
	if !found {
		return 0, 0, total, false
	}
	if size != "*" {
		t, err := strconv.ParseInt(size, 10, 64)
		if err != nil {
			return 0, 0, total, false
		}
		total = t
	}
	a, b, found := strings.Cut(span, "-")
	if !found {
		return 0, 0, total, false
	}
	from, err1 := strconv.ParseInt(a, 10, 64)
	to, err2 := strconv.ParseInt(b, 10, 64)
	return from, to, total, err1 == nil && err2 == nil
}
