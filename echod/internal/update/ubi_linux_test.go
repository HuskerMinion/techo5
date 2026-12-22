package update

import (
	"os"
	"path/filepath"
	"testing"
)

// The sysfs side of the real volume, against a fake tree. The ioctls themselves have no host test: they run
// only on a unit (INSTALLER-618 U26).
func TestTheRealVolumeIsFoundAndMeasuredThroughSysfs(t *testing.T) {
	dir := t.TempDir()
	set(t, &sysfsUBI, dir)
	set(t, &devDir, filepath.Join(dir, "dev"))
	set(t, &procMount, filepath.Join(dir, "mounts"))
	for vol, name := range map[string]string{"ubi0_3": "system_a", "ubi0_4": ubiVolName} {
		d := filepath.Join(dir, vol)
		os.MkdirAll(d, 0o755)
		for f, v := range map[string]string{"name": name, "type": "dynamic", "usable_eb_size": "253952", "reserved_ebs": "260"} {
			os.WriteFile(filepath.Join(d, f), []byte(v+"\n"), 0o644)
		}
	}
	v, err := findSystemB()
	if err != nil {
		t.Fatal(err)
	}
	if rv := v.(*realVolume); rv.name != "ubi0_4" || rv.blockName() != "ubiblock0_4" {
		t.Errorf("found %s (%s)", rv.name, rv.blockName())
	}
	if leb, n, err := v.Geometry(); err != nil || leb != 253952 || n != 260 {
		t.Errorf("geometry %d x %d: %v", leb, n, err)
	}
	// a ubiblock device or a mount of it means the volume is not idle
	if err := v.Idle(); err != nil {
		t.Errorf("an idle volume: %v", err)
	}
	os.MkdirAll(filepath.Join(dir, "dev"), 0o755)
	os.WriteFile(filepath.Join(dir, "dev", "ubiblock0_4"), nil, 0o644)
	if err := v.Idle(); err == nil {
		t.Error("a volume with a ubiblock is idle")
	}
	// the dynamic check
	os.WriteFile(filepath.Join(dir, "ubi0_4", "type"), []byte("static\n"), 0o644)
	if _, _, err := v.Geometry(); err == nil {
		t.Error("a static volume was accepted")
	}
}

// The three ioctl numbers, from include/uapi/mtd/ubi-user.h of the 6.18 kernel.
func TestTheUBIIoctlNumbers(t *testing.T) {
	for name, c := range map[string][2]uintptr{
		"UBI_IOCEBCH":     {ubiIocEBCH, 0x40044f02},
		"UBI_IOCVOLCRBLK": {ubiIocVolCrBlk, 0x40804f07},
		"UBI_IOCVOLRMBLK": {ubiIocVolRmBlk, 0x4f08},
	} {
		if c[0] != c[1] {
			t.Errorf("%s = %#x, want %#x", name, c[0], c[1])
		}
	}
}
