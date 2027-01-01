//go:build linux

package update

import (
	"bufio"
	"bytes"
	"compress/flate"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/update/delta"
)

// A delta update builds the new root filesystem in the other slot from the release's per-file pack
// (internal/update/delta) rather than from the tarball: files the running slot already has are hard
// linked (under /usr, /lib, /bin and /sbin) or copied from it, and only the rest is downloaded. No
// tarball is stored, so the peak on the store is the changed files, not a tarball and a whole tree, which
// is what lets the Echo Dot 4th and 5th gen with Fire OS kept take an update beside the running slot.
//
// Nothing of the other slot is touched until the index is fetched and checked, the build is planned and
// the room for it is known to be there: a failure up to that point (no index, a refused one, no room, a
// cut connection while the index downloads) leaves the slot a rollback would go to as it was, and the
// update goes on from the tarball as it always has. The changed files are then downloaded into that slot,
// so it is emptied first: a failure from there on (a connection cut while the pack downloads included)
// leaves it empty, as the tarball path leaves it once its download is complete. From the moment the slot
// is emptied until the whole tree is proved against the index it has no state file, so no boot path ever
// takes it half built; any failure empties it, and the tarball path runs.

var (
	// deltaBoard is true on the boards whose updates may be built from a pack: the Echo Dot 4th and
	// 5th gen (phase 1), and the 2019 Echo Dot 3rd gen, whose build finds out as it starts
	// (inplace_donut_linux.go). A variable so a test can stand on one.
	deltaBoard = archSuffix == "-cannoli" || archSuffix == "-brownie"

	// fsRatio is what a byte of file data takes on the filesystem holding path: ubifsRatio on UBIFS,
	// which compresses, and the whole byte elsewhere. A hook for tests.
	fsRatio = func(path string) float64 {
		var s syscall.Statfs_t
		if err := syscall.Statfs(path, &s); err == nil && uint32(s.Type) == ubifsMagic {
			return ubifsRatio
		}
		return 1
	}

	// syncAll flushes every filesystem (a stand-in in tests).
	syncAll = syscall.Sync

	// memAvailable is MemAvailable from /proc/meminfo in bytes, or -1 (a stand-in in tests).
	memAvailable = func() int64 {
		f, err := os.Open("/proc/meminfo")
		if err != nil {
			return -1
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			if rest, ok := bytes.CutPrefix(sc.Bytes(), []byte("MemAvailable:")); ok {
				fields := bytes.Fields(rest)
				if len(fields) > 0 {
					if kb, err := strconv.ParseInt(string(fields[0]), 10, 64); err == nil {
						return kb << 10
					}
				}
			}
		}
		return -1
	}
)

const (
	ubifsMagic = 0x24051905

	// ubifsRatio is what a byte of a delta's files is taken to take on UBIFS. Measured on a Dot 5: 44.5 MB
	// written took 20.1 to 22.8 MB (0.45 to 0.51), nearly all of it echod, so this is a fifth above the most.
	// It was 0.75, which refused deltas that had room twice over (techo5-dot#167).
	ubifsRatio = 0.625

	// creditMost is how much of what a slot's files are worked out to take, in percent, is counted as given
	// back once it is emptied. The benches gave back 87 to 100.
	creditMost = 80

	// deltaPerFile is the room a file takes beyond its bytes: its inode and the last block, roughly.
	deltaPerFile = 4 << 10
	// deltaPerLink is the room a file linked from the running slot takes: a directory entry, and its inode
	// written again for the new link.
	deltaPerLink = 512

	// buildingSuffix marks a slot a delta build has started in (slots/<x>.building), so a start of
	// the daemon after a power cut can tell a half-built slot from anything else without a state file.
	buildingSuffix = ".building"
)

// creditShare is creditMost, or a board's own (inplace_donut_linux.go).
var creditShare int64 = creditMost

// creditOf is what emptying a slot is counted on to give back, for files that take flash bytes.
func creditOf(flash int64) int64 { return flash * creditShare / 100 }

// A blob is hashed before it is decompressed, so it is held whole first: in memory when it is at most
// memBlobCap and the unit has memFloor to spare beside it, else written into the slot (spooled).
// echod's blob (about 16 MB) is the one this is for; the Echo Dot 5th gen has about 350 MB.
var (
	memBlobCap int64 = 24 << 20
	memFloor   int64 = 150 << 20
)

// blobInMemory is whether a blob of n bytes is held in memory rather than spooled.
func blobInMemory(n int64) bool {
	if n > memBlobCap {
		return false
	}
	avail := memAvailable()
	return avail >= 0 && avail >= memFloor+n
}

