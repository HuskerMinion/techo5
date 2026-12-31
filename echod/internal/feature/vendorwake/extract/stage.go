package extract

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/keywords"
)

const (
	stageRequiredLocale  = "en-US"
	stageKeywordWord     = "ALEXA"
	stageMaxLocalesInput = 256
	stageCopyBufSize     = 32 * 1024
)

// StageLimits bounds what Stage may copy into the staging directory.
// A zero-value StageLimits selects DefaultStageLimits. Negative values in any field are rejected
// with ErrLimit; in a non-zero StageLimits, explicit zero fields are honored.
type StageLimits struct {
	MaxLibs       int   // maximum libraries staged (seed Pryon libs + DT_NEEDED closure)
	MaxBytes      int64 // maximum total bytes written across all staged files
	MaxModelFiles int   // maximum ALEXA keyword model files staged across all locales
	MaxModelDepth int   // maximum subdirectory depth under each ALEXA directory
	MaxSymlinks   int   // maximum symlinks followed per path resolution inside the source FS
	MaxDepth      int   // maximum path components walked per path resolution inside the source FS
}

// DefaultStageLimits returns limits matching vendorwake.Adopt's caps on a 1 GB Echo unit.
func DefaultStageLimits() StageLimits {
	return StageLimits{
		MaxLibs:       64,
		MaxBytes:      80 << 20, // 80 MiB
		MaxModelFiles: 400,
		MaxModelDepth: 8,
		MaxSymlinks:   8,
		MaxDepth:      40,
	}
}

func normalizeStageLimits(lim StageLimits) (StageLimits, error) {
	if lim == (StageLimits{}) {
		return DefaultStageLimits(), nil
	}
	if lim.MaxLibs < 0 || lim.MaxBytes < 0 || lim.MaxModelFiles < 0 ||
		lim.MaxModelDepth < 0 || lim.MaxSymlinks < 0 || lim.MaxDepth < 0 {
		return StageLimits{}, fmt.Errorf("%w: negative stage limit", ErrLimit)
	}
	return lim, nil
}

// Staged summarizes the files Stage wrote into dst.
type Staged struct {
	Files      int            // total regular files written (build.prop, bin/linker, libs, models)
	Libs       int            // libraries written under lib/
	ModelFiles int            // model files written under local/models/keyword/*/ALEXA/
	Bytes      int64          // total bytes written across all staged files
	Locales    []string       // locales Alexa was staged from ("en-US" always among them when the source holds it)
	Dropped    []string       // sorted regional variants left out because they would not fit the byte limit
	Words      []string       // sorted words besides Alexa staged
	Found      keywords.Found // the words besides Alexa the source holds, with their languages
}

type stagePlannedModel struct {
	srcResolved string
	ent         Entry
	dstRel      string
}

// StageSink receives directories and regular files produced by StageStream.
// Directories are emitted parent-first with mode 0755; regular files are
// emitted with mode 0644 and exact declared size.
type StageSink interface {
	Mkdir(rel string, mode fs.FileMode) error
	WriteFile(rel string, mode fs.FileMode, size int64, r io.Reader) error
}

type stageTarget interface {
	ensureDir(rel string) error
	copyFile(fsys FS, srcResolved string, ent Entry, dstRel string, remainingBytes int64, inspectELF bool) (written int64, needed []string, err error)
}

type diskStageTarget struct {
	dstRoot     string
	createdDirs map[string]bool
	copyBuf     []byte
}

func (d *diskStageTarget) ensureDir(rel string) error {
	return mkdirAllExactMode(d.dstRoot, rel, 0o755, d.createdDirs)
}

func (d *diskStageTarget) copyFile(fsys FS, srcResolved string, ent Entry, dstRel string, remainingBytes int64, inspectELF bool) (int64, []string, error) {
	dstPath, written, err := stageCopyFile(fsys, d.dstRoot, srcResolved, ent, dstRel, remainingBytes, d.createdDirs, d.copyBuf)
	if err != nil {
		return 0, nil, err
	}
	if !inspectELF {
		return written, nil, nil
	}
	needed, err := inspectELFNeededFile(dstPath, openSystemMaxELFNeeded)
	if err != nil {
		return 0, nil, fmt.Errorf("inspect %s: %w", dstRel, err)
	}
	return written, needed, nil
}

type streamStageTarget struct {
	sink        StageSink
	emittedDirs map[string]bool
}

func (s *streamStageTarget) ensureDir(rel string) error {
	if rel == "" || rel == "." {
		return nil
	}
	parts, err := validateStageDstRel(rel)
	if err != nil {
		return err
	}
	cur := ""
	for _, part := range parts {
		if cur == "" {
			cur = part
		} else {
			cur = cur + "/" + part
		}
		if s.emittedDirs[cur] {
			continue
		}
		if err := s.sink.Mkdir(cur, 0o755); err != nil {
			return err
		}
		s.emittedDirs[cur] = true
	}
	return nil
}

type exactCountingReader struct {
	r io.Reader
	n int64
}

