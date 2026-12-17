package extract

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"sort"
	"strings"
)

const (
	twrpMaxSymlinkLen        = 65536
	twrpNodeOverhead         = 256
	twrpHeaderSize           = 512
	twrpMaxZeroPadding       = 1 << 20
	twrpMaxDecompressedBytes = 4 << 30
	twrpMaxHeaderBytesCap    = 256 << 10
	twrpMinHeaderBytesCap    = 4096
)

type twrpBlob struct {
	data []byte
	refs int
}

type twrpNode struct {
	name     string
	mode     fs.FileMode
	blob     *twrpBlob
	target   string
	children map[string]*twrpNode
}

func (n *twrpNode) dataBytes() []byte {
	if n.blob == nil {
		return nil
	}
	return n.blob.data
}

func (n *twrpNode) setChild(name string, child *twrpNode) {
	if n.children == nil {
		n.children = make(map[string]*twrpNode)
	}
	n.children[name] = child
}

type twrpFS struct {
	root *twrpNode
	lim  Limits
}

type twrpMultiPartReader struct {
	parts []func() (io.Reader, error)
	idx   int
	cur   io.Reader
	read  int64
	max   int64
}

func (m *twrpMultiPartReader) closeCur() {
	if m.cur != nil {
		if c, ok := m.cur.(io.Closer); ok {
			_ = c.Close()
		}
		m.cur = nil
	}
}

func (m *twrpMultiPartReader) Close() error {
	m.closeCur()
	return nil
}

func (m *twrpMultiPartReader) readRaw(p []byte) (int, error) {
	for {
		if m.cur == nil {
			if m.idx >= len(m.parts) {
				return 0, io.EOF
			}
			openFn := m.parts[m.idx]
			m.idx++
			if openFn == nil {
				return 0, fmt.Errorf("tar: nil part opener: %w", ErrFormat)
			}
			r, err := openFn()
			if err != nil {
				return 0, err
			}
			if r == nil {
				return 0, fmt.Errorf("tar: nil part reader: %w", ErrFormat)
			}
			m.cur = r
		}
		n, err := m.cur.Read(p)
		if n > 0 {
			if errors.Is(err, io.EOF) {
				m.closeCur()
				return n, nil
			}
			return n, err
		}
		if errors.Is(err, io.EOF) {
			m.closeCur()
			continue
		}
		return 0, err
	}
}

func (m *twrpMultiPartReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if m.read >= m.max {
		var probe [1]byte
		n, err := m.readRaw(probe[:])
		if n > 0 {
			return 0, fmt.Errorf("tar: input exceeds MaxReadBytes (%d): %w", m.max, ErrLimit)
		}
		if err != nil {
			return 0, err
		}
		return 0, fmt.Errorf("tar: input exceeds MaxReadBytes (%d): %w", m.max, ErrLimit)
	}
	rem := m.max - m.read
	if int64(len(p)) > rem {
		p = p[:rem]
	}
	n, err := m.readRaw(p)
	m.read += int64(n)
	return n, err
}

type twrpLimitReader struct {
	r    io.Reader
	read int64
	max  int64
}

func (l *twrpLimitReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if l.read >= l.max {
		var probe [1]byte
		n, err := l.r.Read(probe[:])
		if n > 0 {
			return 0, fmt.Errorf("tar: decompressed stream exceeds MaxReadBytes (%d): %w", l.max, ErrLimit)
		}
		if err != nil {
			return 0, err
		}
		return 0, fmt.Errorf("tar: decompressed stream exceeds MaxReadBytes (%d): %w", l.max, ErrLimit)
	}
	rem := l.max - l.read
	if int64(len(p)) > rem {
		p = p[:rem]
	}
	n, err := l.r.Read(p)
	l.read += int64(n)
	return n, err
}

type twrpHeaderLimitReader struct {
	r      io.Reader
	active bool
	rem    int64
}