// errNoDelta is a unit or manifest the delta path does not serve: the tarball path runs as before,
// and nothing is said beyond a log line.
var errNoDelta = errors.New("update: no delta update here")

// installDelta builds the new slot from the release's pack and switches to it, or fails. It does not
// reboot: installRootfs's caller does. A failure before the other slot is emptied leaves it untouched; a
// failure after leaves it empty and without a state file.
func installDelta(ctx context.Context, m Manifest, key string, b Binary, progress func(float32), phase func(string)) error {
	return installDeltaHint(ctx, m, key, b, progress, phase, nil)
}

// installDeltaHint is installDelta, also telling unpacked (when not nil) how large the release's tarball
// unpacks, from the index, once the index has been read: the tarball path checks the room for an
// in-place install with it before it downloads anything.
func installDeltaHint(ctx context.Context, m Manifest, key string, b Binary, progress func(float32), phase func(string), unpacked *int64) (err error) {
	d := b.Delta
	if !deltaBoard || d == nil {
		return errNoDelta
	}
	if err := d.valid(m.Version, key); err != nil {
		return err
	}
	// The slot to build in: the other one, under the same rules as for a download's room (findSpare).
	// Only looked at here.
	sp, ok := findSpare(ctx, storeRoot())
	if !ok {
		return fmt.Errorf("%w: the other slot cannot be used for it", errNoDelta)
	}
	root, target := sp.root, sp.name
	booted := bootedSlot()
	slotsDir := filepath.Join(root, "slots")
	runDir := filepath.Join(slotsDir, booted)

	x, err := fetchIndex(ctx, m, key, d)
	if err != nil {
		return err
	}
	if err := indexServes(x); err != nil {
		return err
	}
	if unpacked != nil {
		*unpacked = x.TarSize()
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
	var spare *os.Root
	if !sp.missing {
		if spare, err = slots.OpenRoot(target); err != nil {
			return err
		}
	}
	link := oneVolume(runDir, sp.dir)
	plan, err := delta.MakePlan(ctx, x, run, delta.PlanOptions{Link: link, Spare: spare})
	if spare != nil {
		spare.Close()
	}
	if err != nil {
		return err
	}
	// Which blobs are held in memory and which spooled is decided once, here, so the room counted below is
	// the room the build takes whatever the memory does meanwhile.
	inMemory := map[int64]bool{}
	for _, s := range plan.Blobs() {
		inMemory[s.Offset] = blobInMemory(s.Length)
	}
	slog.Info("update: delta plan", "version", m.Version, "slot", target, "fetch_files", plan.Fetched,
		"fetch_bytes", plan.FetchBytes, "linked", plan.Linked, "copied", plan.Copied, "write_bytes", plan.WriteBytes)
	// Where to build, and whether the slot a rollback goes to may be given up for it (deltaWhere).
	spool := spoolNeed(plan, inMemory)
	free := freeAt(slotsDir)
	emptyFirst, err := deltaWhere(free, slotsDir, plan, spool, sp)
	putBack, wake := func() error { return nil }, int64(0)
	if err != nil {
		var blobs int64
		for _, s := range plan.Blobs() {
			if inMemory[s.Offset] {
				blobs = max(blobs, s.Length)
			}
		}
		runCtx, run, aerr := beginAside(ctx)
		if aerr != nil {
			return aerr
		}
		back, takes, aerr := setWakeAside(runCtx, free, deltaNeed(slotsDir, plan, spool), sp, blobs)
		if aerr != nil {
			stopped := run.end()
			run.stop()
			if errors.Is(aerr, errWakeAside) {
				recoverLater()
				return aerr
			}
			if stopped {
				return fmt.Errorf("%w: the device is restarting", errWakeAside)
			}
			slog.Info("update: no room made by setting Amazon's wake files aside", "why", aerr)
			return roomHint(err)
		}
		ctx, putBack, wake = runCtx, back, takes
		// However this ends, the files go back to the flash. Registered before the build's own clean-up, so
		// on a failure what was built is gone by then, and its room given back (syncAll).
		defer func() {
			if err != nil {
				syncAll()
			}
			perr := putBack()
			if stopped := run.end(); perr != nil {
				slog.Error("update: Amazon's wake files are still only in memory; they are tried again", "err", perr)
				err = fmt.Errorf("%w (%w)", errWakeAside, errors.Join(perr, err))
				recoverLater()
			} else if stopped && err != nil {
				err = fmt.Errorf("%w: the device is restarting", errWakeAside)
			}
			run.stop()
		}()
		free = freeAt(slotsDir)
		if emptyFirst, err = deltaWhere(free, slotsDir, plan, spool, sp); err != nil {
			return roomHint(err)
		}
	}

	// The running slot is the one a rollback goes back to, and it is about to share files with the new
	// slot: its list of them is written first, and without it nothing is shared (the delta is not built).
	if err := keepRunningSums(run, booted, plan); err != nil {
		return err
	}

	if emptyFirst && !sp.empty(ctx, "to build the update in it") {
		return fmt.Errorf("%w: the other slot could not be emptied", errNoDelta)
	}
	if emptyFirst {
		// What it gave back, for the next time the credit is in question (techo5-dot#189). Nothing is refused
		// here: the previous release is gone by now, and the build checks the room before each file it writes.
		syncAll()
		slog.Info("update: room once the other slot was emptied", "before", free, "now", freeAt(slotsDir))
	}
	// The new tree is built beside the other slot, in slots/<x>.next, and takes its place only once it is
	// proved: until then the other slot keeps the previous release (unless deltaWhere gave it up first).
	buildName := target + nextSuffix
	buildDir := filepath.Join(slotsDir, buildName)
	marker := filepath.Join(slotsDir, target+buildingSuffix)
	if err := removeOneFS(buildDir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("update: clearing %s: %w", buildDir, err)
	}
	if err := os.WriteFile(marker, []byte(m.Version+"\n"), 0o644); err != nil {
		return fmt.Errorf("update: marking slot %s as being built: %w", target, err)
	}
	if err := os.Mkdir(buildDir, 0o755); err != nil {
		os.Remove(marker)
		return fmt.Errorf("update: making %s: %w", buildDir, err)
	}
	syncDir(slotsDir)
	// handedOff is set once slotctl switch is asked: from then on the verified tree is slotctl's and the
	// state files are read back, never the tree emptied behind slotctl's back.
	handedOff := false
	defer func() {
		if err != nil && !handedOff {
			// Nothing of the build is wanted; the other slot, if it was kept, is as it was.
			if rerr := removeOneFS(buildDir); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
				slog.Warn("update: could not remove what the delta build left", "dir", buildDir, "err", rerr)
			}
		}
		os.Remove(marker)
		syncDir(slotsDir)
	}()

	tgt, err := slots.OpenRoot(buildName)
	if err != nil {
		return err
	}
	defer tgt.Close()
	ratio := fsRatio(slotsDir)
	freeBefore := freeAt(slotsDir)
	bld := &delta.Builder{
		Index: x, Plan: plan, Target: tgt, Slots: slots, Run: run, RunName: booted, TargetName: buildName,
		InMemory: func(s delta.Step) bool { return inMemory[s.Offset] },
		// Before each fetched file: room for it on this filesystem's measure and for its spooled blob,
		// which stays beside it until it is written, with the margin left over.
		RoomFor: func(out, spool int64) error {
			free := freeAt(slotsDir)
			if want := int64(float64(out)*ratio) + spool + deltaSyncEvery + slotMargin; free >= 0 && free < want {
				return fmt.Errorf("update: %d bytes free on the store, and the next file needs about %d: %w", free, want, syscall.ENOSPC)
			}
			return nil
		},
		RoomEvery: deltaRoomEvery,
		SyncEvery: deltaSyncEvery,
		// The build stops with the margin still free, checked every MiB written, so the unit's own state
		// never meets a full store while it runs. A file being written is synced every few MiB, and
		// again before a check that fails is believed: UBIFS holds room for data not yet written as
		// though it did not compress, and gives the rest back once it is written.
		Room: func() error {
			if free := freeAt(slotsDir); free >= 0 && free < slotMargin {
				return fmt.Errorf("update: %d bytes left on the store while building slot %s: %w", free, target, syscall.ENOSPC)
			}
			return nil
		},
	}
	if deltaCreate != nil {
		bld.Create = func(name string) (delta.File, error) { return deltaCreate(tgt, name) }
	}
	if err := bld.Prepare(ctx); err != nil {
		return err
	}
	f := &delta.Fetcher{Client: clientAt(ctx, d.Pack.URL), URL: d.Pack.URL, Size: d.Pack.Size}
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
	if !rootfsOK(buildDir) {
		return fmt.Errorf("update: slot %s was built and is not a TECHO5 Dot rootfs", target)
	}
	syncAll()
	if err := delta.WriteSums(tgt, delta.SumsOf(x)); err != nil {
		return fmt.Errorf("update: writing %s: %w", delta.SumsFile, err)
	}
	syncAll()
	// What the new tree took on the store, measured, so a later update knows what emptying it gives back.
	took := int64(-1)
	if after := freeAt(slotsDir); freeBefore >= 0 && after >= 0 {
		took = max(freeBefore-after, 0)
	}
	// Nothing switches to the new slot while the wake files are only in memory: the reboot would lose them.
	if now := freeAt(slotsDir); wake > 0 && now >= 0 && now < wake+wakeBackSpare {
		return fmt.Errorf("update: %d bytes free beside the new slot, and Amazon's wake files need about %d to go back: %w", now, wake, syscall.ENOSPC)
	}
	if err := putBack(); err != nil {
		return fmt.Errorf("update: the new slot leaves no room to put Amazon's wake files back: %w", err)
	}
	// The proved tree takes the other slot's place: its state file first, then the old tree aside and
	// the new one in, then the old one removed. A power cut at any point leaves no state file on the
	// slot, which nothing boots, and the next start sweeps what is left (sweepHalfBuilt).
	if err := swapIn(ctx, sp, buildDir); err != nil {
		return err
	}
	recordFlash(slotsDir, target, took)
	// The tree is proved: the building mark goes before the switch, so a power cut between the two never
	// leaves a mark beside a slot that is on trial.
	os.Remove(marker)
	syncAll()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// Not tied to ctx: slotctl writes the state and then the active slot, and a kill between the two is
	// exactly what must not happen.
	handedOff = true
	out, err := withLock(exec.Command(slotctl, "-s", root, "switch", target)).CombinedOutput()
	if err != nil {
		return reconcileSwitch(root, booted, target, fmt.Errorf("slotctl switch %s: %w: %s", target, err, bytes.TrimSpace(out)))
	}
	// An earlier try of the tarball path may have left part of a download: no longer wanted.
	dropParts(filepath.Join(tarballDir(), "techo5-rootfs-*.part"), "")
	slog.Warn("update: rootfs built from the delta, ready to reboot into it", "version", m.Version, "slot", target,
		"fetched", plan.FetchBytes, "slotctl", string(out))
	return nil
}

