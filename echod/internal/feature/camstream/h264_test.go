package camstream

import (
	"bytes"
	"errors"
	"image"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/h264enc"
	"github.com/HuskerMinion/techo5/echod/internal/lib/rtph264"
)

var (
	fakeSPS = []byte{0x67, 0x42, 0xc0, 0x1f, 0xda, 0x01, 0x40}
	fakePPS = []byte{0x68, 0xce, 0x3c, 0x80}
)

// fakeEncoder makes a keyframe (SPS, PPS and an IDR slice too big for one packet) when asked or first,
// else a small P slice; it fails every picture once fail is set.
type fakeEncoder struct {
	mu    sync.Mutex
	n     int
	keys  int
	fail  bool
	shut  bool
	sizes []image.Point
}

func (e *fakeEncoder) Encode(img image.Image, key bool) ([]byte, bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.fail {
		return nil, false, errors.New("the encoder fell over")
	}
	e.sizes = append(e.sizes, img.Bounds().Size())
	e.n++
	start := []byte{0, 0, 0, 1}
	if key || e.n == 1 {
		e.keys++
		au := append(append(append([]byte{}, start...), fakeSPS...), start...)
		au = append(append(au, fakePPS...), start...)
		return append(append(au, 0x65), bytes.Repeat([]byte{0x11}, 3000)...), true, nil
	}
	return append(append([]byte{}, start...), 0x41, 0x9a, 0x22), false, nil
}

func (e *fakeEncoder) Close() {
	e.mu.Lock()
	e.shut = true
	e.mu.Unlock()
}

func h264Server(t *testing.T, enc *fakeEncoder) (*Feature, string, chan image.Image) {
	t.Helper()
	f, addr, pics, _ := server(t)
	f.h264OK = func() bool { return true }
	f.newEncoder = func(h264enc.Settings) (encoder, error) { return enc, nil }
	return f, addr, pics
}

func play(t *testing.T, c *client) string {
	t.Helper()
	r := c.do("DESCRIBE", c.url, "Accept: application/sdp")
	if r.status != 200 {
		t.Fatalf("DESCRIBE: %d", r.status)
	}
	sdp := r.body
	r = c.do("SETUP", r.headers["content-base"]+"track1", "Transport: RTP/AVP/TCP;unicast;interleaved=0-1")
	if r.status != 200 {
		t.Fatalf("SETUP: %d", r.status)
	}
	id, _, _ := strings.Cut(r.headers["session"], ";")
	if r = c.do("PLAY", c.url, "Session: "+id); r.status != 200 {
		t.Fatalf("PLAY: %d", r.status)
	}
	return sdp
}

// accessUnit reads packets up to a marker, putting FU-A pieces back together, and is the NAL units.
func (c *client) accessUnit() [][]byte {
	c.t.Helper()
	var nals [][]byte
	var cur []byte
	for i := 0; i < 1000; i++ {
		_, p := c.packet()
		if pt := p[1] & 0x7f; pt != rtph264.PayloadType {
			c.t.Fatalf("payload type %d", pt)
		}
		pl := p[12:]
		if pl[0]&0x1f == 28 {
			if pl[1]&0x80 != 0 {
				cur = []byte{pl[0]&0xe0 | pl[1]&0x1f}
			}
			cur = append(cur, pl[2:]...)
			if pl[1]&0x40 != 0 {
				nals = append(nals, cur)
			}
		} else {
			nals = append(nals, append([]byte{}, pl...))
		}
		if p[1]&0x80 != 0 {
			return nals
		}
	}
	c.t.Fatal("no marker")
	return nil
}

// With an encoder, the stream is described and sent as H.264: its parameter sets in the SDP, the
// viewer's first picture a keyframe, large units in pieces.
func TestH264StreamEndToEnd(t *testing.T) {
	enc := &fakeEncoder{}
	_, addr, pics := h264Server(t, enc)
	c := dial(t, addr, "viewer", "secret")
	sdp := play(t, c)
	for _, want := range []string{"m=video 0 RTP/AVP 96", "a=rtpmap:96 H264/90000", "packetization-mode=1",
		"profile-level-id=42c01f", "sprop-parameter-sets=Z0LAH9oBQA==,aM48gA=="} {
		if !strings.Contains(sdp, want) {
			t.Fatalf("SDP without %q:\n%s", want, sdp)
		}
	}
	pics <- picture(64, 48)
	au := c.accessUnit()
	if len(au) != 3 || au[0][0]&0x1f != 7 || au[1][0]&0x1f != 8 || au[2][0]&0x1f != 5 || len(au[2]) != 3001 {
		t.Fatalf("first access unit: %d units", len(au))
	}
	time.Sleep(time.Second / h264FPS)
	pics <- picture(64, 48)
	if au := c.accessUnit(); len(au) != 1 || au[0][0]&0x1f != 1 {
		t.Fatalf("second access unit: %x", au)
	}
}

