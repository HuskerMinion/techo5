package kernel

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The 1st gen Show 5's images are synthetic here, as the other boards' are. No unit's image is used.

// mkBoardImage is a 6.18 image with the trees given behind its kernel.
func mkBoardImage(tag, cmdline string, trees ...[]byte) []byte {
	k := append([]byte("arm kernel gz "+tag+" Linux version "+testRelease+" (b@h) #"+testBuild+" SMP "), bytes.Repeat([]byte{0x5c}, 5000)...)
	for _, d := range trees {
		k = append(k, d...)
	}
	return mkImageWithKernel(k, tag, cmdline, true)
}

func mkCheckersImage(t *testing.T, tag string) []byte {
	t.Helper()
	return mkBoardImage(tag, cronos618Cmdline, mkFDT("amazon,checkers", "amzn,checkers", "mediatek,mt8163"))
}

// mkCheckers49Image is a stand-in for a unit's own 4.9 image: TECHO5's command line, a bad id.
func mkCheckers49Image(t *testing.T, tag string) []byte {
	t.Helper()
	return mkCronosImage(t, "checkers "+tag, cronos49Cmdline, false)
}

func newCheckersRig(t *testing.T, running, prev []byte) *rig {
	t.Helper()
	r := newCronosRig(t, running, prev)
	d := filepath.Dir(filepath.Dir(r.p.Shipped))
	r.p.Board = Checkers
	r.p.Shipped = filepath.Join(d, "slot", "boot-checkers.img")
	r.p.ShippedSum = r.p.Shipped + ".sha256"
	return r
}

func pinCheckers(t *testing.T, img []byte) {
	t.Helper()
	im, err := parseImage(img)
	if err != nil {
		t.Fatal(err)
	}
	old := pinnedCheckers49
	pinnedCheckers49 = map[string]string{sha(img[:im.extent]): "test"}
	t.Cleanup(func() { pinnedCheckers49 = old })
}