const (
	// nextSuffix is the directory a new tree is built in (slots/<x>.next) and oldSuffix the one the
	// previous tree is moved to for the moment of the swap (slots/<x>.old). Nothing boots either name.
	nextSuffix = ".next"
	oldSuffix  = ".old"
	// flashSuffix is a slot's record of what its tree took on the store when it was built by a delta
	// update (slots/<x>.flash: "<flash bytes> <apparent bytes written>").
	flashSuffix = ".flash"
)

var (
	// deltaRoomEvery and deltaSyncEvery are how often the build asks for room and syncs the file it is
	// writing (variables so a test can scale them with its files).
	deltaRoomEvery int64 = 1 << 20
	deltaSyncEvery int64 = 4 << 20
	// deltaCreate, when set, opens the files the build writes (a test's model of the filesystem).
	deltaCreate func(root *os.Root, name string) (delta.File, error)
)

// deltaNeed is what the build is taken to need on the store, conservatively: the bytes it writes at
// this filesystem's measure (fsRatio: ubifsRatio on UBIFS, measured at about half on the Dot 5), the
// largest blob spooled beside its file, a little per file (hardly any for one that is linked), what one sync interval may hold reserved
// uncompressed before it is written, and the margin left for the unit's own state.
func deltaNeed(path string, plan *delta.Plan, spool int64) int64 {
	files := int64(plan.Fetched+plan.Copied)*deltaPerFile + int64(plan.Linked)*deltaPerLink
	return int64(float64(plan.WriteBytes)*fsRatio(path)) + spool + files + deltaSyncEvery + slotMargin
}

