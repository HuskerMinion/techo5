package extract

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/keywords"
)

// ErrIncremental is returned by OpenSystem when an OTA package is an incremental (delta) update
// rather than a full system update. It wraps ErrUnsupported so callers can match either sentinel.
var ErrIncremental = fmt.Errorf("%w: incremental update", ErrUnsupported)

// SourceKind identifies the container/filesystem format detected by OpenSystem.
type SourceKind string

const (
	SourceRawExt4      SourceKind = "ext4"
	SourceRawSquashFS  SourceKind = "squashfs"
	SourceSparseExt4   SourceKind = "sparse-ext4"
	SourceSparseSquash SourceKind = "sparse-squashfs"
	SourcePayload      SourceKind = "payload"
	SourcePayloadZip   SourceKind = "ota-payload"
	SourceBlockOTA     SourceKind = "ota-block"
	SourceFileZip      SourceKind = "ota-files"
	SourceTWRPTar      SourceKind = "twrp-tar"
	SourceAssistModels SourceKind = "assist-models" // echo-dot-assist's saved models: words alone, never an engine
)

// SourceInfo describes the detected container and Fire OS build metadata from an opened source.
type SourceInfo struct {
	Kind        SourceKind
	Device      string // ro.product.device (fallback ro.build.product, ro.product.name, or OTA pre-device)
	OTADevice   string // the update file's own target (OTA metadata pre-device), when it names one
	Build       string // ro.build.version.incremental (fallback ro.build.display.id or OTA post-build-incremental)
	DisplayID   string // ro.build.display.id
	Fingerprint string // ro.build.fingerprint (fallback OTA post-build)
	SystemRoot  bool   // true when system-as-root layout (entered system/)
	Incremental bool   // true when OTA metadata or image operations indicate an incremental update
}

// BlockOTAMaxPasses caps the total number of full-stream passes over a sequential
// block OTA (system.new.dat / system.new.dat.br) across OpenSystem and Stage.
const BlockOTAMaxPasses = 10

const (
	openSystemSniffBytes              = 2048
	openSystemPropMaxBytes            = 256 << 10
	openSystemMaxPropValueLen         = 256
	openSystemBlockOTAMaxCache        = 64 << 20
	openSystemBlockOTADirectMaxPasses = 32
	openSystemTWRPMaxClosurePasses    = 8
	openSystemEROFSMagic              = 0xE0F5E1E2
	openSystemExt4Magic               = 0xEF53
	openSystemZipNodeOverhead         = 256
	openSystemMaxELFNeeded            = 4096
)

// OpenSystem detects the container format of an owner-supplied Fire OS backup or Amazon update
// file from its magic bytes and returns an FS rooted at Android's /system (entering system/ when
// system-as-root is detected), along with parsed device/build metadata in SourceInfo.
//
// Supported containers:
//   - raw ext2/ext3/ext4 image
//   - raw SquashFS image
//   - Android sparse image wrapping ext4 or SquashFS
//   - standalone Android A/B payload.bin ("system" partition)
//   - OTA zip with stored payload.bin ("system" partition)
//   - OTA zip with system.transfer.list + system.new.dat or system.new.dat.br
//   - file-based OTA zip containing system/ or build.prop entries
//   - TWRP tar backup (plain or gzip-compressed; when r is nil, open("") is read as a stream)
//   - echo-dot-assist models file (openAssistModels: its wake words besides Alexa alone)
//
// Incremental updates (OTA metadata ota-type, delta payload ops, block OTA diff commands, missing
// system.new.dat, or patch-only zips), EROFS images, and encrypted backups are refused with
// ErrUnsupported (ErrIncremental for incremental OTAs).
func OpenSystem(r io.ReaderAt, size int64, lim Limits, open func(name string) (io.Reader, error)) (FS, SourceInfo, error) {
	return OpenSystemWords(r, size, lim, open, nil)
}

// OpenSystemWords is OpenSystem for a copy that also takes words besides Alexa (folder names such as
// COMPUTER): a TWRP backup, read in one pass, keeps their model folders too, and every word's
// pryon.manifest so the words it holds can be listed.
func OpenSystemWords(r io.ReaderAt, size int64, lim Limits, open func(name string) (io.Reader, error), words []string) (FS, SourceInfo, error) {
	wantTWRPFile := twrpWant(words)
	lim, err := normalizeExtractLimits(lim)
	if err != nil {
		return nil, SourceInfo{}, err
	}

	if r == nil {
		if open == nil {
			return nil, SourceInfo{}, fmt.Errorf("%w: nil input source", ErrFormat)
		}
		parts := []func() (io.Reader, error){
			func() (io.Reader, error) { return open("") },
		}
		rawFS, err := OpenTarStream(parts, wantTWRPFile, lim)
		if err != nil {
			return nil, SourceInfo{}, err
		}
		return finalizeSystemFS(rawFS, SourceInfo{Kind: SourceTWRPTar}, lim)
	}

	if size <= 0 {
		return nil, SourceInfo{}, fmt.Errorf("%w: invalid source size %d", ErrFormat, size)
	}

	cr := &CountingReaderAt{R: r, Max: lim.MaxReadBytes}

	headLen := size
	if headLen > openSystemSniffBytes {
		headLen = openSystemSniffBytes
	}
	head := make([]byte, int(headLen))
	if err := readExactAt(cr, head, 0); err != nil {
		return nil, SourceInfo{}, err
	}

	switch {
	case isZipMagic(head):
		return openZipSystem(cr, size, lim)

	case len(head) >= 4 && string(head[0:4]) == payloadMagic:
		return openPayloadSystem(cr, size, lim, SourceInfo{Kind: SourcePayload})

	case len(head) >= 4 && binary.LittleEndian.Uint32(head[0:4]) == sparseMagic:
		return openSparseSystem(cr, size, lim)

	case len(head) >= 4 && string(head[0:4]) == "hsqs":
		rawFS, err := OpenSquashFS(cr, size, lim)
		if err != nil {
			return nil, SourceInfo{}, err
		}
		return finalizeSystemFS(rawFS, SourceInfo{Kind: SourceRawSquashFS}, lim)

	case len(head) >= 4 && string(head[0:4]) == "sqsh":
		return nil, SourceInfo{}, fmt.Errorf("%w: big-endian SquashFS is not supported", ErrUnsupported)

	case len(head) >= 8 && string(head[0:8]) == "Salted__":
		return nil, SourceInfo{}, fmt.Errorf("%w: encrypted backup is not supported", ErrUnsupported)

	case len(head) >= 2 && head[0] == 0x1f && head[1] == 0x8b:
		return openTWRPRandomAccess(cr, size, lim, words)

	case twrpHasTarMagic(head):
		if fsys, info, ok, err := openAssistModels(cr, size, lim, words); ok {
			return fsys, info, err
		}
		return openTWRPRandomAccess(cr, size, lim, words)

	case len(head) >= 1082 && binary.LittleEndian.Uint16(head[1080:1082]) == openSystemExt4Magic:
		rawFS, err := OpenExt4(cr, size, lim)
		if err != nil {
			return nil, SourceInfo{}, err
		}
		return finalizeSystemFS(rawFS, SourceInfo{Kind: SourceRawExt4}, lim)

	case len(head) >= 1028 && binary.LittleEndian.Uint32(head[1024:1028]) == openSystemEROFSMagic:
		return nil, SourceInfo{}, fmt.Errorf("%w: EROFS filesystem is not supported", ErrUnsupported)

	default:
		return nil, SourceInfo{}, fmt.Errorf("%w: unrecognized container format", ErrFormat)
	}
}

