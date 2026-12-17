package extractproto

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type readDeadliner interface {
	SetReadDeadline(time.Time) error
}

// deadlineReader wraps an io.Reader whose read deadline is managed per record
// or fixed-size progress chunk rather than reset on every single byte read, so
// a hostile peer cannot bypass StreamIdleTimeout by dripping one byte at a time.
type deadlineReader struct {
	r  io.Reader
	dl readDeadliner
}

func (d *deadlineReader) setDeadline(t time.Time) {
	if d != nil && d.dl != nil {
		_ = d.dl.SetReadDeadline(t)
	}
}

func (d *deadlineReader) Read(p []byte) (int, error) {
	n, err := d.r.Read(p)
	if err != nil && isTimeoutErr(err) {
		return n, fmt.Errorf("%w: %v", context.DeadlineExceeded, err)
	}
	return n, err
}

func isTimeoutErr(err error) bool {
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}
	var netErr interface{ Timeout() bool }
	return errors.As(err, &netErr) && netErr.Timeout()
}

const streamCopyBufSize = 32 * 1024

// StreamWriter writes the child -> parent output stream onto w (fd 4).
// It satisfies extract.StageSink via Mkdir and WriteFile, and is safe to call
// WriteKeepalive concurrently while OpenSystem or StageStream runs.
type StreamWriter struct {
	mu         sync.Mutex
	w          io.Writer
	wroteHdr   bool
	wroteEnd   bool
	totalBytes int64
	copyBuf    []byte
}

// NewStreamWriter creates an output stream writer over w.
func NewStreamWriter(w io.Writer) *StreamWriter {
	return &StreamWriter{
		w:       w,
		copyBuf: make([]byte, streamCopyBufSize),
	}
}

// WriteKeepalive emits a zero-length keepalive record to refresh the parent's
// idle deadline during long OpenSystem probes or slow gaps between entries.
// It is a no-op once WriteEnd has been called.
func (s *StreamWriter) WriteKeepalive() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.wroteEnd {
		return nil
	}
	return writeFrame(s.w, recKeepalive, nil)
}

// WriteHeader emits the leading Header record.
func (s *StreamWriter) WriteHeader(h Header) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.wroteHdr || s.wroteEnd {
		return fmt.Errorf("%w: header already written or stream ended", ErrProtocol)
	}
	if err := h.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(h)
	if err != nil {
		return err
	}
	if len(raw) > MaxHeaderMetaBytes {
		return fmt.Errorf("%w: header metadata size %d exceeds %d", ErrLimit, len(raw), MaxHeaderMetaBytes)
	}
	if err := writeFrame(s.w, recHeader, raw); err != nil {
		return err
	}
	s.wroteHdr = true
	return nil
}

// Mkdir emits a directory entry record (mode 0755, size 0).
func (s *StreamWriter) Mkdir(rel string, mode fs.FileMode) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.wroteHdr || s.wroteEnd {
		return fmt.Errorf("%w: cannot write directory outside entry phase", ErrProtocol)
	}
	if mode != ModeDir {
		return fmt.Errorf("%w: directory mode %#o must be %#o", ErrProtocol, mode, ModeDir)
	}
	if _, _, err := ValidateEntryPath(rel, true); err != nil {
		return err
	}
	return s.writeEntryMeta(EntryMeta{
		Path: rel,
		Mode: ModeDir,
		Size: 0,
	})
}