func (c *exactCountingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func (s *streamStageTarget) copyFile(fsys FS, srcResolved string, ent Entry, dstRel string, remainingBytes int64, inspectELF bool) (int64, []string, error) {
	if !ent.Mode.IsRegular() {
		return 0, nil, fmt.Errorf("%w: %s is not a regular file", ErrFormat, dstRel)
	}
	if ent.Size < 0 {
		return 0, nil, fmt.Errorf("%w: %s has negative size %d", ErrFormat, dstRel, ent.Size)
	}
	if ent.Size > remainingBytes {
		return 0, nil, fmt.Errorf("%w: %s (%d bytes) exceeds remaining byte limit %d", ErrLimit, dstRel, ent.Size, remainingBytes)
	}

	parts, err := validateStageDstRel(dstRel)
	if err != nil {
		return 0, nil, err
	}
	if len(parts) > 1 {
		if err := s.ensureDir(strings.Join(parts[:len(parts)-1], "/")); err != nil {
			return 0, nil, err
		}
	}

	rc, err := fsys.Open(srcResolved)
	if err != nil {
		return 0, nil, fmt.Errorf("open %s: %w", dstRel, err)
	}
	if c, ok := rc.(io.Closer); ok {
		defer c.Close()
	}

	if inspectELF {
		data, err := io.ReadAll(io.LimitReader(rc, remainingBytes+1))
		if err != nil {
			return 0, nil, fmt.Errorf("copy %s: %w", dstRel, err)
		}
		if int64(len(data)) > remainingBytes {
			return 0, nil, fmt.Errorf("%w: %s grew past remaining byte limit %d", ErrLimit, dstRel, remainingBytes)
		}
		if int64(len(data)) != ent.Size {
			return 0, nil, fmt.Errorf("%w: %s size mismatch (read %d, expected %d)", ErrFormat, dstRel, len(data), ent.Size)
		}
		needed, err := inspectELFNeededBytes(data, openSystemMaxELFNeeded)
		if err != nil {
			return 0, nil, fmt.Errorf("inspect %s: %w", dstRel, err)
		}
		if err := s.sink.WriteFile(dstRel, 0o644, ent.Size, bytes.NewReader(data)); err != nil {
			return 0, nil, err
		}
		return ent.Size, needed, nil
	}

	cr := &exactCountingReader{r: io.LimitReader(rc, ent.Size)}
	if err := s.sink.WriteFile(dstRel, 0o644, ent.Size, cr); err != nil {
		return 0, nil, err
	}
	if cr.n != ent.Size {
		return 0, nil, fmt.Errorf("%w: %s size mismatch (read %d, expected %d)", ErrFormat, dstRel, cr.n, ent.Size)
	}
	var extra [1]byte
	nExtra, extraErr := rc.Read(extra[:])
	if nExtra > 0 {
		if ent.Size+1 > remainingBytes {
			return 0, nil, fmt.Errorf("%w: %s grew past remaining byte limit %d", ErrLimit, dstRel, remainingBytes)
		}
		return 0, nil, fmt.Errorf("%w: %s size mismatch (extra data past expected %d)", ErrFormat, dstRel, ent.Size)
	}
	if extraErr != nil && !errors.Is(extraErr, io.EOF) {
		return 0, nil, fmt.Errorf("copy %s: %w", dstRel, extraErr)
	}
	return ent.Size, nil, nil
}

// Stage copies only the files vendorwake.Adopt needs from fsys into dst (a fresh empty directory
// created if absent):
//   - build.prop
//   - bin/linker
//   - lib/libpryon*.so, lib/libPryonDetector.so, and their recursive DT_NEEDED closure from lib/
//     or vendor/lib/, all staged in lib/
//   - local/models/keyword/<loc>/ALEXA/** for en-US (keywords.Base without it) plus requested extra locales
//
// Symlinks are resolved inside fsys only and never created in dst: a symlinked library is copied
// as the target's bytes under the link's name, and a symlinked locale directory is copied as real
// directories and regular files, matching vendorwake.Adopt. Files are written mode 0644 and
// directories mode 0755; nothing else is created. On error, any files created by Stage are removed.
func Stage(fsys FS, dst string, locales []string, lim StageLimits) (Staged, error) {
	return StageWords(fsys, dst, locales, nil, lim)
}

// StageWords is Stage for a copy that also takes words besides Alexa (folder names such as COMPUTER),
// each once as keywords.Pick chooses; a word the source does not hold is skipped.
func StageWords(fsys FS, dst string, locales, words []string, lim StageLimits) (Staged, error) {
	return stageWords(fsys, dst, locales, words, false, lim)
}

// StageWordsOnly is StageWords for a file made for another Echo model: only the words asked for, each
// once, and no engine, linker or Alexa (the unit keeps its own); Found lists the words it holds.
func StageWordsOnly(fsys FS, dst string, locales, words []string, lim StageLimits) (Staged, error) {
	return stageWords(fsys, dst, locales, words, true, lim)
}

func stageWords(fsys FS, dst string, locales, words []string, wordsOnly bool, lim StageLimits) (Staged, error) {
	if fsys == nil {
		return Staged{}, fmt.Errorf("%w: nil filesystem", ErrFormat)
	}
	lim, err := normalizeStageLimits(lim)
	if err != nil {
		return Staged{}, err
	}
	requestedLocales, err := normalizeStageLocales(locales)
	if err != nil {
		return Staged{}, err
	}

	dstClean, createdDst, err := prepareStageDst(dst)
	if err != nil {
		return Staged{}, err
	}

	succeeded := false
	defer func() {
		if !succeeded {
			cleanupStageDst(dstClean, createdDst)
		}
	}()

	target := &diskStageTarget{
		dstRoot:     dstClean,
		createdDirs: map[string]bool{dstClean: true},
		copyBuf:     make([]byte, stageCopyBufSize),
	}
	wantWords, ok := keywords.Words(words)
	if !ok {
		return Staged{}, fmt.Errorf("%w: invalid word in %q", ErrFormat, words)
	}
	staged, err := stageCore(fsys, target, stageModelRequest{sorted: requestedLocales, order: locales, words: wantWords, wordsOnly: wordsOnly}, lim)
	if err != nil {
		return Staged{}, err
	}
	succeeded = true
	return staged, nil
}

// StageStream selects and resolves the exact same subset of files as Stage,
// streaming them to sink without touching the local filesystem. Libraries are
// inspected for DT_NEEDED in memory within lim.MaxBytes before being emitted.
func StageStream(fsys FS, sink StageSink, locales []string, lim StageLimits) (Staged, error) {
	return StageStreamWords(fsys, sink, locales, nil, lim)
}

// StageStreamWords is StageStream for a copy that also takes words besides Alexa (StageWords).
func StageStreamWords(fsys FS, sink StageSink, locales, words []string, lim StageLimits) (Staged, error) {
	return stageStreamWords(fsys, sink, locales, words, false, lim)
}

// StageStreamWordsOnly is StageStreamWords for a file made for another Echo model (StageWordsOnly).
func StageStreamWordsOnly(fsys FS, sink StageSink, locales, words []string, lim StageLimits) (Staged, error) {
	return stageStreamWords(fsys, sink, locales, words, true, lim)
}

func stageStreamWords(fsys FS, sink StageSink, locales, words []string, wordsOnly bool, lim StageLimits) (Staged, error) {
	if fsys == nil {
		return Staged{}, fmt.Errorf("%w: nil filesystem", ErrFormat)
	}
	if sink == nil {
		return Staged{}, fmt.Errorf("%w: nil stage sink", ErrFormat)
	}
	lim, err := normalizeStageLimits(lim)
	if err != nil {
		return Staged{}, err
	}
	requestedLocales, err := normalizeStageLocales(locales)
	if err != nil {
		return Staged{}, err
	}

	wantWords, ok := keywords.Words(words)
	if !ok {
		return Staged{}, fmt.Errorf("%w: invalid word in %q", ErrFormat, words)
	}
	target := &streamStageTarget{
		sink:        sink,
		emittedDirs: make(map[string]bool),
	}
	return stageCore(fsys, target, stageModelRequest{sorted: requestedLocales, order: locales, words: wantWords, wordsOnly: wordsOnly}, lim)
}

// stageModelRequest is what keyword models a copy asks for: the requested locales sorted (en-US
// included, as validated), the same in the caller's order of preference, and the words besides Alexa.
type stageModelRequest struct {
	sorted, order, words []string
	wordsOnly            bool // only the words: no build.prop, engine, linker or Alexa (a file for another model)
}

func stageCore(fsys FS, target stageTarget, req stageModelRequest, lim StageLimits) (Staged, error) {
	if mpFS, mpPrefix := unwrapMultiPass(fsys); mpFS != nil {
		return stageCoreMultiPass(fsys, mpFS, mpPrefix, target, req, lim)
	}

	remainingBytes := lim.MaxBytes
	var staged Staged

	copyOne := func(srcResolved string, ent Entry, dstRel string, inspectELF bool) ([]string, error) {
		written, needed, err := target.copyFile(fsys, srcResolved, ent, dstRel, remainingBytes, inspectELF)
		if err != nil {
			return nil, err
		}
		remainingBytes -= written
		staged.Bytes += written
		staged.Files++
		return needed, nil
	}

	if req.wordsOnly {
		return stageModelsOnly(fsys, target, req, lim, &staged, copyOne)
	}

	// 1. Copy build.prop and bin/linker.
	bpSrc, bpEnt, err := resolveInFS(fsys, "build.prop", lim.MaxDepth, lim.MaxSymlinks)
	if err != nil {
		return Staged{}, fmt.Errorf("build.prop: %w", err)
	}
	if !bpEnt.Mode.IsRegular() {
		return Staged{}, fmt.Errorf("%w: build.prop is not a regular file", ErrFormat)
	}
	if _, err := copyOne(bpSrc, bpEnt, "build.prop", false); err != nil {
		return Staged{}, err
	}

	linkerSrc, linkerEnt, err := resolveInFS(fsys, "bin/linker", lim.MaxDepth, lim.MaxSymlinks)
	if err != nil {
		return Staged{}, fmt.Errorf("bin/linker: %w", err)
	}
	if !linkerEnt.Mode.IsRegular() {
		return Staged{}, fmt.Errorf("%w: bin/linker is not a regular file", ErrFormat)
	}
	if _, err := copyOne(linkerSrc, linkerEnt, "bin/linker", false); err != nil {
		return Staged{}, err
	}

	// 2. Discover seed Pryon libraries in lib/ and copy their recursive DT_NEEDED closure.
	libDirSrc, libDirEnt, err := resolveInFS(fsys, "lib", lim.MaxDepth, lim.MaxSymlinks)
	if err != nil {
		return Staged{}, fmt.Errorf("lib: %w", err)
	}
	if !libDirEnt.Mode.IsDir() {
		return Staged{}, fmt.Errorf("%w: lib is not a directory", ErrFormat)
	}
	libEntries, err := fsys.ReadDir(libDirSrc)
	if err != nil {
		return Staged{}, fmt.Errorf("read lib: %w", err)
	}

	var queue []string
	seen := make(map[string]bool)
	neededBy := make(map[string]string)
	for _, e := range libEntries {
		if !isSeedLibName(e.Name) {
			continue
		}
		if !seen[e.Name] {
			seen[e.Name] = true
			queue = append(queue, e.Name)
		}
	}
	sort.Strings(queue)

	if len(queue) == 0 {
		return Staged{}, fmt.Errorf("%w: no Amazon wake engine libraries found in lib/", ErrNotFound)
	}
	if len(queue) > lim.MaxLibs {
		return Staged{}, fmt.Errorf("%w: seed library count %d exceeds limit %d", ErrLimit, len(queue), lim.MaxLibs)
	}

	for len(queue) > 0 {
		wave := queue
		queue = nil

		for _, name := range wave {
			if !isSafeStageBaseName(name) {
				return Staged{}, fmt.Errorf("%w: invalid library name %q", ErrFormat, name)
			}
			relLib := path.Join("lib", name)
			srcLib, libEnt, err := resolveLibInFS(fsys, name, lim)
			if err != nil {
				if errors.Is(err, ErrNotFound) {
					if parent := neededBy[name]; parent != "" {
						return Staged{}, fmt.Errorf("%w: missing dependency %q (needed by %q)", ErrNotFound, name, parent)
					}
					return Staged{}, fmt.Errorf("%w: missing library %q", ErrNotFound, name)
				}
				return Staged{}, fmt.Errorf("lib/%s: %w", name, err)
			}
			if !libEnt.Mode.IsRegular() {
				return Staged{}, fmt.Errorf("%w: lib/%s is not a regular file", ErrFormat, name)
			}

			needed, err := copyOne(srcLib, libEnt, relLib, true)
			if err != nil {
				return Staged{}, err
			}
			staged.Libs++

			for _, dep := range needed {
				if !isSafeStageBaseName(dep) {
					return Staged{}, fmt.Errorf("%w: invalid DT_NEEDED entry %q in lib/%s", ErrFormat, dep, name)
				}
				if !seen[dep] {
					if len(seen) >= lim.MaxLibs {
						return Staged{}, fmt.Errorf("%w: library closure exceeds limit %d", ErrLimit, lim.MaxLibs)
					}
					seen[dep] = true
					neededBy[dep] = name
					queue = append(queue, dep)
				}
			}
		}
	}

	// 3. Collect and copy the keyword models: Alexa for en-US + requested locales, and each word asked for.
	modelFiles, modelDirs, err := planStageModels(fsys, req, lim, &staged, remainingBytes)
	if err != nil {
		return Staged{}, err
	}

	for _, d := range modelDirs {
		if err := target.ensureDir(d); err != nil {
			return Staged{}, err
		}
	}

	for _, mf := range modelFiles {
		if _, err := copyOne(mf.srcResolved, mf.ent, mf.dstRel, false); err != nil {
			return Staged{}, err
		}
		staged.ModelFiles++
	}

	// 4. The libraries a model set has the engine open, as far as they can be taken.
	extra := newModelLibs(fsys, lim, libEntries)
	for more := true; more; more = extra.follow(seen) {
		for _, name := range extra.unread() {
			extra.read(name)
		}
	}
	if err := extra.copyTo(target, seen, &staged, remainingBytes); err != nil {
		return Staged{}, err
	}

	return staged, nil
}

// stageModelsOnly copies only the keyword model folders a words-only request chooses.
func stageModelsOnly(fsys FS, target stageTarget, req stageModelRequest, lim StageLimits, staged *Staged,
	copyOne func(string, Entry, string, bool) ([]string, error)) (Staged, error) {
	modelFiles, modelDirs, err := planStageModels(fsys, req, lim, staged, lim.MaxBytes)
	if err != nil {
		return Staged{}, err
	}
	for _, d := range modelDirs {
		if err := target.ensureDir(d); err != nil {
			return Staged{}, err
		}
	}
	for _, mf := range modelFiles {
		if _, err := copyOne(mf.srcResolved, mf.ent, mf.dstRel, false); err != nil {
			return Staged{}, err
		}
		staged.ModelFiles++
	}
	return *staged, nil
}

type stagePlannedLib struct {
	name        string
	srcResolved string
	dstRel      string
	ent         Entry
}

// stageCoreMultiPass plans file reads across a sequential block OTA MultiPass filesystem so that
// all metadata lookups hit the pinned pass-1/pass-2 cache, all initial files (build.prop,
// bin/linker, seed Pryon libraries, and every wanted ALEXA model file) are fetched together in
// one data pass, and each DT_NEEDED wave is fetched in one pass with unpinned eviction between waves.
// stageMaxPasses is Stage's cap on passes over an update file (a variable for tests).
var stageMaxPasses = BlockOTAMaxPasses

func stageCoreMultiPass(fsys FS, mpFS *multiPassFS, mpPrefix string, target stageTarget, req stageModelRequest, lim StageLimits) (Staged, error) {
	if mpFS.mp.Passes() > stageMaxPasses {
		return Staged{}, fmt.Errorf("%w: exceeded max passes (%d)", ErrLimit, stageMaxPasses)
	}
	prevMaxPasses := mpFS.mp.setMaxPasses(stageMaxPasses)
	defer mpFS.mp.setMaxPasses(prevMaxPasses)

	toRawPath := func(rel string) string {
		if mpPrefix == "" {
			return rel
		}
		return mpPrefix + "/" + rel
	}

	remainingBytes := lim.MaxBytes
	var staged Staged

	copyOne := func(srcResolved string, ent Entry, dstRel string, inspectELF bool) ([]string, error) {
		written, needed, err := target.copyFile(fsys, srcResolved, ent, dstRel, remainingBytes, inspectELF)
		if err != nil {
			return nil, err
		}
		remainingBytes -= written
		staged.Bytes += written
		staged.Files++
		return needed, nil
	}

	if req.wordsOnly {
		modelFiles, modelDirs, err := planStageModels(fsys, req, lim, &staged, lim.MaxBytes)
		if err != nil {
			return Staged{}, err
		}
		for _, d := range modelDirs {
			if err := target.ensureDir(d); err != nil {
				return Staged{}, err
			}
		}
		batch := make([]multiPassBatchItem, 0, len(modelFiles))
		for _, mf := range modelFiles {
			mf := mf
			batch = append(batch, multiPassBatchItem{
				rawPath: toRawPath(mf.srcResolved),
				run: func() error {
					if _, err := copyOne(mf.srcResolved, mf.ent, mf.dstRel, false); err != nil {
						return err
					}
					staged.ModelFiles++
					return nil
				},
			})
		}
		if len(batch) > 0 {
			if err := mpFS.runDataBatch(batch, false); err != nil {
				return Staged{}, err
			}
		}
		return staged, nil
	}

	// 1. Resolve all initial files and directories using cached metadata (0 stream passes).
	bpSrc, bpEnt, err := resolveInFS(fsys, "build.prop", lim.MaxDepth, lim.MaxSymlinks)
	if err != nil {
		return Staged{}, fmt.Errorf("build.prop: %w", err)
	}
	if !bpEnt.Mode.IsRegular() {
		return Staged{}, fmt.Errorf("%w: build.prop is not a regular file", ErrFormat)
	}

	linkerSrc, linkerEnt, err := resolveInFS(fsys, "bin/linker", lim.MaxDepth, lim.MaxSymlinks)
	if err != nil {
		return Staged{}, fmt.Errorf("bin/linker: %w", err)
	}
	if !linkerEnt.Mode.IsRegular() {
		return Staged{}, fmt.Errorf("%w: bin/linker is not a regular file", ErrFormat)
	}

	libDirSrc, libDirEnt, err := resolveInFS(fsys, "lib", lim.MaxDepth, lim.MaxSymlinks)
	if err != nil {
		return Staged{}, fmt.Errorf("lib: %w", err)
	}
	if !libDirEnt.Mode.IsDir() {
		return Staged{}, fmt.Errorf("%w: lib is not a directory", ErrFormat)
	}
	libEntries, err := fsys.ReadDir(libDirSrc)
	if err != nil {
		return Staged{}, fmt.Errorf("read lib: %w", err)
	}

	var seedNames []string
	seen := make(map[string]bool)
	neededBy := make(map[string]string)
	for _, e := range libEntries {
		if !isSeedLibName(e.Name) {
			continue
		}
		if !seen[e.Name] {
			seen[e.Name] = true
			seedNames = append(seedNames, e.Name)
		}
	}
	sort.Strings(seedNames)

	if len(seedNames) == 0 {
		return Staged{}, fmt.Errorf("%w: no Amazon wake engine libraries found in lib/", ErrNotFound)
	}
	if len(seedNames) > lim.MaxLibs {
		return Staged{}, fmt.Errorf("%w: seed library count %d exceeds limit %d", ErrLimit, len(seedNames), lim.MaxLibs)
	}

	seedPlanned := make([]stagePlannedLib, 0, len(seedNames))
	for _, name := range seedNames {
		if !isSafeStageBaseName(name) {
			return Staged{}, fmt.Errorf("%w: invalid library name %q", ErrFormat, name)
		}
		relLib := path.Join("lib", name)
		srcLib, libEnt, err := resolveInFS(fsys, relLib, lim.MaxDepth, lim.MaxSymlinks)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return Staged{}, fmt.Errorf("%w: missing library %q", ErrNotFound, name)
			}
			return Staged{}, fmt.Errorf("lib/%s: %w", name, err)
		}
		if !libEnt.Mode.IsRegular() {
			return Staged{}, fmt.Errorf("%w: lib/%s is not a regular file", ErrFormat, name)
		}
		seedPlanned = append(seedPlanned, stagePlannedLib{
			name:        name,
			srcResolved: srcLib,
			dstRel:      relLib,
			ent:         libEnt,
		})
	}

	// The models are planned before the engine's whole library closure is known here, so the regional
	// variants that may be left out (#866) are held back and copied in a last pass after the DT_NEEDED
	// waves, when what is left of the limit is exact.
	modelFiles, modelDirs, variants, err := planStageModelsSplit(fsys, req, lim, &staged)
	if err != nil {
		return Staged{}, err
	}
	for _, d := range modelDirs {
		if err := target.ensureDir(d); err != nil {
			return Staged{}, err
		}
	}

	// 2. Data pass 1: batch build.prop, bin/linker, seed Pryon libs, and all wanted ALEXA models.
	var queue []string
	initialBatch := make([]multiPassBatchItem, 0, 2+len(seedPlanned)+len(modelFiles))
	initialBatch = append(initialBatch, multiPassBatchItem{
		rawPath: toRawPath(bpSrc),
		run: func() error {
			_, err := copyOne(bpSrc, bpEnt, "build.prop", false)
			return err
		},
	})
	initialBatch = append(initialBatch, multiPassBatchItem{
		rawPath: toRawPath(linkerSrc),
		run: func() error {
			_, err := copyOne(linkerSrc, linkerEnt, "bin/linker", false)
			return err
		},
	})
	for _, sl := range seedPlanned {
		sl := sl
		initialBatch = append(initialBatch, multiPassBatchItem{
			rawPath: toRawPath(sl.srcResolved),
			run: func() error {
				needed, err := copyOne(sl.srcResolved, sl.ent, sl.dstRel, true)
				if err != nil {
					return err
				}
				staged.Libs++
				for _, dep := range needed {
					if !isSafeStageBaseName(dep) {
						return fmt.Errorf("%w: invalid DT_NEEDED entry %q in lib/%s", ErrFormat, dep, sl.name)
					}
					if !seen[dep] {
						if len(seen) >= lim.MaxLibs {
							return fmt.Errorf("%w: library closure exceeds limit %d", ErrLimit, lim.MaxLibs)
						}
						seen[dep] = true
						neededBy[dep] = sl.name
						queue = append(queue, dep)
					}
				}
				return nil
			},
		})
	}
	for _, mf := range modelFiles {
		mf := mf
		initialBatch = append(initialBatch, multiPassBatchItem{
			rawPath: toRawPath(mf.srcResolved),
			run: func() error {
				if _, err := copyOne(mf.srcResolved, mf.ent, mf.dstRel, false); err != nil {
					return err
				}
				staged.ModelFiles++
				return nil
			},
		})
	}

	// The libraries a model set has the engine open are read in the same pass, and copied last.
	extra := newModelLibs(fsys, lim, libEntries)
	readExtra := func() []multiPassBatchItem {
		var batch []multiPassBatchItem
		for _, name := range extra.unread() {
			batch = append(batch, multiPassBatchItem{
				rawPath: toRawPath(extra.found[name].src),
				run:     func() error { extra.read(name); return nil },
			})
		}
		return batch
	}
	initialBatch = append(initialBatch, readExtra()...)

	if err := mpFS.runDataBatch(initialBatch, false); err != nil {
		return Staged{}, err
	}

	// 3. Subsequent data passes: one batched pass per DT_NEEDED wave.
	for len(queue) > 0 {
		wave := queue
		queue = nil
		sort.Strings(wave)

		waveBatch := make([]multiPassBatchItem, 0, len(wave))
		for _, name := range wave {
			if !isSafeStageBaseName(name) {
				return Staged{}, fmt.Errorf("%w: invalid library name %q", ErrFormat, name)
			}
			relLib := path.Join("lib", name)
			srcLib, libEnt, err := resolveLibInFS(fsys, name, lim)
			if err != nil {
				if errors.Is(err, ErrNotFound) {
					if parent := neededBy[name]; parent != "" {
						return Staged{}, fmt.Errorf("%w: missing dependency %q (needed by %q)", ErrNotFound, name, parent)
					}
					return Staged{}, fmt.Errorf("%w: missing library %q", ErrNotFound, name)
				}
				return Staged{}, fmt.Errorf("lib/%s: %w", name, err)
			}
			if !libEnt.Mode.IsRegular() {
				return Staged{}, fmt.Errorf("%w: lib/%s is not a regular file", ErrFormat, name)
			}

			libName := name
			src := srcLib
			ent := libEnt
			rel := relLib
			waveBatch = append(waveBatch, multiPassBatchItem{
				rawPath: toRawPath(src),
				run: func() error {
					needed, err := copyOne(src, ent, rel, true)
					if err != nil {
						return err
					}
					staged.Libs++
					for _, dep := range needed {
						if !isSafeStageBaseName(dep) {
							return fmt.Errorf("%w: invalid DT_NEEDED entry %q in lib/%s", ErrFormat, dep, libName)
						}
						if !seen[dep] {
							if len(seen) >= lim.MaxLibs {
								return fmt.Errorf("%w: library closure exceeds limit %d", ErrLimit, lim.MaxLibs)
							}
							seen[dep] = true
							neededBy[dep] = libName
							queue = append(queue, dep)
						}
					}
					return nil
				},
			})
		}

		if err := mpFS.runDataBatch(waveBatch, true); err != nil {
			return Staged{}, err
		}
	}

	// 4. The regional variants that fit what is left, the most preferred first; the rest are left out.
	// They take one more pass (or a few, for deep extents), so with the pass budget spent before any of
	// their files is written they are all left out too, rather than failing the copy the core made.
	var (
		variantBatch []multiPassBatchItem
		chosen       []string
		copied       int
	)
	left := remainingBytes
	for i, v := range variants {
		if v.bytes > left {
			for _, rest := range variants[i:] {
				staged.Dropped = append(staged.Dropped, rest.d.Locale)
			}
			break
		}
		left -= v.bytes
		chosen = append(chosen, v.d.Locale)
		v := v
		dirsMade := false
		for _, mf := range v.files {
			mf := mf
			variantBatch = append(variantBatch, multiPassBatchItem{
				rawPath: toRawPath(mf.srcResolved),
				run: func() error {
					// The folders only once a file of theirs is on its way, so a variant left out
					// leaves no empty folder behind.
					if !dirsMade {
						for _, d := range append([]string{v.d.Path()}, v.sub...) {
							if err := target.ensureDir(d); err != nil {
								return err
							}
						}
						dirsMade = true
					}
					if _, err := copyOne(mf.srcResolved, mf.ent, mf.dstRel, false); err != nil {
						return err
					}
					copied++
					staged.ModelFiles++
					return nil
				},
			})
		}
	}
	if err := mpFS.runDataBatch(variantBatch, true); err != nil {
		if !errors.Is(err, errMaxPasses) || copied > 0 {
			return Staged{}, err
		}
		staged.Dropped = append(staged.Dropped, chosen...)
		chosen = nil
	}
	staged.Locales = append(staged.Locales, chosen...)
	sort.Strings(staged.Locales)
	sort.Strings(staged.Dropped)

	// 5. The libraries a model set has the engine open, as far as they can be taken. What they need is there
	// already but in an odd Fire OS, and is not worth failing for with the pass budget spent.
	for extra.follow(seen) {
		if err := mpFS.runDataBatch(readExtra(), true); err != nil {
			if !errors.Is(err, errMaxPasses) {
				return Staged{}, err
			}
			break
		}
	}
	if err := extra.copyTo(target, seen, &staged, remainingBytes); err != nil {
		return Staged{}, err
	}

	return staged, nil
}

