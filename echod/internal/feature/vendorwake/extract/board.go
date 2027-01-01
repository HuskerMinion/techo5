package extract

import (
	"errors"
	"fmt"
	"strings"
)

// ErrWrongBoard is returned by CheckBoard when the source identifies a different device than the
// target board. It wraps ErrUnsupported so callers can match either sentinel with errors.Is.
var ErrWrongBoard = fmt.Errorf("%w: wrong board", ErrUnsupported)

// boardDeviceNames maps each TECHO5 board name to the Fire OS ro.product.device (or OTA metadata
// pre-device) values accepted for that board.
//
// Checked against real files on 2026-12-15 (build.prop ro.product.device, or the update file's
// metadata): rook (Spot backup), athena (Show 8 2nd gen backup), cupcake (Echo Input backup),
// biscuit_puffin (Dot 2 update file), donut_puffin (Dot 3 update file), radar_puffin (Echo 2nd gen
// backup). On 2026-12-16 against Amazon's full update files (pre-device and build.prop alike):
// cronos (Show 5 2nd gen), cannoli (Dot 5) and brownie (Dot 4, whose ro.product.name is
// brownie_mt8512_nand). On 2026-12-22: crumpet (Dot 3, 2019, the unit's own system image; no update
// file). On 2026-12-31: doebrite (Dot 3 with clock, update file 8149). Not yet checked against a real file: checkers, crown. Suffixes such as
// _puffin are accepted only where listed here and are never stripped generically.
var boardDeviceNames = map[string][]string{
	// Echo Shows and Echo Spot.
	"rook":     {"rook"},
	"athena":   {"athena"},
	"cronos":   {"cronos"},
	"checkers": {"checkers"}, // unchecked
	"crown":    {"crown"},    // unchecked

	// Echo Dots and the other speakers.
	"biscuit":        {"biscuit", "biscuit_puffin"},
	"biscuit_puffin": {"biscuit_puffin"},
	"donut":          {"donut", "donut_puffin"},
	"donut_puffin":   {"donut_puffin"},
	"radar":          {"radar", "radar_puffin"},
	"cupcake":        {"cupcake"},
	"crumpet":        {"crumpet"},
	"doebrite":       {"doebrite"},
	"cannoli":        {"cannoli"},
	"brownie":        {"brownie", "ganache"}, // ganache: the Echo Dot 4th gen with clock, unchecked
	"laser":          {"laser"},              // unchecked: the Echo 4th gen, against no real file yet
	"churro":         {"churro"},             // unchecked: the Echo Pop, against no real file yet
	"lidar":          {"lidar"},              // unchecked: the Echo Plus 2nd gen, against no real file yet
}

// BoardMismatchError is CheckBoard's refusal of a file made for another device. Got is the
// device name the file gave that is not this board's; it is untrusted and sanitized only by
// Error. It matches ErrWrongBoard (and so ErrUnsupported) with errors.Is.
type BoardMismatchError struct {
	Got  string
	Want string
}

func (e *BoardMismatchError) Error() string {
	return fmt.Sprintf("%v: this file is for %s; this is a %s", ErrWrongBoard, safeDisplayValue(e.Got), e.Want)
}

func (e *BoardMismatchError) Unwrap() error { return ErrWrongBoard }

