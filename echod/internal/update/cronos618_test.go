//go:build !dot && !spot && !panel

package update

import (
	"os"
	"strings"
	"testing"
)

// A 6.18 cronos takes only the "arm-cronos618" rootfs, never the 4.9 Shows' plain "arm" one, and the
// key matches the one its rootfs's device.conf names.
func TestCronos618TakesOnlyItsOwnRootfs(t *testing.T) {
	restoreArch, restoreBoard := arch, boardRootfs
	t.Cleanup(func() { arch, boardRootfs = restoreArch, restoreBoard })
	arch = "arm"
	boardRootfs = cronos618Rootfs

	if got := rootfsArch(); got != "arm-cronos618" {
		t.Fatalf("6.18 cronos rootfs key is %q, want arm-cronos618", got)
	}
	rootfs := func(key string) Binary {
		return Binary{URL: "https://example/techo5-rootfs-" + key + ".tar.gz", SHA256: strings.Repeat("d", 64), Size: 60 << 20}
	}
	bin := map[string]Binary{"arm": {URL: "https://example/echod-arm", SHA256: strings.Repeat("b", 64), Size: 22 << 20}}
	showOnly := Manifest{Version: "1.3.0", Binaries: bin, Rootfs: map[string]Binary{"arm": rootfs("arm")}}
	both := Manifest{Version: "1.3.0", Binaries: bin, Rootfs: map[string]Binary{"arm": rootfs("arm"), "arm-cronos618": rootfs("cronos618")}}
	if showOnly.serves(true) {
		t.Error("a release with only the 4.9 Shows' rootfs was offered to a 6.18 cronos")
	}
	if !both.serves(true) {
		t.Error("a release carrying the cronos618 rootfs was not offered to a 6.18 cronos")
	}

	boardRootfs = ""
	if got := rootfsArch(); got == "arm-cronos618" {
		t.Error("a 4.9 Show took the cronos618 key")
	}

	conf, err := os.ReadFile("../../../tools/linux/cronos618/overlay/etc/techo5/device.conf")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(conf), "\nT5_ROOTFS_KEY=arm-"+cronos618Rootfs+"\n") {
		t.Error("device.conf T5_ROOTFS_KEY does not match the daemon's cronos618 key")
	}
}

// clearBoardRootfs empties boardRootfs for one test. A host on a non-4.x kernel, building the default
// (cronos) layout, reads as a 6.18 cronos, so cronos618.go's init sets the key on the test machine too.
func clearBoardRootfs(t *testing.T) {
	t.Helper()
	restore := boardRootfs
	t.Cleanup(func() { boardRootfs = restore })
	boardRootfs = ""
}
