package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// 6.18 image-slot updates on the Echo Dot 4th gen (INSTALLER-618 section 10, 11, 12.4). The store holds
// slot-volumes-618, both slots are SquashFS images, and slotctl (image mode) owns every durable record of the
// update transaction. echod's part: take the shared lock, admit the update, move the image bytes, and call
// slotctl for each step in the order of 10.3. It never writes a state file, `active` or `tries` itself.

var (
	// abiFile is the running kernel's ABI, copied there by the ramdisk before switch_root.
	abiFile = "/run/techo5/kernel-abi"

	// imageBoard is whether this build is the Echo Dot 4th gen on its 64-bit 6.18 kernel (a stand-in in tests).
	imageBoard = func() bool { return archSuffix == "-brownie" && strings.HasPrefix(arch, "arm64") }

	// imageReboot restarts the device (a stand-in in tests).
	imageReboot = rebootIntoSlot

	// updateStartedThisBoot is set once this process has begun an update: a row 2 found after that is the
	// owner's own update cut by a failure, so it is continued; after a reboot it is a choice (10.3a row 2).
	updateStartedThisBoot bool

	statusMu    sync.Mutex
	imageStatus ImageStatus
)

// imageMode is whether this unit is a Dot 4 on 6.18 whose store holds image slots. It is the one question
// that sends an update down this path instead of slotctl install; on every other board and store it is false.
// Amazon's 4.9 kernel is never image mode: a unit on its way back to 4.9 boots it with the marker still there.
func imageMode() bool {
	if !imageBoard() || !slotSystem() || kernel49() {
		return false
	}
	_, err := os.Stat(filepath.Join(storeRoot(), imageMarker))
	return err == nil
}

// kernel49 is whether the running kernel is Amazon's 4.9 (slotctl's mode618 asks the same).
func kernel49() bool { return strings.HasPrefix(runningKernel(), "4.") }

// CurrentImageStatus is what the last reconciliation found, for the update card.
func CurrentImageStatus() ImageStatus {
	statusMu.Lock()
	defer statusMu.Unlock()
	return imageStatus
}

func setImageStatus(s ImageStatus) {
	statusMu.Lock()
	imageStatus = s
	statusMu.Unlock()
}

