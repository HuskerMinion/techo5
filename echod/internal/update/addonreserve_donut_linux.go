//go:build linux && dot && donut

package update

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/update/delta"
)

// addonUpdateMargin is kept beyond the updater's own estimate (which already holds deltaSyncEvery and
// slotMargin), for a next release that changes a little more than this one.
const addonUpdateMargin int64 = 2 << 20

var addonReserveCrumpet = layout.Crumpet

// AddonUpdateReserveMB is the room, in whole MB, an add-on must leave free for the next firmware update
// on a crumpet. ok is false on every other board and whenever the estimate cannot be made: the caller
// then keeps its usual reserve. Only metadata is read; no file of the slots is compressed or hashed,
// apart from the spare slot's small list that checks its flash record.
func AddonUpdateReserveMB(addonRoot string) (mb int64, ok bool) {
	if !addonReserveCrumpet() || !deltaBoard {
		return 0, false
	}
	root := storeRoot()
	sp, found := findSpare(context.Background(), root)
	if !found {
		return 0, false
	}
	slotsDir := filepath.Join(root, "slots")
	if !oneVolume(root, slotsDir, addonRoot) {
		return 0, false
	}
	if fsRatio(slotsDir) >= 1 {
		return 0, false
	}
	plan, ok := expectedDelta(filepath.Join(slotsDir, bootedSlot()))
	if !ok {
		return 0, false
	}
	need := deltaNeed(slotsDir, plan, 0)

	// Emptying the spare slot: only what a delta update measured when it built that slot, at the same
	// share the updater counts, and no more than the files that are still the spare slot's own.
	var credit int64
	if !sp.missing && sp.size > 0 {
		if took, recorded := readFlashRecord(slotsDir, sp.name); recorded && took > 0 {
			ratio := fsRatio(slotsDir)
			var own int64
			for _, f := range ownFiles(sp.dir) {
				own += int64(float64(f.size)*ratio) + deltaPerFile
			}
			credit = min(creditOf(took), creditOf(own))
		}
	}

	left := max(need+addonUpdateMargin-credit, slotMargin)
	return (left + (1 << 20) - 1) >> 20, true
}

// expectedDelta stands in for the next delta plan, before the next release is known: the files of the
// running slot that change with nearly every release are fetched, the ones a delta cannot link are
// copied, and the rest are linked. A tree's own hard links (echod and btbridge) are written once.
func expectedDelta(runDir string) (*delta.Plan, bool) {
	fi, err := os.Lstat(runDir)
	if err != nil || !fi.IsDir() {
		return nil, false
	}
	type inode struct{ dev, ino uint64 }
	type file struct {
		size int64
		how  int
	}
	seen := map[inode]int{}
	var files []file
	err = filepath.WalkDir(runDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() && d.Type()&fs.ModeType != 0 {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(runDir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		how := delta.Link
		switch {
		case info.Size() == 0 || !delta.Linkable(rel):
			how = delta.Copy
		case delta.Frequent(rel):
			how = delta.Fetch
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
			key := inode{uint64(st.Dev), uint64(st.Ino)}
			if i, exists := seen[key]; exists {
				// The most expensive of its names.
				if writeRank(how) > writeRank(files[i].how) {
					files[i].how = how
				}
				return nil
			}
			seen[key] = len(files)
		}
		files = append(files, file{info.Size(), how})
		return nil
	})
	if err != nil || len(files) == 0 {
		return nil, false
	}
	p := &delta.Plan{}
	for _, f := range files {
		switch f.how {
		case delta.Fetch:
			p.Fetched++
			p.WriteBytes += f.size
		case delta.Copy:
			p.Copied++
			p.WriteBytes += f.size
		default:
			p.Linked++
		}
	}
	if p.WriteBytes <= 0 {
		return nil, false
	}
	return p, true
}

func writeRank(how int) int {
	switch how {
	case delta.Copy:
		return 2
	case delta.Fetch:
		return 1
	default:
		return 0
	}
}
