package vendorwake

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
)

const (
	// maxManifestBytes bounds reads of manifest.json so a corrupt file cannot
	// allocate unbounded memory.
	maxManifestBytes = 1 << 20

	// maxMissingBytes bounds reads of the small missing-locale cache file.
	maxMissingBytes = 4096
)

type missingRecord struct {
	Stamp   string   `json:"stamp"`
	Locales []string `json:"locales"`
}

var (
	missingMu    sync.Mutex
	missingCache = map[string]missingRecord{}
)

// AdoptedLocales returns the sorted list of valid locale names whose ALEXA
// keyword manifest is currently present in store.
func AdoptedLocales(store string) []string {
	if store == "" {
		return nil
	}
	kwDir := filepath.Join(filepath.Clean(store), DirName, "system", "local", "models", "keyword")
	st, err := os.Lstat(kwDir)
	if err != nil || st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return nil
	}
	entries, err := os.ReadDir(kwDir)
	if err != nil {
		return nil
	}
	var out []string
	for _, entry := range entries {
		name := entry.Name()
		if isValidWantLocale(name) && Adopted(store, name) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func readManifestMeta(store string) (Manifest, bool) {
	if store == "" {
		return Manifest{}, false
	}
	dir := filepath.Join(filepath.Clean(store), DirName)
	st, err := os.Lstat(dir)
	if err != nil || st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return Manifest{}, false
	}
	raw, err := readRegularNoFollow(filepath.Join(dir, ManifestName), maxManifestBytes)
	if err != nil {
		return Manifest{}, false
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil || m.Version != manifestVersion {
		return Manifest{}, false
	}
	return m, true
}

func manifestAvailableLocales(store string) ([]string, bool) {
	m, ok := readManifestMeta(store)
	if !ok || len(m.AvailableLocales) == 0 {
		return nil, false
	}
	seen := make(map[string]bool, len(m.AvailableLocales))
	out := make([]string, 0, len(m.AvailableLocales))
	for _, raw := range m.AvailableLocales {
		loc := strings.TrimSpace(raw)
		if !isValidWantLocale(loc) || seen[loc] {
			continue
		}
		seen[loc] = true
		out = append(out, loc)
	}
	if len(out) == 0 {
		return nil, false
	}
	sort.Strings(out)
	return out, true
}

// storeStamp ties cached absent-locale entries to the current Fire OS build
// and adopted locale set so an OTA or another adoption automatically
// invalidates stale cache entries.
func storeStamp(store string) string {
	buildID := ""
	if m, ok := readManifestMeta(store); ok {
		buildID = m.BuildID
	}
	return buildID + "|" + strings.Join(AdoptedLocales(store), ",")
}

// forgetMissing drops any in-memory absent-locale cache for store.
func forgetMissing(store string) {
	if store == "" {
		return
	}
	key := filepath.Clean(store)
	missingMu.Lock()
	delete(missingCache, key)
	missingMu.Unlock()
}

func loadMissingLocales(store, stamp string) map[string]bool {
	if store == "" {
		return nil
	}
	key := filepath.Clean(store)

	missingMu.Lock()
	if rec, ok := missingCache[key]; ok {
		if rec.Stamp == stamp {
			out := sliceToSet(rec.Locales)
			missingMu.Unlock()
			return out
		}
		delete(missingCache, key)
	}
	missingMu.Unlock()

	rec, ok := readMissingFile(key, stamp)
	if !ok {
		return nil
	}

	missingMu.Lock()
	if cur, exists := missingCache[key]; !exists || cur.Stamp != stamp {
		missingCache[key] = rec
	} else {
		rec = cur
	}
	out := sliceToSet(rec.Locales)
	missingMu.Unlock()
	return out
}

func recordMissingLocales(store, stamp string, locales []string) {
	if store == "" || len(locales) == 0 {
		return
	}
	var add []string
	for _, raw := range locales {
		loc := strings.TrimSpace(raw)
		if loc == "" || loc == Locale || !isValidWantLocale(loc) {
			continue
		}
		add = append(add, loc)
	}
	if len(add) == 0 {
		return
	}

	key := filepath.Clean(store)
	existing := loadMissingLocales(key, stamp)

	missingMu.Lock()
	merged := make(map[string]bool, len(existing)+len(add))
	if rec, ok := missingCache[key]; ok && rec.Stamp == stamp {
		for _, loc := range rec.Locales {
			merged[loc] = true
		}
	}
	for loc := range existing {
		merged[loc] = true
	}
	for _, loc := range add {
		merged[loc] = true
	}
	all := make([]string, 0, len(merged))
	for loc := range merged {
		all = append(all, loc)
	}
	sort.Strings(all)
	rec := missingRecord{Stamp: stamp, Locales: all}
	missingCache[key] = rec
	missingMu.Unlock()

	// When manifest.json already inventories every Fire OS locale on this unit
	// and none of the missed locales are in it, there is no need to write a
	// separate cache file to flash.
	if avail, ok := manifestAvailableLocales(key); ok {
		covered := true
		for _, loc := range all {
			if slices.Contains(avail, loc) {
				covered = false
				break
			}
		}
		if covered {
			return
		}
	}

	if err := writeMissingFile(key, rec); err != nil {
		slog.Warn("vendor wake: could not save missing-locale cache", "err", err)
	}
}

func readMissingFile(store, stamp string) (missingRecord, bool) {
	dir := filepath.Join(store, DirName)
	st, err := os.Lstat(dir)
	if err != nil || st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return missingRecord{}, false
	}
	raw, err := readRegularNoFollow(filepath.Join(dir, MissingName), maxMissingBytes)
	if err != nil {
		return missingRecord{}, false
	}
	var rec missingRecord
	if err := json.Unmarshal(raw, &rec); err != nil || rec.Stamp != stamp {
		return missingRecord{}, false
	}
	seen := make(map[string]bool, len(rec.Locales))
	clean := make([]string, 0, len(rec.Locales))
	for _, rawLoc := range rec.Locales {
		loc := strings.TrimSpace(rawLoc)
		if loc == "" || loc == Locale || !isValidWantLocale(loc) || seen[loc] {
			continue
		}
		seen[loc] = true
		clean = append(clean, loc)
	}
	sort.Strings(clean)
	return missingRecord{Stamp: stamp, Locales: clean}, true
}

