package update

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// The first 6.18 update on a unit whose slot a still holds the 4.9 tree (INSTALLER-618 10.7, 12.3, 18). This
// file is the part that needs no device: the space formulas, the four branches, the card texts, the consent
// record the ramdisk's return mode reads, and the state the update card shows. The part that touches the
// store is migrate618_linux.go.

const (
	// mbyte is the megabyte the design's figures are in.
	mbyte int64 = 1_000_000

	// growthReserve is G of 12.3: a guess until U8 and U41 measure real units.
	growthReserve int64 = 10 * mbyte

	// returnRetryMargin is the "retry" of M in 12.3.
	returnRetryMargin int64 = 1 * mbyte

	// stagedFITMax is F, the staged FIT of the installer-only return (the boot_b cap, 12.1).
	stagedFITMax int64 = 12_697_600

	// migrationCardVersion is the version of the consent cards below; the consent is bound to it.
	migrationCardVersion = 1

	// rootfsKey49 is the key the 4.9 release is published under in a manifest's Rootfs.
	rootfsKey49 = "arm-brownie"
)

// The two modes of $S/return-49-mode (10.7), as the ramdisk's parser knows them.
const (
	ModeInstallerOnly = "installer-only"
	ModeUSBOnly       = "usb-only"
)

// u31Passed is whether the installer-only return has been shown to work on a unit (U31). While it is open,
// branch 2 is never taken: every measured shortfall gets the usb-only card, which promises no installer
// (10.7, 9.1b). A variable so a test can stand where U31 has passed; nothing in the daemon sets it.
var u31Passed = false

// MigrationBranch is the one of four mutually exclusive outcomes of the space rule (10.7).
type MigrationBranch int

const (
	// BranchUnmeasurable (0): refuse, nothing written.
	BranchUnmeasurable MigrationBranch = iota
	// BranchWireless (1): the wireless check passes; D1, no mode file.
	BranchWireless
	// BranchInstallerOnly (2): measured shortfall, installer-only return provable.
	BranchInstallerOnly
	// BranchUSBOnly (3): measured shortfall, not provable.
	BranchUSBOnly
)

// SpaceFigures are the measurements of one request, in bytes.
type SpaceFigures struct {
	Userdata    int64 // userdata size
	Used        int64 // userdata used
	Avail       int64 // A: df Available now
	S49Old      int64 // what removing the 4.9 tree in slot a is counted to free (treeCredit), not its measured flash use
	WayBack     int64 // W: the on-unit way-back set
	T49         int64 // the signed 4.9 tarball
	S49NewBound int64 // tree_flash_bytes of the signed 4.9 release
	Image       int64 // I: the new image
}

// margin is M of 12.3: 8 MiB, the retry margin and G.
func (f SpaceFigures) margin() int64 { return 8<<20 + returnRetryMargin + growthReserve }

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// wirelessNeed is what A must reach for the wireless return to stay (12.3):
// T49 + max(I, s49_new_bound) - s49_old + M.
func (f SpaceFigures) wirelessNeed() int64 {
	return f.T49 + max64(f.Image, f.S49NewBound) - f.S49Old + f.margin()
}

// WirelessOK is the wireless check of 12.3.
func (f SpaceFigures) WirelessOK() bool { return f.Avail >= f.wirelessNeed() }

// installerHave and installerNeed are the two sides of the single projected requirement of 10.7:
// A + s49_old + W >= F + max(I, s49_new_bound) + M.
func (f SpaceFigures) installerHave() int64 { return f.Avail + f.S49Old + f.WayBack }
func (f SpaceFigures) installerNeed() int64 {
	return stagedFITMax + max64(f.Image, f.S49NewBound) + f.margin()
}

// InstallerOnlyProvable is the projected requirement AND U31 having passed.
func (f SpaceFigures) InstallerOnlyProvable(u31 bool) bool {
	return u31 && f.installerHave() >= f.installerNeed()
}

// valid is whether every figure that must be known is.
func (f SpaceFigures) valid() bool {
	return f.Avail >= 0 && f.S49Old >= 0 && f.WayBack >= 0 && f.Userdata >= 0 && f.Used >= 0 &&
		f.T49 > 0 && f.S49NewBound > 0 && f.Image > 0
}

