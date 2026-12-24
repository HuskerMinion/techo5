package update

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// The Echo Dot 4th gen on TECHO5's 6.18 kernel keeps its two root filesystem slots as SquashFS images
// (slot a a file on userdata, slot b the system_b UBI volume) and the store marks that with the file
// slot-volumes-618. This file is the part of that update path that needs no device: the names, the
// reconciliation answer slotctl gives, and the checks on what a manifest and an image say.

const (
	// imageMarker is the store file that makes a store an image-mode one (INSTALLER-618 6.2).
	imageMarker = "slot-volumes-618"

	// rootfsKey618 is the key the 6.18 image is published under in a manifest's Rootfs. No 4.9 daemon asks
	// for it, so none can be offered an image it could not boot.
	rootfsKey618 = "arm64-brownie618"

	// imageRetryMargin is what stays free on userdata beyond slotMargin for one more try of a download.
	imageRetryMargin int64 = 4 << 20

	// imageMetaBytes is what the slot's .meta and the transaction records are budgeted at.
	imageMetaBytes int64 = 64 << 10

	// maxImageAttempts is how many fresh attempts a release gets per slot (INSTALLER-618 10.3, bounded retries).
	maxImageAttempts = 3
)

// slotMargin is what stays free on the partition after an install: the logs, the state and
// UBIFS's own bookkeeping.
var slotMargin int64 = 8 << 20

// ImagePhase is what the update card has to say about an image-mode store.
type ImagePhase string

const (
	// ImageIdle: nothing is pending; an update may start.
	ImageIdle ImagePhase = "idle"
	// ImageDownloadPending: a transaction was cut during the download; the next update request resumes it.
	ImageDownloadPending ImagePhase = "download-pending"
	// ImageChoice: row 4 of the pending-switch table. NOTHING is done automatically: the owner chooses
	// ImageResume (finish installing and restart) or ImageCancel.
	ImageChoice ImagePhase = "choice"
	// ImageArmed: the new slot is verified, on trial and active; a restart takes it.
	ImageArmed ImagePhase = "armed"
	// ImageBlocked: the store is in a state no row describes (row 13); updates refuse until it is looked at.
	ImageBlocked ImagePhase = "blocked"
	// ImageFrozen: the staged slot did not verify (row 12); it was set aside and the running slot is untouched.
	ImageFrozen ImagePhase = "frozen"
)

// ImageStatus is the image-mode store as echod found it at the last reconciliation.
type ImageStatus struct {
	// Mode is whether this is an image-mode store at all; every other field is zero when it is not.
	Mode bool
	// Row and Action are slotctl reconcile's answer ("4", "choice-resume-or-cancel").
	Row    string
	Action string
	Phase  ImagePhase
	// Slot is the slot the transaction is for ("" when there is none).
	Slot string
	// Message is the sentence for the update card.
	Message string
}

// ImageMode is whether this unit is a Dot 4 on 6.18 whose store holds image slots.
func ImageMode() bool { return imageMode() }

// Errors an update card shows as they are.
var (
	// ErrImageBusy is a UBI volume somebody else has open (a mounted ubiblock, another opener): nothing is
	// written to it, and the checkpoint is kept for a later try.
	ErrImageBusy = errors.New("update: the system_b volume is in use (EBUSY); nothing was written to it")
)

// parseReconcile reads the one line `slotctl reconcile` prints: "row <n> <action>", or on row 13
// "row 13 refuse".
func parseReconcile(out string) (row, action string, ok bool) {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	f := strings.Fields(lines[len(lines)-1])
	if len(f) != 3 || f[0] != "row" {
		return "", "", false
	}
	return f[1], f[2], true
}

// statusFor is the card's answer for a reconciliation result (INSTALLER-618 10.3a, the table's action column).
func statusFor(row, action string) ImageStatus {
	st := ImageStatus{Mode: true, Row: row, Action: action, Phase: ImageIdle}
	switch row {
	case "0", "3", "5", "5a", "6", "9", "11":
		// steady state, or a record slotctl retired or demoted itself: an update may start
	case "1":
		st.Phase = ImageDownloadPending
		st.Message = "An update was interrupted while downloading. Updating again carries on from where it stopped."
	case "2", "4":
		// Row 2 is continued by echod as far as the trial (slotctl trial-set); both end as the explicit choice.
		st.Phase = ImageChoice
		st.Message = "An update finished installing but was not switched to. Restart into it, or cancel it."
	case "7", "8":
		st.Phase = ImageArmed
		st.Message = "The update finished installing. Restart to use it."
	case "10":
		// the trial is running; the commit moves it to good
	case "12":
		st.Phase = ImageFrozen
		st.Message = "An update did not verify and was set aside; the running system is unchanged. Updating again starts over."
	default:
		st.Phase = ImageBlocked
		st.Message = "The system slots are in a state echod does not recognize; no update is offered until they are looked at."
	}
	return st
}