// deltaWhere decides where the build goes, and is the rule that keeps the previous release:
//   - When the build fits in the free space as it is (deltaNeed, conservative), it is built beside the
//     other slot, which keeps the previous release until the new tree is proved and takes its place.
//   - When it does not, the other slot is emptied first only if a conservative bound on what emptying it
//     gives back makes the build fit (spareFreed: on UBIFS, flashEstimate of its own files now, and no
//     more than creditShare of what its tree measurably took when its record holds). Apparent bytes are
//     never counted as freed on UBIFS: a slot of 44.6 MB gave back 20.1.
//   - Otherwise nothing is removed and the delta is refused; the previous release stays.
//
// free < 0 (unknown) builds beside the other slot and leaves the room to the checks while it writes.
func deltaWhere(free int64, path string, plan *delta.Plan, spool int64, sp spareSlot) (emptyFirst bool, err error) {
	needB := deltaNeed(path, plan, spool)
	if free < 0 || free >= needB {
		return false, nil
	}
	credit := spareFreed(sp)
	if credit > 0 && free+credit >= needB {
		slog.Info("update: room for the delta once the other slot is emptied", "free", free, "credit", credit, "need", needB)
		return true, nil
	}
	return false, fmt.Errorf("update: the new slot needs about %d bytes on the store and %d are free (about %d more "+
		"once slot %s, the previous release, is emptied); nothing was removed", needB, free, credit, sp.name)
}