// A second viewer starts on a keyframe it asked for, not on the P-frames in between.
func TestH264LaterViewerStartsOnAKeyframe(t *testing.T) {
	enc := &fakeEncoder{}
	_, addr, pics := h264Server(t, enc)
	a := dial(t, addr, "viewer", "secret")
	play(t, a)
	pics <- picture(64, 48)
	a.accessUnit()
	b := dialFrom(t, "127.0.0.2", addr, "viewer", "secret")
	play(t, b)
	time.Sleep(time.Second / h264FPS)
	pics <- picture(64, 48)
	if au := b.accessUnit(); au[len(au)-1][0]&0x1f != 5 {
		t.Fatalf("the second viewer started on unit type %d", au[len(au)-1][0]&0x1f)
	}
	if enc.keys < 2 {
		t.Fatalf("%d keyframes", enc.keys)
	}
}

// When the encoder fails, the viewers are let go, the encoder is not tried again for a while, and the
// next viewer is described and sent JPEG.
func TestH264FailureGoesBackToJPEG(t *testing.T) {
	enc := &fakeEncoder{fail: true}
	f, addr, pics := h264Server(t, enc)
	c := dial(t, addr, "viewer", "secret")
	play(t, c)
	pics <- picture(64, 48)
	deadline := time.Now().Add(5 * time.Second)
	for f.streamCodec() != codecJPEG {
		if time.Now().After(deadline) {
			t.Fatal("still H.264 after the encoder failed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	c2 := dialFrom(t, "127.0.0.3", addr, "viewer", "secret")
	if r := c2.do("DESCRIBE", c2.url); !strings.Contains(r.body, "JPEG/90000") {
		t.Fatalf("described after the failure as:\n%s", r.body)
	}
}

// ONVIF says H.264 when that is what the stream is.
func TestONVIFSaysH264(t *testing.T) {
	f := &Feature{h264OK: func() bool { return true }}
	body, ok := f.answer("GetProfiles", "", "192.0.2.10", true)
	if !ok || !strings.Contains(body, "<tt:Encoding>H264</tt:Encoding>") || !strings.Contains(body, "<tt:GovLength>24</tt:GovLength>") {
		t.Fatalf("profiles:\n%s", body)
	}
	for _, op := range []string{"GetVideoEncoderConfigurations", "GetVideoSourceConfigurations", "GetVideoEncoderConfigurationOptions"} {
		if _, ok := f.answer(op, "", "192.0.2.10", true); !ok {
			t.Errorf("%s not answered", op)
		}
	}
}

// With TECHO5_H264 naming a built helper (tools/h264/build.sh amd64), the stream goes through the real
// encoder; TECHO5_H264_DUMP names a file to write what came out to, as Annex B, for ffprobe.
func TestH264RealEncoder(t *testing.T) {
	if os.Getenv("TECHO5_H264") == "" {
		t.Skip("TECHO5_H264 names no encoder helper")
	}
	f, addr, pics, _ := server(t)
	f.h264OK = h264enc.Available
	c := dial(t, addr, "viewer", "secret")
	sdp := play(t, c)
	if !strings.Contains(sdp, "H264/90000") {
		t.Fatalf("SDP:\n%s", sdp)
	}
	var dump bytes.Buffer
	for i := 0; i < 20; i++ {
		img := picture(320, 240).(*image.RGBA)
		for y := 0; y < 240; y++ {
			for x := i * 8; x < i*8+30; x++ {
				img.Pix[img.PixOffset(x, y)] = 255
			}
		}
		pics <- img
		au := c.accessUnit()
		if i == 0 && au[0][0]&0x1f != 7 {
			t.Fatalf("the first access unit starts with unit type %d", au[0][0]&0x1f)
		}
		for _, n := range au {
			dump.Write([]byte{0, 0, 0, 1})
			dump.Write(n)
		}
	}
	if p := os.Getenv("TECHO5_H264_DUMP"); p != "" {
		if err := os.WriteFile(p, dump.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