// WriteFile emits a regular file entry record (mode 0644) followed by exact
// size bytes copied from r.
func (s *StreamWriter) WriteFile(rel string, mode fs.FileMode, size int64, r io.Reader) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.wroteHdr || s.wroteEnd {
		return fmt.Errorf("%w: cannot write file outside entry phase", ErrProtocol)
	}
	if mode != ModeFile {
		return fmt.Errorf("%w: file mode %#o must be %#o", ErrProtocol, mode, ModeFile)
	}
	if size < 0 || size > MaxTotalBytes-s.totalBytes {
		return fmt.Errorf("%w: file %q size %d exceeds remaining budget", ErrLimit, rel, size)
	}
	if _, _, err := ValidateEntryPath(rel, false); err != nil {
		return err
	}
	if err := s.writeEntryMeta(EntryMeta{
		Path: rel,
		Mode: ModeFile,
		Size: size,
	}); err != nil {
		return err
	}
	if size > 0 {
		n, err := io.CopyBuffer(s.w, io.LimitReader(r, size), s.copyBuf)
		if err != nil {
			return err
		}
		if n != size {
			return fmt.Errorf("%w: file %q short body (wrote %d, declared %d)", ErrProtocol, rel, n, size)
		}
	}
	s.totalBytes += size
	return nil
}

func (s *StreamWriter) writeEntryMeta(meta EntryMeta) error {
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	if len(raw) > MaxEntryMetaBytes {
		return fmt.Errorf("%w: entry metadata size %d exceeds %d", ErrLimit, len(raw), MaxEntryMetaBytes)
	}
	return writeFrame(s.w, recEntry, raw)
}

// WriteEnd emits the mandatory terminating End record.
func (s *StreamWriter) WriteEnd(e End) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.wroteEnd {
		return fmt.Errorf("%w: end record already written", ErrProtocol)
	}
	if !s.wroteHdr && e.ErrKind == ErrKindOK {
		return fmt.Errorf("%w: cannot emit OK end record without header", ErrProtocol)
	}
	if len(e.ErrMsg) > MaxErrMsgBytes {
		e.ErrMsg = e.ErrMsg[:MaxErrMsgBytes]
	}
	if err := e.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if len(raw) > MaxEndMetaBytes {
		return fmt.Errorf("%w: end metadata size %d exceeds %d", ErrLimit, len(raw), MaxEndMetaBytes)
	}
	if err := writeFrame(s.w, recEnd, raw); err != nil {
		return err
	}
	s.wroteEnd = true
	return nil
}

// StageResult summarizes what the parent validated and staged from the child's
// output stream.
type StageResult struct {
	HasHeader  bool
	Header     Header
	End        End
	Files      int
	Libs       int
	ModelFiles int
	Dirs       int
	Bytes      int64
	Locales    []string
}

// ReceiveAndStage reads the untrusted child output stream from r, validates
// every record, path, mode, count, and size cap independently of the child,
// and stages regular files into dstDir with O_CREAT|O_EXCL|O_NOFOLLOW.
//
// When r supports SetReadDeadline (such as a pipe or socket), each complete
// metadata record and each 32 KiB file body chunk is bounded by
// StreamIdleTimeout (60 s), refreshed by child keepalive records during long
// OpenSystem probes or slow gaps, and post-End EOF verification is bounded by
// StreamTrailingTimeout (10 s).
//
// dstDir must be a fresh empty directory (or not yet exist). On any protocol
// error, I/O error, or non-OK End record, every file and directory written
// into dstDir is removed before returning.
func ReceiveAndStage(r io.Reader, dstDir string, onHeader func(Header) error) (StageResult, error) {
	return ReceiveAndStageWithTimeouts(r, dstDir, onHeader, StreamIdleTimeout, StreamTrailingTimeout)
}

