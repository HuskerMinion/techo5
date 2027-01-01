package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/update"
)

// deployed is the manifest as every device released before the binaries map existed parses it. Those
// devices update through these four fields and nothing else, so a release that stops filling them in
// leaves every one of them stuck on the build it is running.
type deployed struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
}

func write(t *testing.T) (deployed, update.Manifest) {
	t.Helper()
	dir := t.TempDir()

	for name, body := range map[string]string{"echod-arm64": "sixty four", "echod-arm": "thirty two"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	out := filepath.Join(dir, "manifest.json")
	err := run(update.Manifest{Version: "0.0.7"}, "https://example/download/0.0.7", map[string]string{
		"arm64": filepath.Join(dir, "echod-arm64"),
		"arm":   filepath.Join(dir, "echod-arm"),
	}, nil, nil, out)
	if err != nil {
		t.Fatal(err)
	}

	encoded, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}

	var old deployed
	var now update.Manifest
	if err := json.Unmarshal(encoded, &old); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(encoded, &now); err != nil {
		t.Fatal(err)
	}
	return old, now
}

func TestADeployedDeviceCanStillReadIt(t *testing.T) {
	old, now := write(t)

	if old.Version == "" || old.URL == "" || len(old.SHA256) != 64 || old.Size <= 0 {
		t.Fatalf("a device on the old manifest reads %+v, which it will refuse", old)
	}

	// Those fields have to be the arm64 build: every deployed device is one.
	arm64 := now.Binaries["arm64"]
	if old.URL != arm64.URL || old.SHA256 != arm64.SHA256 || old.Size != arm64.Size {
		t.Errorf("the top-level fields describe %+v, want the arm64 build %+v", old, arm64)
	}
}

func TestEachArchitectureGetsItsOwnBuild(t *testing.T) {
	_, now := write(t)

	if err := now.Valid(); err != nil {
		t.Fatal(err)
	}

	for arch, want := range map[string]string{
		"arm64": "https://example/download/0.0.7/echod-arm64",
		"arm":   "https://example/download/0.0.7/echod-arm",
	} {
		b, err := now.For(arch)
		if err != nil {
			t.Errorf("%s: %v", arch, err)
			continue
		}
		if b.URL != want {
			t.Errorf("%s: offered %s, want %s", arch, b.URL, want)
		}
	}

	if now.Binaries["arm64"].SHA256 == now.Binaries["arm"].SHA256 {
		t.Error("both architectures were measured as the same file")
	}
}

// The tag says which device a build is for (dot-vX.Y.Z), the binary built from it is stamped with the
// version alone, and Home Assistant offers an update whenever the two differ. Passing the tag here is
// what put a permanent update card on every Dot and Spot, so a release stops at this point rather than
// writing a manifest no device can ever clear.
func TestARunRefusesATagName(t *testing.T) {
	for version, want := range map[string]bool{
		"v0.7.13":          true,
		"v0.4.10-beta.4":   true,
		"0.5.10":           true,
		"v0.5.10_20260922": true,
		"dot-v0.5.10":      false,
		"spot-v0.4.10":     false,
		"":                 false,
		"v0.5":             false,
	} {
		dir := t.TempDir()
		build := filepath.Join(dir, "echod-arm")
		if err := os.WriteFile(build, []byte("thirty two"), 0o755); err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(dir, "manifest.json")

		err := run(update.Manifest{Version: version}, "https://example/download",
			map[string]string{"arm": build}, nil, nil, out)
		switch {
		case want && err != nil:
			t.Errorf("%q was refused: %v", version, err)
			continue
		case !want && err == nil:
			t.Errorf("%q was accepted, and a release would publish it", version)
		case strings.HasPrefix(version, "dot-") || strings.HasPrefix(version, "spot-"):
			if !strings.Contains(err.Error(), "tag name") {
				t.Errorf("%q was refused without saying a tag name was passed: %v", version, err)
			}
		}
		if _, statErr := os.Stat(out); want == (statErr != nil) {
			t.Errorf("%q: manifest written %v, wanted %v", version, statErr == nil, want)
		}
	}
}