// stagePlannedDir is one keyword model folder to copy, walked: its files, subfolders and total size.
type stagePlannedDir struct {
	d     keywords.Dir
	files []stagePlannedModel
	sub   []string
	bytes int64
}

// planStageModels resolves the keyword model folders keywords.Pick chooses (one of Alexa's required)
// and walks them, recording on staged the locales Alexa comes from, the words taken and the words found.
// Over budget, the regional variants of Alexa are left out, the least preferred first (#866).
func planStageModels(fsys FS, req stageModelRequest, lim StageLimits, staged *Staged, budget int64) ([]stagePlannedModel, []string, error) {
	planned, err := walkStageModels(fsys, req, lim, staged)
	if err != nil {
		return nil, nil, err
	}
	core, variants := splitStageVariants(planned)
	var total int64
	for _, pd := range planned {
		total += pd.bytes
	}
	for len(variants) > 0 && total > budget {
		last := variants[len(variants)-1]
		total -= last.bytes
		staged.Dropped = append(staged.Dropped, last.d.Locale)
		variants = variants[:len(variants)-1]
	}
	files, dirs := flattenStageModels(append(core, variants...), staged)
	sort.Strings(staged.Dropped)
	return files, dirs, nil
}

// planStageModelsSplit is planStageModels for a source whose library closure is not known yet: it
// returns the folders that always go (Alexa in en-US and in the first requested locale that has it, and
// the words) flattened, and the regional variants apart, most preferred first, for the caller to copy
// as far as they fit. staged.Locales lists only the first; the caller adds the variants it copies.
func planStageModelsSplit(fsys FS, req stageModelRequest, lim StageLimits, staged *Staged) ([]stagePlannedModel, []string, []stagePlannedDir, error) {
	planned, err := walkStageModels(fsys, req, lim, staged)
	if err != nil {
		return nil, nil, nil, err
	}
	core, variants := splitStageVariants(planned)
	files, dirs := flattenStageModels(core, staged)
	return files, dirs, variants, nil
}

