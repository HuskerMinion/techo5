//go:build linux

package update

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
)

// Fire OS's voice prompts, on an Echo Dot that keeps Fire OS beside TECHO5: its setup and error messages,
// spoken, one folder a language, in the userdata TECHO5's store shares. About 20 MB on a Dot nobody
// cleared, and nothing in TECHO5 plays them. They are the one part of Fire OS that is removed to make
// room for an update, and only when the owner presses the button that says so (feature/firmware). The
// wakeword_ folders beside them are never touched: they are the unit's only copy of those words.

// ButtonRemovePrompts is the button's name, which the refusal for room names too.
const ButtonRemovePrompts = "Remove Fire OS voice prompts"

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
	// Neither folder may be a link to somewhere else.
	for _, dir := range []string{filepath.Dir(fireOSResources), fireOSResources} {
		if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
			return nil
		}
	}
	entries, err := os.ReadDir(fireOSResources)
	if err != nil {
		return nil
	}
	for _, e := range entries {
		if e.IsDir() && fireOSPrompt.MatchString(e.Name()) {
			dirs = append(dirs, filepath.Join(fireOSResources, e.Name()))
		}
	}
	return dirs
}

// sizeOf is what the files in dirs hold.
func sizeOf(dirs []string) (size int64) {
	for _, dir := range dirs {
		size += dirSize(dir)
	}
	return size
}

// HasFireOSPrompts is whether there are prompts to remove.
func HasFireOSPrompts() bool {
	return len(fireOSPrompts()) > 0
}

// RemoveFireOSPrompts removes the prompts and says how many bytes came free. It is refused while an
// update is installing, whose room check has counted what is there. A removal cut short is finished by
// the next press.
func RemoveFireOSPrompts() (int64, error) {
	if !installing.TryLock() {
		return 0, ErrInstalling
	}
	defer installing.Unlock()
	dirs := fireOSPrompts()
	if len(dirs) == 0 {
		return 0, errors.New("update: there are no Fire OS voice prompts to remove")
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
	dirs := fireOSPrompts()
	if len(dirs) == 0 {
		return err
	}
	return fmt.Errorf("to install this, make room first: press %q (about %d MB; TECHO5 doesn't use them, and it "+
		"can't be undone), then install again. %w", ButtonRemovePrompts, (sizeOf(dirs)+1<<19)>>20, err)
}