func isZipMagic(head []byte) bool {
	if len(head) < 4 {
		return false
	}
	return (head[0] == 'P' && head[1] == 'K') &&
		((head[2] == 0x03 && head[3] == 0x04) ||
			(head[2] == 0x05 && head[3] == 0x06) ||
			(head[2] == 0x07 && head[3] == 0x08))
}

func readExactAt(r io.ReaderAt, p []byte, off int64) error {
	if len(p) == 0 {
		return nil
	}
	n, err := r.ReadAt(p, off)
	if n == len(p) && (err == nil || err == io.EOF) {
		return nil
	}
	if errors.Is(err, ErrNeedPass) || errors.Is(err, ErrLimit) {
		return err
	}
	if err == nil {
		return fmt.Errorf("%w: short read (%d of %d bytes)", ErrFormat, n, len(p))
	}
	return fmt.Errorf("%w: %v", ErrFormat, err)
}

func openImageFS(r io.ReaderAt, size int64, lim Limits) (FS, SourceKind, error) {
	if r == nil || size <= 0 {
		return nil, "", fmt.Errorf("%w: empty filesystem image", ErrFormat)
	}
	headLen := size
	if headLen > openSystemSniffBytes {
		headLen = openSystemSniffBytes
	}
	var headBuf [openSystemSniffBytes]byte
	head := headBuf[:int(headLen)]
	if err := readExactAt(r, head, 0); err != nil {
		return nil, "", err
	}

	switch {
	case len(head) >= 4 && string(head[0:4]) == "hsqs":
		fsys, err := OpenSquashFS(r, size, lim)
		return fsys, SourceRawSquashFS, err
	case len(head) >= 4 && string(head[0:4]) == "sqsh":
		return nil, "", fmt.Errorf("%w: big-endian SquashFS is not supported", ErrUnsupported)
	case len(head) >= 1082 && binary.LittleEndian.Uint16(head[1080:1082]) == openSystemExt4Magic:
		fsys, err := OpenExt4(r, size, lim)
		return fsys, SourceRawExt4, err
	case len(head) >= 1028 && binary.LittleEndian.Uint32(head[1024:1028]) == openSystemEROFSMagic:
		return nil, "", fmt.Errorf("%w: EROFS filesystem is not supported", ErrUnsupported)
	default:
		return nil, "", fmt.Errorf("%w: unrecognized filesystem inside container", ErrFormat)
	}
}

func openSparseSystem(r io.ReaderAt, size int64, lim Limits) (FS, SourceInfo, error) {
	img, imgSize, err := OpenSparse(r, size, lim)
	if err != nil {
		return nil, SourceInfo{}, err
	}
	rawFS, innerKind, err := openImageFS(img, imgSize, lim)
	if err != nil {
		return nil, SourceInfo{}, err
	}
	kind := SourceSparseExt4
	if innerKind == SourceRawSquashFS {
		kind = SourceSparseSquash
	}
	return finalizeSystemFS(rawFS, SourceInfo{Kind: kind}, lim)
}

func openPayloadSystem(r io.ReaderAt, size int64, lim Limits, info SourceInfo) (FS, SourceInfo, error) {
	img, imgSize, err := OpenPayload(r, size, lim, "system")
	if err != nil {
		if errors.Is(err, ErrUnsupported) && strings.Contains(err.Error(), "delta") {
			info.Incremental = true
			return nil, info, fmt.Errorf("%w: %v", ErrIncremental, err)
		}
		return nil, info, err
	}
	rawFS, _, err := openImageFS(img, imgSize, lim)
	if err != nil {
		return nil, info, err
	}
	return finalizeSystemFS(rawFS, info, lim)
}

func openZipSystem(r io.ReaderAt, size int64, lim Limits) (FS, SourceInfo, error) {
	zr, err := OpenZip(r, size, lim)
	if err != nil {
		return nil, SourceInfo{}, err
	}

	var info SourceInfo
	if err := readZipOTAMetadata(zr, lim, &info); err != nil {
		return nil, info, err
	}

	if pf, err := FindZipEntry(zr, "payload.bin"); err == nil {
		info.Kind = SourcePayloadZip
		pr, psize, err := OpenZipStored(r, size, pf)
		if err != nil {
			return nil, info, err
		}
		return openPayloadSystem(pr, psize, lim, info)
	}

	if _, err := FindZipEntry(zr, "system.transfer.list"); err == nil {
		info.Kind = SourceBlockOTA
		return openBlockOTAZip(zr, lim, info)
	}

	return openFileZip(zr, lim, info)
}

func readZipOTAMetadata(zr *zip.Reader, lim Limits, info *SourceInfo) error {
	if props, ok, err := readZipPropFile(zr, "META-INF/com/android/metadata", lim); err != nil {
		return err
	} else if ok {
		if otaType := props["ota-type"]; otaType != "" {
			upper := strings.ToUpper(otaType)
			if strings.Contains(upper, "INCREMENTAL") || strings.Contains(upper, "DELTA") {
				info.Incremental = true
				return fmt.Errorf("%w: OTA metadata ota-type=%s", ErrIncremental, safeDisplayValue(otaType))
			}
		}
		// The update's own target, kept apart from the system's build.prop: CheckBoard needs both
		// to name this board, so neither may stand in for the other.
		if dev := props["pre-device"]; dev != "" {
			info.OTADevice = dev
		}
		if fp := props["post-build"]; fp != "" && info.Fingerprint == "" {
			info.Fingerprint = fp
		}
		if inc := props["post-build-incremental"]; inc != "" && info.Build == "" {
			info.Build = inc
		}
	}

	if props, ok, err := readZipPropFile(zr, "ota.prop", lim); err != nil {
		return err
	} else if ok {
		applyBuildProps(props, info, false)
	}

	if props, ok, err := readZipPropFile(zr, "payload_properties.txt", lim); err != nil {
		return err
	} else if ok {
		applyBuildProps(props, info, false)
	}

	return nil
}

