// Package vendorwake adopts Amazon's Pryon wake-word libraries, 32-bit bionic
// linker, and Alexa keyword models from a unit's own read-only Fire OS system
// partition into the device store, and runs the bionic pryon_stream helper
// inside a read-only chroot, namespace, rlimit, and seccomp sandbox. Every unit
// uses only its own firmware copy: none of these files are ever shipped in
// TECHO5 images, included in backups, or exported in diagnostics.
package vendorwake

import (
	"bufio"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/elfread"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/keywords"
)

const (
	// DefaultMaxBytes is the safety ceiling on total adopted bytes so a
	// misconfigured tree or unexpected model dump cannot fill flash.
	DefaultMaxBytes int64 = 80 * 1024 * 1024

	// DirName is the subdirectory under StoreDir that holds the adopted mini root.
	DirName = "vendor-wake"

	// ManifestName is the manifest written inside DirName.
	ManifestName = "manifest.json"

	// WantName is the newline-separated locale list inside DirName read by boot-time adoption.
	WantName = "want"

	// MissingName is the JSON cache inside DirName recording locales known absent
	// from this unit's Fire OS partition when the manifest lacks available_locales.
	MissingName = "missing"

	manifestVersion = 1
	requiredLocale  = "en-US"
	keywordWord     = "ALEXA"

	// Caps for walking model directories and reading build.prop so a malformed
	// or hostile tree cannot exhaust memory or stack depth during adoption.
	maxModelFiles     = 400
	maxModelDepth     = 8
	maxBuildPropBytes = 256 << 10
	maxBuildIDBytes   = 128

	// adoptLockName is the flock file in StoreDir that serializes all Adopt
	// callers (boot-time helper, CLI tools, and upload.Run).
	adoptLockName = ".vendor-wake.lock"

	// fullHashInterval bounds how long the size+mtime boot fast path may skip
	// full SHA-256 verification of the adopted files.
	fullHashInterval = 7 * 24 * time.Hour
)

// ELFInfo holds the ELF header fields and DT_NEEDED library names that adoption checks.
type ELFInfo struct {
	Class   elf.Class
	Machine elf.Machine
	Needed  []string
}

// ELFInspector reads ELF metadata from a file on disk. Tests substitute a fake
// implementation so they do not have to craft 32-bit ARM ELF binaries by hand.
type ELFInspector interface {
	Inspect(path string) (ELFInfo, error)
}

// stdELFInspector reads ELF headers and DT_NEEDED entries with the bounded ELF reader.
type stdELFInspector struct{}

func (stdELFInspector) Inspect(filePath string) (ELFInfo, error) {
	info, err := elfread.InspectFile(filePath, 0)
	if err != nil {
		return ELFInfo{}, err
	}
	return ELFInfo{
		Class:   info.Class,
		Machine: info.Machine,
		Needed:  info.Needed,
	}, nil
}

// inspectELFSafe wraps any ELFInspector in recover() so a malformed binary
// that triggers a parser panic is rejected as an error instead of crashing.
func inspectELFSafe(inspector ELFInspector, filePath string) (info ELFInfo, err error) {
	defer func() {
		if r := recover(); r != nil {
			info = ELFInfo{}
			err = fmt.Errorf("malformed ELF binary (parser panic: %v)", r)
		}
	}()
	return inspector.Inspect(filePath)
}

// Options configures an adoption run from a mounted Fire OS /system directory
// into the device store.
type Options struct {
	SystemDir   string           // mounted Fire OS /system directory (read-only)
	DavsDir     string           // Fire OS's downloads (DavsDir), read for Alexa when SystemDir has none in any language; empty: not looked at
	StoreDir    string           // writable device store directory; destination is <StoreDir>/vendor-wake
	Locales     []string         // extra locales to adopt alongside en-US when present, in order of preference
	Words       []string         // words to copy besides Alexa (folder names such as COMPUTER), each once (keywords.Pick); the words the store already holds are kept when the source has them
	DropWords   []string         // words the store holds that this copy lets go of
	DryRun      bool             // validate and plan without writing to StoreDir
	FromFile    bool             // the source is a file the owner brought, not the unit's own Fire OS: the copy is kept over boots
	MaxBytes    int64            // maximum total adopted bytes; defaults to DefaultMaxBytes when <= 0
	Inspector   ELFInspector     // defaults to the bounded ELF reader when nil
	TECHO5Build string           // current TECHO5 build identifier (layout.VersionString()), recorded in the manifest; callers pass it
	Now         func() time.Time // clock for periodic full-hash checks; defaults to time.Now when nil
	Ctx         context.Context  // optional cancellation context checked right before Adopt starts writing
}

// BinaryPair identifies an adopted (libpryon.so, linker) SHA-256 digest pair.
type BinaryPair struct {
	PryonSHA256  string
	LinkerSHA256 string
}

// knownPryonBuilds is an observational table of previously seen (libpryon.so,
// linker) SHA-256 pairs. Adoption NEVER blocks on this table: an unseen pair
// still succeeds, sets Result.UnseenBuild = true, and logs a warning with both
// SHA-256 digests.
var knownPryonBuilds = map[BinaryPair]bool{
	// Echo Dot 4 (brownie), Fire OS NS6575/8349: woke 5 of 5 on the device, 2026-12-22.
	{
		PryonSHA256:  "6c6d5b86b1273b27d5bfb316480d2f7f8877bcbe6929f8fdba0843699662c148",
		LinkerSHA256: "73dc93e06a9ce0a76b5353f2c282f1ac3dd0dccd0e8e7f06fc20e5433ef4a3dc",
	}: true,
}

// Manifest records the adopted firmware build, locales, and per-file checksums
// so later boots can verify the store in place without rewriting flash.
type Manifest struct {
	Version          int            `json:"version"`
	BuildID          string         `json:"build_id"`
	TECHO5Build      string         `json:"techo5_build,omitempty"`
	LastFullHashAt   int64          `json:"last_full_hash_at,omitempty"`
	Locales          []string       `json:"locales"`
	AvailableLocales []string       `json:"available_locales,omitempty"`
	ManifestHash     string         `json:"manifest_hash,omitempty"`
	Files            []ManifestFile `json:"files"`
}

// ManifestFile describes one adopted file relative to the vendor-wake root.
type ManifestFile struct {
	Path        string `json:"path"`
	Size        int64  `json:"size"`
	ModTimeUnix int64  `json:"mtime_unix,omitempty"`
	SHA256      string `json:"sha256"`
}

// Result summarizes what Adopt found and did.
type Result struct {
	Found            bool           // false when lib/libpryon.so is absent from SystemDir
	UpToDate         bool           // true when the existing store already matches and nothing was written
	DryRun           bool           // true when Options.DryRun was set
	BuildID          string         // ro.build.display.id from SystemDir/build.prop
	PryonSHA256      string         // SHA-256 hex digest of adopted system/lib/libpryon.so
	LinkerSHA256     string         // SHA-256 hex digest of adopted system/bin/linker
	UnseenBuild      bool           // true when the (libpryon.so, linker) SHA-256 pair was not previously seen (warning only)
	Locales          []string       // sorted list of locales adopted (or planned)
	AvailableLocales []string       // sorted list of ALEXA keyword locales present in SystemDir
	Words            []string       // sorted words besides Alexa adopted (or planned)
	FoundWords       keywords.Found // the words besides Alexa the source holds, with their languages: what an owner can choose to copy
	WordsOnly        bool           // AdoptWords: only words were taken, from a file made for another Echo model
	Files            int            // number of adopted files (excluding manifest.json)
	Bytes            int64          // total bytes of adopted files (excluding manifest.json)
}

