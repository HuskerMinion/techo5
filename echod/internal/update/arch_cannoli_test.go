//go:build dot && cannoli && !brownie && !churro && !laser

package update

import (
	"context"
	"runtime"
	"strings"
	"testing"
)

// The Echo Dot 5th gen (cannoli, -tags dot,cannoli) shares the Dot release channel with the Dot 2,
// Dot 3 and Dot 4 (brownie), but runs another SoC (MT8519) and kernel (5.4). It must take only the
// arm-cannoli binary and rootfs from a manifest, never arm-brownie, arm-donut or arm-dot, and must
// report not served when arm-cannoli is absent rather than falling back to another key.
func TestCannoliTakesOnlyItsOwnAssets(t *testing.T) {
	if archSuffix != "-cannoli" {
		t.Fatalf("cannoli archSuffix is %q, want -cannoli", archSuffix)
	}
	if want := runtime.GOARCH + "-cannoli"; arch != want {
		t.Fatalf("cannoli initial arch is %q, want %q", arch, want)
	}

	restoreArch := arch
	t.Cleanup(func() { arch = restoreArch })
	arch = "arm" + archSuffix

	if arch != "arm-cannoli" {
		t.Fatalf("cannoli arm arch is %q, want arm-cannoli", arch)
	}
	if got := rootfsArch(); got != "arm-cannoli" {
		t.Fatalf("cannoli rootfsArch is %q, want arm-cannoli", got)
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
		t.Error("a release carrying arm-cannoli was not offered as a binary update")
	}
	if !all.serves(true) {
		t.Error("a release carrying the arm-cannoli rootfs was not offered on slots")
	}
	gotBin, err := all.For(arch)
	if err != nil {
		t.Fatalf("For(%q) failed: %v", arch, err)
	}
	if gotBin != all.Binaries["arm-cannoli"] {
		t.Errorf("For(%q) picked %+v, want arm-cannoli %+v", arch, gotBin, all.Binaries["arm-cannoli"])
	}
	if gotRootfs, ok := all.Rootfs[rootfsArch()]; !ok || gotRootfs != all.Rootfs["arm-cannoli"] {
		t.Errorf("Rootfs[%q] picked %+v (ok=%v), want arm-cannoli %+v", rootfsArch(), gotRootfs, ok, all.Rootfs["arm-cannoli"])
	}

	// A manifest carrying arm-brownie and the other Dots without arm-cannoli must report not served
	// and refuse install, never falling back to arm-brownie.
	withoutCannoli := Manifest{
		Version: "1.0.104",
		Binaries: map[string]Binary{
			"arm-dot":     bin("arm-dot", "1"),
			"arm-donut":   bin("arm-donut", "2"),
			"arm-brownie": bin("arm-brownie", "4"),
		},
		Rootfs: map[string]Binary{
			"arm-dot":     rootfs("dot", "a"),
			"arm-donut":   rootfs("donut", "b"),
			"arm-brownie": rootfs("brownie", "d"),
		},
	}
	if err := withoutCannoli.Valid(); err != nil {
		t.Fatalf("manifest without cannoli failed Valid: %v", err)
	}
	if withoutCannoli.serves(false) {
		t.Error("a manifest lacking arm-cannoli was offered to a cannoli daemon (binary)")
	}
	if withoutCannoli.serves(true) {
		t.Error("a manifest lacking arm-cannoli was offered to a cannoli daemon (slots)")
	}
	if b, err := withoutCannoli.For(arch); err == nil {
		t.Errorf("For(%q) fell back to %+v when arm-cannoli was absent", arch, b)
	}
	if err := installRootfs(context.Background(), withoutCannoli, nil, nil); err == nil {
		t.Error("installRootfs accepted a manifest lacking arm-cannoli")
	}
}