// splitStageVariants parts planned into the folders that always go and the regional variants of Alexa
// (every Alexa folder after en-US's and the first requested locale's), keeping each in order.
func splitStageVariants(planned []stagePlannedDir) (core, variants []stagePlannedDir) {
	extras := 0
	for _, pd := range planned {
		if pd.d.Word == stageKeywordWord && pd.d.Locale != stageRequiredLocale {
			extras++
			if extras > 1 {
				variants = append(variants, pd)
				continue
			}
		}
		core = append(core, pd)
	}
	return core, variants
}

// flattenStageModels lists planned's files and folders and records its locales and words on staged.
func flattenStageModels(planned []stagePlannedDir, staged *Staged) ([]stagePlannedModel, []string) {
	var (
		modelFiles []stagePlannedModel
		modelDirs  []string
	)
	for _, pd := range planned {
		modelDirs = append(modelDirs, pd.d.Path())
		modelDirs = append(modelDirs, pd.sub...)
		modelFiles = append(modelFiles, pd.files...)
		if pd.d.Word == stageKeywordWord {
			staged.Locales = append(staged.Locales, pd.d.Locale)
		} else {
			staged.Words = append(staged.Words, pd.d.Word)
		}
	}
	sort.Strings(staged.Locales)
	sort.Strings(staged.Words)
	return modelFiles, modelDirs
}