// squashMagic is the SquashFS superblock magic ("hsqs") and squashBytesUsed the offset of its bytes_used
// field (fs/squashfs/squashfs_fs.h).
const (
	squashMagic     = 0x73717368
	squashBytesUsed = 40
	squashSuperSize = 96
)

// checkSquashSuper checks the first bytes of an image: a SquashFS superblock whose bytes_used is not
// beyond image_size. Nothing past bytes_used is ever read (fs/squashfs/super.c:258-260), so a slot's stale
// tail LEBs are harmless only while that holds (INSTALLER-618 10.3 step 3, U18).
func checkSquashSuper(head []byte, imageSize int64) error {
	if len(head) < squashSuperSize {
		return fmt.Errorf("update: the image starts with %d bytes, too short for a SquashFS superblock", len(head))
	}
	if binary.LittleEndian.Uint32(head) != squashMagic {
		return errors.New("update: the image is not a SquashFS image (bad magic)")
	}
	if used := binary.LittleEndian.Uint64(head[squashBytesUsed:]); used == 0 || used > uint64(imageSize) {
		return fmt.Errorf("update: the image says it uses %d bytes but is offered as %d", used, imageSize)
	}
	return nil
}

// parseABI reads the kernel ABI as /run/techo5/kernel-abi (and /etc/t5-kernel-abi) write it: "T5_KERNEL_ABI=n"
// or a bare "n".
func parseABI(raw string) (int, error) {
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "T5_KERNEL_ABI=")
		if n, err := strconv.Atoi(line); err == nil && n >= 0 {
			return n, nil
		}
	}
	return 0, errors.New("update: the running kernel's ABI is not readable")
}

// lebsFor is how many LEBs of lebSize an image of size bytes takes.
func lebsFor(size int64, lebSize int) int {
	return int((size + int64(lebSize) - 1) / int64(lebSize))
}

// errSpaceUnread refuses an update when the free space cannot be read: room is not known to be missing.
var errSpaceUnread = errors.New("update: the free space on userdata cannot be read, so no update is started")

// admitA is INSTALLER-618 12.4 for target a (a file on userdata): free is df Available (negative: unreadable,
// which refuses), have the bytes of this image already on disk as a part file (they count as used in df, so
// a resume budgets only what is left, never the whole image again).
func admitA(free, size, have int64) error {
	if free < 0 {
		return errSpaceUnread
	}
	if have > size {
		have = 0
	}
	need := size - have + imageMetaBytes + slotMargin + imageRetryMargin
	if free < need {
		what := "the image"
		if have > 0 {
			what = "the rest of the image"
		}
		return fmt.Errorf("update: %d bytes free on userdata, %d needed for %s, the slot record and a margin of %d (%d short); "+
			"the part already downloaded is kept for a later try", free, need, what, slotMargin+imageRetryMargin, need-free)
	}
	return nil
}

// admitB is 12.4 for target b (the system_b volume): the image rounded up to LEBs must fit the volume, and
// userdata needs room for b.progress, the state and the commit.
func admitB(free, size int64, lebSize, lebCount int) error {
	if lebSize <= 0 || lebCount <= 0 {
		return errors.New("update: the size of the system_b volume cannot be read, so no update is started")
	}
	if n := lebsFor(size, lebSize); n > lebCount {
		return fmt.Errorf("update: the image takes %d LEBs of %d bytes and the system_b volume has %d", n, lebSize, lebCount)
	}
	if free < 0 {
		return errSpaceUnread
	}
	if free < imageMetaBytes+slotMargin {
		return fmt.Errorf("update: %d bytes free on userdata; the update's records need %d", free, imageMetaBytes+slotMargin)
	}
	return nil
}

// admitABI is the ABI rule: the image's minimum is at most the running kernel's.
func admitABI(min, running int) error {
	if min > running {
		return fmt.Errorf("update: this release needs kernel ABI %d and this unit runs %d; it needs a kernel update first", min, running)
	}
	return nil
}

// unwrittenError is a failure before any image byte was received (an HTTP refusal before the first byte): it
// spends no attempt, since no image was written. A checkpoint that cannot be written is NOT one: it comes after
// a LEB was written, and counting it is what stops an unwritable b.progress from rewriting that LEB forever.
type unwrittenError struct{ error }

func (e unwrittenError) Unwrap() error { return e.error }

// badImage is an image whose bytes arrived but are not a usable one (not SquashFS, bytes_used past image_size).
type badImage struct{ error }

func (e badImage) Unwrap() error { return e.error }