// ClassifyMigration takes exactly one of the four branches (10.7).
func ClassifyMigration(f SpaceFigures, u31 bool) MigrationBranch {
	switch {
	case !f.valid():
		return BranchUnmeasurable
	case f.WirelessOK():
		return BranchWireless
	case f.InstallerOnlyProvable(u31):
		return BranchInstallerOnly
	}
	return BranchUSBOnly
}

// The texts, exactly as 10.7 gives them.
const (
	// TextD1 is the update-card text of branch 1.
	TextD1 = "This update removes the 4.9 system from this unit. To go back to 4.9 later, the 4.9 files are downloaded again."

	textCard1 = "There is not enough free space on this unit to keep the way back to 4.9 over the air next to two copies of the new " +
		"system. You can still update. If you do, going back to 4.9 will only be possible with the TECHO5 installer on your computer, using USB. " +
		"Keep your installer backup folder; you will need it. Update anyway? Cancel keeps everything as it is."

	textCard2 = "There is not enough free space on this unit to keep any way back to 4.9 next to two copies of the new system. " +
		"This Dot 4 does not have room for any way back to 4.9 after this update. " +
		"Going back would need a full reinstall over USB from a computer. You can still update. Keep your installer backup folder; " +
		"you will need it. A full USB reinstall on a nearly full unit has not been shown to work yet. " +
		"Update anyway? Cancel keeps everything as it is."

	// ButtonInstallerOnly and ButtonUSBOnly are the labels of the two consent actions.
	ButtonInstallerOnly = "Update and use the installer to go back"
	ButtonUSBOnly       = "Update; going back needs a USB reinstall"

	// RefuseInstallerOnly and RefuseUSBOnly are what the return entries say from then on (10.7).
	RefuseInstallerOnly = "This unit does not have room for the wireless way back. Use the TECHO5 installer on your computer to go back to 4.9."
	RefuseUSBOnly       = "This Dot 4 does not have room for any way back to 4.9 after this update. Going back would need a full reinstall over USB from a computer."
)

// ReturnModeMessage is the sentence that goes with a recorded mode ("" for none).
func ReturnModeMessage(mode string) string {
	switch mode {
	case ModeInstallerOnly:
		return RefuseInstallerOnly
	case ModeUSBOnly:
		return RefuseUSBOnly
	}
	return ""
}

// MigrationOffer is the consent card of branch 2 or 3, as the update card shows it.
type MigrationOffer struct {
	Mode   string
	ID     string // binds a consent to this mode, card version and measurement
	Card   int
	Text   string
	Button string
	// Report is the opt-in space report of U41 (userdata size, free space, used, the 4.9 system's size).
	Report string
}

// SpaceReport is the U41 text: no serial, address or name, only sizes.
func (f SpaceFigures) SpaceReport() string {
	return fmt.Sprintf("Space report: userdata %.1f MB, free %.1f MB, used %.1f MB, of which the 4.9 system is counted at about %.1f MB (an estimate, kept low for safety).",
		float64(f.Userdata)/float64(mbyte), float64(f.Avail)/float64(mbyte), float64(f.Used)/float64(mbyte), float64(f.S49Old)/float64(mbyte))
}

// offerFor builds the card for branch 2 or 3. The id covers the mode, the card version and the wireless
// shortfall rounded up to whole megabytes (the number the card was shown), so a consent never covers another
// mode, another card or a materially different measurement.
func offerFor(b MigrationBranch, f SpaceFigures) MigrationOffer {
	o := MigrationOffer{Card: migrationCardVersion, Report: f.SpaceReport()}
	switch b {
	case BranchInstallerOnly:
		o.Mode, o.Text, o.Button = ModeInstallerOnly, textCard1, ButtonInstallerOnly
	default:
		o.Mode, o.Text, o.Button = ModeUSBOnly, textCard2, ButtonUSBOnly
	}
	short := f.wirelessNeed() - f.Avail
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%d", o.Mode, o.Card, (short+mbyte-1)/mbyte)))
	o.ID = hex.EncodeToString(sum[:8])
	return o
}