// spareCredit is a conservative bound on what emptying the spare slot gives back on UBIFS, worked out
// afresh each time from the slot as it is now: flashEstimate of the files that are its own now (already
// at creditShare), and when its record holds, no more than that share of what its tree measurably took
// when a delta update built it. Nothing measured on some files is ever carried to others: which files
// are a slot's own changes as other slots link and drop them, while its list and even its own bytes stay
// the same.
func spareCredit(sp spareSlot) int64 {
	if sp.missing || sp.size <= 0 {
		return 0
	}
	est := flashEstimate(sp.dir)
	if took, ok := readFlashRecord(filepath.Join(sp.root, "slots"), sp.name); ok {
		return min(creditOf(took), est)
	}
	return est
}

// readFlashRecord reads slot name's record (slots/<x>.flash: what its tree took when a delta update
// built it, and the tree it is for). It holds only for that tree: the record names the sha256 of the
// slot's list of shared files (delta.SumsFile), which a delta build writes and no tarball carries, so a
// slot a tarball or an in-place install has filled since (by this daemon, by slotctl, or by an older
// ramdisk that knows nothing of records) has a record that no longer applies.
func readFlashRecord(slotsDir, name string) (took int64, ok bool) {
	b, err := os.ReadFile(filepath.Join(slotsDir, name+flashSuffix))
	if err != nil {
		return 0, false
	}
	f := strings.Fields(string(b))
	if len(f) != 2 {
		return 0, false
	}
	took, err = strconv.ParseInt(f[0], 10, 64)
	if err != nil || took < 0 {
		return 0, false
	}
	if id, ok := treeIdentity(slotsDir, name); !ok || id != f[1] {
		return 0, false
	}
	return took, true
}

// treeIdentity is the sha256 of slot name's list of shared files, when it has one as a regular file.
func treeIdentity(slotsDir, name string) (string, bool) {
	p := filepath.Join(slotsDir, name, delta.SumsFile)
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return "", false
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", false
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), true
}

// recordFlash records what slot name's tree took (took < 0: not measured, no record), bound to the
// tree by treeIdentity.
func recordFlash(slotsDir, name string, took int64) {
	p := filepath.Join(slotsDir, name+flashSuffix)
	os.Remove(p)
	id, ok := treeIdentity(slotsDir, name)
	if took < 0 || !ok {
		return
	}
	if err := os.WriteFile(p+".tmp", []byte(fmt.Sprintf("%d %s\n", took, id)), 0o644); err == nil {
		os.Rename(p+".tmp", p)
	}
}

// swapIn puts the proved tree at buildDir in the spare slot's place: the slot's state file and record
// first, then its tree aside (slots/<x>.old), the new tree in, the old tree removed.
func swapIn(ctx context.Context, sp spareSlot, buildDir string) error {
	slotsDir := filepath.Join(sp.root, "slots")
	if err := os.Remove(filepath.Join(slotsDir, sp.name+".state")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("update: removing slot %s's state: %w", sp.name, err)
	}
	os.Remove(filepath.Join(slotsDir, sp.name+flashSuffix))
	syncDir(slotsDir)
	old := sp.dir + oldSuffix
	if err := removeOneFS(old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("update: clearing %s: %w", old, err)
	}
	if _, err := os.Lstat(sp.dir); err == nil {
		if err := os.Rename(sp.dir, old); err != nil {
			return fmt.Errorf("update: moving slot %s aside: %w", sp.name, err)
		}
	}
	if err := os.Rename(buildDir, sp.dir); err != nil {
		return fmt.Errorf("update: putting the new tree in slot %s: %w", sp.name, err)
	}
	syncDir(slotsDir)
	if err := removeOneFS(old); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("update: could not remove the previous tree", "dir", old, "err", err)
	}
	syncDir(slotsDir)
	return nil
}

