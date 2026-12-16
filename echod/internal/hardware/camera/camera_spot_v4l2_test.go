//go:build spot

package camera

import (
	"os"
	"path/filepath"
	"testing"
)

func fakeSysfs(t *testing.T, names map[string]string) {
	t.Helper()
	dir := t.TempDir()
	for node, name := range names {
		if err := os.MkdirAll(filepath.Join(dir, node), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, node, "name"), []byte(name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	was := spotSysfs
	spotSysfs = dir
	t.Cleanup(func() { spotSysfs = was })
}

var spotNames = map[string]string{
	"v4l-subdev0": "gc0312 0-0021",
	"v4l-subdev1": "15008000.seninf",
	"v4l-subdev2": "15004000.cam",
	"video0":      "15004000.cam video stream",
}

func TestFindSpotChain(t *testing.T) {
	fakeSysfs(t, spotNames)
	c, err := findSpotChain()
	if err != nil {
		t.Fatal(err)
	}
	if c != (spotChain{"/dev/v4l-subdev0", "/dev/v4l-subdev1", "/dev/v4l-subdev2", "/dev/video0"}) {
		t.Errorf("chain %+v", c)
	}
	if !spotV4L2Available() {
		t.Error("not available with the whole chain")
	}
}

func TestFindSpotChainMissing(t *testing.T) {
	for _, drop := range []string{"v4l-subdev0", "v4l-subdev1", "v4l-subdev2", "video0"} {
		names := map[string]string{}
		for k, v := range spotNames {
			if k != drop {
				names[k] = v
			}
		}
		fakeSysfs(t, names)
		if _, err := findSpotChain(); err == nil {
			t.Errorf("no %s: want an error", drop)
		}
		if spotV4L2Available() {
			t.Errorf("no %s: reported available", drop)
		}
	}
}

func TestV4l2BoardFollowsTheKernel(t *testing.T) {
	fakeSysfs(t, spotNames)
	was := spotMainline
	t.Cleanup(func() { spotMainline = was })
	spotMainline = func() bool { return false }
	if is, there := v4l2Board(); is || there {
		t.Errorf("4.9: %v %v, want the vendor path", is, there)
	}
	spotMainline = func() bool { return true }
	if is, there := v4l2Board(); !is || !there {
		t.Errorf("6.18 with the chain: %v %v", is, there)
	}
	fakeSysfs(t, nil)
	if is, there := v4l2Board(); !is || there {
		t.Errorf("6.18 without the chain: %v %v", is, there)
	}
	if Available() {
		t.Error("available without the chain")
	}
}

func TestOpenWithoutChainFails(t *testing.T) {
	fakeSysfs(t, nil)
	was := spotMainline
	t.Cleanup(func() { spotMainline = was })
	spotMainline = func() bool { return true }
	if d, err := open(); err == nil || d != nil {
		t.Errorf("open without a chain: %v %v", d, err)
	}
}

func TestSubdevFormatEncoding(t *testing.T) {
	b := encodeSubdevFormat(1, 640, 480, sv4MbusSRGGB8)
	want := map[uintptr]uint32{0: 1, 4: 1, 8: 640, 12: 480, 16: 0x3014, 20: 1}
	for off, v := range want {
		if got := sv4le32(b[:], off); got != v {
			t.Errorf("offset %d = %#x, want %#x", off, got, v)
		}
	}
	if sv4ioc(3, 5, 88) != 0xC058_5605 {
		t.Errorf("ioctl %#x", sv4ioc(3, 5, 88))
	}
}

func TestVideoFormatEncodingBothWords(t *testing.T) {
	for _, word := range []uintptr{4, 8} {
		f := encodeVideoFormat(word, 640, 480, sv4PixRGGB)
		if len(f) != int(word)+200 {
			t.Errorf("word %d: %d bytes", word, len(f))
		}
		if sv4le32(f, 0) != 9 || sv4le32(f, word) != 640 || sv4le32(f, word+4) != 480 ||
			sv4le32(f, word+8) != 0x42474752 || sv4le32(f, word+12) != 1 {
			t.Errorf("word %d: wrong fields", word)
		}
	}
	if sv4PixRGGB != uint32('R')|'G'<<8|'G'<<16|'B'<<24 {
		t.Error("RGGB fourcc")
	}
}

func TestBufferEncodingBothLayouts(t *testing.T) {
	for _, c := range []struct {
		word uintptr
		size uintptr
	}{{4, 68}, {8, 88}} {
		lay := spotLayoutFor(c.word)
		if lay.size != c.size {
			t.Errorf("word %d: size %d", c.word, lay.size)
		}
		var buf [88]byte
		var plane [64]byte
		fillBuf(&buf, &plane, lay, c.word, 3, 0x1_2345_6780)
		b := buf[:]
		if sv4le32(b, 0) != 3 || sv4le32(b, 4) != 9 || sv4le32(b, lay.seq+4) != 1 || sv4le32(b, lay.length) != 1 {
			t.Errorf("word %d: index/type/memory/planes wrong", c.word)
		}
		if sv4le32(b, lay.mOff) != 0x2345_6780 {
			t.Errorf("word %d: plane pointer low %#x", c.word, sv4le32(b, lay.mOff))
		}
		if c.word == 8 && sv4le32(b, lay.mOff+4) != 1 {
			t.Errorf("64-bit plane pointer high %#x", sv4le32(b, lay.mOff+4))
		}
		if lay.length+4 > lay.size || lay.mOff+c.word > lay.length {
			t.Errorf("word %d: fields overlap or overrun", c.word)
		}
	}
	req := encodeReqbufs(4)
	if sv4le32(req[:], 0) != 4 || sv4le32(req[:], 4) != 9 || sv4le32(req[:], 8) != 1 {
		t.Error("reqbufs")
	}
	if c := encodeCtrl(sv4CidExposure, 400); sv4le32(c[:], 0) != 0x00980911 || sv4le32(c[:], 4) != 400 {
		t.Error("ctrl")
	}
}

func TestVblankFor(t *testing.T) {
	for _, c := range []struct {
		shutter int
		want    int32
	}{{6, 24}, {400, 24}, {504, 24}, {512, 32}, {600, 120}, {1500, 1020}, {9999, 4095 - 480}} {
		if got := vblankFor(c.shutter); got != c.want {
			t.Errorf("shutter %d: vblank %d, want %d", c.shutter, got, c.want)
		}
	}
}

// The build host's kernel may read as a mainline one: the shared tests (lifecycle, and the rest)
// stand in the 4.9 vendor path unless a test says otherwise.
func init() { spotMainline = func() bool { return false } }

func TestUsableBuf(t *testing.T) {
	for _, c := range []struct {
		flags, used uint32
		mapped      int
		want        bool
	}{
		{0, frameBytes, frameBytes, true},
		{sv4BufFlagError, frameBytes, frameBytes, false}, // torn frame, size still preset
		{0x1 | sv4BufFlagError, frameBytes, frameBytes, false},
		{0x1, frameBytes, frameBytes, true},
		{0, frameBytes - 1, frameBytes, false},
		{0, frameBytes, frameBytes - 1, false},
	} {
		if got := usableBuf(c.flags, c.used, c.mapped); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}

// The cached VBLANK starts at a value no write matches, so the first shutter of every run writes it.
func TestFirstShutterWritesVblank(t *testing.T) {
	v := &spotV4L2{vblank: -1}
	if vblankFor(400) == v.vblank {
		t.Fatal("the default frame would be skipped")
	}
}
