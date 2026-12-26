package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ubiVolume is the system_b UBI volume as the writer needs it (INSTALLER-618 10.3 step 3). The real one is
// ubi_linux.go; tests use a fake. Every call that touches the volume takes its own exclusive access and lets
// go of it again, so the writer never holds a descriptor between two LEBs (a second user would make the next
// UBI_IOCEBCH fail EBUSY, cdev.c:453-466).
type ubiVolume interface {
	// Geometry is the data bytes per LEB and the number of LEBs, and an error for a volume that is not a
	// dynamic one.
	Geometry() (lebSize, lebCount int, err error)
	// Quiesce unmounts every mount of the volume's ubiblock device and removes the ubiblock, in that order. A
	// device that is still open stays as it was and ErrImageBusy comes back.
	Quiesce() error
	// Idle says why a write must not start now: a ubiblock exists, or another opener has the volume. Nil
	// when none does. Our own code takes no other opener under the update lock.
	Idle() error
	// ChangeLEB replaces one LEB atomically (UBI_IOCEBCH, then the bytes). A busy volume is ErrImageBusy.
	ChangeLEB(lnum int, data []byte) error
	// ReadLEB reads n bytes of LEB lnum, n at most the LEB size.
	ReadLEB(lnum, n int) ([]byte, error)
	// Restore recreates the ubiblock device that Quiesce removed.
	Restore() error
}

var (
	// busyRetries is how many times a LEB that answered EBUSY is tried again, busyWait apart, before the
	// writer stops. The checkpoint is kept.
	busyRetries = 3
	busyWait    = 2 * time.Second

	// lebRewrites is how many times one LEB is written again after its read-back differed.
	lebRewrites = 2
)

// bProgress is the checkpoint of the write of one image to slot b: the image it is for and how many whole
// LEBs are durably written and read back (INSTALLER-618 10.3 step 3, b.progress).
type bProgress struct {
	Digest string
	Size   int64
	LEBs   int
}

func readBProgress(path string, b Binary) int {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	var p bProgress
	for _, line := range strings.Split(string(raw), "\n") {
		k, v, _ := strings.Cut(line, "=")
		switch k {
		case "digest":
			p.Digest = v
		case "size":
			p.Size, _ = strconv.ParseInt(v, 10, 64)
		case "lebs":
			p.LEBs, _ = strconv.Atoi(v)
		}
	}
	// A checkpoint for another digest or size is ignored: the write starts at LEB 0 (10.3 step 4).
	if p.Digest != b.SHA256 || p.Size != b.Size || p.LEBs < 0 {
		return 0
	}
	return p.LEBs
}

// writeDurable writes data to path aside, renames it over path and syncs the file and its directory.
func writeDurable(path string, data []byte) error {
	tmp := path + ".new"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	return syncDirErr(filepath.Dir(path))
}

func syncDirErr(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func writeBProgress(path string, b Binary, lebs int) error {
	return writeDurable(path, []byte(fmt.Sprintf("slot=b\ndigest=%s\nsize=%d\nlebs=%d\n", b.SHA256, b.Size, lebs)))
}

// rangeBody asks for the image from byte from on and returns the body. A server that sends something else
// than the range asked for is errBadResume, and one that sends the whole file when a range was asked for is
// accepted only when from is 0. The watchdog drops a connection that has gone quiet for stallTimeout.
func rangeBody(ctx context.Context, b Binary, from int64) (io.ReadCloser, error) {
	src := sourceOf(ctx, b.URL) // a failure from here on is the update source's, when b is a file of one
	ctx, cancel := context.WithCancelCause(ctx)
	dog := time.AfterFunc(stallTimeout, func() { cancel(errStalled) })
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.URL, nil)
	if err != nil {
		dog.Stop()
		cancel(nil)
		return nil, unwrittenError{final(err)}
	}
	if from > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", from))
	}
	resp, err := clientAt(ctx, b.URL).Do(req)
	if err != nil {
		dog.Stop()
		err = fromSource(src, stalled(ctx, fmt.Errorf("update: fetching %s: %w", b.URL, err)))
		cancel(nil)
		return nil, err
	}
	fail := func(err error) (io.ReadCloser, error) {
		resp.Body.Close()
		dog.Stop()
		cancel(nil)
		return nil, fromSource(src, err)
	}
	switch code := resp.StatusCode; {
	case code == http.StatusPartialContent && from > 0:
		got, total, ok := contentRange(resp.Header.Get("Content-Range"))
		if total >= 0 && total != b.Size {
			return fail(unwrittenError{final(fmt.Errorf("update: %s is %d bytes, offered as %d", b.URL, total, b.Size))})
		}
		if !ok || got != from {
			return fail(fmt.Errorf("update: asked for %s from byte %d, sent %q: %w", b.URL, from, resp.Header.Get("Content-Range"), errBadResume))
		}
	case code == http.StatusOK && from == 0:
	case code == http.StatusOK:
		return fail(fmt.Errorf("update: asked for %s from byte %d, sent it all: %w", b.URL, from, errBadResume))
	case code == http.StatusRequestedRangeNotSatisfiable:
		return fail(fmt.Errorf("update: fetching %s from byte %d: %s: %w", b.URL, from, resp.Status, errBadResume))
	case code == http.StatusRequestTimeout || code == http.StatusTooManyRequests || code >= 500:
		return fail(fmt.Errorf("update: fetching %s: %s", b.URL, resp.Status))
	default:
		return fail(unwrittenError{final(fmt.Errorf("update: fetching %s: %s", b.URL, resp.Status))})
	}
	return &watched{ReadCloser: resp.Body, dog: dog, cancel: cancel, ctx: ctx, src: src}, nil
}