func writeMissingFile(store string, rec missingRecord) error {
	data, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("marshal %s: %w", MissingName, err)
	}
	return writeStoreFile(store, MissingName, append(data, '\n'))
}

// writeStoreFile writes a small file inside the store's DirName in place (by a temporary file), never
// following a symlink, and not at all when it already holds data.
func writeStoreFile(store, name string, data []byte) error {
	dir := filepath.Join(store, DirName)
	st, err := os.Lstat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("stat %s: %w", dir, err)
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to follow symlink %s", dir)
	}
	if !st.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}

	dstPath := filepath.Join(dir, name)
	tmpPath := filepath.Join(dir, name+".tmp")

	// Skip writing when the cache on flash already matches so steady-state boots
	// perform zero writes.
	if mst, err := os.Lstat(dstPath); err == nil {
		if mst.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to follow symlink %s", dstPath)
		}
		if !mst.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", dstPath)
		}
		existing, err := readRegularNoFollow(dstPath, int64(len(data))+1)
		if err != nil {
			return err
		}
		if bytes.Equal(existing, data) {
			return nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("stat %s: %w", dstPath, err)
	}

	if tst, err := os.Lstat(tmpPath); err == nil {
		if tst.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to follow symlink %s", tmpPath)
		}
		if !tst.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", tmpPath)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("stat %s: %w", tmpPath, err)
	}

	f, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW, 0o644)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return fmt.Errorf("refusing to follow symlink %s", tmpPath)
		}
		return fmt.Errorf("open %s: %w", tmpPath, err)
	}
	fst, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return fmt.Errorf("stat %s: %w", tmpPath, err)
	}
	if !fst.Mode().IsRegular() {
		_ = f.Close()
		return fmt.Errorf("%s is not a regular file", tmpPath)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("write %s: %w", tmpPath, err)
	}
	if err := f.Chmod(0o644); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("chmod %s: %w", tmpPath, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("sync %s: %w", tmpPath, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close %s: %w", tmpPath, err)
	}

	if mst, err := os.Lstat(dstPath); err == nil {
		if mst.Mode()&os.ModeSymlink != 0 {
			_ = os.Remove(tmpPath)
			return fmt.Errorf("refusing to follow symlink %s", dstPath)
		}
		if !mst.Mode().IsRegular() {
			_ = os.Remove(tmpPath)
			return fmt.Errorf("%s is not a regular file", dstPath)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("stat %s: %w", dstPath, err)
	}

	if err := os.Rename(tmpPath, dstPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("replace %s: %w", dstPath, err)
	}
	if err := syncDir(dir); err != nil {
		return fmt.Errorf("sync %s: %w", dir, err)
	}
	return nil
}

// ResolveKnown returns the effective keyword model locale that EnsureAdopted
// would select for (store, locale) when the answer is already known from the
// manifest's available_locales list or the absent-locale cache without running
// Fire OS adoption.
//
// When known is true from manifest available_locales, the returned locale may
// still need to be copied into store if Adopted(store, active) is false.
func ResolveKnown(store, locale string) (string, bool) {
	locale = strings.TrimSpace(locale)
	if locale == "" {
		locale = Locale
	}
	if avail, ok := manifestAvailableLocales(store); ok {
		return SelectLocale(locale, "", avail), true
	}
	if Adopted(store, locale) {
		return locale, true
	}
	candidates := CandidateLocales(locale, "")
	missing := loadMissingLocales(store, storeStamp(store))
	for _, cand := range candidates {
		if Adopted(store, cand) {
			return cand, true
		}
		if !missing[cand] {
			return "", false
		}
	}
	adopted := AdoptedLocales(store)
	if sel := SelectLocale(locale, "", adopted); sel != Locale && Adopted(store, sel) {
		return sel, true
	}
	if Adopted(store, Locale) {
		return Locale, true
	}
	return "", false
}

func sliceToSet(items []string) map[string]bool {
	out := make(map[string]bool, len(items))
	for _, item := range items {
		out[item] = true
	}
	return out
}