// inPlaceWouldRefuse says, before a tarball of size bytes is downloaded (have of it already there), why
// installing it would be refused once it is, or nil: when the other slot cannot take the tree unpacked
// (what is free after the download plus what emptying it conservatively gives back) and an in-place
// install would be refused for the ramdisk or for room, as installInPlace refuses after the download.
func inPlaceWouldRefuse(size, have, unpacked int64) error {
	root := storeRoot()
	booted := bootedSlot()
	other := otherSlotIn(root, booted).Name
	if other == "" {
		return nil
	}
	otherDir := filepath.Join(root, "slots", other)
	free := freeAt(otherDir)
	if free < 0 {
		return nil
	}
	// What emptying the other slot gives back is only asked for when it matters (it can take a while).
	if free+have-size >= need(unpacked) {
		return nil // the other slot takes it as it is (A/B)
	}
	credit := dirSize(otherDir)
	sp, mayEmpty := findSpare(context.Background(), root)
	if mayEmpty {
		credit = spareFreed(sp)
	}
	if free+have-size+credit >= need(unpacked) {
		return nil // the other slot takes it once emptied (A/B)
	}
	if !oneVolume(root, filepath.Join(root, "slots", booted), otherDir) {
		return nil // slot volumes: A/B, which reports its own room
	}
	if _, err := os.Stat(inPlaceFlag); err != nil {
		return fmt.Errorf("%w. Nothing was downloaded", bootBRefusal{needsNewBootB()})
	}
	// The other slot is emptied before anything is staged (makeRoomFromOtherSlot for the download,
	// installInPlace for the rest): its room counts, and what the running slot shares with it is the
	// running slot's own by then (#1293).
	bootedDir := filepath.Join(root, "slots", booted)
	avail, running := free+have, int64(0)
	if mayEmpty {
		avail += credit
		running = dirSizeWithout(bootedDir, otherDir)
	} else {
		running = dirSize(bootedDir)
	}
	if err := inPlaceRoom(avail, running, size, unpacked); err != nil {
		return fmt.Errorf("%w; nothing was downloaded", err)
	}
	return nil
}

// spareFreed is what emptying the spare slot is taken to give back, wherever a slot may be emptied for
// room: spareCredit on UBIFS, its bytes as dirSize counts them elsewhere (no compression there).
func spareFreed(sp spareSlot) int64 {
	// On UBIFS a slot's bytes are no measure of what emptying it gives back (44.6 MB gave back 20.1 on
	// the Dot 5), and a good slot emptied for room that is not there is a rollback lost for nothing.
	if fsRatio(filepath.Join(sp.root, "slots")) < 1 {
		return spareCredit(sp)
	}
	return sp.size
}

// flashEstimate is a conservative estimate of what emptying dir gives back on UBIFS, for a tree no record
// measured (a slot a tarball filled, as every Dot 4 and 5 spare slot was before delta updates). UBIFS
// compresses each 4 KiB block of a file on its own; each block of each file whose names are all in dir
// (as dirSize counts) is compressed alone with DEFLATE at its default level, a block that does not
// shrink is taken whole, a data node's header is added, and creditShare of the sum is the credit.
// Checked against the Dot 5 bench: a whole tree (v1.0.200-delta1) estimated at 50.3 MB, credited 40.2,
// took about 49 MB; a delta slot's own files estimated at 23.2 MB, credited 18.5, gave back 20.1. It reads
// every such file once (about 27 s for a whole tree on a Dot 5 at work), only when room is short, and once
// per install attempt (beginEstimates). A variable so a test can stand in for it.
var flashEstimate = func(dir string) int64 {
	files := ownFiles(dir)
	key := dir + "\x00" + files.fingerprint()
	estimateMu.Lock()
	if v, ok := estimateMemo[key]; ok && estimateMemo != nil {
		estimateMu.Unlock()
		return v
	}
	estimateMu.Unlock()
	v := estimateOwn(files)
	estimateMu.Lock()
	if estimateMemo != nil {
		estimateMemo[key] = v
	}
	estimateMu.Unlock()
	return v
}

// Within one install attempt an estimate is worked out once per slot as it is: the room checks of the
// delta and of the tarball path after it ask for the same slot, and on a Dot 5 a whole tree takes about
// half a minute to estimate. The key is the slot's own files as they are (each one's inode, size, change
// time and path), so a slot whose files changed is estimated again. Outside an attempt nothing is kept.
var (
	estimateMu   sync.Mutex
	estimateMemo map[string]int64
	estimateRuns atomic.Int64 // estimates worked out, for tests
)

// beginEstimates starts an install attempt's memory of estimates; the function it returns ends it.
func beginEstimates() (end func()) {
	estimateMu.Lock()
	estimateMemo = map[string]int64{}
	estimateMu.Unlock()
	return func() {
		estimateMu.Lock()
		estimateMemo = nil
		estimateMu.Unlock()
	}
}

// ownFile is one file whose names are all in a slot.
type ownFile struct {
	path           string
	dev, ino, size uint64
	ctime, mtime   int64
}

type ownList []ownFile

