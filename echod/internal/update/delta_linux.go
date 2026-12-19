//go:build linux

package update

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/HuskerMinion/techo5/echod/internal/update/delta"
)

// A delta update builds the new root filesystem in the other slot from the release's per-file pack
// (internal/update/delta) rather than from the tarball: files the running slot already has are hard
// linked (under /usr, /lib, /bin and /sbin) or copied from it, and only the rest is downloaded. No
// tarball is stored, so the peak on the store is the changed files, not a tarball and a whole tree, which
// is what lets the Echo Dot 4th and 5th gen with Fire OS kept take an update beside the running slot.
//
// The target slot has no state file from before it is emptied until the whole tree is proved against the
// index, so no boot path ever takes it half built. Any failure empties it and the update goes on the way
// it always has, from the tarball.

var (
	// deltaBoard is true on the boards whose updates may be built from a pack: the Echo Dot 4th and
	// 5th gen (phase 1). A variable so a test can stand on one.
	deltaBoard = archSuffix == "-cannoli" || archSuffix == "-brownie"

	// fsRatio is what a byte of file data takes on the filesystem holding path: about two thirds on
	// UBIFS, which compresses (measured 12-18: 63.4 MB of flash for a 93 MB tree, rounded up here), and
	// the whole byte elsewhere. A hook for tests.
	fsRatio = func(path string) float64 {
		var s syscall.Statfs_t
		if err := syscall.Statfs(path, &s); err == nil && uint32(s.Type) == ubifsMagic {
			return 0.75
		}
		return 1
	}

	// syncAll flushes every filesystem (a stand-in in tests).
	syncAll = syscall.Sync
)

const ubifsMagic = 0x24051905

// errNoDelta is a unit or manifest the delta path does not serve: the tarball path runs as before,
// and nothing is said beyond a log line.
var errNoDelta = errors.New("update: no delta update here")

// deltaPerFile is the room a file takes beyond its bytes: its inode and the last block, roughly.
const deltaPerFile = 4 << 10

// installDelta builds the new slot from the release's pack and switches to it, or fails with the
// target slot empty and without a state file. It does not reboot: installRootfs's caller does.
func installDelta(ctx context.Context, m Manifest, key string, b Binary, progress func(float32), phase func(string)) (err error) {
	d := b.Delta
	if !deltaBoard || d == nil {
		return errNoDelta
	}
	if err := d.valid(m.Version, key); err != nil {
		return err
	}
	root := storeRoot()
	booted := bootedSlot()
	// The other slot is emptied under the same rules as for a download's room (emptySpareSlot): a good,
	// active, booted slot; the other good, bad or never installed; one filesystem; nothing mounted in it;
	// no in-place install staged. Its state file goes first.
	target, ok := emptySpareSlot(ctx, root, func(int64, int64) bool { return true }, "to build the update in it")
	if !ok {
		return fmt.Errorf("%w: the other slot cannot be used for it", errNoDelta)
	}
	slotsDir := filepath.Join(root, "slots")
	targetDir := filepath.Join(slotsDir, target)
	runDir := filepath.Join(slotsDir, booted)
	if err := os.Mkdir(targetDir, 0o755); err != nil {
		return fmt.Errorf("update: making slot %s: %w", target, err)
	}
	syncDir(slotsDir)
	defer func() {
		if err != nil {
			// Nothing of it is wanted: the tarball path, or the next try, starts from an empty slot.
			os.Remove(filepath.Join(slotsDir, target+".state"))
			if rerr := removeOneFS(targetDir); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
				slog.Warn("update: could not empty the slot the delta build left", "slot", target, "err", rerr)
			}
			syncDir(slotsDir)
		}
	}()

	x, err := fetchIndex(ctx, m, key, d)
	if err != nil {
		return err
	}

	slots, err := os.OpenRoot(slotsDir)
	if err != nil {
		return err
	}
	defer slots.Close()
	run, err := slots.OpenRoot(booted)
	if err != nil {
		return err
	}
	defer run.Close()
	tgt, err := slots.OpenRoot(target)
	if err != nil {
		return err
	}
	defer tgt.Close()

	plan, err := delta.MakePlan(ctx, x, run, oneVolume(runDir, targetDir))
	if err != nil {
		return err
	}
	slog.Info("update: delta plan", "version", m.Version, "slot", target, "fetch_files", plan.Fetched,
		"fetch_bytes", plan.FetchBytes, "linked", plan.Linked, "copied", plan.Copied, "write_bytes", plan.WriteBytes)
	if err := deltaRoom(targetDir, plan); err != nil {
		return roomHint(err)
	}

	bld := &delta.Builder{
		Index: x, Plan: plan, Target: tgt, Slots: slots, Run: run, RunName: booted, TargetName: target,
		Room: func() error {
			if free := freeAt(targetDir); free >= 0 && free < slotMargin/2 {
				return fmt.Errorf("update: %d bytes left on the store while building slot %s: %w", free, target, syscall.ENOSPC)
			}
			return nil
		},
	}
	if err := bld.Prepare(ctx); err != nil {
		return err
	}
	f := &delta.Fetcher{Client: clientOf(ctx), URL: d.Pack.URL, Size: d.Pack.Size}
	if progress != nil && plan.FetchBytes > 0 {
		last := float32(0)
		f.Progress = func(n int64) {
			if at := float32(n) / float32(plan.FetchBytes); at-last >= 0.01 || at >= 1 {
				last = at
				progress(min(at, 1))
			}
		}
		progress(0)
	}
	// The same bound as a tarball's download (downloadCap): a link that trickles does not hold the
	// unit in an install for ever.
	fctx, cancel := context.WithTimeout(ctx, downloadCap)
	defer cancel()
	if err := f.Fetch(fctx, plan.Blobs(), bld.Blob); err != nil {
		return err
	}
	report(phase, installStep)
	if err := bld.Finish(ctx); err != nil {
		return err
	}
	if err := delta.VerifyTree(ctx, tgt, x); err != nil {
		return err
	}
	if !rootfsOK(targetDir) {
		return fmt.Errorf("update: slot %s was built and is not a TECHO5 Dot rootfs", target)
	}
	syncAll()
	if err := delta.WriteSums(tgt, x); err != nil {
		return fmt.Errorf("update: writing %s: %w", delta.SumsFile, err)
	}
	syncAll()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	out, err := exec.CommandContext(ctx, slotctl, "-s", root, "switch", target).CombinedOutput()
	if err != nil {
		return fmt.Errorf("update: slotctl switch %s: %w: %s", target, err, out)
	}
	slog.Warn("update: rootfs built from the delta, ready to reboot into it", "version", m.Version, "slot", target,
		"fetched", plan.FetchBytes, "slotctl", string(out))
	return nil
}