type plannedFile struct {
	src  string      // resolved source path within SystemDir
	rel  string      // slash-separated path relative to vendor-wake/
	mode os.FileMode // destination file mode (0644, or 0755 for linker)
	size int64
}

// Adopt inspects a mounted Fire OS /system tree and copies Pryon, its DT_NEEDED
// closure, the 32-bit bionic linker, and the requested ALEXA keyword model sets
// into <StoreDir>/vendor-wake as a mini root for the helper's chroot.
func Adopt(opts Options) (Result, error) {
	res, err := adopt(opts)
	if err == nil && res.Found && opts.FromFile && !opts.DryRun {
		stopFollowingFireOS(opts.StoreDir)
	}
	return res, err
}

// followFireOSName is the store file with which a Dot's boot script copies the engine from the unit's own Fire
// OS again whenever the copy differs from it (techo5-vendor-wake-adopt touches it).
const followFireOSName = "vendor-wake.on"

// stopFollowingFireOS keeps an engine the owner brought from a file: the next boot would put the unit's own
// back, which may be the one that did not work (#866). Copying from the unit's Fire OS again turns it on again.
func stopFollowingFireOS(storeDir string) {
	if err := os.Remove(filepath.Join(filepath.Clean(storeDir), followFireOSName)); err == nil {
		slog.Info("vendor-wake: the engine from the file is kept; no longer copied from this unit's Fire OS at boot")
	} else if !errors.Is(err, os.ErrNotExist) {
		slog.Warn("vendor-wake: the next boot may copy this unit's own engine over the one from the file", "err", err)
	}
}

func adopt(opts Options) (Result, error) {
	if opts.SystemDir == "" {
		return Result{}, errors.New("system directory is required")
	}
	if opts.StoreDir == "" {
		return Result{}, errors.New("store directory is required")
	}
	if opts.Ctx != nil {
		if err := opts.Ctx.Err(); err != nil {
			return Result{}, err
		}
	}

	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	inspector := opts.Inspector
	if inspector == nil {
		inspector = stdELFInspector{}
	}
	techo5Build := opts.TECHO5Build
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()

	systemDir := filepath.Clean(opts.SystemDir)
	storeDir := filepath.Clean(opts.StoreDir)

	realSystem, err := filepath.EvalSymlinks(systemDir)
	if err != nil {
		return Result{}, fmt.Errorf("system directory %s: %w", systemDir, err)
	}
	sysInfo, err := os.Stat(realSystem)
	if err != nil {
		return Result{}, fmt.Errorf("system directory %s: %w", systemDir, err)
	}
	if !sysInfo.IsDir() {
		return Result{}, fmt.Errorf("system path %s is not a directory", systemDir)
	}

	dstDir := filepath.Join(storeDir, DirName)
	stageDir := filepath.Join(storeDir, DirName+".new")
	backupDir := filepath.Join(storeDir, DirName+".old")

	// Serialize all non-dry-run Adopt callers (boot helper, CLI, upload.Run) on a
	// shared exclusive flock in storeDir so concurrent runs never race on the
	// .new / .old / vendor-wake rename sequence.
	if !opts.DryRun {
		unlock, err := acquireAdoptLock(storeDir)
		if err != nil {
			return Result{}, fmt.Errorf("lock vendor-wake store: %w", err)
		}
		defer unlock()
	}

	// Clean up leftovers from an interrupted prior run before doing any work.
	if !opts.DryRun {
		if err := cleanStaleStore(dstDir, stageDir, backupDir); err != nil {
			return Result{}, err
		}
	}

	// Absence of libpryon.so is not an error: some firmware images do not carry Pryon.
	pryonPath := filepath.Join(systemDir, "lib", "libpryon.so")
	if _, err := os.Lstat(pryonPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Result{Found: false, DryRun: opts.DryRun}, nil
		}
		return Result{}, fmt.Errorf("stat lib/libpryon.so: %w", err)
	}

	buildID, err := readBuildID(realSystem, systemDir)
	if err != nil {
		return Result{}, err
	}

	var planned []plannedFile

	linkerFile, err := planLinker(realSystem, systemDir, inspector)
	if err != nil {
		return Result{}, err
	}
	planned = append(planned, linkerFile)

	libFiles, err := planLibraryClosure(realSystem, systemDir, inspector)
	if err != nil {
		return Result{}, err
	}
	planned = append(planned, libFiles...)

	availableLocales, err := discoverAvailableLocales(realSystem, systemDir)
	if err != nil {
		return Result{}, err
	}

	words, err := adoptWords(opts, dstDir)
	if err != nil {
		return Result{}, err
	}
	modelFiles, adoptedLocales, adoptedWords, err := planModels(realSystem, systemDir, opts.Locales, words, dstDir)
	if errors.Is(err, errNoAlexa) && opts.DavsDir != "" {
		var alexa []plannedFile
		alexa, adoptedLocales, availableLocales, err = planDownloaded(opts.DavsDir, opts.Locales)
		modelFiles = append(modelFiles, alexa...)
		sort.Strings(adoptedLocales)
	}
	if err != nil {
		return Result{}, err
	}
	found := discoverWords(realSystem, systemDir, opts.Locales)
	planned = append(planned, modelFiles...)
	// A word the store holds that this source does not (one copied from another model's file, or
	// from another build) is kept as the store has it.
	for _, w := range words {
		if slices.Contains(adoptedWords, w) {
			continue
		}
		kept, err := keptWordFiles(dstDir, w)
		if err != nil {
			return Result{}, err
		}
		if len(kept) > 0 {
			planned = append(planned, kept...)
			adoptedWords = append(adoptedWords, w)
		}
	}
	sort.Strings(adoptedWords)

	sort.Slice(planned, func(i, j int) bool {
		return planned[i].rel < planned[j].rel
	})

	var totalBytes int64
	for _, p := range planned {
		totalBytes += p.size
	}
	if totalBytes > maxBytes {
		var dropped []string
		planned, adoptedLocales, dropped, totalBytes = dropVariantsToFit(planned, adoptedLocales, opts.Locales, totalBytes, maxBytes)
		if len(dropped) > 0 {
			slog.Info("vendor wake: regional variants left out to fit the copy limit", "dropped", dropped, "kept", adoptedLocales)
		}
	}
	if totalBytes > maxBytes {
		return Result{}, fmt.Errorf("adopted files total %d bytes, exceeding %d-byte limit", totalBytes, maxBytes)
	}

	if extra := planModelLibraries(realSystem, systemDir, libFiles, maxBytes-totalBytes, inspector); len(extra) > 0 {
		planned = append(planned, extra...)
		for _, f := range extra {
			totalBytes += f.size
		}
		sort.Slice(planned, func(i, j int) bool { return planned[i].rel < planned[j].rel })
	}

	prevPryonSHA, prevLinkerSHA := readPreviousBinaryHashes(dstDir)

	outcome, refreshed := verifyStore(dstDir, buildID, techo5Build, adoptedLocales, availableLocales, planned, now)
	switch outcome {
	case verifyUpToDate:
		pryonSHA, linkerSHA := manifestBinaryHashes(refreshed.Files)
		return Result{
			Found:            true,
			UpToDate:         true,
			DryRun:           opts.DryRun,
			BuildID:          buildID,
			PryonSHA256:      pryonSHA,
			LinkerSHA256:     linkerSHA,
			UnseenBuild:      isUnseenBuild(pryonSHA, linkerSHA, prevPryonSHA, prevLinkerSHA),
			Locales:          adoptedLocales,
			AvailableLocales: availableLocales,
			Words:            adoptedWords,
			FoundWords:       found,
			Files:            len(planned),
			Bytes:            totalBytes,
		}, nil
	case verifyUpToDateRefreshManifest:
		if !opts.DryRun {
			if opts.Ctx != nil {
				if err := opts.Ctx.Err(); err != nil {
					return Result{}, err
				}
			}
			if err := writeManifestAtomic(dstDir, refreshed); err != nil {
				return Result{}, err
			}
			forgetMissing(storeDir)
		}
		pryonSHA, linkerSHA := manifestBinaryHashes(refreshed.Files)
		return Result{
			Found:            true,
			UpToDate:         true,
			DryRun:           opts.DryRun,
			BuildID:          buildID,
			PryonSHA256:      pryonSHA,
			LinkerSHA256:     linkerSHA,
			UnseenBuild:      isUnseenBuild(pryonSHA, linkerSHA, prevPryonSHA, prevLinkerSHA),
			Locales:          adoptedLocales,
			AvailableLocales: availableLocales,
			Words:            adoptedWords,
			FoundWords:       found,
			Files:            len(planned),
			Bytes:            totalBytes,
		}, nil
	}

	if opts.DryRun {
		pryonSHA, linkerSHA, err := plannedBinaryHashes(planned)
		if err != nil {
			return Result{}, err
		}
		return Result{
			Found:            true,
			DryRun:           true,
			BuildID:          buildID,
			PryonSHA256:      pryonSHA,
			LinkerSHA256:     linkerSHA,
			UnseenBuild:      isUnseenBuild(pryonSHA, linkerSHA, prevPryonSHA, prevLinkerSHA),
			Locales:          adoptedLocales,
			AvailableLocales: availableLocales,
			Words:            adoptedWords,
			FoundWords:       found,
			Files:            len(planned),
			Bytes:            totalBytes,
		}, nil
	}

	// Check cancellation right before Adopt starts writing to StoreDir; once
	// stageAndReplace begins, leave the atomic staging and rename uninterrupted.
	if opts.Ctx != nil {
		if err := opts.Ctx.Err(); err != nil {
			return Result{}, err
		}
	}

	writtenBytes, pryonSHA, linkerSHA, err := stageAndReplace(storeDir, dstDir, stageDir, backupDir, buildID, techo5Build, adoptedLocales, availableLocales, planned, maxBytes, now)
	if err != nil {
		return Result{}, err
	}

	res := Result{
		Found:            true,
		BuildID:          buildID,
		PryonSHA256:      pryonSHA,
		LinkerSHA256:     linkerSHA,
		UnseenBuild:      isUnseenBuild(pryonSHA, linkerSHA, prevPryonSHA, prevLinkerSHA),
		Locales:          adoptedLocales,
		AvailableLocales: availableLocales,
		Words:            adoptedWords,
		FoundWords:       found,
		Files:            len(planned),
		Bytes:            writtenBytes,
	}
	logAdoptedBuild(res)
	return res, nil
}

