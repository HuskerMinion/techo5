package update

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// The migration update of INSTALLER-618 10.7: the first 6.18 update on a unit whose slot a is the 4.9 tree.
// Order, every step durable and resumable: measure and decide (nothing written), consent if the unit is short
// of space, return-49-mode written aside, renamed and synced, then (in installImage) slot a `installing` by
// slotctl txn-begin, the way-back set W dropped (consent modes only), the 4.9 tree removed, and the ordinary
// image update into slot a.

var (
	// userdataFigures is the userdata size and what is used on it (a stand-in in tests).
	userdataFigures = func(path string) (total, used int64, err error) {
		var s syscall.Statfs_t
		for p := path; ; p = filepath.Dir(p) {
			if err := syscall.Statfs(p, &s); err == nil {
				return int64(s.Blocks) * int64(s.Bsize), int64(s.Blocks-s.Bfree) * int64(s.Bsize), nil
			}
			if p == "/" || p == "." {
				return 0, 0, errors.New("cannot read the userdata size")
			}
		}
	}

	// diskUsage is the allocated size of a tree, 0 for no such path; any entry that cannot be read is an error (a
	// stand-in in tests). st_blocks on UBIFS is the logical size, not the compressed flash use, so for the 4.9
	// tree it overstates what a removal frees: see treeCredit.
	diskUsage = func(root string) (int64, error) {
		var n int64
		seen := map[[2]uint64]bool{} // each inode once: hard links share their blocks
		err := filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			fi, err := d.Info()
			if err != nil {
				return err
			}
			if st, ok := fi.Sys().(*syscall.Stat_t); ok {
				k := [2]uint64{uint64(st.Dev), st.Ino}
				if seen[k] {
					return nil
				}
				seen[k] = true
				n += st.Blocks * 512
			} else {
				n += fi.Size()
			}
			return nil
		})
		if errors.Is(err, fs.ErrNotExist) && !present(root) {
			return 0, nil
		}
		return n, err
	}

	// removeTree removes a directory tree (a stand-in in tests that cut the removal).
	removeTree = os.RemoveAll
)

const wayBackDir = "way-back-4.9"

// treeCredit is what removing a tree is counted to free before the removal (12.3: no credit for unmeasured
// compressed reclaim). The 4.9 tree's logical size is halved: the released trees v1.0.109 to v1.0.112 take 0.70 of
// it with the kernel's LZO, so half is a low figure for them, and it is never more than creditCap.
// The way-back set W is counted at its logical size: it holds the staged boot FIT, the payload SquashFS and the
// loader image, which are already compressed, so logical is close to flash use.
func treeCredit(path string) (int64, error) {
	n, err := diskUsage(path)
	if path == slotPath(wayBackDir) {
		return n, err
	}
	return min(n/2, creditCap), err
}

// creditCap is the most the 4.9 tree may count for: a low figure for what any released tree the move starts from
// takes on flash (the smallest of v1.0.109 to v1.0.112 is v1.0.111, about 67.3 MB). It belongs to the old tree, so neither files a
// user added to slot a, which can compress far better than 2:1, nor a larger new release can raise the credit.
// install-brownie618.py has the same number (OLD_TREE_CREDIT_MAX).
const creditCap = 48_000_000

// migrationPlan is what installImage carries from the decision to the removal.
type migrationPlan struct {
	txn    string // the transaction id echod will use; the consent record names it
	credit int64  // bytes the removal frees for the admission of the image
	dropW  bool   // the way-back set goes (a consent mode is recorded)
}

func returnModePath() string { return slotPath("return-49-mode") }

// recordedTxn is the transaction id the mode record names ("" when there is none). A retry after a cut between
// the consent and txn-begin reuses it, so the record never names an id the transaction does not have.
func recordedTxn() string {
	b, err := os.ReadFile(returnModePath())
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "txn="); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// readReturnMode is the recorded mode: ("", false, nil) for none; a file that exists but is not understood is
// an error, because the ramdisk refuses on it and no update may go on top (fail closed).
func readReturnMode() (string, bool, error) {
	b, err := os.ReadFile(returnModePath())
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", true, fmt.Errorf("update: return-49-mode cannot be read (%w); nothing was changed", err)
	}
	m := ParseReturnMode(string(b))
	if !Recognized(m) {
		return "", true, errors.New("update: return-49-mode is not a mode this daemon knows; nothing was changed")
	}
	return m, true, nil
}

func refuse(why string) error {
	return fmt.Errorf("update: this unit still carries the 4.9 system in slot a, and %s; nothing was changed", why)
}

// measureMigration takes every figure under the lock. Anything unreadable fails closed.
func measureMigration(m Manifest, b Binary) (SpaceFigures, error) {
	var f SpaceFigures
	old, ok := m.Rootfs[rootfsKey49]
	if !ok || old.Size <= 0 || old.TreeFlashBytes <= 0 {
		return f, refuse("this release carries no 4.9 manifest with its size, so the space for a way back cannot be measured")
	}
	dir := slotPath("slots")
	f.Avail = freeAt(dir)
	if f.Avail < 0 {
		return f, refuse("the free space on userdata cannot be read")
	}
	var err error
	if f.Userdata, f.Used, err = userdataFigures(dir); err != nil {
		return f, refuse("the userdata size cannot be read")
	}
	if f.S49Old, err = treeCredit(slotPath("slots", "a")); err != nil {
		return f, refuse("the size of the 4.9 system cannot be read")
	}
	if f.WayBack, err = treeCredit(slotPath(wayBackDir)); err != nil {
		return f, refuse("the size of the way-back files cannot be read")
	}
	f.T49, f.S49NewBound, f.Image = old.Size, old.TreeFlashBytes, b.Size
	if !f.valid() {
		return f, refuse("a size is not known")
	}
	return f, nil
}