// walkStageModels resolves and walks the folders keywords.Pick chooses, in its order, and records the
// words found on staged.
func walkStageModels(fsys FS, req stageModelRequest, lim StageLimits, staged *Staged) ([]stagePlannedDir, error) {
	var order []string
	for _, l := range req.order {
		if l = strings.TrimSpace(l); l != "" && l != stageRequiredLocale {
			order = append(order, l)
		}
	}
	// Alexa beyond en-US keeps its old order (sorted); a word goes by the caller's preference.
	for _, l := range req.sorted {
		if !slices.Contains(order, l) && l != stageRequiredLocale {
			order = append(order, l)
		}
	}

	haveRequired := true // whether the source holds Alexa's en-US folder
	resolved := map[keywords.Dir]string{}
	var walkErr error
	has := func(loc, word string) bool {
		d := keywords.Dir{Locale: loc, Word: word}
		src, ent, err := resolveInFS(fsys, d.Path(), lim.MaxDepth, lim.MaxSymlinks)
		if err != nil {
			if !errors.Is(err, ErrNotFound) && walkErr == nil && (loc == stageRequiredLocale || slices.Contains(order, loc)) {
				walkErr = fmt.Errorf("locale %s: %w", loc, err)
			}
			return false
		}
		if !ent.Mode.IsDir() {
			return false
		}
		if word != stageKeywordWord || !haveRequired {
			// A word needs its manifest, and so does an Alexa that may have to stand in for en-US's;
			// otherwise Alexa's folders are taken as before.
			if _, mEnt, err := resolveInFS(fsys, d.Path()+"/pryon.manifest", lim.MaxDepth, lim.MaxSymlinks); err != nil || !mEnt.Mode.IsRegular() {
				return false
			}
		}
		resolved[d] = src
		return true
	}

	if !req.wordsOnly {
		// Alexa's en-US folder, where there is one, must be a directory.
		alexaRel := path.Join("local/models/keyword", stageRequiredLocale, stageKeywordWord)
		_, alexaEnt, err := resolveInFS(fsys, alexaRel, lim.MaxDepth, lim.MaxSymlinks)
		if errors.Is(err, ErrNotFound) {
			haveRequired = false
		} else if err != nil {
			return nil, fmt.Errorf("locale %s: %w", stageRequiredLocale, err)
		} else if !alexaEnt.Mode.IsDir() {
			return nil, fmt.Errorf("%w: required %s %s model path is not a directory", ErrFormat, stageRequiredLocale, stageKeywordWord)
		}
	}

	held := stageLocales(fsys, lim)
	dirs := keywords.Pick(req.words, order, held, has)
	if walkErr != nil {
		return nil, walkErr
	}
	if !req.wordsOnly && (len(dirs) == 0 || dirs[0].Word != stageKeywordWord) {
		return nil, fmt.Errorf("%w: no %s model directory found in any language", ErrNotFound, stageKeywordWord)
	}
	if req.wordsOnly {
		// Another model's Alexa is never taken: the unit keeps its own.
		dirs = slices.DeleteFunc(dirs, func(d keywords.Dir) bool { return d.Word == stageKeywordWord })
	}
	var (
		planned   []stagePlannedDir
		fileCount int
	)
	for _, d := range dirs {
		src := resolved[d]
		visitedDirs := map[string]bool{src: true}
		files, sub, err := walkStageModelDir(fsys, src, d.Path(), visitedDirs, 0, &fileCount, lim)
		if err != nil {
			return nil, fmt.Errorf("locale %s %s: %w", d.Locale, d.Word, err)
		}
		pd := stagePlannedDir{d: d, files: files, sub: sub}
		for _, f := range files {
			pd.bytes += f.ent.Size
		}
		planned = append(planned, pd)
	}
	staged.Found = stageFoundWords(fsys, keywords.Order(order, held), lim)
	return planned, nil
}