// cleanStaleStore clears what an interrupted copy left. Checking with Lstat first avoids touching the
// store when nothing is stale.
func cleanStaleStore(dstDir, stageDir, backupDir string) error {
	if _, err := os.Lstat(stageDir); err == nil {
		if err := os.RemoveAll(stageDir); err != nil {
			return fmt.Errorf("remove stale staging directory: %w", err)
		}
	}
	if _, err := os.Lstat(dstDir); err == nil {
		if _, err := os.Lstat(backupDir); err == nil {
			if err := os.RemoveAll(backupDir); err != nil {
				return fmt.Errorf("remove stale backup directory: %w", err)
			}
		}
	} else if errors.Is(err, os.ErrNotExist) {
		// A run that stopped between its two renames left the last copy as the backup only: it is
		// put back, then checked like any copy (and replaced if it is not right), rather than left on
		// the flash for good.
		if st, err := os.Lstat(backupDir); err == nil && st.IsDir() {
			if err := os.Rename(backupDir, dstDir); err != nil {
				return fmt.Errorf("put back the last copy: %w", err)
			}
		}
	}
	return nil
}

func manifestBinaryHashes(files []ManifestFile) (pryonSHA, linkerSHA string) {
	for _, f := range files {
		switch f.Path {
		case "system/lib/libpryon.so":
			pryonSHA = f.SHA256
		case "system/bin/linker":
			linkerSHA = f.SHA256
		}
	}
	return pryonSHA, linkerSHA
}

func plannedBinaryHashes(planned []plannedFile) (pryonSHA, linkerSHA string, err error) {
	for _, p := range planned {
		switch p.rel {
		case "system/lib/libpryon.so":
			pryonSHA, err = sha256File(p.src)
			if err != nil {
				return "", "", fmt.Errorf("hash %s: %w", p.rel, err)
			}
		case "system/bin/linker":
			linkerSHA, err = sha256File(p.src)
			if err != nil {
				return "", "", fmt.Errorf("hash %s: %w", p.rel, err)
			}
		}
	}
	return pryonSHA, linkerSHA, nil
}

func readPreviousBinaryHashes(dstDir string) (pryonSHA, linkerSHA string) {
	raw, err := os.ReadFile(filepath.Join(dstDir, ManifestName))
	if err != nil {
		return "", ""
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return "", ""
	}
	return manifestBinaryHashes(m.Files)
}

func isUnseenBuild(pryonSHA, linkerSHA, prevPryonSHA, prevLinkerSHA string) bool {
	if pryonSHA == "" || linkerSHA == "" {
		return true
	}
	if knownPryonBuilds[BinaryPair{PryonSHA256: pryonSHA, LinkerSHA256: linkerSHA}] {
		return false
	}
	if prevPryonSHA != "" && prevLinkerSHA != "" &&
		pryonSHA == prevPryonSHA && linkerSHA == prevLinkerSHA {
		return false
	}
	return true
}

func logAdoptedBuild(res Result) {
	if !res.Found || res.DryRun {
		return
	}
	if res.UnseenBuild {
		slog.Warn("vendor-wake: adopted libpryon.so/linker build not seen before",
			"build_id", res.BuildID,
			"pryon_sha256", res.PryonSHA256,
			"linker_sha256", res.LinkerSHA256)
		return
	}
	slog.Info("vendor-wake: adopted libpryon.so and linker",
		"build_id", res.BuildID,
		"pryon_sha256", res.PryonSHA256,
		"linker_sha256", res.LinkerSHA256)
}