// ReceiveAndStageWithTimeouts behaves like ReceiveAndStage with explicit per-read
// idle and post-End trailing-EOF timeouts. Zero or negative timeouts select the
// package defaults.
func ReceiveAndStageWithTimeouts(r io.Reader, dstDir string, onHeader func(Header) error, idleTimeout, trailingTimeout time.Duration) (StageResult, error) {
	if r == nil {
		return StageResult{}, fmt.Errorf("%w: nil output stream", ErrProtocol)
	}
	if idleTimeout <= 0 {
		idleTimeout = StreamIdleTimeout
	}
	if trailingTimeout <= 0 {
		trailingTimeout = StreamTrailingTimeout
	}
	var dr *deadlineReader
	if dl, ok := r.(readDeadliner); ok {
		dr = &deadlineReader{
			r:  r,
			dl: dl,
		}
		defer func() {
			_ = dl.SetReadDeadline(time.Time{})
		}()
		r = dr
	}
	dstClean, createdDst, err := prepareFreshStageDir(dstDir)
	if err != nil {
		return StageResult{}, err
	}

	keepStaged := false
	defer func() {
		if !keepStaged {
			cleanupFreshStageDir(dstClean, createdDst)
		}
	}()

	var (
		hasHeader   bool
		hdr         Header
		endRec      End
		seenPaths   = make(map[string]bool)
		createdDirs = map[string]bool{dstClean: true}
		localesSet  = make(map[string]bool)
		copyBuf     = make([]byte, streamCopyBufSize)

		hasBuildProp   bool
		hasLinker      bool
		dirCount       int
		fileCount      int
		libCount       int
		modelCount     int
		keepaliveCount int
		totalBytes     int64
	)

	const (
		stateStart = iota
		stateEntries
		stateDone
	)
	state := stateStart

	for state != stateDone {
		// Set one fixed deadline covering both the 5-byte frame header and the
		// full metadata payload so byte-by-byte slow-dripping cannot reset it.
		dr.setDeadline(time.Now().Add(idleTimeout))
		typ, metaLen, err := readFrameHeader(r)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return StageResult{}, fmt.Errorf("%w: truncated output stream before end record", ErrProtocol)
			}
			return StageResult{}, err
		}

		switch typ {
		case recKeepalive:
			if metaLen != 0 {
				return StageResult{}, fmt.Errorf("%w: non-empty keepalive payload length %d", ErrProtocol, metaLen)
			}
			keepaliveCount++
			if keepaliveCount > MaxKeepalives {
				return StageResult{}, fmt.Errorf("%w: keepalive count exceeds %d", ErrLimit, MaxKeepalives)
			}
			continue

		case recHeader:
			if state != stateStart {
				return StageResult{}, fmt.Errorf("%w: unexpected header record", ErrProtocol)
			}
			if metaLen == 0 || metaLen > MaxHeaderMetaBytes {
				return StageResult{}, fmt.Errorf("%w: invalid header length %d", ErrLimit, metaLen)
			}
			payload := make([]byte, metaLen)
			if _, err := io.ReadFull(r, payload); err != nil {
				if errors.Is(err, context.DeadlineExceeded) {
					return StageResult{}, err
				}
				return StageResult{}, fmt.Errorf("%w: truncated header payload: %v", ErrProtocol, err)
			}
			if err := decodeStrictJSON(payload, &hdr); err != nil {
				return StageResult{}, fmt.Errorf("%w: invalid header JSON: %v", ErrProtocol, err)
			}
			if err := hdr.Validate(); err != nil {
				return StageResult{}, err
			}
			hasHeader = true
			state = stateEntries
			if onHeader != nil {
				if err := onHeader(hdr); err != nil {
					return StageResult{}, err
				}
			}

		case recEntry:
			if state != stateEntries {
				return StageResult{}, fmt.Errorf("%w: entry record before header", ErrProtocol)
			}
			if metaLen == 0 || metaLen > MaxEntryMetaBytes {
				return StageResult{}, fmt.Errorf("%w: invalid entry metadata length %d", ErrLimit, metaLen)
			}
			payload := make([]byte, metaLen)
			if _, err := io.ReadFull(r, payload); err != nil {
				if errors.Is(err, context.DeadlineExceeded) {
					return StageResult{}, err
				}
				return StageResult{}, fmt.Errorf("%w: truncated entry metadata: %v", ErrProtocol, err)
			}
			var meta EntryMeta
			if err := decodeStrictJSON(payload, &meta); err != nil {
				return StageResult{}, fmt.Errorf("%w: invalid entry JSON: %v", ErrProtocol, err)
			}

			var isDir bool
			switch meta.Mode {
			case ModeDir:
				isDir = true
			case ModeFile:
				isDir = false
			default:
				return StageResult{}, fmt.Errorf("%w: forbidden mode %#o for %q", ErrProtocol, meta.Mode, meta.Path)
			}

			cat, locale, err := ValidateEntryPath(meta.Path, isDir)
			if err != nil {
				return StageResult{}, err
			}
			if seenPaths[meta.Path] {
				return StageResult{}, fmt.Errorf("%w: duplicate entry path %q", ErrProtocol, meta.Path)
			}
			seenPaths[meta.Path] = true

			if isDir {
				if meta.Size != 0 {
					return StageResult{}, fmt.Errorf("%w: directory %q has non-zero size %d", ErrProtocol, meta.Path, meta.Size)
				}
				if err := ensureStageDirs(dstClean, meta.Path, createdDirs, &dirCount); err != nil {
					return StageResult{}, err
				}
				if locale != "" && strings.HasSuffix(meta.Path, "/ALEXA") {
					localesSet[locale] = true
				}
				continue
			}

			// Regular file.
			if meta.Size < 0 {
				return StageResult{}, fmt.Errorf("%w: negative file size %d for %q", ErrProtocol, meta.Size, meta.Path)
			}
			if meta.Size > MaxTotalBytes-totalBytes {
				return StageResult{}, fmt.Errorf("%w: total staged bytes exceed %d at %q", ErrLimit, MaxTotalBytes, meta.Path)
			}

			switch cat {
			case CatBuildProp:
				if hasBuildProp {
					return StageResult{}, fmt.Errorf("%w: duplicate build.prop", ErrProtocol)
				}
				if meta.Size > MaxBuildPropBytes {
					return StageResult{}, fmt.Errorf("%w: build.prop size %d exceeds %d", ErrLimit, meta.Size, MaxBuildPropBytes)
				}
				hasBuildProp = true
			case CatLinker:
				if hasLinker {
					return StageResult{}, fmt.Errorf("%w: duplicate bin/linker", ErrProtocol)
				}
				hasLinker = true
			case CatLib:
				libCount++
				if libCount > MaxLibs {
					return StageResult{}, fmt.Errorf("%w: library count exceeds %d", ErrLimit, MaxLibs)
				}
			case CatModelFile:
				modelCount++
				if modelCount > MaxModelFiles {
					return StageResult{}, fmt.Errorf("%w: model file count exceeds %d", ErrLimit, MaxModelFiles)
				}
				if locale != "" {
					localesSet[locale] = true
				}
			default:
				return StageResult{}, fmt.Errorf("%w: unexpected entry category for %q", ErrProtocol, meta.Path)
			}

			parts := strings.Split(meta.Path, "/")
			if len(parts) > 1 {
				parentRel := strings.Join(parts[:len(parts)-1], "/")
				if err := ensureStageDirs(dstClean, parentRel, createdDirs, &dirCount); err != nil {
					return StageResult{}, err
				}
			}

			dstPath := filepath.Join(append([]string{dstClean}, parts...)...)
			out, err := openFileExclusiveNoFollow(dstPath, ModeFile)
			if err != nil {
				return StageResult{}, fmt.Errorf("create staged file %s: %w", meta.Path, err)
			}

			var written int64
			if meta.Size > 0 {
				// Enforce one fixed deadline per complete chunk (up to 32 KiB) so
				// slow-dripping 1 byte at a time cannot hold the stream open past
				// idleTimeout, while legitimate slow links still make steady progress.
				remaining := meta.Size
				for remaining > 0 {
					chunk := int64(len(copyBuf))
					if remaining < chunk {
						chunk = remaining
					}
					dr.setDeadline(time.Now().Add(idleTimeout))
					n, copyErr := io.ReadFull(r, copyBuf[:chunk])
					if n > 0 {
						if _, wErr := out.Write(copyBuf[:n]); wErr != nil {
							_ = out.Close()
							return StageResult{}, fmt.Errorf("write staged file %s: %w", meta.Path, wErr)
						}
						written += int64(n)
						remaining -= int64(n)
					}
					if copyErr != nil {
						_ = out.Close()
						if errors.Is(copyErr, context.DeadlineExceeded) {
							return StageResult{}, fmt.Errorf("write staged file %s: %w", meta.Path, copyErr)
						}
						if errors.Is(copyErr, io.EOF) || errors.Is(copyErr, io.ErrUnexpectedEOF) {
							return StageResult{}, fmt.Errorf("%w: truncated body for %q (got %d, want %d)", ErrProtocol, meta.Path, written, meta.Size)
						}
						return StageResult{}, fmt.Errorf("write staged file %s: %w", meta.Path, copyErr)
					}
				}
			}
			if err := out.Chmod(ModeFile); err != nil {
				_ = out.Close()
				return StageResult{}, fmt.Errorf("chmod staged file %s: %w", meta.Path, err)
			}
			if err := out.Close(); err != nil {
				return StageResult{}, fmt.Errorf("close staged file %s: %w", meta.Path, err)
			}

			totalBytes += written
			fileCount++

		case recEnd:
			if metaLen == 0 || metaLen > MaxEndMetaBytes {
				return StageResult{}, fmt.Errorf("%w: invalid end metadata length %d", ErrLimit, metaLen)
			}
			payload := make([]byte, metaLen)
			if _, err := io.ReadFull(r, payload); err != nil {
				if errors.Is(err, context.DeadlineExceeded) {
					return StageResult{}, err
				}
				return StageResult{}, fmt.Errorf("%w: truncated end payload: %v", ErrProtocol, err)
			}
			if err := decodeStrictJSON(payload, &endRec); err != nil {
				return StageResult{}, fmt.Errorf("%w: invalid end JSON: %v", ErrProtocol, err)
			}
			if err := endRec.Validate(); err != nil {
				return StageResult{}, err
			}
			if !hasHeader && endRec.ErrKind == ErrKindOK {
				return StageResult{}, fmt.Errorf("%w: OK end record without header", ErrProtocol)
			}
			state = stateDone

		default:
			return StageResult{}, fmt.Errorf("%w: unknown record type %d", ErrProtocol, typ)
		}
	}

	// Reject any trailing bytes after the End record, with a tight deadline so
	// a hostile child holding fd 4 open after End cannot stall the parent.
	dr.setDeadline(time.Now().Add(trailingTimeout))
	var extra [1]byte
	nExtra, extraErr := r.Read(extra[:])
	if nExtra > 0 {
		return StageResult{}, fmt.Errorf("%w: unexpected trailing data after end record", ErrProtocol)
	}
	if extraErr != nil && !errors.Is(extraErr, io.EOF) {
		return StageResult{}, fmt.Errorf("verify end of stream: %w", extraErr)
	}

	if endRec.ErrKind != ErrKindOK {
		return StageResult{
			HasHeader: hasHeader,
			Header:    hdr,
			End:       endRec,
		}, nil
	}

	// Verify child's claimed counts match what the parent independently received.
	if endRec.Files != fileCount || endRec.Libs != libCount ||
		endRec.ModelFiles != modelCount || endRec.Bytes != totalBytes {
		return StageResult{}, fmt.Errorf("%w: end counts mismatch (claimed files=%d libs=%d models=%d bytes=%d; received files=%d libs=%d models=%d bytes=%d)",
			ErrProtocol, endRec.Files, endRec.Libs, endRec.ModelFiles, endRec.Bytes,
			fileCount, libCount, modelCount, totalBytes)
	}
	if (hdr.Files != 0 && hdr.Files != fileCount) ||
		(hdr.Libs != 0 && hdr.Libs != libCount) ||
		(hdr.ModelFiles != 0 && hdr.ModelFiles != modelCount) ||
		(hdr.Bytes != 0 && hdr.Bytes != totalBytes) {
		return StageResult{}, fmt.Errorf("%w: header declared counts mismatch received entries", ErrProtocol)
	}

	locales := make([]string, 0, len(localesSet))
	for loc := range localesSet {
		locales = append(locales, loc)
	}
	sort.Strings(locales)

	keepStaged = true
	return StageResult{
		HasHeader:  hasHeader,
		Header:     hdr,
		End:        endRec,
		Files:      fileCount,
		Libs:       libCount,
		ModelFiles: modelCount,
		Dirs:       dirCount,
		Bytes:      totalBytes,
		Locales:    locales,
	}, nil
}