// CheckBoard verifies that info's Fire OS device name matches board. It requires an exact match
// against one of the device names listed for board (with _puffin-style suffixes accepted only
// where explicitly listed in boardDeviceNames).
//
// Error wrapping:
//   - unknown or empty board: ErrUnsupported
//   - missing info.Device: ErrFormat
//   - device mismatch: *BoardMismatchError (matches ErrWrongBoard, which wraps ErrUnsupported)
//
// An update file names its target twice: in /system's build.prop and in its own metadata
// (pre-device, which Amazon's updater checks before it installs). Both must name this board:
// a file whose metadata targets another device is refused even if its build.prop names this one.
func CheckBoard(info SourceInfo, board string) error {
	board = strings.TrimSpace(board)
	allowed, ok := boardDeviceNames[board]
	if !ok {
		return fmt.Errorf("%w: unknown board %s", ErrUnsupported, safeDisplayValue(board))
	}

	dev := strings.TrimSpace(info.Device)
	if info.Kind == SourceAssistModels {
		// Words alone, whichever Echo saved them: never this board's own system.
		if dev == "" {
			dev = "echo-dot-assist"
		}
		return &BoardMismatchError{Got: dev, Want: board}
	}
	if dev == "" {
		return fmt.Errorf("%w: source does not identify a device (missing ro.product.device)", ErrFormat)
	}

	if !deviceAllowed(allowed, dev) {
		return &BoardMismatchError{Got: dev, Want: board}
	}
	// An update zip (payload, block-based or file-based) must say which device it is for, as every
	// Amazon one does: one that names none is refused rather than judged on build.prop alone. A bare
	// payload.bin and the backups (images, TWRP tars) carry no such metadata, so their build.prop
	// decides.
	if (info.Kind == SourcePayloadZip || info.Kind == SourceBlockOTA || info.Kind == SourceFileZip) && strings.TrimSpace(info.OTADevice) == "" {
		return fmt.Errorf("%w: update file names no target device (missing pre-device in its metadata)", ErrFormat)
	}
	if ota := strings.TrimSpace(info.OTADevice); ota != "" && !deviceAllowed(allowed, ota) {
		return &BoardMismatchError{Got: ota, Want: board}
	}
	return nil
}

// CheckBoardWords is CheckBoard for a copy that may take only the words from a file made for another
// Echo model: a file for this board passes as CheckBoard passes it, and one whose device is another
// Echo TECHO5 knows passes with wordsOnly set. Anything else is refused as CheckBoard refuses it.
func CheckBoardWords(info SourceInfo, board string) (wordsOnly bool, err error) {
	err = CheckBoard(info, board)
	var bm *BoardMismatchError
	if info.Kind == SourceAssistModels && errors.As(err, &bm) {
		return true, nil
	}
	if err == nil || !errors.As(err, &bm) || !knownEchoDevice(bm.Got) {
		return false, err
	}
	// The file names its device consistently (build.prop and an update's own target), as a file for
	// this board must, and an update names its target at all.
	if (info.Kind == SourcePayloadZip || info.Kind == SourceBlockOTA || info.Kind == SourceFileZip) && strings.TrimSpace(info.OTADevice) == "" {
		return false, fmt.Errorf("%w: update file names no target device (missing pre-device in its metadata)", ErrFormat)
	}
	if ota := strings.TrimSpace(info.OTADevice); ota != "" && !sameEcho(ota, strings.TrimSpace(info.Device)) {
		return false, err
	}
	return true, nil
}

// knownEchoDevice is whether dev is a device name some board TECHO5 knows accepts.
func knownEchoDevice(dev string) bool {
	for _, names := range boardDeviceNames {
		if deviceAllowed(names, dev) {
			return true
		}
	}
	return false
}

// sameEcho is whether two device names are accepted by a common board.
func sameEcho(a, b string) bool {
	for _, names := range boardDeviceNames {
		if deviceAllowed(names, a) && deviceAllowed(names, b) {
			return true
		}
	}
	return false
}

func deviceAllowed(allowed []string, dev string) bool {
	for _, want := range allowed {
		if dev == want {
			return true
		}
	}
	return false
}

// safeDisplayValue bounds and sanitizes an untrusted string before embedding it in an error message
// so hostile metadata cannot inject control characters, newlines, or huge text.
func safeDisplayValue(s string) string {
	const maxLen = 64
	if len(s) > maxLen {
		s = s[:maxLen]
	}
	if s == "" {
		return `""`
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == '-'
		if !ok {
			return fmt.Sprintf("%q", s)
		}
	}
	return s
}