func readZipPropFile(zr *zip.Reader, name string, lim Limits) (map[string]string, bool, error) {
	if _, err := FindZipEntry(zr, name); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	rc, sz, err := OpenZipStream(zr, name, lim)
	if err != nil {
		return nil, false, err
	}
	defer rc.Close()

	if sz > openSystemPropMaxBytes {
		return nil, false, fmt.Errorf("%w: %s size %d exceeds limit %d", ErrLimit, name, sz, openSystemPropMaxBytes)
	}
	data, err := readBoundedPropBytes(rc, name)
	if err != nil {
		return nil, false, err
	}
	return parsePropBytes(data), true, nil
}

func openBlockOTAZip(zr *zip.Reader, lim Limits, info SourceInfo) (FS, SourceInfo, error) {
	rc, _, err := OpenZipStream(zr, "system.transfer.list", lim)
	if err != nil {
		return nil, info, err
	}
	tl, err := ParseTransferList(rc, lim)
	_ = rc.Close()
	if err != nil {
		if errors.Is(err, ErrUnsupported) && strings.Contains(err.Error(), "incremental") {
			info.Incremental = true
			return nil, info, fmt.Errorf("%w: %v", ErrIncremental, err)
		}
		return nil, info, err
	}

	if len(tl.NewRanges) == 0 {
		info.Incremental = true
		return nil, info, fmt.Errorf("%w: block OTA transfer list has no new data ranges", ErrIncremental)
	}

	var openDat func() (io.Reader, error)
	if f, err := FindZipEntry(zr, "system.new.dat.br"); err == nil {
		if f.UncompressedSize64 == 0 {
			info.Incremental = true
			return nil, info, fmt.Errorf("%w: empty system.new.dat.br", ErrIncremental)
		}
		rawOpen := func() (io.Reader, error) {
			s, _, err := OpenZipStream(zr, "system.new.dat.br", lim)
			return s, err
		}
		openDat = WrapBrotliOpenWithLimit(rawOpen, lim.MaxReadBytes)
	} else if f, err := FindZipEntry(zr, "system.new.dat"); err == nil {
		if f.UncompressedSize64 == 0 {
			info.Incremental = true
			return nil, info, fmt.Errorf("%w: empty system.new.dat", ErrIncremental)
		}
		openDat = func() (io.Reader, error) {
			s, _, err := OpenZipStream(zr, "system.new.dat", lim)
			return s, err
		}
	} else {
		info.Incremental = true
		return nil, info, fmt.Errorf("%w: block OTA is missing system.new.dat", ErrIncremental)
	}

	cacheBytes := lim.MaxMetadata
	if cacheBytes > openSystemBlockOTAMaxCache {
		cacheBytes = openSystemBlockOTAMaxCache
	}
	mp := NewMultiPassWithLimits(openDat, tl.NewRanges, tl.TotalBlocks, cacheBytes, BlockOTAMaxPasses, lim)
	if mp.initErr != nil {
		return nil, info, mp.initErr
	}

	// Reserve at least a quarter of the block cache for file data passes while giving metadata
	// prefetch (superblock, GDT, all inode tables, and all directory blocks) up to 75%.
	maxCacheBlks := mp.cacheBytes / BlockOTABlockSize
	metaCapBlks := (maxCacheBlks * 3) / 4
	if metaCapBlks < 2 && maxCacheBlks >= 2 {
		metaCapBlks = 2
	}

	// Pass 1: fetch superblock, group descriptors, and all inode tables (or SquashFS metadata).
	if err := ext4PrefetchBlockOTAPass1(mp, lim, metaCapBlks); err != nil {
		return nil, info, err
	}

	var rawFS FS
	err = mp.Run(func(ra io.ReaderAt) error {
		f, _, err := openImageFS(ra, mp.Size(), lim)
		if err != nil {
			return err
		}
		rawFS = f
		return nil
	})
	if err != nil {
		return nil, info, err
	}

	// Pass 2: for ext4, fetch all directory blocks (plus any extent/indirect index blocks)
	// and slow symlinks so path resolution and directory listings need no further passes.
	if e, ok := rawFS.(*ext4FS); ok {
		if err := e.prefetchBlockOTADirsAndSymlinks(mp, metaCapBlks); err != nil {
			return nil, info, err
		}
	}
	mp.pinCached()

	mpFS := &multiPassFS{
		mp:  mp,
		raw: rawFS,
	}
	fsys, outInfo, err := finalizeSystemFS(mpFS, info, lim)
	if err != nil {
		return nil, outInfo, err
	}
	// Direct FS reads outside Stage's batched pass plan are unbatched across distinct files; allow
	// a higher bounded cap here while OpenSystem and Stage stay within BlockOTAMaxPasses.
	mp.setMaxPasses(openSystemBlockOTADirectMaxPasses)
	return fsys, outInfo, nil
}

func openFileZip(zr *zip.Reader, lim Limits, info SourceInfo) (FS, SourceInfo, error) {
	hasPatch := false
	hasBuildProp := false
	for _, f := range zr.File {
		norm, _, err := zipNormalizePath(f.Name, lim.MaxDepth)
		if err != nil {
			continue
		}
		if norm == "build.prop" || norm == "system/build.prop" {
			hasBuildProp = true
		}
		if norm == "system.patch.dat" || norm == "patch" || strings.HasPrefix(norm, "patch/") {
			hasPatch = true
		}
	}

	if hasPatch && !hasBuildProp {
		info.Incremental = true
		return nil, info, fmt.Errorf("%w: zip contains patch data without a full system tree", ErrIncremental)
	}
	if !hasBuildProp {
		return nil, info, fmt.Errorf("%w: zip does not contain a system image or build.prop", ErrFormat)
	}

	zfs, err := newZipFS(zr, lim)
	if err != nil {
		return nil, info, err
	}
	info.Kind = SourceFileZip
	return finalizeSystemFS(zfs, info, lim)
}

// twrpWant selects regular files to retain when scanning a TWRP tar backup in one pass, for a copy
// taking words besides Alexa.
func twrpWant(words []string) func(norm string) bool {
	isModel := twrpModelPath(words)
	return func(norm string) bool {
		p := strings.TrimPrefix(norm, "system/")
		if p == "build.prop" || p == "bin/linker" || strings.HasPrefix(p, "bin/linker") {
			return true
		}
		if strings.HasPrefix(p, "lib/") {
			return true
		}
		return isModel(p)
	}
}