// acquireAdoptLock takes an exclusive flock on <storeDir>/.vendor-wake.lock,
// retrying on EINTR. The returned closure releases and closes the lock file.
func acquireAdoptLock(storeDir string) (func(), error) {
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(storeDir, adoptLockName)
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if err == nil {
			break
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		_ = f.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// sanitizeBuildID strips ANSI/VT100 escape sequences and control/format
// characters from a build.prop value and bounds it to maxBuildIDBytes on a
// valid UTF-8 boundary.
func sanitizeBuildID(raw string) string {
	var b strings.Builder
	s := strings.TrimSpace(raw)
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) {
			switch s[i+1] {
			case '[': // CSI sequence: ESC [ ... <final 0x40..0x7e>
				j := i + 2
				for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
					j++
				}
				if j < len(s) {
					j++
				}
				i = j
				continue
			case ']': // OSC sequence: ESC ] ... (BEL or ESC \)
				j := i + 2
				for j < len(s) {
					if s[j] == 0x07 {
						j++
						break
					}
					if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
						j += 2
						break
					}
					j++
				}
				i = j
				continue
			default:
				i += 2
				continue
			}
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			i++
			continue
		}
		i += size
		if r < 0x20 || r == 0x7f || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		if b.Len()+size > maxBuildIDBytes {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// readBuildID parses ro.build.display.id from <system>/build.prop within a fixed size cap.
func readBuildID(realSystem, systemDir string) (string, error) {
	propPath, err := resolveWithin(realSystem, filepath.Join(systemDir, "build.prop"))
	if err != nil {
		return "", fmt.Errorf("read build.prop: %w", err)
	}
	st, err := os.Lstat(propPath)
	if err != nil || !st.Mode().IsRegular() {
		return "", fmt.Errorf("build.prop is not a regular file")
	}
	if st.Size() > maxBuildPropBytes {
		return "", fmt.Errorf("build.prop (%d bytes) exceeds %d-byte limit", st.Size(), maxBuildPropBytes)
	}
	f, err := os.Open(propPath)
	if err != nil {
		return "", fmt.Errorf("open build.prop: %w", err)
	}
	defer f.Close()

	scanner := bufio.NewScanner(io.LimitReader(f, maxBuildPropBytes))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if strings.TrimSpace(k) == "ro.build.display.id" {
			id := sanitizeBuildID(v)
			if id != "" {
				return id, nil
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("scan build.prop: %w", err)
	}
	return "", errors.New("ro.build.display.id not found in build.prop")
}

// planLinker validates that <system>/bin/linker is a 32-bit ARM ELF binary.
func planLinker(realSystem, systemDir string, inspector ELFInspector) (plannedFile, error) {
	realLinker, err := resolveWithin(realSystem, filepath.Join(systemDir, "bin", "linker"))
	if err != nil {
		return plannedFile{}, fmt.Errorf("bin/linker: %w", err)
	}
	st, err := os.Stat(realLinker)
	if err != nil {
		return plannedFile{}, fmt.Errorf("bin/linker: %w", err)
	}
	if !st.Mode().IsRegular() {
		return plannedFile{}, errors.New("bin/linker is not a regular file")
	}

	info, err := inspectELFSafe(inspector, realLinker)
	if err != nil {
		return plannedFile{}, fmt.Errorf("inspect bin/linker: %w", err)
	}
	if err := checkARM32ELF("bin/linker", info); err != nil {
		return plannedFile{}, err
	}

	return plannedFile{
		src:  realLinker,
		rel:  "system/bin/linker",
		mode: 0o755,
		size: st.Size(),
	}, nil
}

// resolveLibrary finds a library in <system>/lib or, as on the Echo 4th gen, in <system>/vendor/lib. When
// neither has it, the error is the one for lib.
func resolveLibrary(realSystem, systemDir, name string) (string, error) {
	realLib, err := resolveWithin(realSystem, filepath.Join(systemDir, "lib", name))
	if errors.Is(err, os.ErrNotExist) {
		realVendor, vendorErr := resolveWithin(realSystem, filepath.Join(systemDir, "vendor", "lib", name))
		if !errors.Is(vendorErr, os.ErrNotExist) {
			return realVendor, vendorErr
		}
	}
	return realLib, err
}

// planLibraryClosure walks DT_NEEDED recursively from lib/libpryon.so within <system>/lib and
// <system>/vendor/lib. All are stored in system/lib.
func planLibraryClosure(realSystem, systemDir string, inspector ELFInspector) ([]plannedFile, error) {
	return planLibrary(realSystem, systemDir, "libpryon.so", map[string]bool{}, inspector)
}

// planModelLibraries is the libraries a model set has the engine open (keywords.ModelLib), each with what only
// it needs, besides the engine's own closure and within budget bytes. One that can't be taken is left out:
// the engine was copied without them before, and most words need none.
func planModelLibraries(realSystem, systemDir string, engine []plannedFile, budget int64, inspector ELFInspector) []plannedFile {
	dir, err := resolveWithin(realSystem, filepath.Join(systemDir, "lib"))
	if err != nil {
		return nil
	}
	entries, err := os.ReadDir(dir) // sorted
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	for _, f := range engine {
		seen[path.Base(f.rel)] = true
	}
	var out []plannedFile
	for _, e := range entries {
		name := e.Name()
		if !keywords.ModelLib(name) || seen[name] {
			continue
		}
		with := maps.Clone(seen)
		files, err := planLibrary(realSystem, systemDir, name, with, inspector)
		var size int64
		for _, f := range files {
			size += f.size
		}
		if err == nil && size > budget {
			err = fmt.Errorf("%d bytes, and %d left of the copy limit", size, budget)
		}
		if err != nil {
			slog.Warn("vendor wake: a library a wake word may need was left out", "library", name, "err", err)
			continue
		}
		seen = with
		budget -= size
		out = append(out, files...)
	}
	return out
}

// planLibrary walks DT_NEEDED recursively from a library, leaving out those in seen, to which it adds the rest.
func planLibrary(realSystem, systemDir, start string, seen map[string]bool, inspector ELFInspector) ([]plannedFile, error) {
	queue := []string{start}
	seen[start] = true
	neededBy := map[string]string{}
	var planned []plannedFile

	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]

		if !isSafeBaseName(name) {
			return nil, fmt.Errorf("invalid library name %q", name)
		}

		realLib, err := resolveLibrary(realSystem, systemDir, name)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				if parent := neededBy[name]; parent != "" {
					return nil, fmt.Errorf("missing dependency %q (needed by %q)", name, parent)
				}
				return nil, fmt.Errorf("missing library %q", name)
			}
			return nil, fmt.Errorf("lib/%s: %w", name, err)
		}

		st, err := os.Stat(realLib)
		if err != nil {
			return nil, fmt.Errorf("lib/%s: %w", name, err)
		}
		if !st.Mode().IsRegular() {
			return nil, fmt.Errorf("lib/%s is not a regular file", name)
		}

		info, err := inspectELFSafe(inspector, realLib)
		if err != nil {
			return nil, fmt.Errorf("inspect lib/%s: %w", name, err)
		}
		if err := checkARM32ELF("lib/"+name, info); err != nil {
			return nil, err
		}

		planned = append(planned, plannedFile{
			src:  realLib,
			rel:  path.Join("system/lib", name),
			mode: 0o644,
			size: st.Size(),
		})

		for _, dep := range info.Needed {
			if !isSafeBaseName(dep) {
				return nil, fmt.Errorf("invalid DT_NEEDED entry %q in lib/%s", dep, name)
			}
			if !seen[dep] {
				seen[dep] = true
				neededBy[dep] = name
				queue = append(queue, dep)
			}
		}
	}

	return planned, nil
}

func checkARM32ELF(label string, info ELFInfo) error {
	if info.Class != elf.ELFCLASS32 || info.Machine != elf.EM_ARM {
		return fmt.Errorf("%s is %s/%s, want %s/%s", label, info.Class, info.Machine, elf.ELFCLASS32, elf.EM_ARM)
	}
	return nil
}

// discoverAvailableLocales scans <system>/local/models/keyword for every valid
// locale directory that holds an ALEXA/pryon.manifest file inside realSystem.
// Recording this list in manifest.json lets the runtime choose regional variants
// actually present on the unit and skip futile adoptions for absent locales.
func discoverAvailableLocales(realSystem, systemDir string) ([]string, error) {
	kwPath := filepath.Join(systemDir, "local", "models", "keyword")
	realKW, err := resolveWithin(realSystem, kwPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("keyword models directory: %w", err)
	}
	st, err := os.Stat(realKW)
	if err != nil {
		return nil, fmt.Errorf("keyword models directory: %w", err)
	}
	if !st.IsDir() {
		return nil, nil
	}
	entries, err := os.ReadDir(realKW)
	if err != nil {
		return nil, fmt.Errorf("read keyword models directory: %w", err)
	}

	var avail []string
	for _, entry := range entries {
		name := entry.Name()
		if !isValidWantLocale(name) {
			continue
		}
		manifestPath := filepath.Join(realKW, name, keywordWord, "pryon.manifest")
		realManifest, err := resolveWithin(realSystem, manifestPath)
		if err != nil {
			continue
		}
		mst, err := os.Stat(realManifest)
		if err != nil || !mst.Mode().IsRegular() {
			continue
		}
		avail = append(avail, name)
	}
	sort.Strings(avail)
	return avail, nil
}