func (h *twrpHeaderLimitReader) Read(p []byte) (int, error) {
	if !h.active {
		return h.r.Read(p)
	}
	if len(p) == 0 {
		return 0, nil
	}
	if h.rem <= 0 {
		return 0, fmt.Errorf("tar: header metadata exceeds limit: %w", ErrLimit)
	}
	if int64(len(p)) > h.rem {
		p = p[:h.rem]
	}
	n, err := h.r.Read(p)
	h.rem -= int64(n)
	return n, err
}

func twrpTarMode(raw int64) fs.FileMode {
	m := fs.FileMode(raw & 0o777)
	if raw&0o4000 != 0 {
		m |= fs.ModeSetuid
	}
	if raw&0o2000 != 0 {
		m |= fs.ModeSetgid
	}
	if raw&0o1000 != 0 {
		m |= fs.ModeSticky
	}
	return m
}

func twrpHasTarMagic(hdr []byte) bool {
	if len(hdr) < twrpHeaderSize {
		return false
	}
	magic := hdr[257:263]
	return bytes.Equal(magic, []byte("ustar\x00")) || bytes.Equal(magic, []byte("ustar "))
}

func twrpNormalizePath(raw string, maxDepth int) (string, []string, error) {
	if strings.ContainsRune(raw, 0) {
		return "", nil, fmt.Errorf("tar: NUL byte in path: %w", ErrFormat)
	}
	p := raw
	for strings.HasPrefix(p, "./") {
		p = p[2:]
	}
	p = strings.TrimPrefix(p, "/")
	p = strings.TrimRight(p, "/")
	if p == "" || p == "." {
		return "", nil, nil
	}
	var out []string
	for len(p) > 0 {
		var seg string
		if idx := strings.IndexByte(p, '/'); idx >= 0 {
			seg = p[:idx]
			p = p[idx+1:]
		} else {
			seg = p
			p = ""
		}
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return "", nil, fmt.Errorf("tar: parent directory reference in path %q: %w", raw, ErrFormat)
		}
		if len(out) >= maxDepth {
			return "", nil, fmt.Errorf("tar: path depth exceeds MaxDepth (%d): %w", maxDepth, ErrLimit)
		}
		out = append(out, seg)
	}
	if len(out) == 0 {
		return "", nil, nil
	}
	return strings.Join(out, "/"), out, nil
}

func twrpReadExact(r io.Reader, size int64) ([]byte, error) {
	if size == 0 {
		return nil, nil
	}
	if size < 0 {
		return nil, fmt.Errorf("tar: negative file size %d: %w", size, ErrFormat)
	}
	if size > math.MaxInt {
		return nil, fmt.Errorf("tar: file size %d exceeds platform address space: %w", size, ErrLimit)
	}
	want := int(size)
	var out []byte
	for len(out) < want {
		var nextCap int
		if len(out) == 0 {
			nextCap = 64 * 1024
		} else if len(out) > want-len(out) {
			nextCap = want
		} else {
			nextCap = len(out) * 2
		}
		if nextCap > want {
			nextCap = want
		}
		grown := make([]byte, nextCap)
		copy(grown, out)
		prev := len(out)
		out = grown
		if _, err := io.ReadFull(r, out[prev:nextCap]); err != nil {
			if errors.Is(err, ErrLimit) {
				return nil, err
			}
			return nil, fmt.Errorf("tar: read file body: %w", ErrFormat)
		}
	}
	var extra [1]byte
	n, err := r.Read(extra[:])
	if n > 0 {
		return nil, fmt.Errorf("tar: file body longer than header size %d: %w", size, ErrFormat)
	}
	if err != nil && !errors.Is(err, io.EOF) {
		if errors.Is(err, ErrLimit) {
			return nil, err
		}
		return nil, fmt.Errorf("tar: read file body: %w", ErrFormat)
	}
	return out, nil
}

