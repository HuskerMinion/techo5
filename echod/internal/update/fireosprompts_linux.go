//go:build linux

package update

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

// Fire OS's voice prompts, on an Echo Dot that keeps Fire OS beside TECHO5: its setup and error messages,
// spoken, one folder a language, in the userdata TECHO5's store shares. About 20 MB on a Dot nobody
// cleared, and nothing in TECHO5 plays them. They are the one part of Fire OS that is removed to make
// room for an update, and only after the owner has read what that means and said yes (feature/firmware). The
// wakeword_ folders beside them are never touched: they are the unit's only copy of those words.

// fireOSResources is where Fire OS keeps what it downloads or came with, the prompts among it.
var fireOSResources = "/data/davs/resources"

// fireOSPrompt is the name of one language's folder. Only the ones Fire OS came with: what it has
// downloaded since for the language it speaks (earcon_speech_*) stays.
var fireOSPrompt = regexp.MustCompile(`^earconspeech_[a-z]{2}-[A-Z]{2}_preinstall$`)

// fireOSPrompts lists the folders there are. Nothing on a board that does not share its store with
// Fire OS.
func fireOSPrompts() (dirs []string) {
	if !inPlaceBoard {
		return nil
	}
	// None of the folders above them may be a link to somewhere else.
	davs := filepath.Dir(fireOSResources)
	for _, dir := range []string{filepath.Dir(davs), davs, fireOSResources} {
		if _, ok := dirDev(dir); !ok {
			return nil
		}
	}
	// Only what lies on the store's own filesystem makes room for an update: the 2019 Dot 3's store is on
	// a partition of its own, where removing the prompts would gain nothing.
	dev, _ := dirDev(fireOSResources)
	if store, ok := dirDev(storeRoot()); !ok || store != dev {
		return nil
	}
	entries, err := os.ReadDir(fireOSResources)
	if err != nil {
		return nil
	}
	for _, e := range entries {
		if !fireOSPrompt.MatchString(e.Name()) {
			continue
		}
		dir := filepath.Join(fireOSResources, e.Name())
		if d, ok := dirDev(dir); ok && d == dev {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

// dirDev is the filesystem a folder is on; not ok for a link or anything else that is no folder.
func dirDev(dir string) (dev uint64, ok bool) {
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() {
		return 0, false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint64(st.Dev), true
}

// sizeOf is what the files in dirs hold.
func sizeOf(dirs []string) (size int64) {
	for _, dir := range dirs {
		size += dirSize(dir)
	}
	return size
}

// offerOf is what removing dirs means: how much they hold, and an id for exactly these folders and size.
func offerOf(dirs []string) PromptsOffer {
	size := sizeOf(dirs)
	return PromptsOffer{Size: size, ID: fmt.Sprintf("%d %s", size, strings.Join(dirs, " "))}
}

// FireOSPromptsOffer is what a removal would take away now; not ok when there is nothing.
func FireOSPromptsOffer() (PromptsOffer, bool) {
	dirs := fireOSPrompts()
	if len(dirs) == 0 {
		return PromptsOffer{}, false
	}
	return offerOf(dirs), true
}

// HasFireOSPrompts is whether there are prompts to remove.
func HasFireOSPrompts() bool {
	return len(fireOSPrompts()) > 0
}

// RemoveFireOSPrompts removes the prompts the owner agreed to (id: their offer's) and says how many bytes
// came free. Prompts that are no longer the ones of that offer stay: ErrPromptsChanged. It is refused while an
// update is installing, whose room check has counted what is there, and while anything else holds the
// store: slotctl, a tool on a computer, or a move to 6.18. A removal cut short is finished by the next
// press.
func RemoveFireOSPrompts(id string) (int64, error) {
	if !installing.TryLock() {
		return 0, ErrInstalling
	}
	defer installing.Unlock()
	unlock, err := lockStoreWait(0)
	if err != nil {
		return 0, err
	}
	defer unlock()
	dirs := fireOSPrompts()
	if len(dirs) == 0 {
		return 0, errors.New("update: there are no Fire OS voice prompts to remove")
	}
	if offerOf(dirs).ID != id {
		return 0, ErrPromptsChanged
	}
	for _, dir := range dirs {
		if err := checkNoMountUnder(dir); err != nil {
			return 0, err
		}
	}
	size, before := sizeOf(dirs), freeAt(fireOSResources)
	for _, dir := range dirs {
		if err := removeOneFS(dir); err != nil {
			syncDir(fireOSResources)
			return 0, fmt.Errorf("update: removing Fire OS's voice prompts: %w", err)
		}
	}
	syncDir(fireOSResources)
	freed := size
	if after := freeAt(fireOSResources); before >= 0 && after > before {
		freed = after - before // what the disk says, since it compresses
	}
	slog.Info("update: removed Fire OS's voice prompts", "languages", len(dirs), "held", size, "freed", freed)
	return freed, nil
}

// promptsHint puts what the owner can do first in a refusal for room, since Home Assistant cuts a long one.
func promptsHint(err error) error {
	if errors.As(err, new(bootBRefusal)) {
		return err
	}
	size := sizeOf(fireOSPrompts())
	if size < 1<<20 {
		return err // none, or too little to matter
	}
	return fmt.Errorf("to install this, make room first: press %q (up to %d MB). It says what that means and "+
		"asks before it removes anything. Then install again. %w", ButtonRemovePrompts, (size+1<<19)>>20, err)
}
