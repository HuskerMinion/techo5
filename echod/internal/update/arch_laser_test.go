//go:build dot && cannoli && brownie && laser

package update

import (
	"runtime"
	"strings"
	"testing"
)

// The Echo 4th gen (laser, -tags dot,cannoli,brownie,laser) shares the Dot release channel and the Echo
// Dot 4th gen's platform, but not its board: it takes only the arm-laser binary and rootfs from a
// manifest, never arm-brownie, and is not served by a release that lacks them.
func TestLaserTakesOnlyItsOwnAssets(t *testing.T) {
	if archSuffix != "-laser" {
		t.Fatalf("laser archSuffix is %q, want -laser", archSuffix)
	}
	if want := runtime.GOARCH + "-laser"; arch != want {
		t.Fatalf("laser initial arch is %q, want %q", arch, want)
	}
	restoreArch := arch
	t.Cleanup(func() { arch = restoreArch })
	arch = "arm" + archSuffix
	if got := rootfsArch(); got != "arm-laser" {
		t.Fatalf("laser rootfsArch is %q, want arm-laser", got)
	}
	if got := Stable.URL(); !strings.Contains(got, "/techo5-dot/releases/") {
		t.Errorf("laser stable channel URL is %q, want techo5-dot releases", got)
	}

	bin := func(key, hexChar string) Binary {
		return Binary{URL: "https://example/download/dot-v1.0.111/echod-" + key, SHA256: strings.Repeat(hexChar, 64), Size: 20 << 20}
	}
	rootfs := func(name, hexChar string) Binary {
		return Binary{URL: "https://example/download/dot-v1.0.111/techo5-" + name + "-rootfs-1.0.111.tar.gz",
			SHA256: strings.Repeat(hexChar, 64), Size: 60 << 20}
	}

	withLaser := Manifest{
		Version:  "1.0.111",
		Binaries: map[string]Binary{"arm-brownie": bin("arm-brownie", "4"), "arm-laser": bin("arm-laser", "5")},
		Rootfs:   map[string]Binary{"arm-brownie": rootfs("brownie", "d"), "arm-laser": rootfs("laser", "e")},
	}
	if err := withLaser.Valid(); err != nil {
		t.Fatalf("valid Dot manifest was refused: %v", err)
	}
	if !withLaser.serves(false) || !withLaser.serves(true) {
		t.Error("a release carrying arm-laser was not offered")
	}
	if got, err := withLaser.For(arch); err != nil || got != withLaser.Binaries["arm-laser"] {
		t.Errorf("For(%q) picked %+v (%v), want arm-laser", arch, got, err)
	}
	if got := withLaser.Rootfs[rootfsArch()]; got != withLaser.Rootfs["arm-laser"] {
		t.Errorf("Rootfs[%q] picked %+v, want arm-laser", rootfsArch(), got)
	}

	brownieOnly := Manifest{
		Version:  "1.0.111",
		Binaries: map[string]Binary{"arm-brownie": bin("arm-brownie", "4"), "arm-cannoli": bin("arm-cannoli", "3")},
		Rootfs:   map[string]Binary{"arm-brownie": rootfs("brownie", "d"), "arm-cannoli": rootfs("cannoli", "c")},
	}
	if brownieOnly.serves(false) || brownieOnly.serves(true) {
		t.Error("a release without arm-laser was offered to the Echo 4th gen")
	}
	if _, err := brownieOnly.For(arch); err == nil {
		t.Error("For picked another board's binary for the Echo 4th gen")
	}
}