// twrpNextArchive skips the zero blocks after an archive's end marker and says whether another
// archive follows. Trailing bytes that are neither zero nor a whole tar header are ErrFormat.
func twrpNextArchive(r *bufio.Reader, maxZeroBytes int64) (bool, error) {
	var skipped int64
	for {
		b, err := r.Peek(twrpHeaderSize)
		if errors.Is(err, ErrLimit) {
			return false, err
		}
		zero := true
		for _, c := range b {
			if c != 0 {
				zero = false
				break
			}
		}
		if err != nil {
			if zero && errors.Is(err, io.EOF) {
				return false, nil
			}
			return false, fmt.Errorf("tar: %d stray bytes after the archive's end: %w", len(b), ErrFormat)
		}
		if !zero {
			if !twrpHasTarMagic(b) {
				return false, fmt.Errorf("tar: data after the archive's end is not a tar header: %w", ErrFormat)
			}
			return true, nil
		}
		if skipped >= maxZeroBytes {
			return false, fmt.Errorf("tar: trailing zero padding exceeds %d bytes: %w", maxZeroBytes, ErrLimit)
		}
		n, err := r.Discard(twrpHeaderSize)
		if err != nil {
			return false, fmt.Errorf("tar: skip padding: %w", ErrFormat)
		}
		skipped += int64(n)
	}
}