// ConsentNeededError is the refusal of an update that needs the owner's consent first: the card is the offer.
type ConsentNeededError struct {
	Offer MigrationOffer
	// Changed is true when a consent was given but the measurement under the lock gave another card.
	Changed bool
}

func (e *ConsentNeededError) Error() string {
	if e.Changed {
		return "update: the space on this unit changed since the card was shown; nothing was changed. " + e.Offer.Text
	}
	return "update: " + e.Offer.Text
}

// ErrNoOffer is a consent for an offer that is not on the card.
var ErrNoOffer = errors.New("update: there is nothing to consent to; the update card shows what is needed")

var (
	migMu     sync.Mutex
	migOffer  *MigrationOffer
	migGrant  *[2]string // mode, id
	migNotice string     // the text of the migration in progress (D1) or ""
	migReport string
)

// CurrentMigrationOffer is the consent card now shown, if any.
func CurrentMigrationOffer() (MigrationOffer, bool) {
	migMu.Lock()
	defer migMu.Unlock()
	if migOffer == nil {
		return MigrationOffer{}, false
	}
	return *migOffer, true
}

// MigrationNotice is the text the update card carries for the migration (D1, or the last refusal) and the
// space report of its last measurement.
func MigrationNotice() (text, report string) {
	migMu.Lock()
	defer migMu.Unlock()
	return migNotice, migReport
}

// GrantMigrationConsent is the owner's explicit action. It names the mode and the id of the card shown; the
// next Install takes it (once) and, under the lock, uses it only if the measurement still gives that card.
func GrantMigrationConsent(mode, id string) error {
	migMu.Lock()
	defer migMu.Unlock()
	if migOffer == nil || migOffer.Mode != mode || migOffer.ID != id {
		return ErrNoOffer
	}
	migGrant = &[2]string{mode, id}
	return nil
}

func takeGrant() (mode, id string, ok bool) {
	migMu.Lock()
	defer migMu.Unlock()
	if migGrant == nil {
		return "", "", false
	}
	g := *migGrant
	migGrant = nil
	return g[0], g[1], true
}

func setMigrationCard(offer *MigrationOffer, notice, report string) {
	migMu.Lock()
	defer migMu.Unlock()
	if offer == nil || migOffer == nil || *offer != *migOffer {
		migGrant = nil // a consent belongs to the card it was given for
	}
	migOffer, migNotice, migReport = offer, notice, report
}

// ParseReturnMode applies the ramdisk's rules (init-brownie rp_mode_refuses) to the file's text: `mode=X` on
// any line (the first one), else the first word of line 1. The result may be unrecognized; Recognized says.
func ParseReturnMode(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if rest, ok := strings.CutPrefix(line, "mode="); ok {
			if m := firstWord(rest); m != "" {
				return m
			}
			break // sed printed an empty value: the ramdisk then falls back to line 1
		}
	}
	line, _, _ := strings.Cut(text, "\n")
	return firstWord(line)
}

func firstWord(s string) string {
	if i := strings.IndexAny(s, " \t\r\n\v\f"); i >= 0 {
		return s[:i]
	}
	return s
}

// Recognized is whether the ramdisk accepts the mode (anything else makes it refuse).
func Recognized(mode string) bool { return mode == ModeInstallerOnly || mode == ModeUSBOnly }

// returnModeRecord is the content of $S/return-49-mode: the mode first, then the transaction id, the measured
// numbers, the card version and the time. No line other than the first starts with "mode=".
func returnModeRecord(mode, txn string, f SpaceFigures, card int, now int64) []byte {
	return []byte(fmt.Sprintf("mode=%s\ntxn=%s\nuserdata=%d\nused=%d\navail=%d\ns49_old=%d\nway_back=%d\nt49=%d\ns49_new_bound=%d\nimage=%d\nfit=%d\nmargin=%d\ncard=%d\ntime=%d\n",
		mode, txn, f.Userdata, f.Used, f.Avail, f.S49Old, f.WayBack, f.T49, f.S49NewBound, f.Image, stagedFITMax, f.margin(), card, now))
}