func checkersSlotWith(t *testing.T, img []byte) string {
	t.Helper()
	d := filepath.Join(t.TempDir(), "slot")
	k := filepath.Join(d, "usr/share/techo5/kernel")
	if err := os.MkdirAll(k, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(k, "boot-checkers.img"), img, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(k, "boot-checkers.img.sha256"), []byte(sha(img)+"  boot-checkers.img\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return d
}

// Every board on the 6.18 pair takes its own image and no other board's, in every pairing, and an
// image whose trees name no board, an unknown board, or two boards is nobody's.
func TestEachBoardTakesOnlyItsOwn618Image(t *testing.T) {
	tree := func(c ...string) []byte { return mkFDT(append(c, "mediatek,mt8163")...) }
	own := map[Board][]byte{
		Cronos:   mkBoardImage("c", cronos618Cmdline, tree("amazon,cronos-v4.3", "amazon,cronos", "amzn,cronos"), tree("amazon,cronos")),
		Checkers: mkBoardImage("k", cronos618Cmdline, tree("amazon,checkers", "amzn,checkers"), tree("amazon,checkers", "amzn,checkers")),
		Crown:    mkBoardImage("w", cronos618Cmdline, tree("amazon,crown"), tree("amazon,crown")),
		Rook:     mkBoardImage("r", cronos618Cmdline, tree("amazon,rook-pvt", "amazon,rook")),
	}
	for b := range own {
		for of, img := range own {
			_, err := checkShipped618(b, img)
			if (err == nil) != (b == of) {
				t.Errorf("%s given %s's image: %v", b.spec().what, of.spec().what, err)
			}
			p := Paths{Board: b}
			if err := p.mayOverwrite(img); (err == nil) != (b == of) {
				t.Errorf("%s writing over %s's image: %v", b.spec().what, of.spec().what, err)
			}
		}
		for name, img := range map[string][]byte{
			"no tree":         mkBoardImage("n", cronos618Cmdline),
			"no board":        mkBoardImage("m", cronos618Cmdline, tree()),
			"an unknown one":  mkBoardImage("u", cronos618Cmdline, tree("amazon,other")),
			"checkers+crown":  mkBoardImage("7", cronos618Cmdline, tree("amazon,checkers"), tree("amazon,crown")),
			"checkers+cronos": mkBoardImage("2", cronos618Cmdline, tree("amazon,checkers"), tree("amazon,cronos")),
			"rook+checkers":   mkBoardImage("3", cronos618Cmdline, tree("amazon,checkers"), tree("amazon,rook")),
			"cronos+rook":     mkBoardImage("4", cronos618Cmdline, tree("amazon,rook"), tree("amazon,cronos")),
			"one tree, two":   mkBoardImage("5", cronos618Cmdline, tree("amazon,cronos", "amazon,checkers", "amazon,rook")),
			"4.9 line":        mkBoardImage("6", cronos49Cmdline, tree("amazon,checkers")),
		} {
			if _, err := checkShipped618(b, img); err == nil {
				t.Errorf("%s: %s passed", b.spec().what, name)
			}
		}
	}
}

// The unit's recorded 4.9 image is a checkers's way back, as a Spot's, and never a cronos's.
func TestCheckersWayBackIsTheUnitsOwn49(t *testing.T) {
	mine, other := mkCheckers49Image(t, "mine"), mkCheckers49Image(t, "another unit")
	r := newCheckersRig(t, mkCheckersImage(t, "6.18"), mine)
	if err := RestoreTo49(r.p); err == nil {
		t.Fatal("an unrecorded 4.9 image was written")
	}
	writeFile(r.p.file(unit49File), []byte(sha(mine)+"\n"))
	c := r.p
	c.Board = Cronos
	if c.valid49(mine) {
		t.Error("a cronos took the recorded image")
	}
	if r.p.valid49(other) {
		t.Error("another unit's image passed")
	}
	if err := RestoreTo49(r.p); err != nil || !r.holds(mine) {
		t.Fatalf("RestoreTo49: %v", err)
	}
	if !r.p.Chose49() {
		t.Error("the choice of 4.9 was not marked")
	}
	if _, err := Prepare(r.p, checkersSlotWith(t, mkCheckersImage(t, "6.18.b")), "618"); err == nil || !strings.Contains(err.Error(), "installer") {
		t.Errorf("Prepare after choosing 4.9: %v", err)
	}
}

// A slot's root is a board's own by its key, and no other board's.
func TestRootForTakesTheBoardsKey(t *testing.T) {
	boards := []Board{Cronos, Checkers, Rook}
	for _, of := range boards {
		d := t.TempDir()
		mods := filepath.Join(d, "lib/modules", testRelease, "extra")
		for p, s := range map[string]string{
			"sbin/init":                                   "#!/bin/sh\n",
			"etc/techo5/kernel-release":                   testRelease + "\n",
			"etc/techo5/kernel-build":                     testBuild + "\n",
			"etc/techo5/device.conf":                      "T5_ROOTFS_KEY=" + of.spec().rootKey + "\n",
			"lib/modules/" + testRelease + "/modules.dep": "x",
		} {
			full := filepath.Join(d, p)
			os.MkdirAll(filepath.Dir(full), 0o755)
			os.WriteFile(full, []byte(s), 0o755)
		}
		os.MkdirAll(mods, 0o755)
		os.WriteFile(filepath.Join(mods, "mt76x8_wlan.ko"), []byte("x"), 0o644)
		for _, b := range boards {
			err := rootFor(d, testRelease, testBuild, b.spec().rootKey)
			if (err == nil) != (b == of) {
				t.Errorf("%s given %s's root: %v", b.spec().what, of.spec().what, err)
			}
		}
		if err := rootFor(d, testRelease, testBuild, Skylight.spec().rootKey); err == nil {
			t.Error("a board with no key took a root")
		}
	}
}
