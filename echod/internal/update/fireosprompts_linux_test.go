//go:build linux

package update

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// promptsRig is a Fire OS resources folder with two languages, a wake word, a downloaded prompt and a
// link named like a language.
func promptsRig(t *testing.T) (res, outside string) {
	t.Helper()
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

func there(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	return err == nil
}

func TestRemovingFireOSPromptsLeavesEverythingElse(t *testing.T) {
	res, outside := promptsRig(t)
	if !HasFireOSPrompts() {
		t.Fatal("the prompts are not seen")
	}
	freed, err := RemoveFireOSPrompts()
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
	if _, err := RemoveFireOSPrompts(); err == nil {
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
	} {
		t.Run(name, func(t *testing.T) {
			res, _ := promptsRig(t)
			set(t, res)
			if _, err := RemoveFireOSPrompts(); err == nil {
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
	for _, want := range []string{ButtonRemovePrompts, "about 3 MB", "can't be undone", "install again"} {
		if !strings.Contains(first, want) {
			t.Errorf("%q is not in the first 200 characters of %q", want, got)
		}
	}
	if _, err := RemoveFireOSPrompts(); err != nil {
		t.Fatal(err)
	}
	if got := roomHint(refused); got != refused {
		t.Errorf("with the prompts gone: %q", got)
	}
}