// twrpModelPath is whether a path under the system root is a keyword model file a copy keeps: anything
// in an Alexa folder or in the folder of a word asked for, and any word's pryon.manifest (one small file
// per word and language, so the words the backup holds can be listed).
func twrpModelPath(words []string) func(p string) bool {
	return func(p string) bool {
		rest, ok := strings.CutPrefix(p, "local/models/keyword/")
		if !ok {
			return false
		}
		_, afterLoc, ok := strings.Cut(rest, "/")
		if !ok {
			return false
		}
		if afterLoc == "ALEXA" || strings.HasPrefix(afterLoc, "ALEXA/") || strings.HasPrefix(afterLoc, "ALEXA.") {
			return true
		}
		word, inner, ok := strings.Cut(afterLoc, "/")
		if !ok {
			return false
		}
		if inner == "pryon.manifest" && keywords.ValidWord(word) {
			return true
		}
		return slices.Contains(words, word)
	}
}

func openTWRPRandomAccess(r io.ReaderAt, size int64, lim Limits, words []string) (FS, SourceInfo, error) {
	wantTWRPFile := twrpWant(words)
	openPart := func() (io.Reader, error) {
		return io.NewSectionReader(r, 0, size), nil
	}
	parts := []func() (io.Reader, error){openPart}

	rawFS, err := OpenTarStream(parts, wantTWRPFile, lim)
	if err == nil {
		return finalizeSystemFS(rawFS, SourceInfo{Kind: SourceTWRPTar}, lim)
	}

	// If retaining all of lib/ exceeded MaxMetadata on a large Fire OS backup, fall back to a
	// narrow closure scan that keeps only build.prop, bin/linker*, ALEXA models, and the Pryon
	// libraries plus their DT_NEEDED closure.
	if errors.Is(err, ErrLimit) && strings.Contains(err.Error(), "MaxMetadata") {
		rawFS, narrowErr := openTWRPNarrow(openPart, lim, words, isStartLibName)
		if errors.Is(narrowErr, ErrLimit) {
			// Without the libraries only a model set may need: they never cost the engine its copy.
			rawFS, narrowErr = openTWRPNarrow(openPart, lim, words, isSeedLibName)
		}
		if narrowErr != nil {
			return nil, SourceInfo{}, narrowErr
		}
		return finalizeSystemFS(rawFS, SourceInfo{Kind: SourceTWRPTar}, lim)
	}

	return nil, SourceInfo{}, err
}

func openTWRPNarrow(openPart func() (io.Reader, error), lim Limits, words []string, start func(name string) bool) (FS, error) {
	wantedLibs := make(map[string]bool)
	isTWRPModelPath := twrpModelPath(words)
	parts := []func() (io.Reader, error){openPart}

	wantFn := func(norm string) bool {
		p := strings.TrimPrefix(norm, "system/")
		if p == "build.prop" || p == "bin/linker" || strings.HasPrefix(p, "bin/linker") {
			return true
		}
		if isTWRPModelPath(p) {
			return true
		}
		if strings.HasPrefix(p, "lib/") {
			base := strings.TrimPrefix(p, "lib/")
			if !strings.Contains(base, "/") {
				if start(base) || wantedLibs[base] {
					return true
				}
			}
		}
		return false
	}

	for pass := 0; pass < openSystemTWRPMaxClosurePasses; pass++ {
		rawFS, err := OpenTarStream(parts, wantFn, lim)
		if err != nil {
			return nil, err
		}

		sysFS := rawFS
		if _, err := rawFS.Lstat("build.prop"); errors.Is(err, ErrNotFound) {
			if sysEnt, sErr := rawFS.Lstat("system"); sErr == nil && sysEnt.Mode.IsDir() {
				if _, bpErr := rawFS.Lstat("system/build.prop"); bpErr == nil {
					sysFS = newSubFS(rawFS, "system", lim)
				}
			}
		}

		entries, err := sysFS.ReadDir("lib")
		if err != nil {
			return rawFS, nil
		}

		// Discover any symlink targets or DT_NEEDED dependencies missing from the retained set.
		added := false
		for _, e := range entries {
			if !start(e.Name) && !wantedLibs[e.Name] {
				continue
			}
			libRel := path.Join("lib", e.Name)
			if e.Mode&fs.ModeSymlink != 0 {
				if target, lErr := sysFS.Readlink(libRel); lErr == nil {
					if base, ok := twrpSymlinkLibTarget(target); ok && !wantedLibs[base] {
						wantedLibs[base] = true
						added = true
					}
				}
			}
			resolved, ent, err := resolveInFS(sysFS, libRel, lim.MaxDepth, lim.MaxSymlinks)
			if err != nil || !ent.Mode.IsRegular() {
				continue
			}
			if strings.HasPrefix(resolved, "lib/") {
				base := strings.TrimPrefix(resolved, "lib/")
				if isSafeStageBaseName(base) && !wantedLibs[base] {
					wantedLibs[base] = true
					added = true
				}
			}
			rc, err := sysFS.Open(resolved)
			if err != nil {
				continue
			}
			data, readErr := io.ReadAll(io.LimitReader(rc, lim.MaxFileSize+1))
			if c, ok := rc.(io.Closer); ok {
				_ = c.Close()
			}
			if readErr != nil || int64(len(data)) > lim.MaxFileSize {
				continue
			}
			needed, err := inspectELFNeededBytes(data, openSystemMaxELFNeeded)
			if err != nil {
				continue
			}
			for _, dep := range needed {
				if isSafeStageBaseName(dep) && !wantedLibs[dep] {
					wantedLibs[dep] = true
					added = true
				}
			}
		}

		if !added {
			return rawFS, nil
		}
	}

	return nil, fmt.Errorf("%w: TWRP library closure exceeded %d passes", ErrLimit, openSystemTWRPMaxClosurePasses)
}

// isStartLibName is whether a library in lib/ is copied without another's DT_NEEDED naming it: the engine's
// own, and those a model set has it open (keywords.ModelLib).
func isStartLibName(name string) bool {
	return isSeedLibName(name) || isSafeStageBaseName(name) && keywords.ModelLib(name)
}

func isSeedLibName(name string) bool {
	if !isSafeStageBaseName(name) {
		return false
	}
	return name == "libPryonDetector.so" ||
		(strings.HasPrefix(name, "libpryon") && strings.HasSuffix(name, ".so"))
}

// twrpSymlinkLibTarget returns the target basename when a symlink inside lib/ points to another
// regular file inside lib/ (relative or /system/lib/...).
func twrpSymlinkLibTarget(target string) (string, bool) {
	if target == "" || strings.ContainsRune(target, 0) || strings.ContainsRune(target, '\\') {
		return "", false
	}
	var cleaned string
	if strings.HasPrefix(target, "/") {
		trimmed := strings.TrimPrefix(target, "/")
		if !strings.HasPrefix(trimmed, "system/") {
			return "", false
		}
		cleaned = path.Clean(strings.TrimPrefix(trimmed, "system/"))
	} else {
		cleaned = path.Clean(path.Join("lib", target))
	}
	if !strings.HasPrefix(cleaned, "lib/") {
		return "", false
	}
	base := strings.TrimPrefix(cleaned, "lib/")
	if !isSafeStageBaseName(base) {
		return "", false
	}
	return base, true
}