// fingerprint names the list exactly: every file's identity, size, times and path.
func (l ownList) fingerprint() string {
	h := sha256.New()
	for _, f := range l {
		fmt.Fprintf(h, "%d %d %d %d %d %s\n", f.dev, f.ino, f.size, f.ctime, f.mtime, f.path)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ownFiles is the regular files of dir whose names are all in it (as dirSize counts), in walk order.
func ownFiles(dir string) ownList {
	type inode struct{ dev, ino uint64 }
	type names struct {
		f           ownFile
		nlink, seen uint64
	}
	files := map[inode]*names{}
	var order []inode
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			return nil
		}
		k := inode{uint64(st.Dev), uint64(st.Ino)}
		if files[k] == nil {
			files[k] = &names{f: ownFile{path: p, dev: k.dev, ino: k.ino, size: uint64(st.Size),
				ctime: st.Ctim.Nano(), mtime: st.Mtim.Nano()}, nlink: uint64(st.Nlink)}
			order = append(order, k)
		}
		files[k].seen++
		return nil
	})
	var out ownList
	for _, k := range order {
		if f := files[k]; f.seen >= f.nlink {
			out = append(out, f.f)
		}
	}
	return out
}

// estimateOwn is flashEstimate's work on a list of files: each 4 KiB block compressed alone, a node
// header added per block, creditShare of the sum.
func estimateOwn(files ownList) int64 {
	estimateRuns.Add(1)
	var total int64
	var out countWriter
	zw, _ := flate.NewWriter(&out, flate.DefaultCompression)
	block := make([]byte, 4096)
	for _, f := range files {
		r, err := os.Open(f.path)
		if err != nil {
			continue
		}
		for {
			n, err := io.ReadFull(r, block)
			if n > 0 {
				out = 0
				zw.Reset(&out)
				zw.Write(block[:n])
				zw.Close()
				total += min(int64(out), int64(n)) + 48
			}
			if err != nil {
				break
			}
		}
		r.Close()
	}
	return creditOf(total)
}

// countWriter counts what is written to it.
type countWriter int64

func (c *countWriter) Write(p []byte) (int, error) { *c += countWriter(len(p)); return len(p), nil }

// errSwitchFailed is a switch to a verified slot that slotctl did not finish. The tree is kept and the
// tarball path does not run: what slotctl wrote is read back instead (reconcileSwitch).
var errSwitchFailed = errors.New("update: the new slot was built and checked, and the switch to it did not finish")

// reconcileSwitch reads back what a failed slotctl switch left. When the target is active and on trial,
// the switch happened (slotctl failed after its writes): the update goes on to the reboot. Anything else
// puts the booted slot back as the active one (slotctl switch to it; it is good), keeps the verified
// tree in the target slot without a state file, and fails without falling back to the tarball: slotctl
// next boots the good booted slot whatever was left, and the next update starts the other slot again.
func reconcileSwitch(root, booted, target string, cause error) error {
	active, _ := os.ReadFile(filepath.Join(root, "active"))
	state, serr := slotState(root, target)
	if strings.TrimSpace(string(active)) == target && serr == nil && strings.HasPrefix(state, "trial") {
		slog.Warn("update: slotctl switch reported a failure after it switched; the new slot is active on trial",
			"slot", target, "state", state, "err", cause)
		return nil
	}
	back, berr := withLock(exec.Command(slotctl, "-s", root, "switch", booted)).CombinedOutput()
	if berr != nil {
		return fmt.Errorf("%w (%v); putting slot %s back as active failed too (%v: %s); the next boot falls back to it "+
			"as the good slot", errSwitchFailed, cause, booted, berr, bytes.TrimSpace(back))
	}
	os.Remove(filepath.Join(root, "slots", target+".state"))
	syncDir(filepath.Join(root, "slots"))
	return fmt.Errorf("%w (%v); slot %s stays active", errSwitchFailed, cause, booted)
}

// keepRunningSums keeps the running slot's list of the files it will share with the slot being built:
// the slot a rollback goes back to. It is written before the build, and a failure stops the build. A slot installed from a tarball has none until a delta update links from
// it, and a later build may link files an earlier one did not, so the files this build links are added
// to whatever list is there (their content, mode and owner as they were planned). A rollback checks it
// (otherSlotIntact).
func keepRunningSums(run *os.Root, name string, plan *delta.Plan) error {
	linked := plan.LinkedSums()
	if len(linked) == 0 {
		return nil
	}
	have, _, err := delta.ReadSums(run)
	if err != nil {
		// A list that is there and cannot be read is the evidence a rollback needs: it is kept as it is,
		// and nothing more is shared with the slot. Only a slot with no list at all gets a new one.
		return fmt.Errorf("update: the running slot's list of shared files cannot be read (%v); it is kept as it is "+
			"and no delta update is built", err)
	}
	merged := delta.MergeSums(have, linked)
	if len(merged) == len(have) {
		return nil // nothing new
	}
	if err := delta.WriteSums(run, merged); err != nil {
		return fmt.Errorf("update: the running slot's list of the files it would share could not be written (%v); "+
			"nothing is shared without it, so no delta update", err)
	}
	return nil
}

