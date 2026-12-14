package video

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// ffmpegFixture makes a small clip with the host's ffmpeg, remuxed the way DemuxArgs does, or skips.
func ffmpegFixture(t *testing.T, codec string, extra ...string) []byte {
	t.Helper()
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg on this host")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "src.mp4")
	args := append([]string{"-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=128x96:rate=25:duration=2",
		"-c:v", codec, "-pix_fmt", "yuv420p", "-g", "10", "-bf", "2"}, extra...)
	if out, err := exec.Command(ff, append(args, src)...).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg cannot make %s here: %v %s", codec, err, out)
	}
	out, err := exec.Command(ff, "-hide_banner", "-loglevel", "error", "-i", src, "-map", "0:v:0", "-c:v", "copy",
		"-bsf:v", annexBFilter(map[string]string{"libx265": "hevc"}[codec]), "-f", "matroska", "pipe:1").Output()
	if err != nil {
		t.Skipf("ffmpeg cannot remux: %v", err)
	}
	return out
}

func readAll(t *testing.T, data []byte) (*MKVReader, []MKVPacket) {
	t.Helper()
	m := NewMKVReader(bytes.NewReader(data))
	if err := m.Header(); err != nil {
		t.Fatal(err)
	}
	var ps []MKVPacket
	for {
		p, err := m.Next()
		if err == io.EOF {
			return m, ps
		}
		if err != nil {
			t.Fatal(err)
		}
		ps = append(ps, p)
	}
}

func TestMKVRealH264(t *testing.T) {
	m, ps := readAll(t, ffmpegFixture(t, "libx264", "-profile:v", "high"))
	if m.Codec() != codecAVC {
		t.Fatal(m.Codec())
	}
	if !bytes.HasPrefix(m.ParamSets(), startCode) || m.ParamSets()[4]&0x1f != 7 {
		t.Errorf("parameter sets %x", m.ParamSets()[:8])
	}
	if len(ps) != 50 {
		t.Fatalf("%d packets", len(ps))
	}
	if !ps[0].Key || !bytes.HasPrefix(ps[0].Data, startCode) {
		t.Error("first packet is not an Annex-B key frame")
	}
	var max time.Duration
	seen := map[time.Duration]bool{}
	for _, p := range ps {
		if p.PTS < 0 || seen[p.PTS] {
			t.Fatalf("pts %v", p.PTS)
		}
		seen[p.PTS] = true
		max = max2(max, p.PTS)
	}
	// 25 frames a second, 2 seconds: PTS are multiples of 40 ms (the container's ms ticks) up to 1.96 s.
	if max < 1900*time.Millisecond || max > 2100*time.Millisecond {
		t.Errorf("last pts %v", max)
	}
}

func max2(a, b time.Duration) time.Duration {
	if b > a {
		return b
	}
	return a
}

func TestMKVRealHEVC(t *testing.T) {
	m, ps := readAll(t, ffmpegFixture(t, "libx265", "-x265-params", "log-level=none"))
	if m.Codec() != codecHEVC || len(ps) == 0 {
		t.Fatal(m.Codec(), len(ps))
	}
	// VPS, SPS, PPS in that order.
	var types []byte
	for _, n := range splitAnnexB(m.ParamSets()) {
		types = append(types, n[0]>>1&0x3f)
	}
	if !bytes.Equal(types, []byte{32, 33, 34}) {
		t.Errorf("param NAL types %v", types)
	}
}

func splitAnnexB(b []byte) [][]byte {
	var out [][]byte
	for _, p := range bytes.Split(b, startCode) {
		if len(p) > 0 {
			out = append(out, p)
		}
	}
	return out
}

func TestMKVRobustToGarbage(t *testing.T) {
	good := ffmpegFixture(t, "libx264")
	// Cut anywhere: an error or a clean EOF, never a panic.
	for _, n := range []int{0, 1, 5, 40, 100, 300, len(good) / 2, len(good) - 3} {
		m := NewMKVReader(bytes.NewReader(good[:n]))
		for {
			if _, err := m.Next(); err != nil {
				break
			}
		}
	}
	// Flip bytes through the headers and the first packets.
	for i := 0; i < 600 && i < len(good); i++ {
		bad := append([]byte(nil), good...)
		bad[i] ^= 0xFF
		m := NewMKVReader(bytes.NewReader(bad))
		for n := 0; n < 100; n++ {
			if _, err := m.Next(); err != nil {
				break
			}
		}
	}
	// Not Matroska at all.
	for _, junk := range [][]byte{{}, bytes.Repeat([]byte{0xFF}, 100), bytes.Repeat([]byte{0x00}, 100), []byte("hello, this is not a matroska file")} {
		if _, err := NewMKVReader(bytes.NewReader(junk)).Next(); err == nil {
			t.Errorf("%q: no error", junk)
		}
	}
}

// vint builds an element: id, size, body.
func el(id uint32, body []byte) []byte {
	var out []byte
	switch {
	case id > 0xFFFFFF:
		out = binary.BigEndian.AppendUint32(out, id)
	case id > 0xFFFF:
		out = append(out, byte(id>>16), byte(id>>8), byte(id))
	case id > 0xFF:
		out = append(out, byte(id>>8), byte(id))
	default:
		out = append(out, byte(id))
	}
	out = append(out, 0x08|0x00) // placeholder replaced below
	out = out[:len(out)-1]
	out = append(out, 0x01)
	out = binary.BigEndian.AppendUint64(out[:len(out)-1], uint64(len(body))|0x0100000000000000)
	return append(out, body...)
}