// adoptWords is the words a copy takes besides Alexa: those asked for and those the store already holds
// (so a copy for another language, or of a newer build, keeps them), less those let go of.
func adoptWords(opts Options, dstDir string) ([]string, error) {
	asked, ok := keywords.Words(opts.Words)
	if !ok {
		return nil, fmt.Errorf("invalid word in %q", opts.Words)
	}
	drop, ok := keywords.Words(opts.DropWords)
	if !ok {
		return nil, fmt.Errorf("invalid word in %q", opts.DropWords)
	}
	all := append(asked, storeWords(dstDir)...)
	var out []string
	for _, w := range all {
		if !slices.Contains(drop, w) && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	if len(out) > keywords.MaxWords {
		return nil, fmt.Errorf("more than %d words asked for", keywords.MaxWords)
	}
	return out, nil
}

// storeWords is the words besides Alexa the store's manifest lists files for.
func storeWords(dstDir string) []string {
	m, ok := readManifestMeta(filepath.Dir(dstDir))
	if !ok {
		return nil
	}
	var out []string
	for _, f := range m.Files {
		rest, ok := strings.CutPrefix(f.Path, "system/local/models/keyword/")
		if !ok {
			continue
		}
		parts := strings.SplitN(rest, "/", 3)
		if len(parts) < 3 || parts[1] == keywordWord || !keywords.ValidWord(parts[1]) || slices.Contains(out, parts[1]) {
			continue
		}
		out = append(out, parts[1])
	}
	sort.Strings(out)
	return out
}

// keptWordFiles plans the store's own files of word's folders (any locale) as its manifest lists them,
// to copy into a new copy unchanged. A listed file that is not a regular file inside the store is an
// error: the copy then fails rather than dropping half a word.
func keptWordFiles(dstDir, word string) ([]plannedFile, error) {
	if word == keywordWord || !keywords.ValidWord(word) {
		return nil, nil
	}
	m, ok := readManifestMeta(filepath.Dir(dstDir))
	if !ok {
		return nil, nil
	}
	var out []plannedFile
	for _, f := range m.Files {
		rest, ok := strings.CutPrefix(f.Path, "system/local/models/keyword/")
		if !ok {
			continue
		}
		parts := strings.SplitN(rest, "/", 3)
		if len(parts) < 3 || parts[1] != word {
			continue
		}
		if !isValidWantLocale(parts[0]) || path.Clean(f.Path) != f.Path || strings.Contains(f.Path, "..") {
			return nil, fmt.Errorf("store lists an unsafe path %q", f.Path)
		}
		src := filepath.Join(dstDir, filepath.FromSlash(f.Path))
		st, err := os.Lstat(src)
		if err != nil || !st.Mode().IsRegular() {
			return nil, fmt.Errorf("the store's %s is missing or not a file", f.Path)
		}
		out = append(out, plannedFile{src: src, rel: f.Path, mode: st.Mode().Perm(), size: st.Size()})
	}
	return out, nil
}

// WordsOptions configures a copy of words alone from a file made for another Echo model into a store
// that already holds Amazon's engine (AdoptWords).
type WordsOptions struct {
	WordsDir    string   // staged /system holding the other model's keyword folders (read-only)
	StoreDir    string   // device store directory; destination is <StoreDir>/vendor-wake
	Locales     []string // locales in order of preference for each word (en-US is the fallback)
	Words       []string // words to copy (keywords.Words); none: only list the words WordsDir holds
	TECHO5Build string
	Now         func() time.Time
	Ctx         context.Context
}

// ErrNoEngineCopy is AdoptWords' refusal when the store holds no copy of Amazon's engine to add words to.
var ErrNoEngineCopy = errors.New("no copy of Amazon's engine on this device to add words to")

// AdoptWords adds words from another Echo model's keyword folders to the store's copy, keeping its
// engine, Alexa, build and every word it holds (one asked for again is replaced). Words always take the
// locale order the owner's device uses. Result.FoundWords lists the words WordsDir holds.
func AdoptWords(opts WordsOptions) (Result, error) {
	if opts.WordsDir == "" || opts.StoreDir == "" {
		return Result{}, errors.New("words and store directories are required")
	}
	if opts.Ctx != nil {
		if err := opts.Ctx.Err(); err != nil {
			return Result{}, err
		}
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	asked, ok := keywords.Words(opts.Words)
	if !ok {
		return Result{}, fmt.Errorf("invalid word in %q", opts.Words)
	}
	for _, raw := range opts.Locales {
		if loc := strings.TrimSpace(raw); loc != "" && !isSafeBaseName(loc) {
			return Result{}, fmt.Errorf("invalid locale name %q", loc)
		}
	}
	wordsDir := filepath.Clean(opts.WordsDir)
	realWords, err := filepath.EvalSymlinks(wordsDir)
	if err != nil {
		return Result{}, fmt.Errorf("words directory %s: %w", wordsDir, err)
	}
	storeDir := filepath.Clean(opts.StoreDir)
	dstDir := filepath.Join(storeDir, DirName)
	stageDir := filepath.Join(storeDir, DirName+".new")
	backupDir := filepath.Join(storeDir, DirName+".old")

	unlock, err := acquireAdoptLock(storeDir)
	if err != nil {
		return Result{}, fmt.Errorf("lock vendor-wake store: %w", err)
	}
	defer unlock()
	if err := cleanStaleStore(dstDir, stageDir, backupDir); err != nil {
		return Result{}, err
	}
	m, ok := readManifestMeta(storeDir)
	if !ok || len(m.Files) == 0 {
		return Result{}, ErrNoEngineCopy
	}
	if pryonSHA, _ := manifestBinaryHashes(m.Files); pryonSHA == "" {
		return Result{}, ErrNoEngineCopy
	}
	found := discoverWords(realWords, wordsDir, opts.Locales)

	has := func(loc, word string) bool {
		if word == keywordWord || !isSafeBaseName(loc) {
			return false
		}
		_, ok := keywordDirIn(realWords, wordsDir, loc, word)
		return ok
	}
	var (
		planned   []plannedFile
		newWords  []string
		fileCount int
	)
	for _, d := range keywords.Pick(asked, opts.Locales, keywordLocales(realWords, wordsDir), has) {
		if d.Word == keywordWord {
			continue
		}
		real, err := resolveWithin(realWords, filepath.Join(wordsDir, filepath.FromSlash(d.Path())))
		if err != nil {
			return Result{}, fmt.Errorf("locale %s %s: %w", d.Locale, d.Word, err)
		}
		files, err := walkModelDir(realWords, real, path.Join("system", d.Path()), map[string]bool{real: true}, 0, &fileCount)
		if err != nil {
			return Result{}, fmt.Errorf("locale %s %s: %w", d.Locale, d.Word, err)
		}
		planned = append(planned, files...)
		newWords = append(newWords, d.Word)
	}
	held := storeWords(dstDir)
	res := Result{
		Found:            true,
		BuildID:          m.BuildID,
		Locales:          m.Locales,
		AvailableLocales: m.AvailableLocales,
		FoundWords:       found,
		WordsOnly:        true,
	}
	res.PryonSHA256, res.LinkerSHA256 = manifestBinaryHashes(m.Files)
	if len(newWords) == 0 {
		res.UpToDate = true
		res.Words = held
		res.Files = len(m.Files)
		for _, f := range m.Files {
			res.Bytes += f.Size
		}
		return res, nil
	}

	// Everything the store holds stays, as it is, but the old folders of a word copied anew.
	for _, f := range m.Files {
		if w := manifestWord(f.Path); w != "" && slices.Contains(newWords, w) {
			continue
		}
		if path.Clean(f.Path) != f.Path || strings.HasPrefix(f.Path, "/") || strings.Contains(f.Path, "..") {
			return Result{}, fmt.Errorf("store lists an unsafe path %q", f.Path)
		}
		src := filepath.Join(dstDir, filepath.FromSlash(f.Path))
		st, err := os.Lstat(src)
		if err != nil || !st.Mode().IsRegular() {
			return Result{}, fmt.Errorf("the store's %s is missing or not a file", f.Path)
		}
		planned = append(planned, plannedFile{src: src, rel: f.Path, mode: st.Mode().Perm(), size: st.Size()})
	}
	sort.Slice(planned, func(i, j int) bool { return planned[i].rel < planned[j].rel })
	var total int64
	for _, p := range planned {
		total += p.size
	}
	if total > DefaultMaxBytes {
		return Result{}, fmt.Errorf("adopted files total %d bytes, exceeding %d-byte limit", total, int64(DefaultMaxBytes))
	}
	if opts.Ctx != nil {
		if err := opts.Ctx.Err(); err != nil {
			return Result{}, err
		}
	}
	written, _, _, err := stageAndReplace(storeDir, dstDir, stageDir, backupDir, m.BuildID, opts.TECHO5Build, m.Locales, m.AvailableLocales, planned, DefaultMaxBytes, nowFn().UTC())
	if err != nil {
		return Result{}, err
	}
	for _, w := range newWords {
		if !slices.Contains(held, w) {
			held = append(held, w)
		}
	}
	sort.Strings(held)
	res.Words = held
	res.Files = len(planned)
	res.Bytes = written
	slog.Info("vendor-wake: copied words alone from a file (another model's, or a word file)", "words", newWords, "build_id", m.BuildID)
	return res, nil
}

// manifestWord is the word (besides Alexa) whose keyword folder holds the store path p, or "".
func manifestWord(p string) string {
	rest, ok := strings.CutPrefix(p, "system/local/models/keyword/")
	if !ok {
		return ""
	}
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) < 3 || parts[1] == keywordWord || !keywords.ValidWord(parts[1]) {
		return ""
	}
	return parts[1]
}

// keywordDirIn resolves <system>/local/models/keyword/<loc>/<word> inside realSystem, and whether it is a
// directory holding a regular pryon.manifest.
func keywordDirIn(realSystem, systemDir, loc, word string) (string, bool) {
	dir := filepath.Join(systemDir, "local", "models", "keyword", loc, word)
	real, err := resolveWithin(realSystem, dir)
	if err != nil {
		return "", false
	}
	if st, err := os.Stat(real); err != nil || !st.IsDir() {
		return "", false
	}
	m, err := resolveWithin(realSystem, filepath.Join(dir, "pryon.manifest"))
	if err != nil {
		return "", false
	}
	if st, err := os.Stat(m); err != nil || !st.Mode().IsRegular() {
		return "", false
	}
	return real, true
}

// discoverWords lists the words besides Alexa the source holds, with their languages, locales first: what the
// owner may choose to copy.
func discoverWords(realSystem, systemDir string, locales []string) keywords.Found {
	out := keywords.Found{}
	for _, loc := range keywords.Order(locales, keywordLocales(realSystem, systemDir)) {
		if !isValidWantLocale(loc) {
			continue
		}
		real, err := resolveWithin(realSystem, filepath.Join(systemDir, "local", "models", "keyword", loc))
		if err != nil {
			continue
		}
		entries, err := os.ReadDir(real)
		if err != nil {
			continue
		}
		for _, e := range entries {
			w := e.Name()
			if w == keywordWord || !keywords.ValidWord(w) {
				continue
			}
			if _, ok := keywordDirIn(realSystem, systemDir, loc, w); ok {
				out.Add(w, loc)
			}
		}
	}
	return out
}

// keywordLocales lists the languages a source has a keyword folder for, sorted. Best effort.
func keywordLocales(realSystem, systemDir string) []string {
	real, err := resolveWithin(realSystem, filepath.Join(systemDir, "local", "models", "keyword"))
	if err != nil {
		return nil
	}
	entries, err := os.ReadDir(real) // sorted
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if isValidWantLocale(e.Name()) && keywords.ValidLocale(e.Name()) && len(out) < keywords.MaxLocales {
			out = append(out, e.Name())
		}
	}
	return out
}