// planMigration618 decides the first 6.18 update, under the lock and before anything is written (except, on
// a consent, the mode record, then only after the image is proven to fit).
func planMigration618(m Manifest, b Binary) (*migrationPlan, error) {
	plan := &migrationPlan{txn: fmt.Sprintf("%d-%d", time.Now().Unix(), os.Getpid())}
	mode, hasMode, err := readReturnMode()
	if err != nil {
		setMigrationCard(nil, err.Error(), "")
		return nil, err
	}

	// Once the removal began (slot a installing, or a mode with W gone) the mode never changes and no
	// consent is asked again: the update has to proceed (10.7, "no downgrade and no upgrade").
	// A cancel removes the transaction but leaves slot a installing, so the state alone decides (any token or
	// none); a recorded mode with no way-back set is the other sign (W goes right after `installing`).
	if slotStateOf("a") == "installing" || (hasMode && !present(slotPath(wayBackDir))) {
		paths := []string{slotPath("slots", "a")}
		if hasMode {
			paths = append(paths, slotPath(wayBackDir)) // W goes on a consent unit only
		}
		for _, p := range paths {
			n, err := treeCredit(p)
			if err != nil {
				e := refuse("what is left of the 4.9 system cannot be measured")
				setMigrationCard(nil, e.Error(), "")
				return nil, e
			}
			plan.credit += n
		}
		plan.dropW = hasMode
		if id := recordedTxn(); hasMode && id != "" {
			plan.txn = id
		}
		return plan, nil
	}

	f, err := measureMigration(m, b)
	if err != nil {
		setMigrationCard(nil, err.Error(), "")
		return nil, err
	}
	branch := ClassifyMigration(f, u31Passed)
	report := f.SpaceReport()

	switch branch {
	case BranchWireless:
		// D1: the wireless return stays. A mode file from an earlier consent goes in this same step, while
		// nothing has been removed.
		plan.credit = f.S49Old
		if err := admitMigration(f, b, plan.credit); err != nil {
			setMigrationCard(nil, err.Error(), report)
			return nil, err
		}
		if hasMode {
			if err := os.Remove(returnModePath()); err != nil {
				return nil, fmt.Errorf("update: the old return-49-mode could not be removed: %w", err)
			}
			if err := syncDirErr(storeRoot()); err != nil {
				return nil, err
			}
		}
		takeGrant() // a consent that is no longer needed is spent
		setMigrationCard(nil, TextD1, report)
		return plan, nil
	case BranchInstallerOnly, BranchUSBOnly:
		offer := offerFor(branch, f)
		plan.credit, plan.dropW = f.S49Old+f.WayBack, true
		if hasMode && mode == offer.Mode {
			// the consent is already on flash for this very mode (a cut after the record): it stands, and so
			// does the transaction id it names
			takeGrant()
			if id := recordedTxn(); id != "" {
				plan.txn = id
			}
		} else {
			gm, gid, ok := takeGrant()
			if !ok || gm != offer.Mode || gid != offer.ID {
				setMigrationCard(&offer, offer.Text, report)
				return nil, &ConsentNeededError{Offer: offer, Changed: ok}
			}
		}
		if err := admitMigration(f, b, plan.credit); err != nil {
			setMigrationCard(nil, err.Error(), report)
			return nil, err
		}
		if !(hasMode && mode == offer.Mode) {
			// durable BEFORE anything is removed: aside, renamed, synced
			if err := writeDurable(returnModePath(), returnModeRecord(offer.Mode, plan.txn, f, offer.Card, time.Now().Unix())); err != nil {
				return nil, fmt.Errorf("update: the consent could not be recorded (%w); nothing was removed", err)
			}
		}
		setMigrationCard(nil, offer.Text, report)
		return plan, nil
	}
	return nil, refuse("the space cannot be measured")
}

// admitMigration is the image's admission (12.4, target a) with the bytes the removal frees counted in, proven
// before anything is removed.
func admitMigration(f SpaceFigures, b Binary, credit int64) error {
	if err := admitA(f.Avail+credit, b.Size, 0); err != nil {
		return roomHint(err)
	}
	return nil
}

// removeLegacy removes what the plan says goes, after slot a is `installing`: the way-back set first, then the
// 4.9 tree. Idempotent, so a cut at any point is finished by the retry.
func removeLegacy(plan *migrationPlan) error {
	if plan.dropW {
		if err := removeTree(slotPath(wayBackDir)); err != nil {
			return fmt.Errorf("update: removing the way-back files failed: %w", err)
		}
		if err := syncDirErr(storeRoot()); err != nil {
			return err
		}
	}
	if err := removeTree(slotPath("slots", "a")); err != nil {
		return fmt.Errorf("update: removing the 4.9 system failed: %w", err)
	}
	return syncDirErr(slotPath("slots"))
}
