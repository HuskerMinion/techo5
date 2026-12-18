package vendorwake

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/keywords"
)

// A word file (owner, 2026-12-18: "Save my Amazon words"): the wake words the store holds besides Alexa,
// saved to the owner's computer and chosen on another of the owner's devices that already holds Amazon's
// engine, which then copies them as it copies words from another Echo model's file. It is a plain tar
// laid out as a Fire OS backup's system partition, so the extractor reads it unchanged:
//
//	system/build.prop                               ro.product.device (this board) and ro.build.display.id
//	system/local/models/keyword/<locale>/<WORD>/... each word's folders, as the store holds them
//
// It holds no engine, linker or Alexa: a device takes those only from its own Fire OS, backup or update
// file.

// maxWordFileBytes bounds a word file: what one copy may stage.
const maxWordFileBytes = 80 << 20

// ErrNoWords is WriteWordFile's refusal when the store holds none of the words asked for.
var ErrNoWords = errors.New("no wake words besides Alexa on this device to save")

// WriteWordFile writes the word file of words (all the store's words besides Alexa when none) to w, for
// board (this device's, extract's board name), and returns the words written.
func WriteWordFile(w io.Writer, store, board string, words []string) ([]string, error) {
	if !validBoardName(board) {
		return nil, fmt.Errorf("unknown board %q", board)
	}
	m, ok := readManifestMeta(store)
	if !ok {
		return nil, ErrNoEngineCopy
	}
	held := HeldWords(store)
	if len(words) == 0 {
		words = held
	}
	asked, ok := keywords.Words(words)
	if !ok {
		return nil, fmt.Errorf("not wake words: %v", words)
	}
	dstDir := filepath.Join(filepath.Clean(store), DirName)
	var files []plannedFile
	var got []string
	var total int64
	for _, word := range asked {
		if !slices.Contains(held, word) {
			continue
		}
		planned, err := keptWordFiles(dstDir, word)
		if err != nil {
			return nil, err
		}
		if len(planned) == 0 {
			continue
		}
		for _, f := range planned {
			total += f.size
		}
		files = append(files, planned...)
		got = append(got, word)
	}
	if len(got) == 0 {
		return nil, ErrNoWords
	}
	if total > maxWordFileBytes {
		return nil, fmt.Errorf("the words are %d bytes, over the %d a copy takes", total, maxWordFileBytes)
	}

	tw := tar.NewWriter(w)
	now := time.Now().Truncate(time.Second)
	prop := fmt.Sprintf("# TECHO5 word file: Amazon wake words saved from this device's copy of its engine\n"+
		"ro.product.device=%s\nro.build.display.id=%s\n", board, sanitizeProp(m.BuildID))
	dirs := map[string]bool{}
	writeDir := func(dir string) error {
		var chain []string
		for d := dir; d != "." && d != "/" && !dirs[d]; d = path.Dir(d) {
			chain = append(chain, d)
		}
		for i := len(chain) - 1; i >= 0; i-- {
			dirs[chain[i]] = true
			if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: chain[i] + "/", Mode: 0o755, ModTime: now}); err != nil {
				return err
			}
		}
		return nil
	}
	if err := writeDir("system"); err != nil {
		return nil, err
	}
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "system/build.prop", Mode: 0o644, Size: int64(len(prop)), ModTime: now}); err != nil {
		return nil, err
	}
	if _, err := io.WriteString(tw, prop); err != nil {
		return nil, err
	}
	for _, f := range files {
		if err := writeDir(path.Dir(f.rel)); err != nil {
			return nil, err
		}
		if err := writeWordFileEntry(tw, f, now); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return got, nil
}

func writeWordFileEntry(tw *tar.Writer, f plannedFile, now time.Time) error {
	src, err := openRegularNoFollow(f.src)
	if err != nil {
		return fmt.Errorf("the store's %s: %w", f.rel, err)
	}
	defer src.Close()
	st, err := src.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() != f.size {
		return fmt.Errorf("the store's %s changed while it was saved", f.rel)
	}
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: f.rel, Mode: 0o644, Size: f.size, ModTime: now}); err != nil {
		return err
	}
	n, err := io.Copy(tw, io.LimitReader(src, f.size))
	if err != nil {
		return err
	}
	if n != f.size {
		return fmt.Errorf("the store's %s changed while it was saved", f.rel)
	}
	return nil
}

// validBoardName is whether board can name a device in build.prop: a codename, [a-z0-9_].
func validBoardName(board string) bool {
	if board == "" || len(board) > 32 {
		return false
	}
	for _, c := range board {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return true
}

// sanitizeProp keeps a build.prop value on one line.
func sanitizeProp(v string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, v)
}

// openRegularNoFollow opens a file without following a symlink at its last element.
func openRegularNoFollow(p string) (*os.File, error) {
	return os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
}
