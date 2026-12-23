//go:build dot && cannoli && brownie && !laser

package update

import (
	"context"
	"runtime"
	"strings"
	"testing"
)

// The Echo Dot 4th gen (brownie, -tags dot,cannoli,brownie) shares the Dot release channel with the
// Dot 2, Dot 3 and Dot 5, but runs another SoC (MT8512) and kernel (4.9). It must take only the
// arm-brownie binary and rootfs from a manifest, never arm-cannoli, arm-donut or arm-dot, and must
// report not served when arm-brownie is absent rather than falling back to another key.
func TestBrownieTakesOnlyItsOwnAssets(t *testing.T) {
	if archSuffix != "-brownie" {
		t.Fatalf("brownie archSuffix is %q, want -brownie", archSuffix)
	}
	if want := runtime.GOARCH + "-brownie"; arch != want {
		t.Fatalf("brownie initial arch is %q, want %q", arch, want)
	}

	restoreArch := arch
	t.Cleanup(func() { arch = restoreArch })
	arch = "arm" + archSuffix

	if arch != "arm-brownie" {
		t.Fatalf("brownie arm arch is %q, want arm-brownie", arch)
	}
	if got := rootfsArch(); got != "arm-brownie" {
		t.Fatalf("brownie rootfsArch is %q, want arm-brownie", got)
	}
	if !Published() {
		t.Fatal("brownie build reports Published() == false")
	}
	if got := Stable.URL(); !strings.Contains(got, "/techo5-dot/releases/") {
		t.Errorf("brownie stable channel URL is %q, want techo5-dot releases", got)
	}

	bin := func(key, hexChar string) Binary {
		return Binary{
			URL:    "https://example/download/dot-v1.0.104/echod-" + key,
			SHA256: strings.Repeat(hexChar, 64),
			Size:   20 << 20,
		}
	}
	rootfs := func(name, hexChar string) Binary {
		return Binary{
			URL:    "https://example/download/dot-v1.0.104/techo5-" + name + "-rootfs-1.0.104.tar.gz",
			SHA256: strings.Repeat(hexChar, 64),
			Size:   60 << 20,
		}
	}

	all := Manifest{
		Version: "1.0.104",
		Binaries: map[string]Binary{
			"arm-dot":     bin("arm-dot", "1"),
			"arm-donut":   bin("arm-donut", "2"),
			"arm-cannoli": bin("arm-cannoli", "3"),
			"arm-brownie": bin("arm-brownie", "4"),
		},
		Rootfs: map[string]Binary{
			"arm-dot":     rootfs("dot", "a"),
			"arm-donut":   rootfs("donut", "b"),
			"arm-cannoli": rootfs("cannoli", "c"),
			"arm-brownie": rootfs("brownie", "d"),
		},
	}
	if err := all.Valid(); err != nil {
		t.Fatalf("valid Dot manifest was refused: %v", err)
	}

	if !all.serves(false) {
		t.Error("a release carrying arm-brownie was not offered as a binary update")
	}
	if !all.serves(true) {
		t.Error("a release carrying the arm-brownie rootfs was not offered on slots")
	}
	gotBin, err := all.For(arch)
	if err != nil {
		t.Fatalf("For(%q) failed: %v", arch, err)
	}
	if gotBin != all.Binaries["arm-brownie"] {
		t.Errorf("For(%q) picked %+v, want arm-brownie %+v", arch, gotBin, all.Binaries["arm-brownie"])
	}
	if gotRootfs, ok := all.Rootfs[rootfsArch()]; !ok || gotRootfs != all.Rootfs["arm-brownie"] {
		t.Errorf("Rootfs[%q] picked %+v (ok=%v), want arm-brownie %+v", rootfsArch(), gotRootfs, ok, all.Rootfs["arm-brownie"])
	}

	// A manifest carrying every other Dot key (plus arm/arm64 and flat fields) but lacking arm-brownie
	// must report not served and refuse install, never falling back to arm-cannoli or arm-dot.
	withoutBrownie := Manifest{
		Version: "1.0.104",
		URL:     "https://example/download/dot-v1.0.104/echod-arm64",
		SHA256:  strings.Repeat("9", 64),
		Size:    20 << 20,
		Binaries: map[string]Binary{
			"arm64":       bin("arm64", "9"),
			"arm":         bin("arm", "8"),
			"arm-dot":     bin("arm-dot", "1"),
			"arm-donut":   bin("arm-donut", "2"),
			"arm-cannoli": bin("arm-cannoli", "3"),
		},
		Rootfs: map[string]Binary{
			"arm":         rootfs("show", "e"),
			"arm-dot":     rootfs("dot", "a"),
			"arm-donut":   rootfs("donut", "b"),
			"arm-cannoli": rootfs("cannoli", "c"),
		},
	}
	if err := withoutBrownie.Valid(); err != nil {
		t.Fatalf("manifest without brownie failed Valid: %v", err)
	}
	if withoutBrownie.serves(false) {
		t.Error("a manifest lacking arm-brownie was offered to a brownie daemon (binary)")
	}
	if withoutBrownie.serves(true) {
		t.Error("a manifest lacking arm-brownie was offered to a brownie daemon (slots)")
	}
	if b, err := withoutBrownie.For(arch); err == nil {
		t.Errorf("For(%q) fell back to %+v when arm-brownie was absent", arch, b)
	}
	if err := installRootfs(context.Background(), withoutBrownie, nil, nil); err == nil {
		t.Error("installRootfs accepted a manifest lacking arm-brownie")
	}

	// Carrying arm-brownie only in Binaries does not serve a brownie device booting from slots: it
	// must not fall back to another Dot's rootfs or to a binary-only update.
	binaryOnly := Manifest{
		Version:  "1.0.104",
		Binaries: all.Binaries,
		Rootfs:   withoutBrownie.Rootfs,
	}
	if !binaryOnly.serves(false) {
		t.Error("binary-only arm-brownie manifest was not offered off slots")
	}
	if binaryOnly.serves(true) {
		t.Error("a manifest with no arm-brownie rootfs was offered to a brownie device on slots")
	}

	// On 64-bit mainline 6.18 (GOARCH=arm64), arch and rootfsArch are "arm64-brownie", distinct from
	// both 32-bit "arm-brownie" and the Show's "arm64".
	arch = "arm64" + archSuffix
	if arch != "arm64-brownie" {
		t.Fatalf("brownie arm64 arch is %q, want arm64-brownie", arch)
	}
	if got := rootfsArch(); got != "arm64-brownie" {
		t.Fatalf("brownie arm64 rootfsArch is %q, want arm64-brownie", got)
	}
	// A manifest carrying only arm-brownie (and arm64 Show) must NOT serve arm64-brownie.
	if all.serves(false) || all.serves(true) {
		t.Error("arm64-brownie accepted a manifest carrying only arm-brownie")
	}
	if withoutBrownie.serves(false) || withoutBrownie.serves(true) {
		t.Error("arm64-brownie fell back to Show arm64 or another Dot key")
	}
	all64 := Manifest{
		Version: "1.0.104",
		Binaries: map[string]Binary{
			"arm-brownie":   bin("arm-brownie", "4"),
			"arm64-brownie": bin("arm64-brownie", "5"),
		},
		Rootfs: map[string]Binary{
			"arm-brownie":   rootfs("brownie", "d"),
			"arm64-brownie": rootfs("brownie-618", "f"),
		},
	}
	if err := all64.Valid(); err != nil {
		t.Fatalf("all64 Valid failed: %v", err)
	}
	if !all64.serves(false) || !all64.serves(true) {
		t.Error("manifest carrying arm64-brownie did not serve arm64-brownie")
	}
	if gotBin64, err := all64.For(arch); err != nil || gotBin64 != all64.Binaries["arm64-brownie"] {
		t.Errorf("For(%q) = (%+v, %v), want %+v", arch, gotBin64, err, all64.Binaries["arm64-brownie"])
	}
	if gotRootfs64 := all64.Rootfs[rootfsArch()]; gotRootfs64 != all64.Rootfs["arm64-brownie"] {
		t.Errorf("Rootfs[%q] = %+v, want %+v", rootfsArch(), gotRootfs64, all64.Rootfs["arm64-brownie"])
	}
}