// stageLocales lists the languages the source has a keyword folder for. Best effort.
func stageLocales(fsys FS, lim StageLimits) []string {
	src, ent, err := resolveInFS(fsys, "local/models/keyword", lim.MaxDepth, lim.MaxSymlinks)
	if err != nil || !ent.Mode.IsDir() {
		return nil
	}
	entries, err := fsys.ReadDir(src)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if keywords.ValidLocale(e.Name) {
			out = append(out, e.Name)
		}
	}
	sort.Strings(out)
	return out[:min(len(out), keywords.MaxLocales)]
}

// stageFoundWords lists the words besides Alexa the source holds (a folder with a pryon.manifest) in
// any of locales: what the owner may choose to copy. Best effort: an unreadable folder lists nothing.
func stageFoundWords(fsys FS, locales []string, lim StageLimits) keywords.Found {
	out := keywords.Found{}
	for _, loc := range locales {
		src, ent, err := resolveInFS(fsys, path.Join("local/models/keyword", loc), lim.MaxDepth, lim.MaxSymlinks)
		if err != nil || !ent.Mode.IsDir() {
			continue
		}
		entries, err := fsys.ReadDir(src)
		if err != nil {
			continue
		}
		for _, e := range entries {
			w := e.Name
			if w == stageKeywordWord || !keywords.ValidWord(w) {
				continue
			}
			if _, mEnt, err := resolveInFS(fsys, path.Join("local/models/keyword", loc, w, "pryon.manifest"), lim.MaxDepth, lim.MaxSymlinks); err == nil && mEnt.Mode.IsRegular() {
				out.Add(w, loc)
			}
		}
	}
	return out
}

