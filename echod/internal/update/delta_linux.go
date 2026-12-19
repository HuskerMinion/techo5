//go:build linux

package update

import (
	"bufio"
	"bytes"
	"context"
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
	"syscall"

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

	// deltaPerFile is the room a file takes beyond its bytes: its inode and the last block, roughly.
	deltaPerFile = 4 << 10

	// buildingSuffix marks a slot a delta build has started in (slots/<x>.building), so a start of
	// the daemon after a power cut can tell a half-built slot from anything else without a state file.
	buildingSuffix = ".building"
)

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
func installDelta(ctx context.Context, m Manifest, key string, b Binary, progress func(float32), phase func(string)) (err error) {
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
	// The room is what is free now and what emptying the other slot frees (only what it does not share
	// with the running slot: dirSize).
	if free := freeAt(slotsDir); free >= 0 {
		if err := deltaRoom(free+sp.size, slotsDir, plan, spoolNeed(plan, inMemory)); err != nil {
			return roomHint(err)
		}
	}

	// The running slot is the one a rollback goes back to, and it is about to share files with the new
	// slot: its list of them is written first, and without it nothing is shared (the delta is not built).
	if err := keepRunningSums(run, booted, plan); err != nil {
		return err
	}

	// From here on the other slot is the build's: emptied (state file first), then marked as a build.
	if !sp.empty(ctx, "to build the update in it") {
		return fmt.Errorf("%w: the other slot could not be emptied", errNoDelta)
	}
	targetDir := sp.dir
	marker := filepath.Join(slotsDir, target+buildingSuffix)
	if err := os.WriteFile(marker, []byte(m.Version+"\n"), 0o644); err != nil {
		return fmt.Errorf("update: marking slot %s as being built: %w", target, err)
	}
	if err := os.Mkdir(targetDir, 0o755); err != nil {
		os.Remove(marker)
		return fmt.Errorf("update: making slot %s: %w", target, err)
	}
	syncDir(slotsDir)
	// handedOff is set once slotctl switch is asked: from then on the verified tree is slotctl's and the
	// state files are read back, never the tree emptied behind slotctl's back.
	handedOff := false
	defer func() {
		if err != nil && !handedOff {
			// Nothing of it is wanted: the tarball path, or the next try, starts from an empty slot.
			os.Remove(filepath.Join(slotsDir, target+".state"))
			if rerr := removeOneFS(targetDir); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
				slog.Warn("update: could not empty the slot the delta build left", "slot", target, "err", rerr)
			}
		}
		os.Remove(marker)
		syncDir(slotsDir)
	}()

	tgt, err := slots.OpenRoot(target)
	if err != nil {
		return err
	}
	defer tgt.Close()
	ratio := fsRatio(targetDir)
	bld := &delta.Builder{
		Index: x, Plan: plan, Target: tgt, Slots: slots, Run: run, RunName: booted, TargetName: target,
		InMemory: func(s delta.Step) bool { return inMemory[s.Offset] },
		// Before each fetched file: room for it on this filesystem's measure and for its spooled blob,
		// which stays beside it until it is written, with the margin left over.
		RoomFor: func(out, spool int64) error {
			free := freeAt(targetDir)
			if want := int64(float64(out)*ratio) + spool + slotMargin; free >= 0 && free < want {
				return fmt.Errorf("update: %d bytes free on the store, and the next file needs about %d: %w", free, want, syscall.ENOSPC)
			}
			return nil
		},
		RoomEvery: 1 << 20,
		// The build stops with the margin still free, checked every MiB written, so the unit's own state
		// never meets a full store while it runs.
		Room: func() error {
			if free := freeAt(targetDir); free >= 0 && free < slotMargin {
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
	if err := delta.WriteSums(tgt, delta.SumsOf(x)); err != nil {
		return fmt.Errorf("update: writing %s: %w", delta.SumsFile, err)
	}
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
	out, err := exec.Command(slotctl, "-s", root, "switch", target).CombinedOutput()
	if err != nil {
		return reconcileSwitch(root, booted, target, fmt.Errorf("slotctl switch %s: %w: %s", target, err, bytes.TrimSpace(out)))
	}
	// An earlier try of the tarball path may have left part of a download: no longer wanted.
	dropParts(filepath.Join(tarballDir(), "techo5-rootfs-*.part"), "")
	slog.Warn("update: rootfs built from the delta, ready to reboot into it", "version", m.Version, "slot", target,
		"fetched", plan.FetchBytes, "slotctl", string(out))
	return nil
}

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
	back, berr := exec.Command(slotctl, "-s", root, "switch", booted).CombinedOutput()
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

// deltaRoom checks free bytes (what the store will have once the other slot is emptied) can take what
// the build writes: the files, the largest blob spooled beside its file (spool, compressed, so counted
// whole), a little per file, and the margin. With room by the pessimistic rule every other install uses
// (need: a tenth more) it goes ahead; failing that, by what the bytes take on this filesystem (fsRatio),
// since running out of room in the spare slot is harmless and the builder checks the room as it writes.
func deltaRoom(free int64, path string, plan *delta.Plan, spool int64) error {
	files := int64(plan.Fetched + plan.Copied + plan.Linked)
	if free >= need(plan.WriteBytes)+spool+files*deltaPerFile {
		return nil
	}
	est := int64(float64(plan.WriteBytes)*fsRatio(path)) + spool + files*deltaPerFile + slotMargin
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

// sweepHalfBuilt empties a slot a delta build was cut off in (a power cut, a crash): marked as being
// built, with no state file, neither booted nor active. Nothing boots it, but it holds room the store
// needs. Run in the background at the daemon's start, and only while no install holds the lock.
func sweepHalfBuilt() {
	if !deltaBoard || !slotSystem() {
		return
	}
	if !installing.TryLock() {
		return
	}
	defer installing.Unlock()
	ctx := context.Background()
	sp, ok := findSpare(ctx, storeRoot())
	if !ok || sp.state != "none" {
		return
	}
	marker := filepath.Join(sp.root, "slots", sp.name+buildingSuffix)
	if absent(marker) {
		return
	}
	if sp.empty(ctx, "a delta build left half built") {
		os.Remove(marker)
		syncDir(filepath.Join(sp.root, "slots"))
	}
}