// finalizeSystemFS enters system/ when the image uses a system-as-root layout and populates
// SourceInfo from build.prop when present.
func finalizeSystemFS(rawFS FS, info SourceInfo, lim Limits) (FS, SourceInfo, error) {
	fsys := rawFS

	_, err := rawFS.Lstat("build.prop")
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, info, err
	}
	if errors.Is(err, ErrNotFound) {
		sysEnt, sysErr := rawFS.Lstat("system")
		if sysErr != nil && !errors.Is(sysErr, ErrNotFound) {
			return nil, info, sysErr
		}
		if sysErr == nil && sysEnt.Mode.IsDir() {
			_, bpErr := rawFS.Lstat("system/build.prop")
			if bpErr != nil && !errors.Is(bpErr, ErrNotFound) {
				return nil, info, bpErr
			}
			if bpErr == nil {
				fsys = newSubFS(rawFS, "system", lim)
				info.SystemRoot = true
			}
		}
	}

	if err := readSystemBuildProp(fsys, lim, &info); err != nil {
		return nil, info, err
	}
	return fsys, info, nil
}

func readSystemBuildProp(fsys FS, lim Limits, info *SourceInfo) error {
	resolved, ent, err := resolveInFS(fsys, "build.prop", lim.MaxDepth, lim.MaxSymlinks)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		return err
	}
	if !ent.Mode.IsRegular() {
		return fmt.Errorf("%w: build.prop is not a regular file", ErrFormat)
	}
	if ent.Size > openSystemPropMaxBytes {
		return fmt.Errorf("%w: build.prop size %d exceeds limit %d", ErrLimit, ent.Size, openSystemPropMaxBytes)
	}
	rc, err := fsys.Open(resolved)
	if err != nil {
		return err
	}
	if c, ok := rc.(io.Closer); ok {
		defer c.Close()
	}
	data, err := readBoundedPropBytes(rc, "build.prop")
	if err != nil {
		return err
	}
	applyBuildProps(parsePropBytes(data), info, true)
	return nil
}

func readBoundedPropBytes(r io.Reader, name string) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, openSystemPropMaxBytes+1))
	if err != nil {
		if errors.Is(err, ErrLimit) || errors.Is(err, ErrFormat) || errors.Is(err, ErrUnsupported) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: read %s: %v", ErrFormat, name, err)
	}
	if len(data) > openSystemPropMaxBytes {
		return nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrLimit, name, openSystemPropMaxBytes)
	}
	return data, nil
}

func parsePropBytes(data []byte) map[string]string {
	props := make(map[string]string)
	for len(data) > 0 {
		var lineBytes []byte
		if idx := bytes.IndexByte(data, '\n'); idx >= 0 {
			lineBytes = data[:idx]
			data = data[idx+1:]
		} else {
			lineBytes = data
			data = nil
		}
		line := strings.TrimSpace(string(lineBytes))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k == "" || strings.ContainsRune(k, 0) || strings.ContainsRune(v, 0) {
			continue
		}
		if len(v) > openSystemMaxPropValueLen {
			v = v[:openSystemMaxPropValueLen]
		}
		switch k {
		case "ro.product.device",
			"ro.build.product",
			"ro.product.name",
			"ro.build.version.incremental",
			"ro.build.display.id",
			"ro.build.fingerprint",
			"pre-device",
			"post-build",
			"post-build-incremental",
			"ota-type":
			props[k] = v
		}
	}
	return props
}

func applyBuildProps(props map[string]string, info *SourceInfo, override bool) {
	dev := props["ro.product.device"]
	if dev == "" {
		dev = props["ro.build.product"]
	}
	if dev == "" {
		dev = props["ro.product.name"]
	}
	if dev != "" && (override || info.Device == "") {
		info.Device = dev
	}

	if disp := props["ro.build.display.id"]; disp != "" && (override || info.DisplayID == "") {
		info.DisplayID = disp
	}

	build := props["ro.build.version.incremental"]
	if build == "" {
		build = props["ro.build.display.id"]
	}
	if build != "" && (override || info.Build == "") {
		info.Build = build
	}

	if fp := props["ro.build.fingerprint"]; fp != "" && (override || info.Fingerprint == "") {
		info.Fingerprint = fp
	}
}

// subFS views a subdirectory (prefix, e.g. "system") of an underlying FS as the root while
// resolving every path and symlink component-by-component so nothing can escape prefix.
type subFS struct {
	inner  FS
	prefix string
	lim    Limits
}

func newSubFS(inner FS, prefix string, lim Limits) *subFS {
	return &subFS{
		inner:  inner,
		prefix: strings.Trim(prefix, "/"),
		lim:    lim,
	}
}

func (s *subFS) joinPrefix(comps []string) string {
	if len(comps) == 0 {
		return s.prefix
	}
	return s.prefix + "/" + strings.Join(comps, "/")
}