func normalizeStageLocales(locales []string) ([]string, error) {
	if len(locales) > stageMaxLocalesInput {
		return nil, fmt.Errorf("%w: too many requested locales (%d, max %d)", ErrLimit, len(locales), stageMaxLocalesInput)
	}
	reqSet := map[string]bool{stageRequiredLocale: true}
	for _, raw := range locales {
		loc := strings.TrimSpace(raw)
		if loc == "" {
			continue
		}
		if !isSafeStageBaseName(loc) {
			return nil, fmt.Errorf("%w: invalid locale name %q", ErrFormat, raw)
		}
		reqSet[loc] = true
	}
	out := make([]string, 0, len(reqSet))
	for loc := range reqSet {
		out = append(out, loc)
	}
	sort.Strings(out)
	return out, nil
}

func prepareStageDst(dst string) (string, bool, error) {
	if dst == "" || strings.ContainsRune(dst, 0) {
		return "", false, fmt.Errorf("%w: invalid destination path", ErrFormat)
	}
	clean := filepath.Clean(dst)

	st, err := os.Lstat(clean)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return "", false, fmt.Errorf("stat destination: %w", err)
		}
		if err := os.MkdirAll(clean, 0o755); err != nil {
			return "", false, fmt.Errorf("create destination: %w", err)
		}
		if err := os.Chmod(clean, 0o755); err != nil {
			return "", false, fmt.Errorf("chmod destination: %w", err)
		}
		st, err = os.Lstat(clean)
		if err != nil {
			return "", false, fmt.Errorf("stat destination: %w", err)
		}
		if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
			return "", false, fmt.Errorf("%w: destination is not a directory", ErrFormat)
		}
		return clean, true, nil
	}

	if st.Mode()&os.ModeSymlink != 0 {
		return "", false, fmt.Errorf("%w: destination is a symlink", ErrFormat)
	}
	if !st.IsDir() {
		return "", false, fmt.Errorf("%w: destination is not a directory", ErrFormat)
	}
	entries, err := os.ReadDir(clean)
	if err != nil {
		return "", false, fmt.Errorf("read destination: %w", err)
	}
	if len(entries) != 0 {
		return "", false, fmt.Errorf("%w: destination directory is not empty", ErrFormat)
	}
	return clean, false, nil
}

func cleanupStageDst(dstClean string, createdDst bool) {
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

func walkStageModelDir(
	fsys FS,
	curDir string,
	dstPrefix string,
	visitedDirs map[string]bool,
	depth int,
	fileCount *int,
	lim StageLimits,
) ([]stagePlannedModel, []string, error) {
	if depth > lim.MaxModelDepth {
		return nil, nil, fmt.Errorf("%w: model directory depth exceeds limit %d at %s", ErrLimit, lim.MaxModelDepth, dstPrefix)
	}

	entries, err := fsys.ReadDir(curDir)
	if err != nil {
		return nil, nil, err
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name < entries[j].Name
	})

	var (
		files []stagePlannedModel
		dirs  []string
	)

	for _, entry := range entries {
		if !isSafeStageBaseName(entry.Name) {
			return nil, nil, fmt.Errorf("%w: invalid model entry name %q", ErrFormat, entry.Name)
		}
		entrySrc := path.Join(curDir, entry.Name)
		entryDst := path.Join(dstPrefix, entry.Name)

		var (
			resolvedPath string
			resolvedEnt  Entry
		)
		if entry.Mode&fs.ModeSymlink != 0 {
			resolvedPath, resolvedEnt, err = resolveInFS(fsys, entrySrc, lim.MaxDepth, lim.MaxSymlinks)
			if err != nil {
				return nil, nil, err
			}
		} else {
			resolvedPath = entrySrc
			resolvedEnt = entry
		}

		if resolvedEnt.Mode.IsDir() {
			if visitedDirs[resolvedPath] {
				continue
			}
			visitedDirs[resolvedPath] = true
			dirs = append(dirs, entryDst)
			subFiles, subDirs, err := walkStageModelDir(fsys, resolvedPath, entryDst, visitedDirs, depth+1, fileCount, lim)
			if err != nil {
				return nil, nil, err
			}
			dirs = append(dirs, subDirs...)
			files = append(files, subFiles...)
			continue
		}

		if !resolvedEnt.Mode.IsRegular() {
			return nil, nil, fmt.Errorf("%w: %s is not a regular file", ErrFormat, entryDst)
		}

		*fileCount++
		if *fileCount > lim.MaxModelFiles {
			return nil, nil, fmt.Errorf("%w: model file count exceeds limit %d", ErrLimit, lim.MaxModelFiles)
		}

		files = append(files, stagePlannedModel{
			srcResolved: resolvedPath,
			ent:         resolvedEnt,
			dstRel:      entryDst,
		})
	}

	return files, dirs, nil
}

// resolveLibInFS finds a library in lib/ or vendor/lib/, as vendorwake.Adopt does. When neither has
// it, the error is the one for lib/.
func resolveLibInFS(fsys FS, name string, lim StageLimits) (string, Entry, error) {
	src, ent, err := resolveInFS(fsys, path.Join("lib", name), lim.MaxDepth, lim.MaxSymlinks)
	if errors.Is(err, ErrNotFound) {
		vendorSrc, vendorEnt, vendorErr := resolveInFS(fsys, path.Join("vendor", "lib", name), lim.MaxDepth, lim.MaxSymlinks)
		if !errors.Is(vendorErr, ErrNotFound) {
			return vendorSrc, vendorEnt, vendorErr
		}
	}
	return src, ent, err
}

