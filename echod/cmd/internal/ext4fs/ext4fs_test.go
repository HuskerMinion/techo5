//go:build linux

package ext4fs

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTheIoctlNumbers(t *testing.T) {
	// include/uapi/linux/ext4.h: _IOW('f', 43, __u32) and _IOW('f', 16, __u64)
	if iocCheckpoint != 0x4004662b || iocResize != 0x40086610 {
		t.Fatalf("iocCheckpoint = %#x, iocResize = %#x", iocCheckpoint, iocResize)
	}
}

func TestItsCommandLine(t *testing.T) {
	for _, args := range [][]string{nil, {"flush"}, {"flush", ""}, {"-h"}, {"flush", "/a", "/b"}, {"grow", "/a"}, {"shrink", "/a", "/b"}} {
		var out bytes.Buffer
		if code := Main(args, &out); code != 2 || !strings.HasPrefix(out.String(), Usage) {
			t.Errorf("Main(%q) = %d, %q; want 2 and the usage", args, code, out.String())
		}
	}
}

// slotctl starts a slot only when flush says it is done, so a folder it cannot do it for must fail.
func TestAFailureIsOne(t *testing.T) {
	for _, dir := range []string{filepath.Join(t.TempDir(), "none"), "/proc"} {
		var out bytes.Buffer
		if code := Main([]string{"flush", dir}, &out); code != 1 || out.Len() == 0 {
			t.Errorf("%s: status %d, %q; want 1 and why", dir, code, out.String())
		}
	}
}

func super(blocks uint64, log uint32) []byte {
	sb := make([]byte, 1024)
	le := binary.LittleEndian
	le.PutUint16(sb[0x38:], 0xEF53)
	le.PutUint32(sb[0x4:], uint32(blocks))
	le.PutUint32(sb[0x150:], uint32(blocks>>32))
	le.PutUint32(sb[0x18:], log)
	le.PutUint32(sb[0x60:], 0x80)
	return sb
}

func TestGrowLeavesAFullPartitionAlone(t *testing.T) {
	dev := filepath.Join(t.TempDir(), "dev")
	img := append(make([]byte, 1024), super(384<<10, 0)...)
	if err := os.WriteFile(dev, img, 0o600); err != nil {
		t.Fatal(err)
	}
	// 20 MB more than the file system: too little to try. Nothing is asked of the kernel.
	if err := os.Truncate(dev, 404<<20); err != nil {
		t.Fatal(err)
	}
	from, to, err := Grow(filepath.Join(t.TempDir(), "none"), dev)
	if err != nil || from != 384<<20 || to != from {
		t.Errorf("Grow = %d, %d, %v", from, to, err)
	}
	if err := os.Truncate(dev, 1224<<20); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Grow("/proc", dev); err == nil {
		t.Error("grown on something that is not ext4")
	}
}

func TestTheSuperblock(t *testing.T) {
	if n, b, err := parseSuper(super(1<<33, 2)); err != nil || n != 1<<33 || b != 4096 {
		t.Errorf("%d blocks of %d, %v", n, b, err)
	}
	if _, _, err := parseSuper(make([]byte, 1024)); err == nil {
		t.Error("zeros taken for ext4")
	}
}