func decodeStrictJSON(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return errors.New("trailing JSON data")
	}
	return nil
}

func prepareFreshStageDir(dst string) (string, bool, error) {
	if dst == "" || strings.ContainsRune(dst, 0) {
		return "", false, fmt.Errorf("%w: invalid staging directory", ErrProtocol)
	}
	clean := filepath.Clean(dst)
	st, err := os.Lstat(clean)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return "", false, fmt.Errorf("stat staging dir: %w", err)
		}
		if err := os.MkdirAll(clean, 0o700); err != nil {
			return "", false, fmt.Errorf("create staging dir: %w", err)
		}
		if err := os.Chmod(clean, 0o700); err != nil {
			return "", false, fmt.Errorf("chmod staging dir: %w", err)
		}
		st, err = os.Lstat(clean)
		if err != nil {
			return "", false, fmt.Errorf("stat staging dir: %w", err)
		}
		if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
			return "", false, fmt.Errorf("%w: staging destination is not a directory", ErrProtocol)
		}
		return clean, true, nil
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return "", false, fmt.Errorf("%w: staging destination is a symlink", ErrProtocol)
	}
	if !st.IsDir() {
		return "", false, fmt.Errorf("%w: staging destination is not a directory", ErrProtocol)
	}
	entries, err := os.ReadDir(clean)
	if err != nil {
		return "", false, fmt.Errorf("read staging dir: %w", err)
	}
	if len(entries) != 0 {
		return "", false, fmt.Errorf("%w: staging directory is not empty", ErrProtocol)
	}
	return clean, false, nil
}