// The Dot's build and rootfs are keyed apart from the Show's, and neither lands in the flat fields an
// older device reads.
func TestTheDotIsKeyedApart(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{"echod-arm": "show", "echod-arm-dot": "dot", "show.tar.gz": "s", "dot.tar.gz": "d"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(dir, "manifest.json")
	err := run(update.Manifest{Version: "0.0.8"}, "https://example/download/0.0.8",
		map[string]string{"arm": filepath.Join(dir, "echod-arm"), "arm-dot": filepath.Join(dir, "echod-arm-dot")},
		map[string]string{"arm": filepath.Join(dir, "show.tar.gz"), "arm-dot": filepath.Join(dir, "dot.tar.gz")}, nil, out)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var m update.Manifest
	if err := json.Unmarshal(encoded, &m); err != nil {
		t.Fatal(err)
	}
	if got := m.Binaries["arm-dot"].URL; got != "https://example/download/0.0.8/echod-arm-dot" {
		t.Errorf("dot binary at %q", got)
	}
	if got := m.Rootfs["arm-dot"].URL; got != "https://example/download/0.0.8/dot.tar.gz" {
		t.Errorf("dot rootfs at %q", got)
	}
	if got := m.Rootfs["arm"].URL; got != "https://example/download/0.0.8/show.tar.gz" {
		t.Errorf("show rootfs at %q", got)
	}
	if m.URL != "https://example/download/0.0.8/echod-arm" {
		t.Errorf("flat fields carry %q, want the Show's arm build", m.URL)
	}
}

// The Echo Dot 3's build and rootfs sit beside the Dot 2's on the same channel, each under its own key:
// a Dot 2 handed the Dot 3's daemon, or the other way round, would come up on the wrong hardware.
func TestTheDot3IsKeyedApartFromTheDot2(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{"echod-arm-dot": "dot", "echod-arm-donut": "donut", "dot.tar.gz": "d", "donut.tar.gz": "n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(dir, "manifest.json")
	err := run(update.Manifest{Version: "1.0.31"}, "https://example/download/dot-v1.0.31",
		map[string]string{"arm-dot": filepath.Join(dir, "echod-arm-dot"), "arm-donut": filepath.Join(dir, "echod-arm-donut")},
		map[string]string{"arm-dot": filepath.Join(dir, "dot.tar.gz"), "arm-donut": filepath.Join(dir, "donut.tar.gz")}, nil, out)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var m update.Manifest
	if err := json.Unmarshal(encoded, &m); err != nil {
		t.Fatal(err)
	}
	if got := m.Binaries["arm-donut"].URL; got != "https://example/download/dot-v1.0.31/echod-arm-donut" {
		t.Errorf("donut binary at %q", got)
	}
	if got := m.Rootfs["arm-donut"].URL; got != "https://example/download/dot-v1.0.31/donut.tar.gz" {
		t.Errorf("donut rootfs at %q", got)
	}
	if m.Binaries["arm-dot"].SHA256 == m.Binaries["arm-donut"].SHA256 {
		t.Error("the two Dots' builds carry the same hash")
	}
}

// The Echo Dot 4th gen (brownie) sits beside the Dot 2, Dot 3 and Dot 5 on the same Dot channel, each
// under its own binary and rootfs key so no Dot is ever offered another generation's image.
func TestTheDot4IsKeyedApartFromTheOtherDots(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"echod-arm-dot":                            "dot2-bin",
		"echod-arm-donut":                          "dot3-bin",
		"echod-arm-cannoli":                        "dot5-bin",
		"echod-arm-brownie":                        "dot4-bin-49",
		"echod-arm64-brownie":                      "dot4-bin-618",
		"techo5-dot-rootfs-1.0.104.tar.gz":         "dot2-rootfs",
		"techo5-donut-rootfs-1.0.104.tar.gz":       "dot3-rootfs",
		"techo5-cannoli-rootfs-1.0.104.tar.gz":     "dot5-rootfs",
		"techo5-brownie-rootfs-1.0.104.tar.gz":     "dot4-rootfs-49",
		"techo5-brownie-618-rootfs-1.0.104.tar.gz": "dot4-rootfs-618",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(dir, "manifest.json")
	from := "https://example/download/dot-v1.0.104"
	err := run(update.Manifest{Version: "1.0.104"}, from,
		map[string]string{
			"arm-dot":       filepath.Join(dir, "echod-arm-dot"),
			"arm-donut":     filepath.Join(dir, "echod-arm-donut"),
			"arm-cannoli":   filepath.Join(dir, "echod-arm-cannoli"),
			"arm-brownie":   filepath.Join(dir, "echod-arm-brownie"),
			"arm64-brownie": filepath.Join(dir, "echod-arm64-brownie"),
		},
		map[string]string{
			"arm-dot":       filepath.Join(dir, "techo5-dot-rootfs-1.0.104.tar.gz"),
			"arm-donut":     filepath.Join(dir, "techo5-donut-rootfs-1.0.104.tar.gz"),
			"arm-cannoli":   filepath.Join(dir, "techo5-cannoli-rootfs-1.0.104.tar.gz"),
			"arm-brownie":   filepath.Join(dir, "techo5-brownie-rootfs-1.0.104.tar.gz"),
			"arm64-brownie": filepath.Join(dir, "techo5-brownie-618-rootfs-1.0.104.tar.gz"),
		}, nil, out)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var m update.Manifest
	if err := json.Unmarshal(encoded, &m); err != nil {
		t.Fatal(err)
	}
	if got := m.Binaries["arm-brownie"].URL; got != from+"/echod-arm-brownie" {
		t.Errorf("brownie binary at %q, want %q", got, from+"/echod-arm-brownie")
	}
	if got := m.Rootfs["arm-brownie"].URL; got != from+"/techo5-brownie-rootfs-1.0.104.tar.gz" {
		t.Errorf("brownie rootfs at %q, want %q", got, from+"/techo5-brownie-rootfs-1.0.104.tar.gz")
	}
	if got := m.Binaries["arm64-brownie"].URL; got != from+"/echod-arm64-brownie" {
		t.Errorf("arm64-brownie binary at %q, want %q", got, from+"/echod-arm64-brownie")
	}
	if got := m.Rootfs["arm64-brownie"].URL; got != from+"/techo5-brownie-618-rootfs-1.0.104.tar.gz" {
		t.Errorf("arm64-brownie rootfs at %q, want %q", got, from+"/techo5-brownie-618-rootfs-1.0.104.tar.gz")
	}
	if m.Binaries["arm-brownie"].SHA256 == m.Binaries["arm64-brownie"].SHA256 {
		t.Error("arm-brownie and arm64-brownie binaries carry the same hash")
	}
	if m.Rootfs["arm-brownie"].SHA256 == m.Rootfs["arm64-brownie"].SHA256 {
		t.Error("arm-brownie and arm64-brownie rootfs entries carry the same hash")
	}
	if got := m.Binaries["arm-cannoli"].URL; got != from+"/echod-arm-cannoli" {
		t.Errorf("cannoli binary at %q, want %q", got, from+"/echod-arm-cannoli")
	}
	if got := m.Rootfs["arm-cannoli"].URL; got != from+"/techo5-cannoli-rootfs-1.0.104.tar.gz" {
		t.Errorf("cannoli rootfs at %q, want %q", got, from+"/techo5-cannoli-rootfs-1.0.104.tar.gz")
	}
	if m.Binaries["arm-brownie"].SHA256 == m.Binaries["arm-cannoli"].SHA256 {
		t.Error("brownie and cannoli binaries carry the same hash")
	}
	if m.Rootfs["arm-brownie"].SHA256 == m.Rootfs["arm-cannoli"].SHA256 {
		t.Error("brownie and cannoli rootfs entries carry the same hash")
	}
	if m.URL != "" || m.SHA256 != "" || m.Size != 0 {
		t.Errorf("flat fields were populated on a Dot-only release: url=%q sha256=%q size=%d", m.URL, m.SHA256, m.Size)
	}
	b, err := m.For("arm-brownie")
	if err != nil {
		t.Fatalf("For(arm-brownie): %v", err)
	}
	if b.URL != from+"/echod-arm-brownie" {
		t.Errorf("For(arm-brownie) returned %q", b.URL)
	}
	b64, err := m.For("arm64-brownie")
	if err != nil {
		t.Fatalf("For(arm64-brownie): %v", err)
	}
	if b64.URL != from+"/echod-arm64-brownie" {
		t.Errorf("For(arm64-brownie) returned %q", b64.URL)
	}

	// A release carrying only arm-brownie or only arm64-brownie is accepted on its own too.
	onlyOut := filepath.Join(dir, "brownie-only.json")
	if err := run(update.Manifest{Version: "1.0.104"}, from,
		map[string]string{"arm-brownie": filepath.Join(dir, "echod-arm-brownie")},
		map[string]string{"arm-brownie": filepath.Join(dir, "techo5-brownie-rootfs-1.0.104.tar.gz")},
		nil, onlyOut); err != nil {
		t.Fatalf("brownie-only run failed: %v", err)
	}

	// The Echo 4th gen (laser) is the Dot 4's platform on another board: keyed arm-laser, never arm-brownie,
	// and accepted on its own.
	for name, body := range map[string]string{"echod-arm-laser": "echo4-bin", "techo5-laser-rootfs-1.0.104.tar.gz": "echo4-rootfs"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	laserOut := filepath.Join(dir, "laser.json")
	if err := run(update.Manifest{Version: "1.0.104"}, from,
		map[string]string{
			"arm-brownie": filepath.Join(dir, "echod-arm-brownie"),
			"arm-laser":   filepath.Join(dir, "echod-arm-laser"),
		},
		map[string]string{
			"arm-brownie": filepath.Join(dir, "techo5-brownie-rootfs-1.0.104.tar.gz"),
			"arm-laser":   filepath.Join(dir, "techo5-laser-rootfs-1.0.104.tar.gz"),
		},
		nil, laserOut); err != nil {
		t.Fatalf("laser run failed: %v", err)
	}
	encoded, err = os.ReadFile(laserOut)
	if err != nil {
		t.Fatal(err)
	}
	var lm update.Manifest
	if err := json.Unmarshal(encoded, &lm); err != nil {
		t.Fatal(err)
	}
	if got := lm.Binaries["arm-laser"].URL; got != from+"/echod-arm-laser" {
		t.Errorf("laser binary at %q, want %q", got, from+"/echod-arm-laser")
	}
	if got := lm.Rootfs["arm-laser"].URL; got != from+"/techo5-laser-rootfs-1.0.104.tar.gz" {
		t.Errorf("laser rootfs at %q, want %q", got, from+"/techo5-laser-rootfs-1.0.104.tar.gz")
	}
	if lm.Binaries["arm-laser"].SHA256 == lm.Binaries["arm-brownie"].SHA256 ||
		lm.Rootfs["arm-laser"].SHA256 == lm.Rootfs["arm-brownie"].SHA256 {
		t.Error("laser and brownie entries carry the same hash")
	}

	// The Echo Pop's builds are keyed arm64-churro and are accepted on their own.
	for name, body := range map[string]string{"echod-arm64-churro": "pop-bin", "techo5-churro-rootfs-1.0.104.tar.gz": "pop-rootfs"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	popOut := filepath.Join(dir, "churro-only.json")
	if err := run(update.Manifest{Version: "1.0.104"}, from,
		map[string]string{"arm64-churro": filepath.Join(dir, "echod-arm64-churro")},
		map[string]string{"arm64-churro": filepath.Join(dir, "techo5-churro-rootfs-1.0.104.tar.gz")},
		nil, popOut); err != nil {
		t.Fatalf("churro-only run failed: %v", err)
	}
	pop, err := os.ReadFile(popOut)
	if err != nil || !strings.Contains(string(pop), from+"/echod-arm64-churro") {
		t.Errorf("churro manifest %q, %v", pop, err)
	}

	only64Out := filepath.Join(dir, "arm64-brownie-only.json")
	if err := run(update.Manifest{Version: "1.0.104"}, from,
		map[string]string{"arm64-brownie": filepath.Join(dir, "echod-arm64-brownie")},
		map[string]string{"arm64-brownie": filepath.Join(dir, "techo5-brownie-618-rootfs-1.0.104.tar.gz")},
		nil, only64Out); err != nil {
		t.Fatalf("arm64-brownie-only run failed: %v", err)
	}
}

// The 2nd gen Show 8's rootfs is keyed apart from the other Shows' even though the two share the arm
// binary: each would fail to boot on the other.
func TestTheAthenaRootfsIsKeyedApart(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{"echod-arm": "show", "techo5-rootfs-0.0.8.tar.gz": "s", "techo5-rootfs-athena-0.0.8.tar.gz": "a"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(dir, "manifest.json")
	err := run(update.Manifest{Version: "0.0.8"}, "https://example/download/0.0.8",
		map[string]string{"arm": filepath.Join(dir, "echod-arm")},
		map[string]string{"arm": filepath.Join(dir, "techo5-rootfs-0.0.8.tar.gz"), "arm-athena": filepath.Join(dir, "techo5-rootfs-athena-0.0.8.tar.gz")}, nil, out)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var m update.Manifest
	if err := json.Unmarshal(encoded, &m); err != nil {
		t.Fatal(err)
	}
	if got := m.Rootfs["arm-athena"].URL; got != "https://example/download/0.0.8/techo5-rootfs-athena-0.0.8.tar.gz" {
		t.Errorf("athena rootfs at %q", got)
	}
	if got := m.Rootfs["arm"].URL; got != "https://example/download/0.0.8/techo5-rootfs-0.0.8.tar.gz" {
		t.Errorf("show rootfs at %q", got)
	}
	if m.Rootfs["arm"].SHA256 == m.Rootfs["arm-athena"].SHA256 {
		t.Error("the two rootfs entries carry the same hash")
	}
}

// The Show 5 2nd gen on 6.18 has a rootfs of its own too ("arm-cronos618"): the 4.9 Shows' rootfs carries
// 4.9 modules and would not come up on it. Without the flag a release publishes no such key.
func TestTheCronos618RootfsIsKeyedApart(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{"echod-arm": "show", "techo5-rootfs-0.0.8.tar.gz": "s", "techo5-rootfs-cronos618-0.0.8.tar.gz": "c"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(rootfs map[string]string) update.Manifest {
		out := filepath.Join(dir, "manifest.json")
		if err := run(update.Manifest{Version: "0.0.8"}, "https://example/download/0.0.8",
			map[string]string{"arm": filepath.Join(dir, "echod-arm")}, rootfs, nil, out); err != nil {
			t.Fatal(err)
		}
		encoded, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		var m update.Manifest
		if err := json.Unmarshal(encoded, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := read(map[string]string{"arm": filepath.Join(dir, "techo5-rootfs-0.0.8.tar.gz"), "arm-cronos618": filepath.Join(dir, "techo5-rootfs-cronos618-0.0.8.tar.gz")})
	if got := m.Rootfs["arm-cronos618"].URL; got != "https://example/download/0.0.8/techo5-rootfs-cronos618-0.0.8.tar.gz" {
		t.Errorf("cronos618 rootfs at %q", got)
	}
	if m.Rootfs["arm-cronos618"].SHA256 == "" || m.Rootfs["arm"].SHA256 == m.Rootfs["arm-cronos618"].SHA256 {
		t.Error("the cronos618 entry is not its own file's hash")
	}
	// The flag given by its own name and by -rootfs is refused, and an empty one publishes nothing.
	extra := rootfsFiles{}
	if err := extra.Set("arm-cronos618=" + filepath.Join(dir, "techo5-rootfs-cronos618-0.0.8.tar.gz")); err != nil {
		t.Fatal(err)
	}
	if err := withRootfs(map[string]string{"arm-cronos618": "named.tar.gz"}, extra); err == nil {
		t.Error("arm-cronos618 given by its own flag and by -rootfs was taken")
	}
	m = read(map[string]string{"arm": filepath.Join(dir, "techo5-rootfs-0.0.8.tar.gz"), "arm-cronos618": ""})
	if _, ok := m.Rootfs["arm-cronos618"]; ok {
		t.Error("a release without a cronos618 rootfs published the key")
	}
}

// The boot images, kernels and rescue bundles an installer downloads are named in the manifest so the
// release key's signature covers them. Before this they were checked against the release's SHA256SUMS,
// which nothing signs, so anything that could hand an installer a manifest of its own could hand it a
// matching SHA256SUMS and a payload to go with it.
func TestTheNamedAssetsAreMeasuredUnderTheirPublishedNames(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"echod-arm":              "show",
		"techo5-boot-v0.0.9.img": "a boot image",
		"techo5-spot-rescue.tar": "scripts this computer runs",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(dir, "manifest.json")
	err := run(update.Manifest{Version: "0.0.9"}, "https://example/download/0.0.9",
		map[string]string{"arm": filepath.Join(dir, "echod-arm")}, nil,
		[]string{filepath.Join(dir, "techo5-boot-v0.0.9.img"), filepath.Join(dir, "techo5-spot-rescue.tar")}, out)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var m update.Manifest
	if err := json.Unmarshal(encoded, &m); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"techo5-boot-v0.0.9.img": "https://example/download/0.0.9/techo5-boot-v0.0.9.img",
		"techo5-spot-rescue.tar": "https://example/download/0.0.9/techo5-spot-rescue.tar",
	} {
		b, ok := m.Asset(name)
		if !ok {
			t.Errorf("%s is not named in the manifest, so no installer can check it", name)
			continue
		}
		if b.URL != want {
			t.Errorf("%s is at %q, want %q", name, b.URL, want)
		}
		if len(b.SHA256) != 64 || b.Size <= 0 {
			t.Errorf("%s was not measured: %+v", name, b)
		}
	}
	if m.Assets["techo5-boot-v0.0.9.img"].SHA256 == m.Assets["techo5-spot-rescue.tar"].SHA256 {
		t.Error("both assets were measured as the same file")
	}

	// A device reads the same manifest, and the fields it updates through are untouched by any of this.
	var old deployed
	if err := json.Unmarshal(encoded, &old); err != nil {
		t.Fatal(err)
	}
	if old.Version != "0.0.9" || old.URL == "" || len(old.SHA256) != 64 || old.Size <= 0 {
		t.Errorf("a device reading this manifest sees %+v, which it will refuse", old)
	}
}

// Two files published under one name would overwrite each other in the manifest, and the installer
// would then check one download against the other's hash. A release stops rather than publish that.
func TestTwoAssetsUnderOneNameAreRefused(t *testing.T) {
	dir := t.TempDir()
	build := filepath.Join(dir, "echod-arm")
	one, two := filepath.Join(dir, "one"), filepath.Join(dir, "two")
	for _, d := range []string{one, two} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "techo5-spot-rescue.tar"), []byte(d), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(build, []byte("show"), 0o755); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "manifest.json")
	err := run(update.Manifest{Version: "0.0.9"}, "https://example/download/0.0.9",
		map[string]string{"arm": build}, nil,
		[]string{filepath.Join(one, "techo5-spot-rescue.tar"), filepath.Join(two, "techo5-spot-rescue.tar")}, out)
	if err == nil {
		t.Fatal("two files under one name were accepted, and a release would publish the manifest")
	}
	if !strings.Contains(err.Error(), "twice") {
		t.Errorf("refused without saying why: %v", err)
	}
}

// A rootfs under a key no flag names, as a board's own is, is published with -rootfs KEY=FILE beside
// the named ones; a key given twice, or both ways, is refused.
func TestARootfsUnderAKeyOfItsOwn(t *testing.T) {
	extra := rootfsFiles{}
	for _, bad := range []string{"", "arm-tablet", "=f.tar.gz", "arm-tablet=", "arm tablet=f.tar.gz"} {
		if err := extra.Set(bad); err == nil {
			t.Errorf("-rootfs %q was taken", bad)
		}
	}

	dir := t.TempDir()
	for name, body := range map[string]string{"echod-arm": "show", "techo5-rootfs-0.0.8.tar.gz": "s", "techo5-rootfs-tablet-0.0.8.tar.gz": "t"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := extra.Set("arm-tablet=" + filepath.Join(dir, "techo5-rootfs-tablet-0.0.8.tar.gz")); err != nil {
		t.Fatal(err)
	}
	if err := extra.Set("arm-tablet=" + filepath.Join(dir, "techo5-rootfs-0.0.8.tar.gz")); err == nil {
		t.Error("-rootfs arm-tablet was taken twice")
	}
	if err := withRootfs(map[string]string{"arm-tablet": "named.tar.gz"}, extra); err == nil {
		t.Error("a key given by its own flag and by -rootfs was taken")
	}

	rootfses := map[string]string{"arm": filepath.Join(dir, "techo5-rootfs-0.0.8.tar.gz"), "arm-athena": ""}
	if err := withRootfs(rootfses, extra); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "manifest.json")
	if err := run(update.Manifest{Version: "0.0.8"}, "https://example/download/0.0.8",
		map[string]string{"arm": filepath.Join(dir, "echod-arm")}, rootfses, nil, out); err != nil {
		t.Fatal(err)
	}
	encoded, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var m update.Manifest
	if err := json.Unmarshal(encoded, &m); err != nil {
		t.Fatal(err)
	}
	if got := m.Rootfs["arm-tablet"].URL; got != "https://example/download/0.0.8/techo5-rootfs-tablet-0.0.8.tar.gz" {
		t.Errorf("the board's rootfs at %q", got)
	}
	if got := m.Rootfs["arm"].URL; got != "https://example/download/0.0.8/techo5-rootfs-0.0.8.tar.gz" {
		t.Errorf("the Show's rootfs at %q", got)
	}
	if _, ok := m.Rootfs["arm-athena"]; ok {
		t.Error("an empty rootfs flag was published")
	}
}

// The Dot 4's 6.18 SquashFS image is published under arm64-brownie618 with its kernel ABI floor, and a manifest
// that names the image without one is refused where it is written.
func TestTheDot4ImageCarriesItsKernelABI(t *testing.T) {
	dir := t.TempDir()
	img := filepath.Join(dir, "techo5-brownie-618.img")
	bin := filepath.Join(dir, "echod-arm64-brownie")
	for f, body := range map[string]string{img: "squashfs", bin: "bin"} {
		if err := os.WriteFile(f, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	defer func() { rootfsExtras = nil }()
	out := filepath.Join(dir, "manifest.json")
	from := "https://example/download/dot-v1.0.104"
	builds := map[string]string{"arm64-brownie": bin}
	rootfses := map[string]string{"arm64-brownie618": img}

	rootfsExtras = map[string]rootfsExtra{"arm64-brownie618": {}}
	if err := run(update.Manifest{Version: "1.0.104"}, from, builds, rootfses, nil, out); err == nil {
		t.Fatal("an image with no kernel ABI was published")
	}
	rootfsExtras = map[string]rootfsExtra{"arm64-brownie618": {minKernelABI: 2, treeFlashBytes: 123456}}
	if err := run(update.Manifest{Version: "1.0.104"}, from, builds, rootfses, nil, out); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(out)
	var m update.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	got := m.Rootfs["arm64-brownie618"]
	if got.URL != from+"/techo5-brownie-618.img" || got.MinKernelABI != 2 || got.TreeFlashBytes != 123456 || got.Size != 8 {
		t.Errorf("image entry %+v", got)
	}
	if _, ok := m.Rootfs["arm64-brownie"]; ok {
		t.Error("the image was also published under the tree key")
	}
}

// The 4.9 tree's flash use is published on its own entry: a unit's first 6.18 update is refused without it.
func TestBrownie49TreeFlashBytes(t *testing.T) {
	dir := t.TempDir()
	tar, bin := filepath.Join(dir, "techo5-brownie-rootfs.tar.gz"), filepath.Join(dir, "echod-arm-brownie")
	for _, f := range []string{tar, bin} {
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	defer func() { rootfsExtras = nil }()
	both := map[string]string{"arm-brownie": tar, "arm64-brownie618": tar}
	if _, err := brownieExtras(both, 1, 0, 0); err == nil {
		t.Error("a 6.18 image was accepted with no flash size for the 4.9 tree")
	}
	if _, err := brownieExtras(map[string]string{"arm64-brownie618": tar}, 1, 0, 70000000); err == nil {
		t.Error("a 6.18 image was accepted with no 4.9 rootfs beside it")
	}
	if _, err := brownieExtras(map[string]string{"arm-brownie": tar}, 0, 0, 0); err != nil {
		t.Errorf("a release with no 6.18 image: %v", err)
	}
	var err error
	if rootfsExtras, err = brownieExtras(both, 1, 0, 70000000); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "manifest.json")
	if err := run(update.Manifest{Version: "1.0.113"}, "https://example/x", map[string]string{"arm-brownie": bin},
		map[string]string{"arm-brownie": tar}, nil, out); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(out)
	var m update.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if got := m.Rootfs["arm-brownie"].TreeFlashBytes; got != 70000000 {
		t.Errorf("tree_flash_bytes %d", got)
	}
}

// A release elsewhere of the same version: its rootfs and assets are named at their own addresses, beside this
// release's, and only when that manifest carries this key's signature.
func TestAnotherReleaseIsIncluded(t *testing.T) {
	dir := t.TempDir()
	put := func(name, body string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	key := put("key", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	otherKey := put("other-key", base64.StdEncoding.EncodeToString(append(make([]byte, 31), 1)))
	arm := put("echod-arm", "show")
	view, viewBoot := put("techo5-rootfs-view.tar.gz", "view"), put("techo5-boot-view.img", "boot")
	const there = "https://example/lenovo/download/v1.2.3"
	lenovo := func(version, from, signedWith string) string {
		t.Helper()
		out := filepath.Join(dir, "lenovo.json")
		if err := run(update.Manifest{Version: version}, from, map[string]string{"arm": arm},
			map[string]string{"arm-view": view}, []string{viewBoot}, out); err != nil {
			t.Fatal(err)
		}
		if err := sign(out, signedWith); err != nil {
			t.Fatal(err)
		}
		return out
	}

	m := update.Manifest{Version: "v1.2.3"}
	if err := includeRelease(&m, lenovo("v1.2.3", there, key), key); err != nil {
		t.Fatal(err)
	}
	show, out := put("techo5-rootfs.tar.gz", "s"), filepath.Join(dir, "manifest.json")
	if err := run(m, "https://example/download/v1.2.3", map[string]string{"arm": arm},
		map[string]string{"arm": show}, []string{put("techo5-boot.img", "b")}, out); err != nil {
		t.Fatal(err)
	}
	encoded, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var got update.Manifest
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("view"))
	if b := got.Rootfs["arm-view"]; b.URL != there+"/techo5-rootfs-view.tar.gz" || b.Size != 4 || b.SHA256 != hex.EncodeToString(sum[:]) {
		t.Errorf("the other release's rootfs is named as %+v", b)
	}
	if u := got.Assets["techo5-boot-view.img"].URL; u != there+"/techo5-boot-view.img" {
		t.Errorf("the other release's asset at %q", u)
	}
	if u := got.Rootfs["arm"].URL; u != "https://example/download/v1.2.3/techo5-rootfs.tar.gz" {
		t.Errorf("this release's rootfs at %q", u)
	}
	if len(got.Rootfs) != 2 || len(got.Assets) != 2 || !strings.HasPrefix(got.Binaries["arm"].URL, "https://example/download/") {
		t.Errorf("unexpected entries: %+v", got)
	}

	// The same rootfs or asset given here as well is refused, never quietly one of the two.
	for name, args := range map[string][2]string{"rootfs": {view, show}, "asset": {"", viewBoot}} {
		m := update.Manifest{Version: "v1.2.3"}
		if err := includeRelease(&m, lenovo("v1.2.3", there, key), key); err != nil {
			t.Fatal(err)
		}
		if err := run(m, "https://example/d", map[string]string{"arm": arm}, map[string]string{"arm-view": args[0]},
			[]string{args[1]}, out); err == nil || !strings.Contains(err.Error(), "-include") {
			t.Errorf("a %s given twice: %v", name, err)
		}
	}
	for name, c := range map[string]struct{ version, from, signedWith, key, want string }{
		"another version": {"v1.2.4", there, key, key, "not v1.2.3"},
		"another key":     {"v1.2.3", there, otherKey, key, "not signed"},
		"no key":          {"v1.2.3", there, key, "", "needs -sign-key"},
		"not over https":  {"v1.2.3", "http://example", key, key, "no usable address"},
	} {
		m := update.Manifest{Version: "v1.2.3"}
		if err := includeRelease(&m, lenovo(c.version, c.from, c.signedWith), c.key); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