// resolveInFS walks relPath component-by-component using only Lstat and Readlink, resolving
// symlinks strictly inside fsys (Android's /system root). Relative symlinks climbing past root
// and absolute symlinks outside /system are rejected with ErrFormat; excess depth or symlink
// hops return ErrLimit.
func resolveInFS(fsys FS, relPath string, maxDepth, maxSymlinks int) (string, Entry, error) {
	if relPath == "" || strings.HasPrefix(relPath, "/") ||
		strings.ContainsRune(relPath, 0) || strings.ContainsRune(relPath, '\\') {
		return "", Entry{}, fmt.Errorf("%w: invalid path %q", ErrFormat, relPath)
	}

	rawParts := strings.Split(relPath, "/")
	queue := make([]string, 0, len(rawParts))
	for _, part := range rawParts {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			return "", Entry{}, fmt.Errorf("%w: path traversal in %q", ErrFormat, relPath)
		}
		queue = append(queue, part)
	}
	if len(queue) == 0 {
		return "", Entry{}, fmt.Errorf("%w: empty path %q", ErrFormat, relPath)
	}

	var cur []string
	steps := 0
	symlinks := 0
	maxQueue := maxDepth * 4
	if maxQueue < 64 {
		maxQueue = 64
	}

	for len(queue) > 0 {
		comp := queue[0]
		queue = queue[1:]

		steps++
		if steps > maxDepth {
			return "", Entry{}, fmt.Errorf("%w: path depth exceeds limit %d", ErrLimit, maxDepth)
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
		if strings.ContainsRune(comp, 0) || strings.ContainsRune(comp, '\\') {
			return "", Entry{}, fmt.Errorf("%w: invalid path component %q", ErrFormat, comp)
		}

		cand := make([]string, len(cur)+1)
		copy(cand, cur)
		cand[len(cur)] = comp
		nextPath := strings.Join(cand, "/")

		ent, err := fsys.Lstat(nextPath)
		if err != nil {
			return "", Entry{}, err
		}

		if ent.Mode&fs.ModeSymlink != 0 {
			symlinks++
			if symlinks > maxSymlinks {
				return "", Entry{}, fmt.Errorf("%w: symlink hops exceed limit %d", ErrLimit, maxSymlinks)
			}
			target, err := fsys.Readlink(nextPath)
			if err != nil {
				return "", Entry{}, err
			}
			if target == "" || strings.ContainsRune(target, 0) || strings.ContainsRune(target, '\\') {
				return "", Entry{}, fmt.Errorf("%w: invalid symlink target %q", ErrFormat, target)
			}
			if strings.HasPrefix(target, "/") {
				trimmed := strings.TrimPrefix(target, "/")
				if trimmed == "system" {
					cur = nil
				} else if strings.HasPrefix(trimmed, "system/") {
					cur = nil
					rest := strings.TrimPrefix(trimmed, "system/")
					tComps := strings.Split(rest, "/")
					if len(tComps)+len(queue) > maxQueue {
						return "", Entry{}, fmt.Errorf("%w: symlink expansion exceeds depth limit", ErrLimit)
					}
					queue = append(tComps, queue...)
				} else {
					return "", Entry{}, fmt.Errorf("%w: symlink %q escapes system root to %q", ErrFormat, nextPath, target)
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
		if len(queue) == 0 {
			return nextPath, ent, nil
		}
		if !ent.Mode.IsDir() {
			return "", Entry{}, fmt.Errorf("%w: %q is not a directory", ErrNotFound, nextPath)
		}
	}

	finalPath := strings.Join(cur, "/")
	if finalPath == "" {
		ent, err := fsys.Lstat(".")
		if err != nil {
			return "", Entry{}, err
		}
		return "", ent, nil
	}
	ent, err := fsys.Lstat(finalPath)
	if err != nil {
		return "", Entry{}, err
	}
	return finalPath, ent, nil
}

func stageCopyFile(
	fsys FS,
	dstRoot string,
	srcResolved string,
	ent Entry,
	dstRel string,
	remainingBytes int64,
	createdDirs map[string]bool,
	copyBuf []byte,
) (string, int64, error) {
	if !ent.Mode.IsRegular() {
		return "", 0, fmt.Errorf("%w: %s is not a regular file", ErrFormat, dstRel)
	}
	if ent.Size < 0 {
		return "", 0, fmt.Errorf("%w: %s has negative size %d", ErrFormat, dstRel, ent.Size)
	}
	if ent.Size > remainingBytes {
		return "", 0, fmt.Errorf("%w: %s (%d bytes) exceeds remaining byte limit %d", ErrLimit, dstRel, ent.Size, remainingBytes)
	}

	parts, err := validateStageDstRel(dstRel)
	if err != nil {
		return "", 0, err
	}
	if len(parts) > 1 {
		parentRel := strings.Join(parts[:len(parts)-1], "/")
		if err := mkdirAllExactMode(dstRoot, parentRel, 0o755, createdDirs); err != nil {
			return "", 0, err
		}
	}

	dstPath := filepath.Join(append([]string{dstRoot}, parts...)...)

	rc, err := fsys.Open(srcResolved)
	if err != nil {
		return "", 0, fmt.Errorf("open %s: %w", dstRel, err)
	}
	if c, ok := rc.(io.Closer); ok {
		defer c.Close()
	}

	out, err := os.OpenFile(dstPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL|oNoFollow, 0o644)
	if err != nil {
		return "", 0, fmt.Errorf("create %s: %w", dstRel, err)
	}

	n, copyErr := io.CopyBuffer(out, io.LimitReader(rc, remainingBytes+1), copyBuf)
	if copyErr != nil {
		_ = out.Close()
		return "", 0, fmt.Errorf("copy %s: %w", dstRel, copyErr)
	}
	if n > remainingBytes {
		_ = out.Close()
		return "", 0, fmt.Errorf("%w: %s grew past remaining byte limit %d", ErrLimit, dstRel, remainingBytes)
	}
	if n != ent.Size {
		_ = out.Close()
		return "", 0, fmt.Errorf("%w: %s size mismatch (read %d, expected %d)", ErrFormat, dstRel, n, ent.Size)
	}
	if err := out.Chmod(0o644); err != nil {
		_ = out.Close()
		return "", 0, fmt.Errorf("chmod %s: %w", dstRel, err)
	}
	if err := out.Close(); err != nil {
		return "", 0, fmt.Errorf("close %s: %w", dstRel, err)
	}
	return dstPath, n, nil
}

func validateStageDstRel(dstRel string) ([]string, error) {
	if dstRel == "" || strings.HasPrefix(dstRel, "/") ||
		strings.ContainsRune(dstRel, 0) || strings.ContainsRune(dstRel, '\\') {
		return nil, fmt.Errorf("%w: invalid destination relative path %q", ErrFormat, dstRel)
	}
	parts := strings.Split(dstRel, "/")
	for _, p := range parts {
		if !isSafeStageBaseName(p) {
			return nil, fmt.Errorf("%w: invalid path segment %q in %q", ErrFormat, p, dstRel)
		}
	}
	return parts, nil
}

func mkdirAllExactMode(base, relSlash string, perm os.FileMode, created map[string]bool) error {
	if relSlash == "" || relSlash == "." {
		return nil
	}
	parts, err := validateStageDstRel(relSlash)
	if err != nil {
		return err
	}
	cur := base
	for _, part := range parts {
		cur = filepath.Join(cur, part)
		if created[cur] {
			continue
		}
		if err := os.Mkdir(cur, perm); err != nil {
			if !errors.Is(err, os.ErrExist) {
				return fmt.Errorf("create directory %s: %w", cur, err)
			}
			st, stErr := os.Lstat(cur)
			if stErr != nil {
				return fmt.Errorf("stat directory %s: %w", cur, stErr)
			}
			if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
				return fmt.Errorf("%w: %s is not a directory", ErrFormat, cur)
			}
		}
		if err := os.Chmod(cur, perm); err != nil {
			return fmt.Errorf("chmod directory %s: %w", cur, err)
		}
		created[cur] = true
	}
	return nil
}

func isSafeStageBaseName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	return !strings.ContainsAny(name, `/\`+"\x00")
}

// inspectELFNeededFile reads DT_NEEDED library names from a staged ELF file on disk
// using the bounded ELF reader.
func inspectELFNeededFile(filePath string, maxEntries int) ([]string, error) {
	info, err := InspectELFFile(filePath, maxEntries)
	if err != nil {
		return nil, err
	}
	return info.Needed, nil
}