// watched feeds the stall watchdog as bytes arrive and releases the request when closed.
type watched struct {
	io.ReadCloser
	dog    *time.Timer
	cancel context.CancelCauseFunc
	ctx    context.Context
	src    string // the update source it comes from, or empty
}

func (w *watched) Read(p []byte) (int, error) {
	n, err := w.ReadCloser.Read(p)
	if n > 0 {
		w.dog.Reset(stallTimeout)
	}
	if err != nil && err != io.EOF {
		err = fromSource(w.src, stalled(w.ctx, err))
	}
	return n, err
}

func (w *watched) Close() error {
	w.dog.Stop()
	err := w.ReadCloser.Close()
	w.cancel(nil)
	return err
}

// writeImageB streams the image into the system_b volume, LEB by LEB, hashing as it goes, and leaves the
// volume with exactly b.Size bytes of the verified image (INSTALLER-618 10.3 step 3, 4). checkpoint is the
// b.progress file. The image is NOT written anywhere else first: there is no spool.
//
// It resumes from the checkpoint: the LEBs it names are read back through the volume to start the hash, and
// the download carries on from the next byte. The tail LEBs past the image are never touched, so after a
// shorter image they hold stale bytes that no hash and no mount reads.
func writeImageB(ctx context.Context, vol ubiVolume, b Binary, checkpoint string, progress func(float32), restarted func(), begin func() error) error {
	// The same bound as a tarball's download: a link that trickles does not hold the update forever.
	ctx, cancel := context.WithTimeout(ctx, downloadCap)
	defer cancel()
	lebSize, lebCount, err := vol.Geometry()
	if err != nil {
		return err
	}
	total := lebsFor(b.Size, lebSize)
	if total > lebCount {
		return fmt.Errorf("update: the image takes %d LEBs of %d bytes and the system_b volume has %d", total, lebSize, lebCount)
	}
	span := func(i int) int { return int(min(int64(lebSize), b.Size-int64(i)*int64(lebSize))) }

	// ubiblock goes first (unmount, then remove), before the volume is opened for writing at all.
	if err := vol.Quiesce(); err != nil {
		return err
	}

	done := readBProgress(checkpoint, b)
	if done > total {
		done = 0
	}
	sum := sha256.New()
	reseed := func() {
		sum.Reset()
		for i := 0; i < done; i++ {
			got, err := vol.ReadLEB(i, span(i))
			if err != nil || len(got) != span(i) {
				// What the checkpoint names cannot be read back: nothing of it is trusted.
				slog.Warn("update: the b checkpoint cannot be read back; starting at LEB 0", "leb", i, "err", err)
				sum.Reset()
				done = 0
				restarted()
				return
			}
			sum.Write(got)
		}
	}
	reseed()
	report := func() {
		if progress != nil {
			progress(float32(done) / float32(total))
		}
	}
	report()

	wait, failed, refused := firstBackoff, 0, 0
	for done < total {
		if err := ctx.Err(); err != nil {
			return err
		}
		before := done
		err := streamLEBs(ctx, vol, b, checkpoint, lebSize, total, span, &done, sum, report, begin)
		if err == nil {
			break
		}
		var f finalError
		if errors.Is(err, ErrImageBusy) || errors.As(err, &f) || ctx.Err() != nil {
			return err
		}
		if errors.Is(err, errBadResume) {
			// A server that will not resume from the middle: from the beginning, which the checkpoint allows, but
			// only badResumes times. One that also cuts every connection would have the flash written without end.
			if refused++; refused > badResumes {
				return err
			}
			slog.Warn("update: the server will not resume; starting the b write over", "err", err)
			done = 0
			sum.Reset()
			restarted()
			if werr := writeBProgress(checkpoint, b, 0); werr != nil {
				return werr
			}
		}
		if done > before {
			failed, wait = 0, firstBackoff
			if before > 0 {
				refused = 0 // it resumed
			}
		}
		if failed++; failed >= tries {
			return err
		}
		slog.Warn("update: the b download was interrupted; carrying on from the last LEB", "leb", done, "of", total, "in", wait, "err", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		wait = min(wait*3, mostBackoff)
		reseed()
	}

	if got := hex.EncodeToString(sum.Sum(nil)); got != b.SHA256 {
		// The bytes that arrived are not the release's. Nothing of this checkpoint may be reused.
		writeBProgress(checkpoint, b, 0)
		return final(fmt.Errorf("update: the image written to system_b hashes to %s, offered as %s", got, b.SHA256))
	}
	// A read-back of exactly image_size bytes through the volume, never the stale tail.
	if err := verifyVolume(vol, b, lebSize, total, span); err != nil {
		writeBProgress(checkpoint, b, 0)
		return err
	}
	if err := vol.Restore(); err != nil {
		// The volume holds the verified image, so the write is not redone. Without the block device slotctl's
		// meta-write refuses (target_proof needs the mount proof) until the device exists again; init creates
		// it at boot.
		slog.Warn("update: the ubiblock device could not be recreated", "err", err)
	}
	return nil
}

// streamLEBs carries the write on from LEB *done to the end of the image, or until something goes wrong.
func streamLEBs(ctx context.Context, vol ubiVolume, b Binary, checkpoint string, lebSize, total int, span func(int) int,
	done *int, sum interface{ Write([]byte) (int, error) }, report func(), begin func() error) error {
	body, err := rangeBody(ctx, b, int64(*done)*int64(lebSize))
	if err != nil {
		return err
	}
	defer body.Close()
	if *done == 0 && begin != nil {
		if err := begin(); err != nil {
			return final(err)
		}
	}
	buf := make([]byte, lebSize)
	for i := *done; i < total; i++ {
		n := span(i)
		if _, err := io.ReadFull(body, buf[:n]); err != nil {
			return fmt.Errorf("update: the connection closed inside LEB %d: %w", i, err)
		}
		if i == 0 {
			if err := checkSquashSuper(buf[:n], b.Size); err != nil {
				return final(badImage{err})
			}
		}
		// The padded LEB: the image bytes, then 0xFF to the end of the LEB.
		for j := n; j < lebSize; j++ {
			buf[j] = 0xff
		}
		if err := putLEB(ctx, vol, i, buf, buf[:n]); err != nil {
			return err
		}
		sum.Write(buf[:n])
		*done = i + 1
		if err := writeBProgress(checkpoint, b, *done); err != nil {
			return final(fmt.Errorf("update: writing %s: %w", checkpoint, err))
		}
		report()
	}
	return nil
}

// putLEB writes one LEB and reads it back. Nothing is written unless the volume is idle just before; EBUSY is
// tried again a bounded number of times and then stops the write. A write whose reply was lost is told from
// one that failed by reading the LEB: if it holds the bytes, it is done.
func putLEB(ctx context.Context, vol ubiVolume, lnum int, padded, want []byte) error {
	for busy := 0; ; busy++ {
		if err := vol.Idle(); err != nil {
			if busy >= busyRetries {
				return fmt.Errorf("%w: %v", ErrImageBusy, err)
			}
			if err := sleepCtx(ctx, busyWait); err != nil {
				return err
			}
			continue
		}
		err := vol.ChangeLEB(lnum, padded)
		if err == nil {
			break
		}
		if errors.Is(err, ErrImageBusy) {
			if busy >= busyRetries {
				return err
			}
			if err := sleepCtx(ctx, busyWait); err != nil {
				return err
			}
			continue
		}
		// A lost reply: the LEB may hold the bytes already.
		if got, rerr := vol.ReadLEB(lnum, len(want)); rerr == nil && bytes.Equal(got, want) {
			return nil
		}
		return fmt.Errorf("update: writing LEB %d of system_b: %w", lnum, err)
	}
	for rewrite := 0; ; rewrite++ {
		got, err := vol.ReadLEB(lnum, len(want))
		if err == nil && bytes.Equal(got, want) {
			return nil
		}
		if rewrite >= lebRewrites {
			if err == nil {
				err = errors.New("the bytes read back differ")
			}
			return final(fmt.Errorf("update: LEB %d of system_b does not read back: %w", lnum, err))
		}
		if err := vol.Idle(); err != nil {
			return fmt.Errorf("%w: %v", ErrImageBusy, err)
		}
		if err := vol.ChangeLEB(lnum, padded); err != nil {
			return err
		}
	}
}

// verifyVolume reads exactly b.Size bytes back through the volume and compares their hash with the release's.
func verifyVolume(vol ubiVolume, b Binary, lebSize, total int, span func(int) int) error {
	sum := sha256.New()
	for i := 0; i < total; i++ {
		got, err := vol.ReadLEB(i, span(i))
		if err != nil || len(got) != span(i) {
			return final(fmt.Errorf("update: reading LEB %d of system_b back: %v", i, err))
		}
		sum.Write(got)
	}
	if got := hex.EncodeToString(sum.Sum(nil)); got != b.SHA256 {
		return final(fmt.Errorf("update: system_b reads back as %s, offered as %s", got, b.SHA256))
	}
	return nil
}

// sleepCtx waits d, or returns the context's error as soon as it is done.
func sleepCtx(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