func (s *subFS) resolve(rel string, followFinal bool) (string, Entry, error) {
	if strings.ContainsRune(rel, 0) || strings.ContainsRune(rel, '\\') {
		return "", Entry{}, fmt.Errorf("%w: invalid path %q", ErrFormat, rel)
	}
	var queue []string
	trimmed := strings.TrimPrefix(rel, "/")
	if trimmed != "" && trimmed != "." {
		for _, part := range strings.Split(trimmed, "/") {
			if part == "" || part == "." {
				continue
			}
			queue = append(queue, part)
		}
	}

	var cur []string
	steps := 0
	symlinks := 0
	maxQueue := s.lim.MaxDepth * 4
	if maxQueue < 64 {
		maxQueue = 64
	}

	for len(queue) > 0 {
		comp := queue[0]
		queue = queue[1:]

		steps++
		if steps > s.lim.MaxDepth {
			return "", Entry{}, fmt.Errorf("%w: path depth exceeds limit %d", ErrLimit, s.lim.MaxDepth)
		}
		if comp == "" || comp == "." {
			continue
		}
		if comp == ".." {
			if len(cur) == 0 {
				return "", Entry{}, fmt.Errorf("%w: path escapes system root", ErrFormat)
			}
			cur = cur[:len(cur)-1]
			continue
		}

		cand := make([]string, len(cur)+1)
		copy(cand, cur)
		cand[len(cur)] = comp
		fullPath := s.joinPrefix(cand)

		ent, err := s.inner.Lstat(fullPath)
		if err != nil {
			return "", Entry{}, err
		}

		isFinal := len(queue) == 0
		if ent.Mode&fs.ModeSymlink != 0 && (followFinal || !isFinal) {
			symlinks++
			if symlinks > s.lim.MaxSymlinks {
				return "", Entry{}, fmt.Errorf("%w: symlink hops exceed limit %d", ErrLimit, s.lim.MaxSymlinks)
			}
			target, err := s.inner.Readlink(fullPath)
			if err != nil {
				return "", Entry{}, err
			}
			if target == "" || strings.ContainsRune(target, 0) || strings.ContainsRune(target, '\\') {
				return "", Entry{}, fmt.Errorf("%w: invalid symlink target %q", ErrFormat, target)
			}
			if strings.HasPrefix(target, "/") {
				tTrim := strings.TrimPrefix(target, "/")
				if tTrim == s.prefix {
					cur = nil
				} else if strings.HasPrefix(tTrim, s.prefix+"/") {
					cur = nil
					rest := strings.TrimPrefix(tTrim, s.prefix+"/")
					tComps := strings.Split(rest, "/")
					if len(tComps)+len(queue) > maxQueue {
						return "", Entry{}, fmt.Errorf("%w: symlink expansion exceeds depth limit", ErrLimit)
					}
					queue = append(tComps, queue...)
				} else {
					return "", Entry{}, fmt.Errorf("%w: symlink %q escapes system root to %q", ErrFormat, strings.Join(cand, "/"), target)
				}
			} else {
				tComps := strings.Split(target, "/")
				if len(tComps)+len(queue) > maxQueue {
					return "", Entry{}, fmt.Errorf("%w: symlink expansion exceeds depth limit", ErrLimit)
				}
				queue = append(tComps, queue...)
			}
			continue
		}

		cur = cand
		if isFinal {
			return fullPath, ent, nil
		}
		if !ent.Mode.IsDir() {
			return "", Entry{}, fmt.Errorf("%w: %q is not a directory", ErrNotFound, strings.Join(cur, "/"))
		}
	}

	fullPath := s.joinPrefix(cur)
	ent, err := s.inner.Lstat(fullPath)
	if err != nil {
		return "", Entry{}, err
	}
	return fullPath, ent, nil
}

func (s *subFS) Lstat(p string) (Entry, error) {
	_, ent, err := s.resolve(p, false)
	return ent, err
}

func (s *subFS) Readlink(p string) (string, error) {
	full, ent, err := s.resolve(p, false)
	if err != nil {
		return "", err
	}
	if ent.Mode&fs.ModeSymlink == 0 {
		return "", fmt.Errorf("%w: %q is not a symlink", ErrFormat, p)
	}
	return s.inner.Readlink(full)
}

func (s *subFS) ReadDir(p string) ([]Entry, error) {
	full, ent, err := s.resolve(p, true)
	if err != nil {
		return nil, err
	}
	if !ent.Mode.IsDir() {
		return nil, fmt.Errorf("%w: %q is not a directory", ErrFormat, p)
	}
	return s.inner.ReadDir(full)
}

func (s *subFS) Open(p string) (io.Reader, error) {
	full, ent, err := s.resolve(p, true)
	if err != nil {
		return nil, err
	}
	if !ent.Mode.IsRegular() {
		return nil, fmt.Errorf("%w: %q is not a regular file", ErrFormat, p)
	}
	return s.inner.Open(full)
}

// multiPassFS wraps an FS backed by a MultiPass block OTA reader so FS calls and file reads
// automatically trigger stream passes on ErrNeedPass within MultiPass's pass and cache limits.
type multiPassFS struct {
	mp  *MultiPass
	raw FS
}

func (m *multiPassFS) run(fn func() error) error {
	return m.mp.Run(func(io.ReaderAt) error {
		return fn()
	})
}

func (m *multiPassFS) Lstat(p string) (Entry, error) {
	var ent Entry
	err := m.run(func() error {
		var err error
		ent, err = m.raw.Lstat(p)
		return err
	})
	return ent, err
}

func (m *multiPassFS) ReadDir(p string) ([]Entry, error) {
	var entries []Entry
	err := m.run(func() error {
		var err error
		entries, err = m.raw.ReadDir(p)
		return err
	})
	return entries, err
}

func (m *multiPassFS) Readlink(p string) (string, error) {
	var target string
	err := m.run(func() error {
		var err error
		target, err = m.raw.Readlink(p)
		return err
	})
	return target, err
}

func (m *multiPassFS) Open(p string) (io.Reader, error) {
	var inner io.Reader
	err := m.run(func() error {
		var err error
		inner, err = m.raw.Open(p)
		return err
	})
	if err != nil {
		return nil, err
	}
	_, isExt4 := m.raw.(*ext4FS)
	return &multiPassFileReader{
		fs:     m,
		path:   p,
		inner:  inner,
		isExt4: isExt4,
	}, nil
}

type multiPassBatchItem struct {
	rawPath string
	run     func() error
}

// runDataBatch fetches the file data blocks for all items in as few stream passes as possible
// (normally one pass for the whole batch), chunking only if the batch exceeds the unpinned block
// cache budget, and executes each item's callback while its blocks are cached.
func (m *multiPassFS) runDataBatch(items []multiPassBatchItem, dropBefore bool) error {
	if len(items) == 0 {
		return nil
	}
	if dropBefore {
		m.mp.dropUnpinned()
	}

	e, isExt4 := m.raw.(*ext4FS)
	if !isExt4 {
		for _, it := range items {
			if err := it.run(); err != nil {
				return err
			}
		}
		return nil
	}

	// Collect physical OTA block ranges for all items; if any file has extent depth > 0 or
	// indirect blocks, batch all missing index blocks across the wave into a single pass.
	fileRanges := make([][][2]int64, len(items))
	for iter := 0; iter <= ext4MaxExtentDepth; iter++ {
		needMeta := false
		for i, it := range items {
			ranges, need := e.collectFileOTARanges(m.mp, it.rawPath)
			fileRanges[i] = ranges
			if need {
				needMeta = true
			}
		}
		if !needMeta || !m.mp.hasWanted() {
			break
		}
		if err := m.mp.runPass(); err != nil {
			return err
		}
	}

	maxBlks := m.mp.cacheBytes / BlockOTABlockSize
	for start := 0; start < len(items); {
		if start > 0 {
			m.mp.dropUnpinned()
		}
		end := start
		for end < len(items) {
			needBlks := m.mp.countNewCoveredBlocks(fileRanges[end])
			avail := m.mp.availCacheBlocks()
			if end > start && needBlks > avail {
				break
			}
			for _, rg := range fileRanges[end] {
				_, capped := m.mp.queueCoveredRange(rg[0], rg[1], maxBlks)
				if capped {
					break
				}
			}
			end++
		}
		if m.mp.hasWanted() {
			if err := m.mp.runPass(); err != nil {
				return err
			}
		}
		for i := start; i < end; i++ {
			if err := items[i].run(); err != nil {
				return err
			}
		}
		start = end
	}
	return nil
}

