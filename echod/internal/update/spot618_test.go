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

// pinSpotRootfs sets boardRootfs to the 4.9 Spot's or the 6.18 Spot's for one test. A test host on a
// non-4.x kernel reads as a 6.18 Spot, so spot618.go's init sets the key on the test machine too.
func pinSpotRootfs(t *testing.T, mainline bool) {
	t.Helper()
	restore := boardRootfs
	t.Cleanup(func() { boardRootfs = restore })
	boardRootfs = ""
	if mainline {
		boardRootfs = spot618Rootfs
	}
}

// A 6.18 Spot takes only the "arm-rook618" rootfs, never the 4.9 Spot's "arm-spot" one, and a 4.9 Spot
// keeps its own. The architecture is the Spot build's own, "-spot" and all, as on a unit.
func TestSpot618TakesOnlyItsOwnRootfs(t *testing.T) {
	restoreArch := arch
	t.Cleanup(func() { arch = restoreArch })
	arch = "arm" + archSuffix
	pinSpotRootfs(t, true)

	if got := rootfsArch(); got != "arm-rook618" {
		t.Fatalf("6.18 Spot rootfs key is %q, want arm-rook618", got)
	}
	rootfs := func(key string) Binary {
		return Binary{URL: "https://example/techo5-rootfs-" + key + ".tar.gz", SHA256: strings.Repeat("d", 64), Size: 60 << 20}
	}
	bin := map[string]Binary{"arm-spot": {URL: "https://example/echod-arm-spot", SHA256: strings.Repeat("b", 64), Size: 22 << 20}}
	spotOnly := Manifest{Version: "1.3.0", Binaries: bin, Rootfs: map[string]Binary{"arm-spot": rootfs("spot")}}
	both := Manifest{Version: "1.3.0", Binaries: bin, Rootfs: map[string]Binary{"arm-spot": rootfs("spot"), "arm-rook618": rootfs("rook618")}}
	if spotOnly.serves(true) {
		t.Error("a release with only the 4.9 Spot's rootfs was offered to a 6.18 Spot")
	}
	if !both.serves(true) {
		t.Error("a release carrying the rook618 rootfs was not offered to a 6.18 Spot")
	}

	pinSpotRootfs(t, false)
	if got := rootfsArch(); got != "arm-spot" {
		t.Errorf("4.9 Spot rootfs key is %q, want arm-spot", got)
	}
	if !spotOnly.serves(true) {
		t.Error("a 4.9 Spot was not offered its own rootfs")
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
