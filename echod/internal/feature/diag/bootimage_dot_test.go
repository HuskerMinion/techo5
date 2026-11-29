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
	if layout.Cannoli() {
		t.Skip("the Echo Dot 5th gen never writes misc")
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
