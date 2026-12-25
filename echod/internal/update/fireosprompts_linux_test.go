//go:build linux

package update

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// promptsRig is a Fire OS resources folder with two languages, a wake word, a downloaded prompt and a
// link named like a language.
func promptsRig(t *testing.T) (res, outside string) {
	t.Helper()
	storeRig(t) // on the same filesystem, as on a Dot 4 or 5
	top := t.TempDir()
	res, outside = filepath.Join(top, "davs", "resources"), filepath.Join(top, "outside")
	oldRes, oldBoard, oldMounts, oldFree := fireOSResources, inPlaceBoard, procMounts, freeAt
	t.Cleanup(func() { fireOSResources, inPlaceBoard, procMounts, freeAt = oldRes, oldBoard, oldMounts, oldFree })
	fireOSResources, inPlaceBoard, procMounts = res, true, filepath.Join(top, "mounts")
	freeAt = func(string) int64 { return -1 }
	write := func(path string, n int) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(procMounts, 0)
	if err := os.WriteFile(procMounts, []byte("ubi0:userdata /data ubifs rw 0 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(res, "earconspeech_de-DE_preinstall", "a.mp3"), 2<<20)
	write(filepath.Join(res, "earconspeech_ja-JP_preinstall", "sub", "b.mp3"), 1<<20)
	write(filepath.Join(res, "wakeword_82b8f33d_preinstall", "final.mdl"), 10)
	write(filepath.Join(res, "earcon_speech_e8c2_unpack", "c.mp3"), 10)
	write(filepath.Join(res, "earconspeech_xx_other", "d.mp3"), 10)
	write(filepath.Join(outside, "keep"), 10)
	if err := os.Symlink(outside, filepath.Join(res, "earconspeech_fr-FR_preinstall")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(res, "earconspeech_de-DE_preinstall", "link")); err != nil {
		t.Fatal(err)
	}
	return res, outside
}

// storeRig is a store on the Dot layout, with its marker, on the filesystem promptsRig uses.
func storeRig(t *testing.T) string {
	t.Helper()
	old := storeDir
	storeDir = t.TempDir()
	t.Cleanup(func() { storeDir = old })
	root := filepath.Join(storeDir, "techo5")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".techo5-store"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func there(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	return err == nil
}

// removeOffered is a yes to what is there now.
func removeOffered() (int64, error) {
	offer, _ := FireOSPromptsOffer()
	return RemoveFireOSPrompts(offer.ID)
}

// A yes is good for the folders and the size it was given for, and for nothing else.
func TestAYesToOtherPromptsRemovesNothing(t *testing.T) {
	res, _ := promptsRig(t)
	offer, ok := FireOSPromptsOffer()
	if !ok || offer.Size != 3<<20 {
		t.Fatalf("offer %+v, %v", offer, ok)
	}
	first := filepath.Join(res, "earconspeech_de-DE_preinstall")
	more := filepath.Join(res, "earconspeech_it-IT_preinstall")
	if err := os.MkdirAll(more, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{offer.ID, ""} {
		if _, err := RemoveFireOSPrompts(id); !errors.Is(err, ErrPromptsChanged) {
			t.Errorf("id %q: %v", id, err)
		}
	}
	if !there(t, first) || !there(t, more) {
		t.Fatal("removed without a yes to these")
	}
	if err := os.Remove(more); err != nil {
		t.Fatal(err)
	}
	if _, err := RemoveFireOSPrompts(offer.ID); err != nil || there(t, first) {
		t.Errorf("the yes to what is there again: %v", err)
	}
}

func TestRemovingFireOSPromptsLeavesEverythingElse(t *testing.T) {
	res, outside := promptsRig(t)
	if !HasFireOSPrompts() {
		t.Fatal("the prompts are not seen")
	}
	freed, err := removeOffered()
	if err != nil || freed < 3<<20 {
		t.Fatalf("freed %d, %v", freed, err)
	}
	for _, gone := range []string{"earconspeech_de-DE_preinstall", "earconspeech_ja-JP_preinstall"} {
		if there(t, filepath.Join(res, gone)) {
			t.Errorf("%s is still there", gone)
		}
	}
	for _, kept := range []string{
		filepath.Join(res, "wakeword_82b8f33d_preinstall", "final.mdl"),
		filepath.Join(res, "earcon_speech_e8c2_unpack", "c.mp3"),
		filepath.Join(res, "earconspeech_xx_other", "d.mp3"),
		filepath.Join(res, "earconspeech_fr-FR_preinstall"),
		filepath.Join(outside, "keep"),
	} {
		if !there(t, kept) {
			t.Errorf("%s is gone", kept)
		}
	}
	if HasFireOSPrompts() {
		t.Error("prompts still seen")
	}
	if _, err := removeOffered(); err == nil {
		t.Error("a second press with nothing left did not say so")
	}
}

func TestFireOSPromptsAreNotRemoved(t *testing.T) {
	for name, set := range map[string]func(t *testing.T, res string){
		"while an update installs": func(t *testing.T, _ string) {
			installing.Lock()
			t.Cleanup(installing.Unlock)
		},
		"with something mounted in one": func(t *testing.T, res string) {
			line := "tmpfs " + filepath.Join(res, "earconspeech_ja-JP_preinstall", "sub") + " tmpfs rw 0 0\n"
			if err := os.WriteFile(procMounts, []byte(line), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"on a board with no Fire OS in its store": func(*testing.T, string) { inPlaceBoard = false },
		"through a link": func(t *testing.T, res string) {
			real := res + "-real"
			if err := os.Rename(res, real); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(real, res); err != nil {
				t.Fatal(err)
			}
		},
		"while another writer holds the store": func(t *testing.T, _ string) {
			f, err := os.OpenFile(filepath.Join(storeRig(t), lockName), os.O_CREATE|os.O_RDWR, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { f.Close() })
			if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
				t.Fatal(err)
			}
		},
		"during a move to 6.18": func(t *testing.T, _ string) {
			if err := os.WriteFile(filepath.Join(storeRig(t), gateName), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"through a link above them": func(t *testing.T, res string) {
			top := filepath.Dir(filepath.Dir(res))
			link := filepath.Join(t.TempDir(), "data")
			if err := os.Symlink(top, link); err != nil {
				t.Fatal(err)
			}
			fireOSResources = filepath.Join(link, "davs", "resources")
		},
	} {
		t.Run(name, func(t *testing.T) {
			res, _ := promptsRig(t)
			set(t, res)
			if _, err := removeOffered(); err == nil {
				t.Fatal("removed")
			}
			for _, d := range []string{"earconspeech_de-DE_preinstall/a.mp3", "earconspeech_ja-JP_preinstall/sub/b.mp3"} {
				if !there(t, filepath.Join(res, d)) {
					t.Errorf("%s is gone", d)
				}
			}
		})
	}
}

// Home Assistant cuts a state at 255 characters, so what to press comes first.
func TestARefusalForRoomNamesThePromptsButtonFirst(t *testing.T) {
	promptsRig(t)
	refused := errors.New("update: the new root filesystem needs 111524044 bytes once unpacked and the store has 111037714 for it")
	got := roomHint(refused)
	if !errors.Is(got, refused) {
		t.Fatalf("got %q", got)
	}
	first := got.Error()[:200]
	for _, want := range []string{ButtonRemovePrompts, "up to 3 MB", "asks before it removes", "nstall again"} {
		if !strings.Contains(first, want) {
			t.Errorf("%q is not in the first 200 characters of %q", want, got)
		}
	}
	if _, err := removeOffered(); err != nil {
		t.Fatal(err)
	}
	if got := roomHint(refused); got != refused {
		t.Errorf("with the prompts gone: %q", got)
	}
}

// The lock is let go again, so the update the owner installs next is not refused.
func TestRemovingFireOSPromptsLetsTheStoreGo(t *testing.T) {
	promptsRig(t)
	storeRig(t)
	if _, err := removeOffered(); err != nil {
		t.Fatal(err)
	}
	unlock, err := lockStoreWait(0)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
}

// Nothing is named for deletion when room is not known to be what is missing, when a newer boot_b is, or
// when it would hardly make any.
func TestARefusalNamesThePromptsOnlyWhenTheyHelp(t *testing.T) {
	res, _ := promptsRig(t)
	unread := admitA(-1, 100, 0)
	if got := roomHint(unread); got != unread {
		t.Errorf("free space unread: %q", got)
	}
	boot := fmt.Errorf("%w. Nothing was downloaded", bootBRefusal{needsNewBootB()})
	if got := roomHint(boot); got != boot {
		t.Errorf("a newer boot_b needed: %q", got)
	}
	short := admitA(1, 100, 0)
	if got := roomHint(short); !strings.Contains(got.Error(), ButtonRemovePrompts) {
		t.Errorf("too little room: %q", got)
	}
	for _, f := range []string{"earconspeech_de-DE_preinstall/a.mp3", "earconspeech_ja-JP_preinstall/sub/b.mp3"} {
		if err := os.Truncate(filepath.Join(res, f), 100<<10); err != nil {
			t.Fatal(err)
		}
	}
	if got := roomHint(short); got != short {
		t.Errorf("200 kB of prompts: %q", got)
	}
	if !HasFireOSPrompts() {
		t.Error("the button is gone with prompts still there")
	}
}

// A store on a filesystem of its own, straight under its mount (the 2019 Dot 3's), gains nothing from the
// prompts: they are not offered, and a yes removes none.
func TestPromptsStayWhereTheStoreIsElsewhere(t *testing.T) {
	res, _ := promptsRig(t)
	old := storeDir
	t.Cleanup(func() { storeDir = old })
	storeDir = "/proc" // a folder that is always there, on another filesystem than the test's
	if HasFireOSPrompts() {
		t.Error("offered, though removing them makes no room")
	}
	if freed, err := removeOffered(); err == nil && freed > 0 {
		t.Errorf("%d bytes removed", freed)
	}
	if !there(t, filepath.Join(res, "earconspeech_de-DE_preinstall", "a.mp3")) {
		t.Error("the prompts are gone")
	}
}
