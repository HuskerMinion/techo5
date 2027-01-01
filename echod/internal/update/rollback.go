package update

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// A slot device keeps the release it ran before in its other slot, and slotctl rollback marks the
// booted slot bad and boots that one. It is what to do about a regression that shows up after the
// new slot has committed itself, when the trial is over and nothing rolls back by itself. Home
// Assistant gets it as a button (feature/firmware); what is here is the part that decides whether
// a rollback is safe, and the slot files it decides from.

// ErrRebootAfterRollback is a rollback that slotctl made but the device did not restart into: the
// other slot boots next, whenever the device next starts.
var ErrRebootAfterRollback = errors.New("update: rolled back, but the reboot failed; restart the device")

// Slot is the slot a rollback would go back to, as the store describes it.
type Slot struct {
	// Name is a or b, or on the 2nd gen Show 5's 6.18 pair 618 or 618b.
	Name string
	// State is good, bad or trial <tries left> from slots/<name>.state, or "none" for a slot never
	// installed.
	State string
	// Version is the release in the slot, from its etc/techo5-release, or "" when there is none.
	Version string
	// Kernel is the kernel release the slot's modules are for (etc/techo5/kernel-release, written on the
	// 6.18 pair), or "".
	Kernel string
	// Build is the kernel build id the slot's modules are for (etc/techo5/kernel-build, the "#N" of uname -v
	// of that kernel), or "" for a slot that predates it.
	Build string
}

// buildFits is whether a slot whose modules are for build slotBuild fits the kernel whose `uname -v` says
// running: the ids must be equal; a slot with no id (it predates them) fits only a kernel that has none (the
// old fixed "#1", or none readable). The same rule as the release init's sl_kernel_build_fits.
func buildFits(slotBuild, running string) bool {
	id := ""
	if f := strings.Fields(running); len(f) > 0 && strings.HasPrefix(f[0], "#") {
		id = strings.TrimPrefix(f[0], "#")
	}
	if slotBuild == "" {
		return id == "" || id == "1"
	}
	return slotBuild == id
}

// String is the slot for a sensor: "v1.6.40 (good)", or "empty" for a slot never installed.
func (s Slot) String() string {
	if s.State == "none" && s.Version == "" {
		return "empty"
	}
	v := s.Version
	if v == "" {
		v = "unknown version"
	}
	return v + " (" + s.State + ")"
}

// pairSlot is whether name is one of the 2nd gen Show 5's 6.18 pair (slots/618 and slots/618b), which
// are slotctl's pair on that kernel, never a and b.
func pairSlot(name string) bool { return name == "618" || name == "618b" }

// otherSlotIn reads the slot that is not booted from the store at store. booted is the slot the
// initramfs booted (a or b, or 618 or 618b); anything else leaves the other slot unnamed.
func otherSlotIn(store, booted string) Slot {
	var name string
	switch booted {
	case "a":
		name = "b"
	case "b":
		name = "a"
	case "618":
		name = "618b"
	case "618b":
		name = "618"
	default:
		return Slot{State: "none"}
	}
	s := Slot{Name: name, State: "none"}
	if b, err := os.ReadFile(filepath.Join(store, "slots", name+".state")); err == nil {
		if st := stateWord(string(b)); st != "" {
			s.State = st
		}
	}
	if b, err := os.ReadFile(filepath.Join(store, "slots", name, "etc", "techo5-release")); err == nil {
		s.Version = releaseVersion(string(b))
	}
	if s.Version == "" {
		// An image slot has no tree to read; its release is in slots/<name>.meta (6.18 image mode).
		if b, err := os.ReadFile(filepath.Join(store, "slots", name+".meta")); err == nil {
			for _, line := range strings.Split(string(b), "\n") {
				if v, ok := strings.CutPrefix(line, "release="); ok {
					s.Version = strings.TrimSpace(v)
				}
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join(store, "slots", name, "etc", "techo5", "kernel-release")); err == nil {
		s.Kernel = strings.TrimSpace(string(b))
	}
	if b, err := os.ReadFile(filepath.Join(store, "slots", name, "etc", "techo5", "kernel-build")); err == nil {
		s.Build = strings.TrimSpace(string(b))
	}
	return s
}

// stateWord is the state in a slots/<name>.state line: the first word, plus the tries left for a trial.
// The image-mode store (6.18) may add a "txn=<id>" token after it, which is never part of the state.
func stateWord(raw string) string {
	f := strings.Fields(raw)
	if len(f) == 0 {
		return ""
	}
	if f[0] == "trial" && len(f) > 1 && !strings.HasPrefix(f[1], "txn=") {
		return "trial " + f[1]
	}
	return f[0]
}

// releaseVersion is the version in an etc/techo5-release line ("techo5 rootfs v1.6.40 built
// 2026-11-10T09:12Z, daemon ..."), or the line itself when it is not in that form.
func releaseVersion(line string) string {
	line = strings.TrimSpace(strings.SplitN(line, "\n", 2)[0])
	f := strings.Fields(line)
	if len(f) >= 3 && f[0] == "techo5" && f[1] == "rootfs" {
		return f[2]
	}
	return line
}

// canRollBack says why a rollback from booted to other would leave the device without a system it
// knows to work, or nil when it would not. Only a slot that committed itself (good) is one to go
// back to: an empty slot has nothing in it, a bad one failed, and one on trial never proved itself.
// slotctl refuses the same cases; asking first gives Home Assistant a reason rather than an exit
// status.
func canRollBack(booted string, other Slot) error {
	if booted != "a" && booted != "b" && !pairSlot(booted) {
		return fmt.Errorf("update: this device did not boot from a slot (%q), so there is no other one to roll back to", booted)
	}
	switch {
	case other.State == "good":
		return nil
	case other.State == "none":
		return fmt.Errorf("update: slot %s has never been installed; there is nothing to roll back to", other.Name)
	case other.State == "bad":
		return fmt.Errorf("update: slot %s (%s) is marked bad; rolling back to it is refused", other.Name, other.Version)
	case strings.HasPrefix(other.State, "trial"):
		return fmt.Errorf("update: slot %s (%s) is on trial and never committed; rolling back to it is refused", other.Name, other.Version)
	default:
		return fmt.Errorf("update: slot %s is %q, not good; rolling back to it is refused", other.Name, other.State)
	}
}

// HeldBack says whether offered is the release a rollback went back from, or one no newer than it,
// so installing updates by themselves leaves it alone until a newer one is out. held is "" when
// nothing was rolled back from. A version neither can be ranked against is held only when it is
// the same one.
func HeldBack(offered, held string) bool {
	if held == "" || offered == "" {
		return false
	}
	if offered == held {
		return true
	}
	rank, ok := compareVersions(offered, held)
	return ok && rank <= 0
}
