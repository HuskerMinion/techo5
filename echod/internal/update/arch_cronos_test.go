//go:build !dot && !spot && !panel

package update

import (
	"strings"
	"testing"
)

// The 2nd gen Show 8 (athena) runs the Show's binary but boots a rootfs of its own. A release's
// plain "arm" rootfs is the other Shows' and must never be offered to an athena or installed there;
// its own is keyed "arm-athena", which the other Shows in turn never take.
func TestAthenaTakesOnlyItsOwnRootfs(t *testing.T) {
	restoreArch, restoreBoard := arch, onAthena
	t.Cleanup(func() { arch, onAthena = restoreArch, restoreBoard })
	arch = "arm"
	clearBoardRootfs(t)

	rootfs := func(key string) Binary {
		return Binary{URL: "https://example/techo5-rootfs-" + key + ".tar.gz", SHA256: strings.Repeat("d", 64), Size: 60 << 20}
	}
	bin := map[string]Binary{"arm": {URL: "https://example/echod-arm", SHA256: strings.Repeat("b", 64), Size: 22 << 20}}
	showOnly := Manifest{Version: "1.3.0", Binaries: bin, Rootfs: map[string]Binary{"arm": rootfs("arm")}}
	both := Manifest{Version: "1.3.0", Binaries: bin, Rootfs: map[string]Binary{"arm": rootfs("arm"), "arm-athena": rootfs("athena")}}

	onAthena = func() bool { return true }
	if got := rootfsArch(); got != "arm-athena" {
		t.Fatalf("athena's rootfs key is %q, want arm-athena", got)
	}
	if showOnly.serves(true) {
		t.Error("a release with only the other Shows' rootfs was offered to an athena")
	}
	if !both.serves(true) {
		t.Error("a release carrying athena's rootfs was not offered to it")
	}

	onAthena = func() bool { return false }
	if got := rootfsArch(); got != "arm" {
		t.Fatalf("the Show's rootfs key is %q, want arm", got)
	}
	if !showOnly.serves(true) {
		t.Error("a Show 5 on slots was not offered the arm rootfs")
	}
	athenaOnly := Manifest{Version: "1.3.0", Binaries: bin, Rootfs: map[string]Binary{"arm-athena": rootfs("athena")}}
	if athenaOnly.serves(true) {
		t.Error("a release with only athena's rootfs was offered to another Show on slots")
	}
	// Off slots (Android) the binary decides, as before, on either board.
	if !athenaOnly.serves(false) {
		t.Error("an Android Show was not offered the arm binary")
	}
}

// The Skylight Calendar 15 is keyed "arm-skylight": it takes only its own rootfs, never the Shows' or
// athena's, and theirs never take it.
func TestSkylightTakesOnlyItsOwnRootfs(t *testing.T) {
	restoreArch, restoreAthena, restoreSkylight := arch, onAthena, onSkylight
	t.Cleanup(func() { arch, onAthena, onSkylight = restoreArch, restoreAthena, restoreSkylight })
	arch = "arm"
	clearBoardRootfs(t)
	onAthena = func() bool { return false }
	onSkylight = func() bool { return true }

	rootfs := func(key string) Binary {
		return Binary{URL: "https://example/techo5-rootfs-" + key + ".tar.gz", SHA256: strings.Repeat("d", 64), Size: 60 << 20}
	}
	bin := map[string]Binary{"arm": {URL: "https://example/echod-arm", SHA256: strings.Repeat("b", 64), Size: 22 << 20}}
	others := Manifest{Version: "1.3.0", Binaries: bin, Rootfs: map[string]Binary{"arm": rootfs("arm"), "arm-athena": rootfs("athena")}}
	all := Manifest{Version: "1.3.0", Binaries: bin, Rootfs: map[string]Binary{"arm": rootfs("arm"), "arm-skylight": rootfs("skylight")}}

	if got := rootfsArch(); got != "arm-skylight" {
		t.Fatalf("the Skylight's rootfs key is %q, want arm-skylight", got)
	}
	if others.serves(true) {
		t.Error("a release with only the Shows' and athena's rootfs was offered to a Skylight")
	}
	if !all.serves(true) {
		t.Error("a release carrying the Skylight's rootfs was not offered to it")
	}

	onSkylight = func() bool { return false }
	skylightOnly := Manifest{Version: "1.3.0", Binaries: bin, Rootfs: map[string]Binary{"arm-skylight": rootfs("skylight")}}
	if skylightOnly.serves(true) {
		t.Error("a release with only the Skylight's rootfs was offered to a Show on slots")
	}
}

// A board that names its own rootfs is keyed by it, and none of the Shows' rootfs is offered to it.
func TestABoardRootfsIsItsOwn(t *testing.T) {
	restoreArch, restoreBoard := arch, boardRootfs
	t.Cleanup(func() { arch, boardRootfs = restoreArch, restoreBoard })
	arch = "arm"
	boardRootfs = "tablet"

	rootfs := func(key string) Binary {
		return Binary{URL: "https://example/techo5-rootfs-" + key + ".tar.gz", SHA256: strings.Repeat("d", 64), Size: 60 << 20}
	}
	bin := map[string]Binary{"arm": {URL: "https://example/echod-arm", SHA256: strings.Repeat("b", 64), Size: 22 << 20}}
	shows := Manifest{Version: "1.3.0", Binaries: bin, Rootfs: map[string]Binary{"arm": rootfs("arm"),
		"arm-athena": rootfs("athena"), "arm-skylight": rootfs("skylight")}}
	own := Manifest{Version: "1.3.0", Binaries: bin, Rootfs: map[string]Binary{"arm": rootfs("arm"), "arm-tablet": rootfs("tablet")}}

	if got := rootfsArch(); got != "arm-tablet" {
		t.Fatalf("the board's rootfs key is %q, want arm-tablet", got)
	}
	if shows.serves(true) {
		t.Error("the Shows' rootfs was offered to a board with its own")
	}
	if !own.serves(true) {
		t.Error("a release carrying the board's rootfs was not offered to it")
	}
}