// OpenTarStream reads a single- or multi-part TWRP tar backup (plain tar or gzip-compressed,
// auto-detected by 0x1f 0x8b on the first part), retains every directory and symlink entry plus
// regular files for which want(name) returns true (or all regular files if want is nil), and
// returns an in-memory FS. Paths have any leading "./" stripped while keeping prefixes such as
// "system/". Encrypted backups or streams without tar ustar magic are refused with ErrFormat.
func OpenTarStream(parts []func() (io.Reader, error), want func(name string) bool, lim Limits) (FS, error) {
	if len(parts) == 0 {
		return nil, fmt.Errorf("tar: no input parts: %w", ErrFormat)
	}
	lim, err := normalizeExtractLimits(lim)
	if err != nil {
		return nil, err
	}

	mpr := &twrpMultiPartReader{
		parts: parts,
		max:   lim.MaxReadBytes,
	}
	defer mpr.Close()

	rawBuf := bufio.NewReaderSize(mpr, 32*1024)
	magic, err := rawBuf.Peek(2)
	if err != nil {
		if errors.Is(err, ErrLimit) {
			return nil, err
		}
		return nil, fmt.Errorf("tar: input too short: %w", ErrFormat)
	}

	var streamBuf *bufio.Reader
	var gz *gzip.Reader
	var gzLim *twrpLimitReader

	if magic[0] == 0x1f && magic[1] == 0x8b {
		gz, err = gzip.NewReader(rawBuf)
		if err != nil {
			if errors.Is(err, ErrLimit) {
				return nil, err
			}
			return nil, fmt.Errorf("tar: invalid gzip header: %w", ErrFormat)
		}
		defer gz.Close()
		gzMax := lim.MaxReadBytes
		if gzMax > twrpMaxDecompressedBytes {
			gzMax = twrpMaxDecompressedBytes
		}
		gzLim = &twrpLimitReader{r: gz, max: gzMax}
		streamBuf = bufio.NewReaderSize(gzLim, 32*1024)
	} else {
		streamBuf = rawBuf
	}

	hdr512, err := streamBuf.Peek(twrpHeaderSize)
	if err != nil {
		if errors.Is(err, ErrLimit) {
			return nil, err
		}
		return nil, fmt.Errorf("tar: missing tar header: %w", ErrFormat)
	}
	if !twrpHasTarMagic(hdr512) {
		return nil, fmt.Errorf("tar: missing tar ustar magic (encrypted or invalid archive): %w", ErrFormat)
	}

	root := &twrpNode{
		name: ".",
		mode: fs.ModeDir | 0o755,
	}
	var usedMem int64

	chargeMem := func(delta int64) error {
		if delta <= 0 {
			usedMem += delta
			if usedMem < 0 {
				usedMem = 0
			}
			return nil
		}
		if delta > lim.MaxMetadata-usedMem {
			return fmt.Errorf("tar: metadata/content exceeds MaxMetadata (%d): %w", lim.MaxMetadata, ErrLimit)
		}
		usedMem += delta
		return nil
	}

	releaseNode := func(n *twrpNode) {
		var freed int64
		if n.blob != nil {
			n.blob.refs--
			if n.blob.refs <= 0 {
				freed += int64(len(n.blob.data))
				n.blob.data = nil
			}
			n.blob = nil
		}
		if len(n.target) > 0 {
			freed += int64(len(n.target))
			n.target = ""
		}
		if freed > 0 {
			_ = chargeMem(-freed)
		}
	}

	ensureParents := func(comps []string) (*twrpNode, error) {
		cur := root
		for _, comp := range comps {
			child, ok := cur.children[comp]
			if ok {
				if !child.mode.IsDir() {
					return nil, fmt.Errorf("tar: %q is not a directory: %w", comp, ErrFormat)
				}
				cur = child
				continue
			}
			if len(cur.children) >= lim.MaxDirEntries {
				return nil, fmt.Errorf("tar: directory exceeds MaxDirEntries (%d): %w", lim.MaxDirEntries, ErrLimit)
			}
			if err := chargeMem(int64(len(comp)) + twrpNodeOverhead); err != nil {
				return nil, err
			}
			dir := &twrpNode{
				name: comp,
				mode: fs.ModeDir | 0o755,
			}
			cur.setChild(comp, dir)
			cur = dir
		}
		return cur, nil
	}

	lookupExact := func(comps []string) *twrpNode {
		cur := root
		for _, comp := range comps {
			if !cur.mode.IsDir() {
				return nil
			}
			next, ok := cur.children[comp]
			if !ok {
				return nil
			}
			cur = next
		}
		return cur
	}

	streamRemaining := func() int64 {
		var rem int64
		var buffered int64
		if gzLim != nil {
			rem = gzLim.max - gzLim.read
			buffered = int64(streamBuf.Buffered())
		} else {
			rem = mpr.max - mpr.read
			buffered = int64(rawBuf.Buffered())
		}
		if rem < 0 {
			rem = 0
		}
		if buffered > math.MaxInt64-rem {
			return math.MaxInt64
		}
		return rem + buffered
	}

	remLogical := lim.MaxReadBytes
	if gzLim != nil && remLogical > gzLim.max {
		remLogical = gzLim.max
	}

	perHeaderCap := lim.MaxMetadata
	if perHeaderCap > twrpMaxHeaderBytesCap {
		perHeaderCap = twrpMaxHeaderBytesCap
	}
	perHeaderCap += twrpMinHeaderBytesCap

	headerLim := &twrpHeaderLimitReader{r: streamBuf}
	tr := tar.NewReader(headerLim)
	hasPrev := false
	for {
		if hasPrev {
			limit := remLogical
			if limit < math.MaxInt64 {
				limit++
			}
			n, err := io.Copy(io.Discard, io.LimitReader(tr, limit))
			if err != nil {
				if errors.Is(err, ErrLimit) {
					return nil, err
				}
				return nil, fmt.Errorf("tar: skip entry body: %w", ErrFormat)
			}
			if n > remLogical {
				return nil, fmt.Errorf("tar: skipped entry data exceeds limit: %w", ErrLimit)
			}
			remLogical -= n
		}
		headerLim.active = true
		headerLim.rem = perHeaderCap
		hdr, err := tr.Next()
		headerLim.active = false
		if errors.Is(err, io.EOF) {
			// TWRP finishes each part of a split backup as an archive of its own, end marker and
			// all: past one archive's end and its zero padding, the next part's archive may follow.
			more, err := twrpNextArchive(streamBuf, twrpMaxZeroPadding)
			if err != nil {
				return nil, err
			}
			if !more {
				break
			}
			tr = tar.NewReader(headerLim)
			hasPrev = false
			continue
		}
		if err != nil {
			if errors.Is(err, ErrLimit) {
				return nil, err
			}
			return nil, fmt.Errorf("tar: read header: %w", ErrFormat)
		}
		hasPrev = true

		if hdr.Size < 0 {
			return nil, fmt.Errorf("tar: negative size %d for %q: %w", hdr.Size, hdr.Name, ErrFormat)
		}
		if hdr.Size > streamRemaining() || hdr.Size > remLogical {
			return nil, fmt.Errorf("tar: entry %q size %d exceeds remaining stream limit: %w", hdr.Name, hdr.Size, ErrLimit)
		}

		norm, comps, err := twrpNormalizePath(hdr.Name, lim.MaxDepth)
		if err != nil {
			return nil, err
		}
		if len(comps) == 0 {
			if hdr.Typeflag == tar.TypeDir {
				root.mode = twrpTarMode(hdr.Mode) | fs.ModeDir
			}
			continue
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			parent, err := ensureParents(comps[:len(comps)-1])
			if err != nil {
				return nil, err
			}
			base := comps[len(comps)-1]
			if existing, ok := parent.children[base]; ok {
				if !existing.mode.IsDir() {
					return nil, fmt.Errorf("tar: directory conflicts with existing non-directory %q: %w", norm, ErrFormat)
				}
				existing.mode = twrpTarMode(hdr.Mode) | fs.ModeDir
				continue
			}
			if len(parent.children) >= lim.MaxDirEntries {
				return nil, fmt.Errorf("tar: directory exceeds MaxDirEntries (%d): %w", lim.MaxDirEntries, ErrLimit)
			}
			if err := chargeMem(int64(len(base)) + twrpNodeOverhead); err != nil {
				return nil, err
			}
			parent.setChild(base, &twrpNode{
				name: base,
				mode: twrpTarMode(hdr.Mode) | fs.ModeDir,
			})

		case tar.TypeSymlink:
			if hdr.Linkname == "" || strings.ContainsRune(hdr.Linkname, 0) {
				return nil, fmt.Errorf("tar: invalid symlink target for %q: %w", norm, ErrFormat)
			}
			if len(hdr.Linkname) > twrpMaxSymlinkLen || int64(len(hdr.Linkname)) > lim.MaxMetadata {
				return nil, fmt.Errorf("tar: symlink target for %q exceeds limit: %w", norm, ErrLimit)
			}
			parent, err := ensureParents(comps[:len(comps)-1])
			if err != nil {
				return nil, err
			}
			base := comps[len(comps)-1]
			if existing, ok := parent.children[base]; ok {
				if existing.mode.IsDir() {
					return nil, fmt.Errorf("tar: symlink conflicts with existing directory %q: %w", norm, ErrFormat)
				}
				releaseNode(existing)
			} else {
				if len(parent.children) >= lim.MaxDirEntries {
					return nil, fmt.Errorf("tar: directory exceeds MaxDirEntries (%d): %w", lim.MaxDirEntries, ErrLimit)
				}
				if err := chargeMem(int64(len(base)) + twrpNodeOverhead); err != nil {
					return nil, err
				}
			}
			if err := chargeMem(int64(len(hdr.Linkname))); err != nil {
				return nil, err
			}
			parent.setChild(base, &twrpNode{
				name:   base,
				mode:   twrpTarMode(hdr.Mode) | fs.ModeSymlink,
				target: hdr.Linkname,
			})

		case tar.TypeReg: // archive/tar reports a legacy TypeRegA entry as TypeReg (or TypeDir)
			if want != nil && !want(norm) {
				continue
			}
			if hdr.Size > lim.MaxFileSize {
				return nil, fmt.Errorf("tar: file %q size %d exceeds MaxFileSize (%d): %w", norm, hdr.Size, lim.MaxFileSize, ErrLimit)
			}

			parent, err := ensureParents(comps[:len(comps)-1])
			if err != nil {
				return nil, err
			}
			base := comps[len(comps)-1]
			if existing, ok := parent.children[base]; ok {
				if existing.mode.IsDir() {
					return nil, fmt.Errorf("tar: file conflicts with existing directory %q: %w", norm, ErrFormat)
				}
				releaseNode(existing)
			} else {
				if len(parent.children) >= lim.MaxDirEntries {
					return nil, fmt.Errorf("tar: directory exceeds MaxDirEntries (%d): %w", lim.MaxDirEntries, ErrLimit)
				}
				if err := chargeMem(int64(len(base)) + twrpNodeOverhead); err != nil {
					return nil, err
				}
			}

			if err := chargeMem(hdr.Size); err != nil {
				return nil, fmt.Errorf("tar: file %q (%d bytes) exceeds MaxMetadata (%d): %w", norm, hdr.Size, lim.MaxMetadata, ErrLimit)
			}

			data, err := twrpReadExact(tr, hdr.Size)
			if err != nil {
				return nil, err
			}
			remLogical -= int64(len(data))
			var blob *twrpBlob
			if len(data) > 0 {
				blob = &twrpBlob{data: data, refs: 1}
			}
			parent.setChild(base, &twrpNode{
				name: base,
				mode: twrpTarMode(hdr.Mode),
				blob: blob,
			})

		case tar.TypeLink:
			if want != nil && !want(norm) {
				continue
			}
			_, targetComps, err := twrpNormalizePath(hdr.Linkname, lim.MaxDepth)
			if err != nil || len(targetComps) == 0 {
				continue
			}
			target := lookupExact(targetComps)
			if target == nil || !target.mode.IsRegular() {
				continue
			}
			parent, err := ensureParents(comps[:len(comps)-1])
			if err != nil {
				return nil, err
			}
			base := comps[len(comps)-1]
			if existing, ok := parent.children[base]; ok {
				if existing.mode.IsDir() {
					return nil, fmt.Errorf("tar: hard link conflicts with existing directory %q: %w", norm, ErrFormat)
				}
				if existing == target {
					continue
				}
				if existing.blob != nil && existing.blob == target.blob {
					existing.mode = target.mode
					continue
				}
				releaseNode(existing)
			} else {
				if len(parent.children) >= lim.MaxDirEntries {
					return nil, fmt.Errorf("tar: directory exceeds MaxDirEntries (%d): %w", lim.MaxDirEntries, ErrLimit)
				}
				if err := chargeMem(int64(len(base)) + twrpNodeOverhead); err != nil {
					return nil, err
				}
			}
			if target.blob != nil {
				target.blob.refs++
			}
			parent.setChild(base, &twrpNode{
				name: base,
				mode: target.mode,
				blob: target.blob,
			})

		default:
			// Ignore device nodes, FIFOs, and archive metadata entries.
		}
	}

	if gz != nil {
		if _, err := io.Copy(io.Discard, streamBuf); err != nil {
			if errors.Is(err, ErrLimit) {
				return nil, err
			}
			return nil, fmt.Errorf("tar: corrupt or truncated gzip trailer: %w", ErrFormat)
		}
		if err := gz.Close(); err != nil {
			return nil, fmt.Errorf("tar: gzip close: %w", ErrFormat)
		}
	}

	return &twrpFS{
		root: root,
		lim:  lim,
	}, nil
}