// holdsOnlyElsewhere is whether the store's copy in dstDir holds a word, but not in locale: a new copy then
// leaves it as it is rather than changing its language.
func holdsOnlyElsewhere(dstDir, locale, word string) bool {
	if st, err := os.Stat(filepath.Join(dstDir, "system", "local", "models", "keyword", locale, word)); err == nil && st.IsDir() {
		return false
	}
	return slices.Contains(storeWords(dstDir), word)
}

// dropVariantsToFit leaves regional variants of Alexa out of planned, the least preferred first (in the
// order of requested), until total fits limit. Alexa in en-US and in the first requested locale that was
// planned (the one the engine runs in) stay, and so do the words. A Spanish Echo Show holds es-ES, es-US
// and es-MX, which with en-US and the engine top 80 MiB (#866). It returns the files, the locales and
// the dropped locales (each sorted) and the new total.
func dropVariantsToFit(planned []plannedFile, locales, requested []string, total, limit int64) ([]plannedFile, []string, []string, int64) {
	var order []string
	for _, raw := range requested {
		loc := strings.TrimSpace(raw)
		if loc == requiredLocale || slices.Contains(order, loc) || !slices.Contains(locales, loc) {
			continue
		}
		order = append(order, loc)
	}
	var dropped []string
	for i := len(order) - 1; i > 0 && total > limit; i-- {
		prefix := path.Join("system", "local", "models", "keyword", order[i], keywordWord) + "/"
		planned = slices.DeleteFunc(planned, func(p plannedFile) bool {
			if strings.HasPrefix(p.rel, prefix) {
				total -= p.size
				return true
			}
			return false
		})
		dropped = append(dropped, order[i])
		locales = slices.DeleteFunc(slices.Clone(locales), func(l string) bool { return l == order[i] })
	}
	sort.Strings(dropped)
	return planned, locales, dropped, total
}

