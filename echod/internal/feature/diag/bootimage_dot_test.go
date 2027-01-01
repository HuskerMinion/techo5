//go:build dot

package diag

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

func TestTheFirstBreadcrumbSaysHowOldTheBootImageIs(t *testing.T) {
	for _, c := range []struct {
		crumb      string
		known, old bool
	}{
		{"TECHO5-DOT 01 bootloader message at boot: empty\n", true, false},
		{"TECHO5-DONUT 01 bootloader message at boot: boot-recovery\n", true, false},
		{"TECHO5-DOT 01 init started: 3.18.19-bt armv7l, MemTotal: 492588 kB\n", true, true},
		{"TECHO5-DONUT 01 init started: 4.4.22+ aarch64\n", true, true},
		{"", false, false},
		{"TECHO5-CANNOLI 01 something else\n", false, false},
		{"TECHO5-DOT 02 bootloader message at boot: empty\n", false, false},
	} {
		b := make([]byte, 512)
		copy(b, c.crumb)
		if known, old := crumbSaysOld(b); known != c.known || old != c.old {
			t.Errorf("%q: known %v old %v, want %v %v", c.crumb, known, old, c.known, c.old)
		}
	}
}

func TestTheBreadcrumbIsReadFromBlock17OfMisc(t *testing.T) {
	if layout.Cannoli() || layout.Lidar() {
		t.Skip("this board's boot image leaves no breadcrumb in misc")
	}
	misc := filepath.Join(t.TempDir(), "misc")
	b := make([]byte, 64*512)
	copy(b[16*512:], "TECHO5-DOT 01 bootloader message at boot: empty\n") // an older layout's block: not this one
	copy(b[17*512:], "TECHO5-DOT 01 init started: 3.18.19-bt armv7l\n")
	if err := os.WriteFile(misc, b, 0o600); err != nil {
		t.Fatal(err)
	}
	was := miscPath
	miscPath = misc
	t.Cleanup(func() { miscPath = was })
	if known, old := bootImageOld(); !known || !old {
		t.Errorf("known %v old %v, want an old image read from block 17", known, old)
	}
	miscPath = filepath.Join(t.TempDir(), "none")
	if known, _ := bootImageOld(); known {
		t.Error("a misc that can't be read gave an answer")
	}
}

// A current crumb is still out of date where kaeru would keep boot-fastboot and the message isn't it.
func TestAnImageThatDoesNotUseKaerusKeptMessageIsOld(t *testing.T) {
	if layout.Cannoli() || layout.Lidar() {
		t.Skip("this board's boot image leaves no breadcrumb in misc")
	}
	dir := t.TempDir()
	was, wasExpdb := miscPath, expdbPath
	t.Cleanup(func() { miscPath, expdbPath = was, wasExpdb })
	miscPath, expdbPath = filepath.Join(dir, "misc"), filepath.Join(dir, "expdb")
	for _, c := range []struct {
		name, msg string
		kaeru     string
		old       bool
	}{
		{"boot-recovery under a kaeru that keeps boot-fastboot", "boot-recovery", "2.0.0-g7673aa2-dirty", true},
		{"boot-fastboot under it", "boot-fastboot", "2.0.0-g7673aa2-dirty", false},
		{"boot-recovery under a loader without it", "boot-recovery", "", false},
		// techo5-dot#101: a 2.0.0 build that carries boot-fastboot but stops in fastboot for it.
		{"boot-recovery under a kaeru build not seen keeping it", "boot-recovery", "2.0.0", false},
	} {
		b := make([]byte, 64*512)
		copy(b, c.msg)
		copy(b[17*512:], "TECHO5-DOT 01 bootloader message at boot: empty\n")
		if err := os.WriteFile(miscPath, b, 0o600); err != nil {
			t.Fatal(err)
		}
		e := make([]byte, 4096)
		if c.kaeru != "" {
			copy(e[100:], "kaeru\x00kaeru-version\x00"+c.kaeru+"\x00")
			copy(e[900:], "boot-fastboot")
		}
		if err := os.WriteFile(expdbPath, e, 0o600); err != nil {
			t.Fatal(err)
		}
		if known, old := bootImageOld(); !known || old != c.old {
			t.Errorf("%s: known %v old %v, want old %v", c.name, known, old, c.old)
		}
	}
}