// fetchIndex downloads the index the manifest names (its size and sha256 checked by download) and reads
// it, refusing one that names another release, board or pack.
func fetchIndex(ctx context.Context, m Manifest, key string, d *Delta) (*delta.Index, error) {
	dir := tarballDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	to := filepath.Join(dir, "techo5-files-"+m.Version+".idx.gz")
	dropParts(filepath.Join(dir, "techo5-files-*"), "")
	defer os.Remove(to)
	if err := download(ctx, d.Index, to, nil); err != nil {
		return nil, err
	}
	f, err := os.Open(to)
	if err != nil {
		return nil, err
	}
	gz, err := io.ReadAll(io.LimitReader(f, delta.MaxIndexGz+1))
	f.Close()
	if err != nil {
		return nil, err
	}
	x, err := delta.ParseGz(gz)
	if err != nil {
		return nil, err
	}
	switch {
	case x.Version != m.Version || x.Board != key:
		return nil, fmt.Errorf("update: the delta index is for %s %s, not %s %s", x.Board, x.Version, key, m.Version)
	case x.PackSHA256 != d.Pack.SHA256 || x.PackSize != d.Pack.Size:
		return nil, fmt.Errorf("update: the delta index names another pack than the manifest")
	case x.TarballSHA256 != m.Rootfs[key].SHA256:
		return nil, fmt.Errorf("update: the delta index was made from another tarball than the manifest's")
	}
	return x, nil
}

// deltaRoom checks the store can take what the build writes. With room by the pessimistic rule every
// other install uses (need: the bytes, a tenth more, the margin) it goes ahead; failing that, by what the
// bytes take on this filesystem (fsRatio) with the margin, since running out of room in the spare slot is
// harmless (the build stops, empties it and says so) and the builder checks the room after every file.
func deltaRoom(targetDir string, plan *delta.Plan) error {
	free := freeAt(targetDir)
	if free < 0 {
		return nil
	}
	files := int64(plan.Fetched + plan.Copied + plan.Linked)
	if free >= need(plan.WriteBytes)+files*deltaPerFile {
		return nil
	}
	est := int64(float64(plan.WriteBytes)*fsRatio(targetDir)) + files*deltaPerFile + slotMargin
	if free >= est {
		slog.Info("update: room for the delta by this filesystem's measure only", "free", free, "estimate", est)
		return nil
	}
	return fmt.Errorf("update: the new slot needs about %d bytes for the %d bytes that changed and the store has %d", est, plan.WriteBytes, free)
}

// rootfsOK is slotctl's rootfs_ok: the files a TECHO5 Dot rootfs always has.
func rootfsOK(dir string) bool {
	for _, f := range []string{"sbin/init", "usr/local/bin/echod", "etc/techo5/boot.sh", "etc/inittab"} {
		if _, err := os.Lstat(filepath.Join(dir, f)); err != nil {
			return false
		}
	}
	return true
}

// otherSlotIntact checks the slot a rollback would boot against the list of its shared files it was
// built with (delta.SumsFile), when it has one: a slot built by a delta update shares those files'
// inodes with the slot after it, and a rollback must not go to a tree that changed.
func otherSlotIntact(name string) error {
	if name == "" {
		return nil
	}
	r, err := os.OpenRoot(filepath.Join(storeRoot(), "slots", name))
	if err != nil {
		return nil // canRollBack has said what there is to say about a missing slot
	}
	defer r.Close()
	if found, err := delta.CheckSums(context.Background(), r); found && err != nil {
		return fmt.Errorf("update: slot %s is not the tree it was built as (%v); rolling back to it is refused", name, err)
	}
	return nil
}