// planModels collects the keyword model files keywords.Pick chooses: Alexa for en-US (or, on a unit without
// it, the locale keywords.Base puts in its place) and the requested locales, and each word once. It returns the files, the locales Alexa was taken from, and the
// words (besides Alexa) taken.
func planModels(realSystem, systemDir string, extraLocales, words []string, dstDir string) ([]plannedFile, []string, []string, error) {
	for _, raw := range extraLocales {
		if loc := strings.TrimSpace(raw); loc != "" && !isSafeBaseName(loc) {
			return nil, nil, nil, fmt.Errorf("invalid locale name %q", loc)
		}
	}
	// Alexa's en-US folder, where there is one, must be a directory inside the system.
	haveRequired := true
	alexaPath := filepath.Join(systemDir, "local", "models", "keyword", requiredLocale, keywordWord)
	realAlexa, err := resolveWithin(realSystem, alexaPath)
	if errors.Is(err, os.ErrNotExist) {
		haveRequired = false
	} else if err != nil {
		return nil, nil, nil, fmt.Errorf("locale %s: %w", requiredLocale, err)
	} else if st, err := os.Stat(realAlexa); err != nil {
		return nil, nil, nil, fmt.Errorf("locale %s: %w", requiredLocale, err)
	} else if !st.IsDir() {
		return nil, nil, nil, fmt.Errorf("required %s %s model path is not a directory", requiredLocale, keywordWord)
	}

	chosen := keywords.Order(extraLocales, nil)
	has := func(loc, word string) bool {
		if loc == requiredLocale && word == keywordWord {
			return haveRequired
		}
		if !isSafeBaseName(loc) {
			return false
		}
		if word == keywordWord {
			if !haveRequired {
				// One may have to stand in for en-US, so it needs its manifest.
				_, ok := keywordDirIn(realSystem, systemDir, loc, word)
				return ok
			}
			// Alexa in another language: a folder is enough, as before.
			real, err := resolveWithin(realSystem, filepath.Join(systemDir, "local", "models", "keyword", loc, word))
			if err != nil {
				return false
			}
			st, err := os.Stat(real)
			return err == nil && st.IsDir()
		}
		if !slices.Contains(chosen, loc) && holdsOnlyElsewhere(dstDir, loc, word) {
			return false
		}
		_, ok := keywordDirIn(realSystem, systemDir, loc, word)
		return ok
	}

	var (
		planned        []plannedFile
		adoptedLocales []string
		adoptedWords   []string
		fileCount      int
	)
	for _, d := range keywords.Pick(words, extraLocales, keywordLocales(realSystem, systemDir), has) {
		real, err := resolveWithin(realSystem, filepath.Join(systemDir, filepath.FromSlash(d.Path())))
		if err != nil {
			return nil, nil, nil, fmt.Errorf("locale %s %s: %w", d.Locale, d.Word, err)
		}
		relPrefix := path.Join("system", d.Path())
		visitedDirs := map[string]bool{real: true}
		files, err := walkModelDir(realSystem, real, relPrefix, visitedDirs, 0, &fileCount)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("locale %s %s: %w", d.Locale, d.Word, err)
		}
		planned = append(planned, files...)
		if d.Word == keywordWord {
			adoptedLocales = append(adoptedLocales, d.Locale)
		} else {
			adoptedWords = append(adoptedWords, d.Word)
		}
	}
	if len(adoptedLocales) == 0 {
		return planned, nil, adoptedWords, errNoAlexa // the words, for a caller with Alexa from elsewhere
	}
	if !haveRequired {
		slog.Info("vendor wake: this Fire OS has no US English Alexa; taking another", "locale", adoptedLocales[0])
	}
	sort.Strings(adoptedLocales)
	sort.Strings(adoptedWords)
	return planned, adoptedLocales, adoptedWords, nil
}

// walkModelDir walks a resolved ALEXA model directory and collects real files,
// following any in-tree symlinks while guarding against symlink cycles, escapes,
// excessive directory depth, and excessive file counts.
func walkModelDir(realSystem, dir, relPrefix string, visitedDirs map[string]bool, depth int, fileCount *int) ([]plannedFile, error) {
	if depth > maxModelDepth {
		return nil, fmt.Errorf("model directory depth exceeds limit of %d at %s", maxModelDepth, relPrefix)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	var planned []plannedFile
	for _, entry := range entries {
		name := entry.Name()
		fullPath := filepath.Join(dir, name)
		relPath := path.Join(relPrefix, name)

		var (
			realPath string
			st       os.FileInfo
		)
		if entry.Type()&os.ModeSymlink != 0 {
			realPath, err = resolveWithin(realSystem, fullPath)
			if err != nil {
				return nil, err
			}
			st, err = os.Stat(realPath)
			if err != nil {
				return nil, err
			}
		} else {
			realPath = fullPath
			st, err = entry.Info()
			if err != nil {
				return nil, err
			}
		}

		if st.IsDir() {
			if visitedDirs[realPath] {
				continue
			}
			visitedDirs[realPath] = true
			sub, err := walkModelDir(realSystem, realPath, relPath, visitedDirs, depth+1, fileCount)
			if err != nil {
				return nil, err
			}
			planned = append(planned, sub...)
			continue
		}

		if !st.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is not a regular file", relPath)
		}

		*fileCount++
		if *fileCount > maxModelFiles {
			return nil, fmt.Errorf("model file count exceeds limit of %d", maxModelFiles)
		}

		planned = append(planned, plannedFile{
			src:  realPath,
			rel:  relPath,
			mode: 0o644,
			size: st.Size(),
		})
	}
	return planned, nil
}

type verifyOutcome int

const (
	verifyMismatch verifyOutcome = iota
	verifyUpToDate
	verifyUpToDateRefreshManifest
)

// verifyStore checks whether dstDir already holds a valid manifest matching
// buildID, locales, and every planned file. On normal boots it verifies the
// stored manifest hash plus each file's size, permissions, and mtime to avoid
// re-hashing up to 80 MiB of adopted files on every boot. It forces a full
// SHA-256 re-hash of every file whenever the TECHO5 build changes, the last
// full hash is older than fullHashInterval (7 days), or a legacy manifest
// lacks manifest_hash/last_full_hash_at. Any mismatch triggers re-adoption; if
// a forced full re-hash succeeds, the caller refreshes manifest.json in place
// so subsequent boots return to the zero-write fast path.
func verifyStore(dstDir, buildID, techo5Build string, locales, availableLocales []string, planned []plannedFile, now time.Time) (verifyOutcome, Manifest) {
	raw, err := os.ReadFile(filepath.Join(dstDir, ManifestName))
	if err != nil {
		return verifyMismatch, Manifest{}
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return verifyMismatch, Manifest{}
	}
	if m.Version != manifestVersion || m.BuildID != buildID || !slices.Equal(m.Locales, locales) {
		return verifyMismatch, Manifest{}
	}
	if len(m.AvailableLocales) > 0 && !slices.Equal(m.AvailableLocales, availableLocales) {
		return verifyMismatch, Manifest{}
	}
	if len(m.Files) != len(planned) {
		return verifyMismatch, Manifest{}
	}

	hasManifestHash := m.ManifestHash != ""
	if hasManifestHash && m.ManifestHash != computeManifestHash(m) {
		return verifyMismatch, Manifest{}
	}

	needFullHash := !hasManifestHash ||
		(len(m.AvailableLocales) == 0 && len(availableLocales) > 0) ||
		m.TECHO5Build != techo5Build ||
		m.LastFullHashAt <= 0 ||
		now.Sub(time.Unix(m.LastFullHashAt, 0)) >= fullHashInterval

	for i, mf := range m.Files {
		p := planned[i]
		if mf.Path != p.rel || mf.Size != p.size {
			return verifyMismatch, Manifest{}
		}
		target := filepath.Join(dstDir, filepath.FromSlash(mf.Path))
		st, err := os.Lstat(target)
		if err != nil || !st.Mode().IsRegular() || st.Size() != mf.Size || st.Mode().Perm() != p.mode {
			return verifyMismatch, Manifest{}
		}
		if !needFullHash && mf.ModTimeUnix != 0 && st.ModTime().UnixNano() == mf.ModTimeUnix {
			continue
		}
		sum, err := sha256File(target)
		if err != nil || sum != mf.SHA256 {
			return verifyMismatch, Manifest{}
		}
	}

	if needFullHash {
		m.TECHO5Build = techo5Build
		m.LastFullHashAt = now.Unix()
		m.AvailableLocales = availableLocales
		m.ManifestHash = computeManifestHash(m)
		return verifyUpToDateRefreshManifest, m
	}
	return verifyUpToDate, m
}

func computeManifestHash(m Manifest) string {
	h := sha256.New()
	fmt.Fprintf(h, "v=%d\nbuild=%s\ntecho5=%s\nfull_hash=%d\nlocales=%s\n",
		m.Version, m.BuildID, m.TECHO5Build, m.LastFullHashAt, strings.Join(m.Locales, ","))
	if len(m.AvailableLocales) > 0 {
		fmt.Fprintf(h, "available=%s\n", strings.Join(m.AvailableLocales, ","))
	}
	for _, f := range m.Files {
		fmt.Fprintf(h, "%s\t%d\t%d\t%s\n", f.Path, f.Size, f.ModTimeUnix, f.SHA256)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func writeManifestAtomic(dstDir string, m Manifest) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal manifest: %w", err)
	}
	data = append(data, '\n')

	tmpPath := filepath.Join(dstDir, ManifestName+".tmp")
	finalPath := filepath.Join(dstDir, ManifestName)
	if err := writeFileSync(tmpPath, data, 0o644); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("write manifest: %w", err)
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("replace manifest: %w", err)
	}
	if err := syncDir(dstDir); err != nil {
		return fmt.Errorf("sync manifest directory: %w", err)
	}
	return nil
}

