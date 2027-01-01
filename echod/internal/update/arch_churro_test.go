//go:build dot && cannoli && churro

package update

import (
	"runtime"
	"strings"
	"testing"
)

// The Echo Pop (churro, -tags dot,cannoli,churro) shares the Dot release channel with the other Dots but
// runs another userspace (arm64) and kernel (6.18). It takes only the arm64-churro binary and rootfs
// from a manifest, never another Dot's, and is not served when they are absent.
func TestChurroTakesOnlyItsOwnAssets(t *testing.T) {
	if archSuffix != "-churro" {
		t.Fatalf("archSuffix is %q, want -churro", archSuffix)
	}
	if want := runtime.GOARCH + "-churro"; arch != want {
		t.Fatalf("initial arch is %q, want %q", arch, want)
	}
	restore := arch
	t.Cleanup(func() { arch = restore })
	arch = "arm64" + archSuffix
	if got := rootfsArch(); got != "arm64-churro" {
		t.Fatalf("rootfsArch is %q, want arm64-churro", got)
	}

	bin := func(key, c string) Binary {
		return Binary{URL: "https://example/download/dot-v1.0.104/echod-" + key, SHA256: strings.Repeat(c, 64), Size: 20 << 20}
	}
	rootfs := func(name, c string) Binary {
		return Binary{URL: "https://example/download/dot-v1.0.104/techo5-" + name + "-rootfs-1.0.104.tar.gz",
			SHA256: strings.Repeat(c, 64), Size: 60 << 20}
	}
	others := Manifest{
		Version: "1.0.104",
		Binaries: map[string]Binary{
			"arm-dot": bin("arm-dot", "1"), "arm-cannoli": bin("arm-cannoli", "3"), "arm-brownie": bin("arm-brownie", "4"),
		},
		Rootfs: map[string]Binary{
			"arm-dot": rootfs("dot", "a"), "arm-cannoli": rootfs("cannoli", "c"), "arm-brownie": rootfs("brownie", "d"),
		},
	}
	if err := others.Valid(); err != nil {
		t.Fatal(err)
	}
	if others.serves(false) || others.serves(true) {
		t.Error("a release with no arm64-churro assets was offered to the Pop")
	}
	if b, err := others.For(arch); err == nil {
		t.Errorf("For(%q) fell back to %+v", arch, b)
	}

	own := others
	own.Binaries = map[string]Binary{"arm64-churro": bin("arm64-churro", "5")}
	own.Rootfs = map[string]Binary{"arm64-churro": rootfs("churro", "e")}
	if err := own.Valid(); err != nil {
		t.Fatal(err)
	}
	if !own.serves(false) || !own.serves(true) {
		t.Error("a release carrying arm64-churro was not offered to the Pop")
	}
	if b, err := own.For(arch); err != nil || b != own.Binaries["arm64-churro"] {
		t.Errorf("For(%q) = %+v, %v", arch, b, err)
	}
}