// lockImageStore takes $S/.update.lock (INSTALLER-618 5.1). The returned file stays open for as long as the lock is
// held and is handed to slotctl as descriptor 3 (T5_LOCK_FD), so the children inherit the open file
// description. A lock that cannot be had in lockWait fails closed.
func lockImageStore() (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(storeRoot(), ".update.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("update: opening the update lock: %w", err)
	}
	deadline := time.Now().Add(lockWait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return f, nil
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, errors.New("update: another writer holds the update lock; try again in a moment")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func unlockImageStore(f *os.File) {
	if f != nil {
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}
}

// slotctlRun runs one slotctl command against this store with the lock handed down. The output is the
// command's, trimmed; a refusal's message is in it, and is what the card shows.
func slotctlRun(ctx context.Context, lock *os.File, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, slotctl, append([]string{"-s", storeRoot()}, args...)...)
	if lock != nil {
		cmd.ExtraFiles = []*os.File{lock}
		cmd.Env = append(os.Environ(), "T5_LOCK_FD=3")
	}
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// slotctlStep runs a command that must succeed.
func slotctlStep(ctx context.Context, lock *os.File, args ...string) (string, error) {
	out, err := slotctlRun(ctx, lock, args...)
	if err != nil {
		return out, fmt.Errorf("update: slotctl %s: %w: %s", args[0], err, out)
	}
	return out, nil
}

func slotPath(parts ...string) string {
	return filepath.Join(append([]string{storeRoot()}, parts...)...)
}

func present(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// slotStateOf is the state word of slots/<name>.state, "none" when there is no file.
func slotStateOf(name string) string {
	b, err := os.ReadFile(slotPath("slots", name+".state"))
	if err != nil {
		return "none"
	}
	if w := stateWord(string(b)); w != "" {
		return w
	}
	return "none"
}

func activeSlot() string {
	b, err := os.ReadFile(slotPath("active"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// txnField is a key of update-618/txn ("" when there is no transaction).
func txnField(key string) string {
	b, err := os.ReadFile(slotPath("update-618", "txn"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok && k == key {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// legacyTreeA is whether slot a is still the 4.9 rootfs tree: a directory slots/a, or a good or trial state with
// neither an image nor a .meta. It is what the first 6.18 update replaces (INSTALLER-618 10.7).
func legacyTreeA() bool {
	if present(slotPath("slots", "a.img")) || present(slotPath("slots", "a.meta")) {
		return false
	}
	if st, err := os.Stat(slotPath("slots", "a")); err == nil && st.IsDir() {
		return true
	}
	switch s := slotStateOf("a"); {
	case s == "good", strings.HasPrefix(s, "trial"):
		return true
	}
	return false
}

// kernelABI is the running kernel's ABI number.
func kernelABI() (int, error) {
	b, err := os.ReadFile(abiFile)
	if err != nil {
		return 0, fmt.Errorf("update: the running kernel's ABI is not readable (%w)", err)
	}
	return parseABI(string(b))
}

// ReconcileImage is the start-of-echod step (INSTALLER-618 10.3a): under the lock, slotctl reconcile classifies
// the store against the pending-switch table and makes the repairs that are safe. The rest is the card's:
// a verified, trial-set new slot that was never switched to (row 4) is NOT resumed or cancelled here. A store
// that is not an image-mode one gets the zero status and nothing is run.
func ReconcileImage(ctx context.Context) ImageStatus {
	if !imageMode() {
		return ImageStatus{}
	}
	if !installing.TryLock() {
		return CurrentImageStatus()
	}
	defer installing.Unlock()
	lock, err := lockImageStore()
	if err != nil {
		st := ImageStatus{Mode: true, Phase: ImageBlocked, Message: err.Error()}
		setImageStatus(st)
		return st
	}
	defer unlockImageStore(lock)
	st := reconcileLocked(ctx, lock)
	setImageStatus(st)
	slog.Info("update: image-slot store reconciled", "row", st.Row, "action", st.Action, "phase", st.Phase, "slot", st.Slot)
	return st
}

// reconcileLocked is reconcile with the lock held.
func reconcileLocked(ctx context.Context, lock *os.File) ImageStatus {
	out, err := slotctlRun(ctx, lock, "reconcile")
	row, action, ok := parseReconcile(out)
	if !ok {
		return ImageStatus{Mode: true, Phase: ImageBlocked, Message: fmt.Sprintf("slotctl reconcile gave no answer (%v): %s", err, out)}
	}
	st := statusFor(row, action)
	if err != nil && row != "13" {
		st.Phase, st.Message = ImageBlocked, fmt.Sprintf("slotctl reconcile failed (%v): %s", err, out)
	}
	st.Slot = txnField("slot")
	if row == "2" && st.Phase == ImageChoice {
		// A verified image whose transaction stopped at staged or trial-set: the idempotent steps (w6, w7) are
		// finished, which only puts the slot on trial. The switch itself is still the owner's choice.
		if tout, err := slotctlRun(ctx, lock, "trial-set", st.Slot); err != nil {
			st.Phase, st.Message = ImageBlocked, "The staged update could not be put on trial: "+tout
		}
	}
	return st
}

// ImageResume finishes a pending switch the owner chose to finish (row 4, or an armed row 7): slotctl resume
// writes the transaction stage and `active`, and the device restarts into the new slot. rolled, when not nil,
// is called before the restart.
func ImageResume(ctx context.Context, rolled func()) error {
	return imageChoice(ctx, "resume", rolled)
}

// ImageCancel cancels a pending switch (rows 1, 4, 7 and 8). It reports the cancel only after slotctl has
// committed it; a failure before that says it is "not cancelled yet".
func ImageCancel(ctx context.Context) error {
	return imageChoice(ctx, "cancel", nil)
}

func imageChoice(ctx context.Context, verb string, rolled func()) error {
	if !imageMode() {
		return errors.New("update: this device has no image-slot update to " + verb)
	}
	if !installing.TryLock() {
		return ErrInstalling
	}
	defer installing.Unlock()
	lock, err := lockImageStore()
	if err != nil {
		return err
	}
	defer unlockImageStore(lock)
	_, serr := slotctlStep(ctx, lock, verb)
	setImageStatus(reconcileLocked(ctx, lock))
	if serr != nil {
		return serr
	}
	if verb == "resume" {
		if rolled != nil {
			rolled()
		}
		if err := imageReboot(); err != nil {
			return fmt.Errorf("%w (%v)", ErrRebootAfterRollback, err)
		}
	}
	return nil
}

// installImage is INSTALLER-618 10.3 for an image-mode store: admission, then the transaction, the image bytes,
// the .meta, and the trial, each through slotctl in the order of the design. It does not reboot; Install runs
// the countdown and asks for it, with the install lock held.
func installImage(ctx context.Context, m Manifest, progress func(float32), phase func(string)) error {
	b, ok := m.Rootfs[rootfsKey618]
	if !ok {
		return fmt.Errorf("update: %s carries no %s image; this unit updates by image", m.Version, rootfsKey618)
	}
	if err := b.valid(m.Version, rootfsKey618); err != nil {
		return err
	}
	lock, err := lockImageStore()
	if err != nil {
		return err
	}
	defer unlockImageStore(lock)

	// 10.3 preconditions, all under the lock and before anything changes.
	booted := bootedSlot()
	if booted != "a" && booted != "b" {
		return fmt.Errorf("update: this system runs from slot %q, not a or b; %s is not installed over it", booted, m.Version)
	}
	for _, f := range []string{"migrating-618", "chose-4.9", filepath.Join("return-49", "phase")} {
		if present(slotPath(f)) {
			return fmt.Errorf("update: %s exists (a move or a return to 4.9 is in progress or was chosen); no update is installed", f)
		}
	}
	if slotStateOf(booted) != "good" || activeSlot() != booted {
		return fmt.Errorf("update: the running slot %s must be good and the active one before an update (it is %s, active %q)",
			booted, slotStateOf(booted), activeSlot())
	}
	st := reconcileLocked(ctx, lock)
	setImageStatus(st)
	if st.Row == "2" && st.Phase == ImageChoice && updateStartedThisBoot && txnMatches(b) {
		// 10.3a row 2, "resume, continue at w6": reconcile put the slot on trial (w6, w7); the owner started
		// this update in this boot, so the switch (w8, w9) goes on too.
		if _, err := slotctlStep(ctx, lock, "resume"); err != nil {
			return err
		}
		setImageStatus(ImageStatus{Mode: true, Phase: ImageArmed, Slot: st.Slot, Message: "The update finished installing. Restart to use it."})
		return nil
	}
	switch st.Phase {
	case ImageChoice, ImageArmed, ImageBlocked:
		return fmt.Errorf("update: %s", st.Message)
	}
	target := "a"
	if booted == "a" {
		target = "b"
	}
	abi, err := kernelABI()
	if err != nil {
		return err
	}
	if err := admitABI(b.MinKernelABI, abi); err != nil {
		return err
	}
	switch s := slotStateOf(target); {
	case s == "good", s == "bad", s == "none", s == "installing", strings.HasPrefix(s, "trial"):
	default:
		return fmt.Errorf("update: slot %s is %q and cannot be overwritten", target, s)
	}

	// The first 6.18 update on a unit whose slot a is the 4.9 tree (10.7): measured, consented and recorded
	// here, before anything is removed; the removal itself follows the durable `installing` below.
	// An attempt that was only cut in its download goes on (row 1): it was counted when it began, and begin below
	// refuses it if it would have to start over with none left.
	if !(st.Row == "1" && txnMatches(b)) {
		if err := checkAttempts(target, b); err != nil { // before any consent is recorded
			return err
		}
	}
	var mig *migrationPlan
	if target == "a" && legacyTreeA() {
		if mig, err = planMigration618(m, b); err != nil {
			return err
		}
	}

	// A transaction cut in its download for another image is cancelled first (10.3a row 1: resume or cancel;
	// slotctl cancel from row 1 retires the transaction and leaves row 5a, an overwrite target).
	if st.Row == "1" && !txnMatches(b) {
		if _, err := slotctlStep(ctx, lock, "cancel"); err != nil {
			return err
		}
		removeImageLeftovers(target)
	}

	// Admission (12.4): measured, and a reading that cannot be had refuses.
	dir := slotPath("slots")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	to := slotPath("slots", "a.img")
	var vol ubiVolume
	if target == "a" {
		dropParts(to+".*.part", partPath(to, b))
		have := partial(to, b)
		if fi, err := os.Stat(to); err == nil && fi.Size() == b.Size {
			have = b.Size // a whole image from a cut after the rename: checked again below
		}
		free := freeAt(dir)
		if mig != nil && free >= 0 {
			free += mig.credit // the removal below frees this; proven in planMigration618 before it is recorded
		}
		if err := admitA(free, b.Size, have); err != nil {
			return roomHint(err)
		}
	} else {
		if vol, err = ubiOpen(); err != nil {
			return err
		}
		lebSize, lebCount, err := vol.Geometry()
		if err != nil {
			return err
		}
		if err := admitB(freeAt(dir), b.Size, lebSize, lebCount); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(slotPath("update-618"), 0o755); err != nil {
		return err
	}
	// w1 and w2: the transaction, then the slot's installing state, both by slotctl.
	id := fmt.Sprintf("%d-%d", time.Now().Unix(), os.Getpid())
	if mig != nil {
		id = mig.txn // the consent record names this transaction
	}
	counted := false // at most one attempt is spent per call, whichever way it is first spent
	out, err := slotctlStep(ctx, lock, "txn-begin", target, b.SHA256, strconv.FormatInt(b.Size, 10), id)
	if err != nil {
		return err
	}
	updateStartedThisBoot = true
	if mig != nil {
		// Slot a is `installing` and the mode (if any) is on flash: now the way-back set and the 4.9 tree go.
		if err := removeLegacy(mig); err != nil {
			return err
		}
		// The credit was an estimate: with the tree and W really gone, the space is measured again and the
		// image must fit with no credit, before any image byte is written (a read-only refusal; a retry reaches
		// the same state).
		if err := admitA(freeAt(slotPath("slots")), b.Size, partial(to, b)); err != nil {
			return roomHint(err)
		}
	}
	fresh := !strings.Contains(out, "resuming")
	if fresh {
		// A new transaction: the old image of this slot goes now, never before w2 (10.3 step 1).
		removeImageLeftovers(target)
	}

	// An attempt is spent by the first image byte of a new transaction, by every hard verification failure and
	// by every restart from byte or LEB 0 of a resumed one: a bad image is never rewritten without end (10.3),
	// and a refusal before any byte (a 404) spends nothing. A counter that cannot be saved stops the attempt.
	dctx, stop := context.WithCancel(ctx)
	defer stop()
	var spendErr error
	spend := func() {
		if counted {
			return
		}
		counted = true
		if err := checkAttempts(target, b); err != nil { // a resumed last attempt: nothing is left to spend
			spendErr = err
			stop()
			return
		}
		if err := bumpAttempts(target, b); err != nil {
			spendErr = fmt.Errorf("update: the attempt could not be counted, so nothing more is written: %w", err)
			stop()
		}
	}
	var derr error
	wrote := false // bytes of the image were received
	onProgress := func(f float32) {
		wrote = wrote || f > 0
		if progress != nil {
			progress(f)
		}
	}
	// begin is the gate before the first write of any start from byte 0 (fresh, resumed with no usable
	// checkpoint, or restarted): the attempt is counted and saved, or nothing is written.
	begin := func() error {
		spend()
		return spendErr
	}
	if target == "a" {
		derr = fetchImageA(dctx, b, to, onProgress, spend, begin)
	} else {
		derr = writeImageB(dctx, vol, b, slotPath("update-618", "b.progress"), onProgress, spend, begin)
	}
	if spendErr != nil {
		return spendErr
	}
	if derr != nil {
		var f finalError
		var nw unwrittenError
		var bad badImage
		if errors.As(derr, &f) && !errors.Is(derr, ErrImageBusy) && !errors.As(derr, &nw) && (target == "b" || wrote || errors.As(derr, &bad)) &&
			checkAttempts(target, b) == nil {
			spend()
			if spendErr != nil {
				return spendErr
			}
		}
		return derr
	}

	// What follows must not be cut half way by a canceled request: each step is slotctl's durable write.
	ctx = context.WithoutCancel(ctx)

	report(phase, installStep)
	// w4 (the .meta, which slotctl writes only after hashing the image to the transaction's digest), w5 staged,
	// w6 and w7 the trial, then w8 and w9 `active`. Each one is slotctl's.
	for _, step := range [][]string{
		{"meta-write", target, m.Version, strconv.Itoa(b.MinKernelABI)},
		{"txn-stage", "staged"},
		{"trial-set", target},
		{"resume"},
	} {
		if _, err := slotctlStep(ctx, lock, step...); err != nil {
			return err
		}
	}
	os.Remove(slotPath("update-618", "b.progress"))
	setImageStatus(ImageStatus{Mode: true, Phase: ImageArmed, Slot: target, Message: "The update finished installing. Restart to use it."})
	slog.Warn("update: image installed, ready to reboot into it", "version", m.Version, "slot", target)
	return nil
}

// txnMatches is whether the transaction on disk is for this release's image.
func txnMatches(b Binary) bool {
	return txnField("digest") == b.SHA256 && txnField("size") == strconv.FormatInt(b.Size, 10)
}

// removeImageLeftovers drops what an earlier image of slot t left: the file or checkpoint and the .meta.
func removeImageLeftovers(t string) {
	if t == "a" {
		os.Remove(slotPath("slots", "a.img"))
		old, _ := filepath.Glob(slotPath("slots", "a.img.*.part"))
		for _, p := range old {
			os.Remove(p)
		}
	} else {
		os.Remove(slotPath("update-618", "b.progress"))
	}
	os.Remove(slotPath("slots", t+".meta"))
}

// fetchImageA streams the image into slots/a.img: a part file (download's hash-named a.img.<hash16>.part, the
// design's slots/a.img.part) that carries on across cuts, the whole image
// hashed against the signed manifest, then the rename and a sync of the directory. An image already there
// from a cut after the rename is kept only if it hashes right.
func fetchImageA(ctx context.Context, b Binary, to string, progress func(float32), restarted func(), begin func() error) error {
	if fi, err := os.Stat(to); err == nil {
		if fi.Size() == b.Size && hashFile(to) == b.SHA256 {
			return checkImageHead(to, b)
		}
		os.Remove(to)
	}
	if err := downloadWith(ctx, b, to, progress, restarted, begin); err != nil {
		return err
	}
	if err := syncDirErr(filepath.Dir(to)); err != nil {
		return err
	}
	return checkImageHead(to, b)
}

func checkImageHead(path string, b Binary) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	head := make([]byte, squashSuperSize)
	if _, err := io.ReadFull(f, head); err != nil {
		return fmt.Errorf("update: reading %s: %w", path, err)
	}
	if err := checkSquashSuper(head, b.Size); err != nil {
		os.Remove(path)
		return final(badImage{err})
	}
	return nil
}

func hashFile(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// checkAttempts refuses a release and slot that have used up their fresh attempts (3), counted durably so a
// cut and a restart do not reset it. A resume of the same transaction does not count.
func checkAttempts(slot string, b Binary) error {
	d, n := readAttempts(slot)
	if d == b.SHA256 && n >= maxImageAttempts {
		return fmt.Errorf("update: %d attempts to write this release to slot %s have failed; it is not tried again until a newer release", n, slot)
	}
	return nil
}

func readAttempts(slot string) (string, int) {
	raw, err := os.ReadFile(slotPath("update-618", "attempts-"+slot))
	if err != nil {
		return "", 0
	}
	f := strings.Fields(string(raw))
	if len(f) != 2 {
		return "", 0
	}
	n, _ := strconv.Atoi(f[1])
	return f[0], n
}

func bumpAttempts(slot string, b Binary) error {
	d, n := readAttempts(slot)
	if d != b.SHA256 {
		n = 0
	}
	return writeDurable(slotPath("update-618", "attempts-"+slot), []byte(fmt.Sprintf("%s %d\n", b.SHA256, n+1)))
}

// rollBackImage is the rollback of an image-mode store (INSTALLER-618 10.5): slotctl rollback checks the
// target's identity and state and any pending update BEFORE it marks the running slot bad, and writes nothing
// when it refuses; echod only passes its message on. A slot a that is still the 4.9 tree is not a rollback
// target at all.
func rollBackImage(ctx context.Context, rolled func()) error {
	booted := bootedSlot()
	other := otherSlotIn(storeRoot(), booted)
	if other.Name == "a" && legacyTreeA() {
		return errors.New("update: slot a still holds the 4.9 system, so there is no 6.18 release to roll back to before the first update")
	}
	if err := canRollBack(booted, other); err != nil {
		return err
	}
	lock, err := lockImageStore()
	if err != nil {
		return err
	}
	defer unlockImageStore(lock)
	out, err := slotctlRun(ctx, lock, "rollback")
	if err != nil {
		return fmt.Errorf("update: slotctl rollback: %w: %s", err, out)
	}
	slog.Warn("update: rolled back, rebooting", "slotctl", out)
	if rolled != nil {
		rolled()
	}
	if err := rollbackReboot(); err != nil {
		return fmt.Errorf("%w (%v)", ErrRebootAfterRollback, err)
	}
	return nil
}

// SwitchSlot boots the named slot next and restarts into it (INSTALLER-618 10.5): only a good or trial slot,
// never an installing or bad one, never while an update is pending. slotctl switch decides; a refusal changes
// no record and is returned as slotctl said it.
func SwitchSlot(ctx context.Context, slot string, rolled func()) error {
	if !installing.TryLock() {
		return ErrInstalling
	}
	defer installing.Unlock()
	if !imageMode() {
		return errors.New("update: this device has no image slots to switch between")
	}
	if slot != "a" && slot != "b" {
		return fmt.Errorf("update: %q is not a slot", slot)
	}
	if slot == "a" && legacyTreeA() {
		return errors.New("update: slot a still holds the 4.9 system and is not switched to")
	}
	lock, err := lockImageStore()
	if err != nil {
		return err
	}
	defer unlockImageStore(lock)
	out, err := slotctlRun(ctx, lock, "switch", slot)
	if err != nil {
		return fmt.Errorf("update: slotctl switch: %w: %s", err, out)
	}
	slog.Warn("update: switching slot", "slot", slot, "slotctl", out)
	if rolled != nil {
		rolled()
	}
	if err := imageReboot(); err != nil {
		return fmt.Errorf("%w (%v)", ErrRebootAfterRollback, err)
	}
	return nil
}