// spoolNeed is the most a spooled blob takes in the slot at once, beside the file it decompresses to:
// the largest blob the plan fetches that is not held in memory.
func spoolNeed(plan *delta.Plan, inMemory map[int64]bool) int64 {
	var most int64
	for _, s := range plan.Blobs() {
		if s.Length > most && !inMemory[s.Offset] {
			most = s.Length
		}
	}
	return most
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

// rootfsOK is slotctl's rootfs_ok: the files a TECHO5 Dot rootfs always has.
func rootfsOK(dir string) bool {
	for _, f := range []string{"sbin/init", "usr/local/bin/echod", "etc/techo5/boot.sh", "etc/inittab"} {
		if _, err := os.Lstat(filepath.Join(dir, f)); err != nil {
			return false
		}
	}
	return true
}

// otherSlotIntact checks the slot a rollback would boot against its list of shared files
// (delta.SumsFile): content, mode and owner. A slot built by a delta update has one for all its files
// under /usr, /lib, /bin and /sbin; a slot installed from a tarball gets one for the files a delta
// update linked from it. A slot with no list has shared nothing and is not checked.
func otherSlotIntact(name string) error {
	if name == "" {
		return nil
	}
	r, err := os.OpenRoot(filepath.Join(storeRoot(), "slots", name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil // canRollBack has said what there is to say about a missing slot
	}
	if err != nil {
		return fmt.Errorf("update: slot %s cannot be read to check it (%v); rolling back to it is refused", name, err)
	}
	defer r.Close()
	if found, err := delta.CheckSums(context.Background(), r); found && err != nil {
		return fmt.Errorf("update: slot %s is not the tree it was built as (%v); rolling back to it is refused", name, err)
	}
	return nil
}

// recoverWakeAside puts back wake files a daemon that was cut off left in memory (wakeaside_linux.go), once
// the sweep has removed what that update had built, and never while an install runs. It tries until they are
// back.
func recoverWakeAside() {
	w := TheWakeFiles
	if !wakeAsideBoard || w == nil {
		return
	}
	for {
		if installing.TryLock() {
			back := w.home()
			installing.Unlock()
			if back {
				return
			}
		}
		time.Sleep(wakeAgain)
	}
}

// sweepLockWait bounds how long the start-up sweep waits for the store lock.
var sweepLockWait = 2 * time.Second

// sweepHalfBuilt empties a slot a delta build was cut off in (a power cut, a crash): marked as being
// built, with no state file, neither booted nor active. Nothing boots it, but it holds room the store
// needs. Run in the background at the daemon's start, and only while no install holds the lock.
func sweepHalfBuilt() {
	if !deltaBoard || !slotSystem() || imageMode() { // an image store is reconciled, never swept
		return
	}
	if !installing.TryLock() {
		return
	}
	defer installing.Unlock()
	// The store belongs to whoever holds the gate or the lock; a sweep that cannot get both quickly
	// waits for the next start. Startup never blocks or fails on it.
	rel, err := lockStoreWait(sweepLockWait)
	if err != nil {
		slog.Info("update: start-up sweep skipped", "why", err)
		return
	}
	defer rel()
	ctx := context.Background()
	sp, ok := findSpare(ctx, storeRoot())
	if !ok {
		return
	}
	slotsDir := filepath.Join(sp.root, "slots")
	// What a build or a swap left beside the slot: never a name anything boots.
	for _, d := range []string{sp.dir + nextSuffix, sp.dir + oldSuffix} {
		if _, err := os.Lstat(d); err == nil {
			if err := removeOneFS(d); err != nil {
				slog.Warn("update: could not remove what a delta build left", "dir", d, "err", err)
				return
			}
			slog.Info("update: removed what a delta build left", "dir", d)
		}
	}
	marker := filepath.Join(slotsDir, sp.name+buildingSuffix)
	if absent(marker) {
		syncDir(slotsDir)
		return
	}
	// A marked slot with a state file kept the previous release (the build was beside it): only the mark
	// goes. One without is a tree the swap put in place before the switch, or an emptied slot.
	if sp.state == "none" && !sp.empty(ctx, "a delta build left half built") {
		return
	}
	os.Remove(marker)
	syncDir(slotsDir)
}