func unwrapMultiPass(fsys FS) (*multiPassFS, string) {
	switch f := fsys.(type) {
	case *multiPassFS:
		return f, ""
	case *subFS:
		if mp, ok := f.inner.(*multiPassFS); ok {
			return mp, f.prefix
		}
	}
	return nil, ""
}

type multiPassFileReader struct {
	fs     *multiPassFS
	path   string
	inner  io.Reader
	pos    int64
	isExt4 bool
}

func (r *multiPassFileReader) ensureOpen() error {
	for r.inner == nil {
		var next io.Reader
		err := r.fs.run(func() error {
			var err error
			next, err = r.fs.raw.Open(r.path)
			return err
		})
		if err != nil {
			return err
		}
		if r.pos > 0 {
			n, copyErr := io.CopyN(io.Discard, next, r.pos)
			if errors.Is(copyErr, ErrNeedPass) {
				if err := r.fs.mp.runPass(); err != nil {
					return err
				}
				continue
			}
			if copyErr != nil || n != r.pos {
				if copyErr != nil {
					return copyErr
				}
				return fmt.Errorf("%w: short seek on %q", ErrFormat, r.path)
			}
		}
		r.inner = next
	}
	return nil
}

func (r *multiPassFileReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		if err := r.ensureOpen(); err != nil {
			return 0, err
		}
		n, err := r.inner.Read(p)
		if n > 0 {
			r.pos += int64(n)
		}
		if errors.Is(err, ErrNeedPass) {
			// SquashFS readers mutate block cursors before ReadAt fails, so reopen and advance
			// to r.pos after fetching the missing blocks. ext4FileReader does not advance r.pos
			// on ErrNeedPass and can be retried in place; prefetch its remaining physical blocks
			// before the pass so sequential reads (e.g. io.Copy) do not spend one pass per chunk.
			if er, ok := r.inner.(*ext4FileReader); ok {
				r.prefetchExt4Remaining(er)
			} else if !r.isExt4 {
				r.inner = nil
			}
			if passErr := r.fs.mp.runPass(); passErr != nil {
				return n, passErr
			}
			if n > 0 {
				return n, nil
			}
			continue
		}
		return n, err
	}
}

func (r *multiPassFileReader) prefetchExt4Remaining(er *ext4FileReader) {
	mp := r.fs.mp
	minMetaBlks := (int64(er.fs.blockSize) + BlockOTABlockSize - 1) / BlockOTABlockSize
	if mp.availCacheBlocks() < minMetaBlks {
		return
	}
	ranges, _ := er.collectRemainingOTARanges(mp)
	maxBlks := mp.cacheBytes / BlockOTABlockSize
	for _, rg := range ranges {
		_, capped := mp.queueCoveredRange(rg[0], rg[1], maxBlks)
		if capped {
			break
		}
	}
}

// zipFS implements FS over a file-based OTA zip archive without decompressing regular file bodies
// into RAM until Open is called.
type zipFS struct {
	zr   *zip.Reader
	root *zipNode
	lim  Limits
}

type zipNode struct {
	name     string
	mode     fs.FileMode
	size     int64
	file     *zip.File
	target   string
	children map[string]*zipNode
}

func (n *zipNode) setChild(name string, child *zipNode) {
	if n.children == nil {
		n.children = make(map[string]*zipNode)
	}
	n.children[name] = child
}

func zipNormalizePath(raw string, maxDepth int) (string, []string, error) {
	if strings.ContainsRune(raw, 0) || strings.ContainsRune(raw, '\\') {
		return "", nil, fmt.Errorf("%w: invalid zip path %q", ErrFormat, raw)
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
	parts := strings.Split(p, "/")
	var comps []string
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			return "", nil, fmt.Errorf("%w: path traversal in zip entry %q", ErrFormat, raw)
		}
		comps = append(comps, part)
		if len(comps) > maxDepth {
			return "", nil, fmt.Errorf("%w: zip entry depth exceeds limit %d", ErrLimit, maxDepth)
		}
	}
	return strings.Join(comps, "/"), comps, nil
}