// stageAndReplace writes all planned files and manifest.json into stageDir,
// fsyncs them, and swaps stageDir into dstDir without discarding the previous
// copy until the new tree is ready.
func stageAndReplace(
	storeDir, dstDir, stageDir, backupDir, buildID, techo5Build string,
	locales, availableLocales []string,
	planned []plannedFile,
	maxBytes int64,
	now time.Time,
) (int64, string, string, error) {
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		return 0, "", "", fmt.Errorf("create store directory: %w", err)
	}
	if err := os.Mkdir(stageDir, 0o755); err != nil {
		return 0, "", "", fmt.Errorf("create staging directory: %w", err)
	}
	if err := os.Chmod(stageDir, 0o755); err != nil {
		_ = os.RemoveAll(stageDir)
		return 0, "", "", fmt.Errorf("chmod staging directory: %w", err)
	}

	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(stageDir)
		}
	}()

	createdDirs := map[string]bool{stageDir: true}
	manifestFiles := make([]ManifestFile, 0, len(planned))
	var writtenBytes int64

	for _, p := range planned {
		relDir := path.Dir(p.rel)
		if relDir != "." {
			if err := mkdirAllExact(stageDir, relDir, 0o755, createdDirs); err != nil {
				return 0, "", "", err
			}
		}

		dstPath := filepath.Join(stageDir, filepath.FromSlash(p.rel))
		n, mtimeUnix, sum, err := copyFileSync(p.src, dstPath, p.mode, maxBytes-writtenBytes)
		if err != nil {
			return 0, "", "", fmt.Errorf("copy %s: %w", p.rel, err)
		}
		writtenBytes += n
		if writtenBytes > maxBytes {
			return 0, "", "", fmt.Errorf("adopted files exceed %d-byte limit", maxBytes)
		}

		manifestFiles = append(manifestFiles, ManifestFile{
			Path:        p.rel,
			Size:        n,
			ModTimeUnix: mtimeUnix,
			SHA256:      sum,
		})
	}

	pryonSHA, linkerSHA := manifestBinaryHashes(manifestFiles)

	manifest := Manifest{
		Version:          manifestVersion,
		BuildID:          buildID,
		TECHO5Build:      techo5Build,
		LastFullHashAt:   now.Unix(),
		Locales:          locales,
		AvailableLocales: availableLocales,
		Files:            manifestFiles,
	}
	manifest.ManifestHash = computeManifestHash(manifest)
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return 0, "", "", fmt.Errorf("marshal manifest: %w", err)
	}
	data = append(data, '\n')

	if err := writeFileSync(filepath.Join(stageDir, ManifestName), data, 0o644); err != nil {
		return 0, "", "", fmt.Errorf("write manifest: %w", err)
	}

	// Keep an existing want file across an atomic directory swap (such as a Fire OS OTA or
	// periodic repair at boot) so a muted unit or early reboot never loses its chosen locale.
	// Deliberately do not copy the missing-locale cache: a fresh adoption reflects the current
	// Fire OS partition, so any previous absent-locale cache must be discarded.
	if err := preserveWantFile(dstDir, stageDir); err != nil {
		return 0, "", "", fmt.Errorf("preserve %s: %w", WantName, err)
	}

	for dir := range createdDirs {
		if err := syncDir(dir); err != nil {
			return 0, "", "", fmt.Errorf("sync %s: %w", dir, err)
		}
	}

	if _, err := os.Lstat(dstDir); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return 0, "", "", fmt.Errorf("stat %s: %w", dstDir, err)
		}
		if err := os.Rename(stageDir, dstDir); err != nil {
			return 0, "", "", fmt.Errorf("rename %s into place: %w", stageDir, err)
		}
		committed = true
		if err := syncDir(storeDir); err != nil {
			return 0, "", "", fmt.Errorf("sync store directory: %w", err)
		}
		forgetMissing(storeDir)
		return writtenBytes, pryonSHA, linkerSHA, nil
	}

	// POSIX rename cannot overwrite a non-empty directory in one call, so move
	// the old tree aside first and roll back if the second rename fails.
	if err := os.RemoveAll(backupDir); err != nil {
		return 0, "", "", fmt.Errorf("clear backup directory: %w", err)
	}
	if err := os.Rename(dstDir, backupDir); err != nil {
		return 0, "", "", fmt.Errorf("move previous adoption aside: %w", err)
	}
	if err := os.Rename(stageDir, dstDir); err != nil {
		_ = os.Rename(backupDir, dstDir)
		return 0, "", "", fmt.Errorf("rename new adoption into place: %w", err)
	}
	committed = true
	if err := syncDir(storeDir); err != nil {
		return 0, "", "", fmt.Errorf("sync store directory: %w", err)
	}
	_ = os.RemoveAll(backupDir)
	_ = syncDir(storeDir)
	forgetMissing(storeDir)

	return writtenBytes, pryonSHA, linkerSHA, nil
}

func mkdirAllExact(base, relSlash string, perm os.FileMode, created map[string]bool) error {
	cur := base
	for _, part := range strings.Split(relSlash, "/") {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		if created[cur] {
			continue
		}
		if err := os.Mkdir(cur, perm); err != nil && !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("create directory %s: %w", cur, err)
		}
		if err := os.Chmod(cur, perm); err != nil {
			return fmt.Errorf("chmod directory %s: %w", cur, err)
		}
		created[cur] = true
	}
	return nil
}

func copyFileSync(srcPath, dstPath string, mode os.FileMode, remaining int64) (int64, int64, string, error) {
	in, err := os.Open(srcPath)
	if err != nil {
		return 0, 0, "", err
	}
	defer in.Close()

	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return 0, 0, "", err
	}

	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(out, h), io.LimitReader(in, remaining+1))
	if copyErr != nil {
		out.Close()
		return 0, 0, "", copyErr
	}
	if n > remaining {
		out.Close()
		return 0, 0, "", errors.New("file grew past size limit during copy")
	}
	if err := out.Chmod(mode); err != nil {
		out.Close()
		return 0, 0, "", err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return 0, 0, "", err
	}
	st, err := out.Stat()
	if err != nil {
		out.Close()
		return 0, 0, "", err
	}
	if err := out.Close(); err != nil {
		return 0, 0, "", err
	}
	return n, st.ModTime().UnixNano(), hex.EncodeToString(h.Sum(nil)), nil
}

func writeFileSync(dstPath string, data []byte, mode os.FileMode) error {
	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := out.Write(data); err != nil {
		out.Close()
		return err
	}
	if err := out.Chmod(mode); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	syncErr := f.Sync()
	closeErr := f.Close()
	if syncErr != nil && !errors.Is(syncErr, syscall.EINVAL) {
		return syncErr
	}
	return closeErr
}

func sha256File(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// resolveWithin resolves symlinks on target and rejects any path that escapes realRoot.
func resolveWithin(realRoot, target string) (string, error) {
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(realRoot, resolved)
	if err != nil {
		return "", fmt.Errorf("%s resolves outside %s", target, realRoot)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s resolves outside %s", target, realRoot)
	}
	return resolved, nil
}

func isSafeBaseName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	return !strings.ContainsAny(name, `/\`)
}