func cleanupFreshStageDir(dstClean string, createdDst bool) {
	if createdDst {
		_ = os.RemoveAll(dstClean)
		return
	}
	entries, err := os.ReadDir(dstClean)
	if err != nil {
		return
	}
	for _, e := range entries {
		_ = os.RemoveAll(filepath.Join(dstClean, e.Name()))
	}
}

func ensureStageDirs(base, relSlash string, created map[string]bool, dirCount *int) error {
	if relSlash == "" || relSlash == "." {
		return nil
	}
	parts := strings.Split(relSlash, "/")
	cur := base
	for _, part := range parts {
		if !isSafePathSegment(part) {
			return fmt.Errorf("%w: invalid directory segment %q", ErrProtocol, part)
		}
		cur = filepath.Join(cur, part)
		if created[cur] {
			continue
		}
		if *dirCount >= MaxDirEntries {
			return fmt.Errorf("%w: directory count exceeds %d", ErrLimit, MaxDirEntries)
		}
		if err := os.Mkdir(cur, ModeDir); err != nil {
			if !errors.Is(err, os.ErrExist) {
				return fmt.Errorf("create staged dir %s: %w", cur, err)
			}
			st, stErr := os.Lstat(cur)
			if stErr != nil {
				return fmt.Errorf("stat staged dir %s: %w", cur, stErr)
			}
			if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
				return fmt.Errorf("%w: %s is not a directory", ErrProtocol, cur)
			}
		}
		if err := os.Chmod(cur, ModeDir); err != nil {
			return fmt.Errorf("chmod staged dir %s: %w", cur, err)
		}
		created[cur] = true
		*dirCount++
	}
	return nil
}