func synthetic(unknownSize bool, block []byte) []byte {
	return syntheticAt([]byte{0x03, 0xE8}, unknownSize, block)
}

// fakeMKV is n packets, 40 ms apart from the start, each a one-NAL SPS-typed access unit (so a test can
// reopen from it), the first a key frame.
func fakeMKV(n int) []byte {
	var blocks []byte
	for i := 0; i < n; i++ {
		flags := byte(0)
		if i == 0 {
			flags = 0x80
		}
		off := i * 40
		body := []byte{0x81, byte(off >> 8), byte(off), flags, 0, 0, 0, 3, 0x67, byte(i), 2}
		blocks = append(blocks, el(idSimpleBlock, body)...)
	}
	return syntheticAt([]byte{0}, false, blocks)
}

func syntheticAt(tc []byte, unknownSize bool, block []byte) []byte {
	avcc := []byte{1, 100, 0, 30, 0xFF, 0xE1, 0, 3, 0x67, 1, 2, 1, 0, 2, 0x68, 9}
	entry := append(append(append(el(idTrackNumber, []byte{1}), el(idTrackType, []byte{1})...), el(idCodecID, []byte(codecAVC))...), el(idCodecPriv, avcc)...)
	tracks := el(idTracks, el(idTrackEntry, entry))
	info := el(idInfo, el(idTimecodeSc, []byte{0x0F, 0x42, 0x40}))
	cluster := el(idCluster, append(el(idTimecode, tc), block...))
	seg := append(append(info, tracks...), cluster...)
	if unknownSize {
		return append(append(el(idEBML, nil), 0x18, 0x53, 0x80, 0x67, 0x01, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF), seg...)
	}
	return append(el(idEBML, nil), el(idSegment, seg)...)
}

func TestMKVSyntheticTimestampsAndConversion(t *testing.T) {
	nal := []byte{0x65, 0xAA, 0xBB}
	body := append([]byte{0x81, 0xFF, 0xF6, 0x80}, 0, 0, 0, byte(len(nal))) // track 1, offset -10, key
	body = append(body, nal...)
	simple := el(idSimpleBlock, body)
	for _, unknown := range []bool{false, true} {
		m := NewMKVReader(bytes.NewReader(synthetic(unknown, simple)))
		p, err := m.Next()
		if err != nil {
			t.Fatal(unknown, err)
		}
		if p.PTS != 990*time.Millisecond || !p.Key || !bytes.Equal(p.Data, append(append([]byte{}, startCode...), nal...)) {
			t.Errorf("%+v", p)
		}
		if !bytes.Equal(m.ParamSets(), []byte{0, 0, 0, 1, 0x67, 1, 2, 0, 0, 0, 1, 0x68, 9}) {
			t.Errorf("params %x", m.ParamSets())
		}
		if _, err := m.Next(); err != io.EOF && err != io.ErrUnexpectedEOF {
			t.Errorf("end: %v", err)
		}
	}
}

func TestMKVRejects(t *testing.T) {
	// A NAL longer than its packet, a laced block, an oversize block.
	for name, body := range map[string][]byte{
		"long NAL": {0x81, 0, 0, 0x80, 0, 0, 0, 9, 1},
		"laced":    {0x81, 0, 0, 0x82, 0, 0, 0, 1, 1},
	} {
		m := NewMKVReader(bytes.NewReader(synthetic(false, el(idSimpleBlock, body))))
		if _, err := m.Next(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	big := el(idSimpleBlock, nil)
	binary.BigEndian.PutUint64(big[len(big)-8:], 0x0100000000000000|uint64(mkvMaxPacket)*4)
	if _, err := NewMKVReader(bytes.NewReader(synthetic(false, big))).Next(); err == nil {
		t.Error("oversize block accepted")
	}
	_ = os.Stdout
}

func TestMKVAbsurdTimes(t *testing.T) {
	blk := el(idSimpleBlock, []byte{0x81, 0, 0, 0x80, 0, 0, 0, 1, 0x65})
	// A cluster time of 2^60 ticks, a time scale of 1e9: rejected, not wrapped.
	for _, tc := range [][]byte{{0x10, 0, 0, 0, 0, 0, 0, 0}, {1, 2, 3, 4, 5, 6, 7, 8, 9}} {
		m := NewMKVReader(bytes.NewReader(syntheticAt(tc, false, blk)))
		if _, err := m.Next(); err == nil {
			t.Errorf("accepted a %d byte time", len(tc))
		}
	}
	// The largest time scale and a large, allowed time: the product overflows, so it is refused.
	m := NewMKVReader(bytes.NewReader(syntheticAt([]byte{0x0F, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}, false, blk)))
	m.scale = 1_000_000_000
	if err := m.Header(); err == nil {
		m.scale = 1_000_000_000
		if _, err := m.Next(); err == nil {
			t.Error("a time that overflows was accepted")
		}
	}
}
