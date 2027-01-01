package vendorwake

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
)

// maxWantBytes bounds reads of the small newline-separated want file so a corrupt or hostile file
// cannot cause unbounded allocation.
const maxWantBytes = 4096

// WriteWantLocales updates <store>/vendor-wake/want to match the extra non-default locales needed
// alongside en-US so boot-time adoption (boot.sh) keeps the same locale set instead of rewriting
// the store back to en-US on every reboot.
//
// Each extra locale is written on its own line (mode 0644) via a synced .tmp file and rename, only
// when the file content actually changes. When only en-US is wanted (empty or only Locale), the
// want file is removed if present; if an extra locale was previously adopted, the next boot
// performs a single re-adoption to drop the unused extra models and reclaim flash, and subsequent
// boots perform zero writes. Symlinks on the vendor-wake directory, want, or want.tmp are always
// refused.
func WriteWantLocales(store string, locales ...string) error {
	if store == "" {
		return errors.New("store directory is required")
	}

	seen := map[string]bool{}
	var extra []string
	for _, raw := range locales {
		loc := strings.TrimSpace(raw)
		if loc == "" || loc == Locale {
			continue
		}
		if !isValidWantLocale(loc) {
			return fmt.Errorf("invalid locale %q", raw)
		}
		if !seen[loc] {
			seen[loc] = true
			extra = append(extra, loc)
		}
	}
	sort.Strings(extra)

	dir := filepath.Join(filepath.Clean(store), DirName)
	wantPath := filepath.Join(dir, WantName)
	tmpPath := filepath.Join(dir, WantName+".tmp")

	if len(extra) == 0 {
		return removeWantFile(dir, wantPath)
	}

	data := []byte(strings.Join(extra, "\n") + "\n")

	st, err := os.Lstat(dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("stat %s: %w", dir, err)
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create %s: %w", dir, err)
		}
		st, err = os.Lstat(dir)
		if err != nil {
			return fmt.Errorf("stat %s: %w", dir, err)
		}
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to follow symlink %s", dir)
	}
	if !st.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}

	// Check existing content without following symlinks so steady-state boots perform zero writes.
	if wst, err := os.Lstat(wantPath); err == nil {
		if wst.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to follow symlink %s", wantPath)
		}
		if !wst.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", wantPath)
		}
		existing, err := readRegularNoFollow(wantPath, int64(len(data))+1)
		if err != nil {
			return err
		}
		if bytes.Equal(existing, data) {
			return nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("stat %s: %w", wantPath, err)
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

	if wst, err := os.Lstat(wantPath); err == nil {
		if wst.Mode()&os.ModeSymlink != 0 {
			_ = os.Remove(tmpPath)
			return fmt.Errorf("refusing to follow symlink %s", wantPath)
		}
		if !wst.Mode().IsRegular() {
			_ = os.Remove(tmpPath)
			return fmt.Errorf("%s is not a regular file", wantPath)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("stat %s: %w", wantPath, err)
	}

	if err := os.Rename(tmpPath, wantPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("replace %s: %w", wantPath, err)
	}
	if err := syncDir(dir); err != nil {
		return fmt.Errorf("sync %s: %w", dir, err)
	}
	return nil
}

// removeWantFile deletes <store>/vendor-wake/want when only en-US is wanted. If the store still
// carries a previously adopted extra locale, boot.sh will perform a single re-adoption on the next
// reboot to drop that extra locale back to en-US, after which steady-state boots perform zero
// writes.
func removeWantFile(dir, wantPath string) error {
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

	wst, err := os.Lstat(wantPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("stat %s: %w", wantPath, err)
	}
	if wst.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to follow symlink %s", wantPath)
	}
	if !wst.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", wantPath)
	}
	if err := os.Remove(wantPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", wantPath, err)
	}
	if err := syncDir(dir); err != nil {
		return fmt.Errorf("sync %s: %w", dir, err)
	}
	return nil
}

// preserveWantFile copies a regular, non-symlink want file from dstDir into stageDir so
// stageAndReplace keeps the boot-time locale list intact across an OTA or repair swap.
func preserveWantFile(dstDir, stageDir string) error {
	if err := preserveSmallFile(dstDir, stageDir, WantName, maxWantBytes); err != nil {
		return err
	}
	// The words the unit's own Fire OS holds stay listed too: the list names the build it is of, so a
	// copy from another build makes it stale by itself.
	return preserveSmallFile(dstDir, stageDir, FoundWordsName, maxFoundWordsBytes)
}

func preserveSmallFile(dstDir, stageDir, name string, limit int) error {
	dstSt, err := os.Lstat(dstDir)
	if err != nil || !dstSt.IsDir() || dstSt.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	src := filepath.Join(dstDir, name)
	st, err := os.Lstat(src)
	if err != nil || !st.Mode().IsRegular() || st.Size() > int64(limit) {
		return nil
	}
	data, err := readRegularNoFollow(src, int64(limit)+1)
	if err != nil || len(data) > limit {
		return nil
	}
	return writeFileSync(filepath.Join(stageDir, name), data, 0o644)
}

func readRegularNoFollow(p string, limit int64) ([]byte, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, fmt.Errorf("refusing to follow symlink %s", p)
		}
		return nil, fmt.Errorf("open %s: %w", p, err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", p, err)
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", p)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", p, err)
	}
	return data, nil
}

// isValidWantLocale checks that loc is a safe single-line locale token accepted by both
// boot.sh's want reader and the adopt scripts' --locales validation.
func isValidWantLocale(loc string) bool {
	if !isSafeBaseName(loc) || strings.HasPrefix(loc, "-") || strings.HasSuffix(loc, "-") {
		return false
	}
	for i := 0; i < len(loc); i++ {
		c := loc[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' {
			continue
		}
		return false
	}
	return true
}