func twrpSplitPath(p string, maxParts int) ([]string, error) {
	if strings.ContainsRune(p, 0) {
		return nil, fmt.Errorf("tar: NUL byte in path: %w", ErrNotFound)
	}
	if p == "" || p == "." || p == "/" {
		return nil, nil
	}
	var out []string
	rem := p
	for len(rem) > 0 {
		var seg string
		if idx := strings.IndexByte(rem, '/'); idx >= 0 {
			seg = rem[:idx]
			rem = rem[idx+1:]
		} else {
			seg = rem
			rem = ""
		}
		if seg == "" {
			continue
		}
		if len(out) >= maxParts {
			return nil, fmt.Errorf("tar: path depth exceeds MaxDepth (%d): %w", maxParts, ErrLimit)
		}
		out = append(out, seg)
	}
	return out, nil
}

func (f *twrpFS) resolve(p string, followFinal bool) (*twrpNode, error) {
	pending, err := twrpSplitPath(p, f.lim.MaxDepth)
	if err != nil {
		return nil, err
	}

	stack := []*twrpNode{f.root}
	steps := 0
	symlinks := 0

	for len(pending) > 0 {
		comp := pending[0]
		pending = pending[1:]

		steps++
		if steps > f.lim.MaxDepth {
			return nil, fmt.Errorf("tar: path traversal exceeds MaxDepth (%d): %w", f.lim.MaxDepth, ErrLimit)
		}

		if comp == "." {
			continue
		}
		if comp == ".." {
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
			continue
		}

		cur := stack[len(stack)-1]
		child, ok := cur.children[comp]
		if !ok {
			return nil, fmt.Errorf("tar: %q: %w", p, ErrNotFound)
		}

		isLast := len(pending) == 0
		if child.mode&fs.ModeSymlink != 0 && (!isLast || followFinal) {
			symlinks++
			if symlinks > f.lim.MaxSymlinks {
				return nil, fmt.Errorf("tar: too many symlinks (>%d): %w", f.lim.MaxSymlinks, ErrLimit)
			}
			target := child.target
			if strings.HasPrefix(target, "/") {
				stack = stack[:1]
			}
			remDepth := f.lim.MaxDepth - len(pending)
			if remDepth < 0 {
				remDepth = 0
			}
			targetComps, err := twrpSplitPath(target, remDepth)
			if err != nil {
				if errors.Is(err, ErrLimit) {
					return nil, err
				}
				return nil, fmt.Errorf("tar: invalid symlink target: %w", ErrFormat)
			}
			next := make([]string, 0, len(targetComps)+len(pending))
			next = append(next, targetComps...)
			next = append(next, pending...)
			pending = next
			continue
		}

		if !isLast {
			if !child.mode.IsDir() {
				return nil, fmt.Errorf("tar: %q is not a directory: %w", comp, ErrNotFound)
			}
			stack = append(stack, child)
			continue
		}

		return child, nil
	}

	return stack[len(stack)-1], nil
}