func newZipFS(zr *zip.Reader, lim Limits) (*zipFS, error) {
	root := &zipNode{
		name: ".",
		mode: fs.ModeDir | 0o755,
	}
	var usedMeta int64
	charge := func(delta int64) error {
		if delta <= 0 {
			return nil
		}
		next, ok := containerAddInt64(usedMeta, delta)
		if !ok || next > lim.MaxMetadata {
			return fmt.Errorf("%w: zip tree metadata exceeds limit %d", ErrLimit, lim.MaxMetadata)
		}
		usedMeta = next
		return nil
	}

	ensureParents := func(comps []string) (*zipNode, error) {
		cur := root
		for _, comp := range comps {
			child, ok := cur.children[comp]
			if ok {
				if !child.mode.IsDir() {
					return nil, fmt.Errorf("%w: zip path conflict at %q", ErrFormat, comp)
				}
				cur = child
				continue
			}
			if len(cur.children) >= lim.MaxDirEntries {
				return nil, fmt.Errorf("%w: zip directory exceeds MaxDirEntries (%d)", ErrLimit, lim.MaxDirEntries)
			}
			if err := charge(int64(len(comp)) + openSystemZipNodeOverhead); err != nil {
				return nil, err
			}
			dir := &zipNode{
				name: comp,
				mode: fs.ModeDir | 0o755,
			}
			cur.setChild(comp, dir)
			cur = dir
		}
		return cur, nil
	}

	for _, f := range zr.File {
		_, comps, err := zipNormalizePath(f.Name, lim.MaxDepth)
		if err != nil {
			return nil, err
		}
		if len(comps) == 0 {
			continue
		}

		mode := f.Mode()
		isDir := f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/") || mode.IsDir()
		isSymlink := !isDir && (mode&fs.ModeSymlink != 0)

		parent, err := ensureParents(comps[:len(comps)-1])
		if err != nil {
			return nil, err
		}
		base := comps[len(comps)-1]

		if isDir {
			if existing, ok := parent.children[base]; ok {
				if !existing.mode.IsDir() {
					return nil, fmt.Errorf("%w: zip directory conflicts with file %q", ErrFormat, f.Name)
				}
				continue
			}
			if len(parent.children) >= lim.MaxDirEntries {
				return nil, fmt.Errorf("%w: zip directory exceeds MaxDirEntries (%d)", ErrLimit, lim.MaxDirEntries)
			}
			if err := charge(int64(len(base)) + openSystemZipNodeOverhead); err != nil {
				return nil, err
			}
			parent.setChild(base, &zipNode{
				name: base,
				mode: fs.ModeDir | 0o755,
			})
			continue
		}

		if existing, ok := parent.children[base]; ok {
			if existing.mode.IsDir() {
				return nil, fmt.Errorf("%w: zip file conflicts with directory %q", ErrFormat, f.Name)
			}
		} else {
			if len(parent.children) >= lim.MaxDirEntries {
				return nil, fmt.Errorf("%w: zip directory exceeds MaxDirEntries (%d)", ErrLimit, lim.MaxDirEntries)
			}
			if err := charge(int64(len(base)) + openSystemZipNodeOverhead); err != nil {
				return nil, err
			}
		}

		if isSymlink {
			if f.UncompressedSize64 > twrpMaxSymlinkLen || f.UncompressedSize64 > uint64(lim.MaxMetadata) {
				return nil, fmt.Errorf("%w: zip symlink %q target exceeds limit", ErrLimit, f.Name)
			}
			rc, _, err := OpenZipEntry(zr, f.Name, lim)
			if err != nil {
				return nil, err
			}
			targetBytes, readErr := io.ReadAll(io.LimitReader(rc, twrpMaxSymlinkLen+1))
			_ = rc.Close()
			if readErr != nil {
				return nil, readErr
			}
			target := string(targetBytes)
			if target == "" || strings.ContainsRune(target, 0) || strings.ContainsRune(target, '\\') {
				return nil, fmt.Errorf("%w: invalid zip symlink target for %q", ErrFormat, f.Name)
			}
			if err := charge(int64(len(target))); err != nil {
				return nil, err
			}
			parent.setChild(base, &zipNode{
				name:   base,
				mode:   fs.ModeSymlink | 0o777,
				size:   int64(len(target)),
				target: target,
			})
			continue
		}

		nodeMode := mode & fs.ModePerm
		if mode&fs.ModeType != 0 {
			nodeMode = mode
		}
		parent.setChild(base, &zipNode{
			name: base,
			mode: nodeMode,
			size: int64(f.UncompressedSize64),
			file: f,
		})
	}

	return &zipFS{
		zr:   zr,
		root: root,
		lim:  lim,
	}, nil
}

func (z *zipFS) resolve(p string, followFinal bool) (*zipNode, error) {
	if strings.ContainsRune(p, 0) || strings.ContainsRune(p, '\\') {
		return nil, fmt.Errorf("%w: invalid path %q", ErrFormat, p)
	}
	trimmed := strings.TrimPrefix(p, "/")
	var queue []string
	if trimmed != "" && trimmed != "." {
		for _, part := range strings.Split(trimmed, "/") {
			if part == "" || part == "." {
				continue
			}
			queue = append(queue, part)
		}
	}

	stack := []*zipNode{z.root}
	steps := 0
	symlinks := 0
	maxQueue := z.lim.MaxDepth * 4
	if maxQueue < 64 {
		maxQueue = 64
	}

	for len(queue) > 0 {
		comp := queue[0]
		queue = queue[1:]

		steps++
		if steps > z.lim.MaxDepth {
			return nil, fmt.Errorf("%w: path depth exceeds limit %d", ErrLimit, z.lim.MaxDepth)
		}
		if comp == "" || comp == "." {
			continue
		}
		if comp == ".." {
			if len(stack) <= 1 {
				return nil, fmt.Errorf("%w: path escapes root", ErrFormat)
			}
			stack = stack[:len(stack)-1]
			continue
		}

		cur := stack[len(stack)-1]
		if !cur.mode.IsDir() {
			return nil, fmt.Errorf("%w: %q is not a directory", ErrNotFound, cur.name)
		}
		child, ok := cur.children[comp]
		if !ok {
			return nil, fmt.Errorf("%w: %q", ErrNotFound, p)
		}

		isFinal := len(queue) == 0
		if child.mode&fs.ModeSymlink != 0 && (followFinal || !isFinal) {
			symlinks++
			if symlinks > z.lim.MaxSymlinks {
				return nil, fmt.Errorf("%w: symlink hops exceed limit %d", ErrLimit, z.lim.MaxSymlinks)
			}
			target := child.target
			if strings.HasPrefix(target, "/") {
				stack = stack[:1]
				target = strings.TrimPrefix(target, "/")
			}
			var tComps []string
			if target != "" {
				tComps = strings.Split(target, "/")
			}
			if len(tComps)+len(queue) > maxQueue {
				return nil, fmt.Errorf("%w: symlink expansion exceeds depth limit", ErrLimit)
			}
			queue = append(tComps, queue...)
			continue
		}

		stack = append(stack, child)
	}

	return stack[len(stack)-1], nil
}

func (z *zipFS) Lstat(p string) (Entry, error) {
	n, err := z.resolve(p, false)
	if err != nil {
		return Entry{}, err
	}
	return Entry{Name: n.name, Mode: n.mode, Size: n.size}, nil
}

func (z *zipFS) Readlink(p string) (string, error) {
	n, err := z.resolve(p, false)
	if err != nil {
		return "", err
	}
	if n.mode&fs.ModeSymlink == 0 {
		return "", fmt.Errorf("%w: %q is not a symlink", ErrFormat, p)
	}
	return n.target, nil
}

func (z *zipFS) ReadDir(p string) ([]Entry, error) {
	n, err := z.resolve(p, true)
	if err != nil {
		return nil, err
	}
	if !n.mode.IsDir() {
		return nil, fmt.Errorf("%w: %q is not a directory", ErrFormat, p)
	}
	out := make([]Entry, 0, len(n.children))
	for _, c := range n.children {
		out = append(out, Entry{Name: c.name, Mode: c.mode, Size: c.size})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (z *zipFS) Open(p string) (io.Reader, error) {
	n, err := z.resolve(p, true)
	if err != nil {
		return nil, err
	}
	if !n.mode.IsRegular() || n.file == nil {
		return nil, fmt.Errorf("%w: %q is not a regular file", ErrFormat, p)
	}
	rc, _, err := OpenZipEntry(z.zr, n.file.Name, z.lim)
	return rc, err
}

// inspectELFNeededBytes parses DT_NEEDED library names from raw ELF bytes using
// the bounded ELF reader.
func inspectELFNeededBytes(data []byte, maxEntries int) ([]string, error) {
	info, err := InspectELFBytes(data, maxEntries)
	if err != nil {
		return nil, err
	}
	return info.Needed, nil
}
