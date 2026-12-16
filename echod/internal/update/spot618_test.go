//go:build spot

package update

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
)

// rook618DeviceConf is the 6.18 Spot rootfs's device.conf, which names the key its releases are
// published under.
const rook618DeviceConf = "../../../tools/linux/rook618/overlay/etc/techo5/device.conf"

// A 6.18 Spot takes only the "arm-rook618" rootfs, never the 4.9 Spot's plain "arm" one. The key is
// set by hand: a test host on a non-4.x kernel reads as a 6.18 Spot, so spot618.go's init sets it on
// the test machine too.
func TestSpot618TakesOnlyItsOwnRootfs(t *testing.T) {
	restoreArch, restoreBoard := arch, boardRootfs
	t.Cleanup(func() { arch, boardRootfs = restoreArch, restoreBoard })
	arch = "arm"
	boardRootfs = spot618Rootfs

	if got := rootfsArch(); got != "arm-rook618" {
		t.Fatalf("6.18 Spot rootfs key is %q, want arm-rook618", got)
	}
	rootfs := func(key string) Binary {
		return Binary{URL: "https://example/techo5-rootfs-" + key + ".tar.gz", SHA256: strings.Repeat("d", 64), Size: 60 << 20}
	}
	bin := map[string]Binary{"arm": {URL: "https://example/echod-arm", SHA256: strings.Repeat("b", 64), Size: 22 << 20}}
	spotOnly := Manifest{Version: "1.3.0", Binaries: bin, Rootfs: map[string]Binary{"arm": rootfs("arm")}}
	both := Manifest{Version: "1.3.0", Binaries: bin, Rootfs: map[string]Binary{"arm": rootfs("arm"), "arm-rook618": rootfs("rook618")}}
	if spotOnly.serves(true) {
		t.Error("a release with only the 4.9 Spot's rootfs was offered to a 6.18 Spot")
	}
	if !both.serves(true) {
		t.Error("a release carrying the rook618 rootfs was not offered to a 6.18 Spot")
	}

	boardRootfs = ""
	if got := rootfsArch(); got != "arm" {
		t.Errorf("4.9 Spot rootfs key is %q, want arm", got)
	}

	// The 6.18 Spot's rootfs overlay is not in the tree yet; once it is, its key must match this one.
	conf, err := os.ReadFile(rook618DeviceConf)
	if errors.Is(err, fs.ErrNotExist) {
		t.Logf("%s is not in this tree yet; checked the key alone", rook618DeviceConf)
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(conf), "\nT5_ROOTFS_KEY=arm-"+spot618Rootfs+"\n") {
		t.Error("device.conf T5_ROOTFS_KEY does not match the daemon's rook618 key")
	}
}