func (f *twrpFS) entryOf(n *twrpNode) Entry {
	var sz int64
	if n.mode.IsRegular() {
		sz = int64(len(n.dataBytes()))
	} else if n.mode&fs.ModeSymlink != 0 {
		sz = int64(len(n.target))
	}
	return Entry{
		Name: n.name,
		Mode: n.mode,
		Size: sz,
	}
}

func (f *twrpFS) Lstat(p string) (Entry, error) {
	n, err := f.resolve(p, false)
	if err != nil {
		return Entry{}, err
	}
	return f.entryOf(n), nil
}

func (f *twrpFS) Readlink(p string) (string, error) {
	n, err := f.resolve(p, false)
	if err != nil {
		return "", err
	}
	if n.mode&fs.ModeSymlink == 0 {
		return "", fmt.Errorf("tar: %q is not a symlink: %w", p, ErrFormat)
	}
	return n.target, nil
}

func (f *twrpFS) ReadDir(p string) ([]Entry, error) {
	n, err := f.resolve(p, true)
	if err != nil {
		return nil, err
	}
	if !n.mode.IsDir() {
		return nil, fmt.Errorf("tar: %q is not a directory: %w", p, ErrFormat)
	}
	entries := make([]Entry, 0, len(n.children))
	for _, child := range n.children {
		entries = append(entries, f.entryOf(child))
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name < entries[j].Name
	})
	return entries, nil
}

func (f *twrpFS) Open(p string) (io.Reader, error) {
	n, err := f.resolve(p, true)
	if err != nil {
		return nil, err
	}
	if !n.mode.IsRegular() {
		return nil, fmt.Errorf("tar: cannot open non-regular file (%v): %w", n.mode.Type(), ErrUnsupported)
	}
	data := n.dataBytes()
	if int64(len(data)) > f.lim.MaxFileSize {
		return nil, fmt.Errorf("tar: file size %d exceeds MaxFileSize (%d): %w", len(data), f.lim.MaxFileSize, ErrLimit)
	}
	return bytes.NewReader(data), nil
}
