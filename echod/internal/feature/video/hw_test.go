//go:build !dot && !panel

package video

import (
	"bytes"
	"errors"
	"image"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/gpu"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/vdec"
)

type fakeHW struct {
	mu        sync.Mutex
	decodes   int
	failAt    int // the decode (1-based) that fails with failErr
	failErr   error
	staleAt   []int         // decodes (1-based) refused as a changed picture, besides failAt
	empty     []int         // decodes (1-based) taken with no picture out
	bigPic    bool          // the pictures of a reopened stream are past 1080p
	hangClose chan struct{} // when set, Close waits on it (or on Abort)
	aborted   bool
	closes    int
	opens     int
	cfgs      [][]byte
	slots     int
}

func (f *fakeHW) Picture() vdec.Picture {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.bigPic && f.opens > 1 {
		return vdec.Picture{W: 2560, H: 1440, BufW: 2560, BufH: 1440}
	}
	return vdec.Picture{W: 1280, H: 720, BufW: 1280, BufH: 736}
}
func (f *fakeHW) Attach(halve bool, k, bytes int) ([]*vdec.Slot, int, int, error) {
	f.mu.Lock()
	f.slots = k
	f.mu.Unlock()
	var out []*vdec.Slot
	for i := 0; i < k; i++ {
		out = append(out, &vdec.Slot{Index: i, Mem: make([]byte, bytes)})
	}
	w, h := 1280, 720
	if halve {
		w, h = 640, 360
	}
	return out, w, h, nil
}
func (f *fakeHW) Decode(au []byte, pts time.Duration, slot int) (vdec.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.decodes++
	if f.failAt == f.decodes {
		return vdec.Result{}, f.failErr
	}
	if slices.Contains(f.staleAt, f.decodes) {
		return vdec.Result{}, syscall.ESTALE
	}
	if slices.Contains(f.empty, f.decodes) {
		return vdec.Result{}, nil
	}
	return vdec.Result{Has: true, PTS: pts}, nil
}
func (f *fakeHW) Drain(int, bool) (vdec.Result, error) { return vdec.Result{}, nil }
func (f *fakeHW) Close() {
	f.mu.Lock()
	f.closes++
	h := f.hangClose
	f.mu.Unlock()
	if h != nil {
		<-h
	}
}
func (f *fakeHW) Abort(error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.hangClose != nil && !f.aborted {
		f.aborted = true
		close(f.hangClose)
	}
}

// hwFake installs the fake helper and a ready GPU, with the fake ffmpeg making mkv packets.
func hwFake(t *testing.T, packets string, h *fakeHW, openErr error) *Feature {
	t.Helper()
	savedO, savedC, savedP, savedG := hwOpen, hwCaps, hwProbe, gpuUp
	t.Cleanup(func() { hwOpen, hwCaps, hwProbe, gpuUp = savedO, savedC, savedP, savedG })
	hwOpen = func(codec int, cfg []byte) (hwStream, error) {
		if openErr != nil {
			return nil, openErr
		}
		h.mu.Lock()
		h.opens++
		h.cfgs = append(h.cfgs, cfg)
		h.mu.Unlock()
		return h, nil
	}
	hwCaps = func() (vdec.Caps, error) { return vdec.Caps{Chip: 19, Codecs: 3, MaxW: 1920, MaxH: 1088}, nil }
	hwProbe = func() bool { return true }
	gpuUp = func() bool { return true }
	f := fake(t, 40, false)
	decoderEnv = append(decoderEnv, "TECHO5_FAKE_MKV="+packets)
	return f
}

// pump takes frames as the screen would until the player is idle, returning whether any was hardware's.
func pump(t *testing.T, f *Feature) (hw, sw int) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	started := false
	for time.Now().Before(deadline) {
		fr, _, _ := f.Next()
		if fr != nil {
			if fr.NV12 != nil {
				hw++
			} else {
				sw++
			}
			f.Done(fr)
			continue
		}
		st := f.State()
		if st.Phase != Idle {
			started = true
		}
		if started && st.Phase == Idle {
			return
		}
		time.Sleep(3 * time.Millisecond)
	}
	t.Fatal("never ended")
	return
}

func TestHWGate(t *testing.T) {
	caps := vdec.Caps{Codecs: 3, MaxW: 1920, MaxH: 1088}
	hwProbe = func() bool { return true }
	t.Cleanup(func() { hwProbe = func() bool { return false } })
	ok := Info{VideoCodec: "h264", Profile: "High", PixFmt: "yuv420p", Width: 1920, Height: 1080, FPS: 30}
	if !hwEligible(ok, true, false, caps) {
		t.Fatal("a plain 1080p30 H.264 is refused")
	}
	for name, c := range map[string]func(*Info) (bool, bool){
		"no GPU":      func(i *Info) (bool, bool) { return false, false },
		"noHW":        func(i *Info) (bool, bool) { return true, true },
		"10-bit":      func(i *Info) (bool, bool) { i.PixFmt = "yuv420p10le"; return true, false },
		"interlaced":  func(i *Info) (bool, bool) { i.Interlaced = true; return true, false },
		"rotated":     func(i *Info) (bool, bool) { i.Rotation = -90; return true, false },
		"vp9":         func(i *Info) (bool, bool) { i.VideoCodec = "vp9"; return true, false },
		"High 10":     func(i *Info) (bool, bool) { i.Profile = "High 10"; return true, false },
		"4K":          func(i *Info) (bool, bool) { i.Width, i.Height = 3840, 2160; return true, false },
		"too small":   func(i *Info) (bool, bool) { i.Width, i.Height = 32, 32; return true, false },
		"1080p60":     func(i *Info) (bool, bool) { i.FPS = 60; return true, false },
		"HEVC Main10": func(i *Info) (bool, bool) { i.VideoCodec, i.Profile = "hevc", "Main 10"; return true, false },
	} {
		i := ok
		gpuUp, noHW := c(&i)
		if hwEligible(i, gpuUp, noHW, caps) {
			t.Errorf("%s: taken", name)
		}
	}
	i := ok
	i.VideoCodec, i.Profile = "hevc", "Main"
	if !hwEligible(i, true, false, caps) {
		t.Error("HEVC Main refused")
	}
	if hwEligible(i, true, false, vdec.Caps{Codecs: 1, MaxW: 1920, MaxH: 1088}) {
		t.Error("HEVC taken by a decoder without it")
	}
}

func TestHWPlaysAndShowsNV12(t *testing.T) {
	h := &fakeHW{}
	f := hwFake(t, "30", h, nil)
	if _, err := f.Play(Request{URL: "http://198.51.100.20/a.mp4"}); err != nil {
		t.Fatal(err)
	}
	hw, sw := pump(t, f)
	if hw == 0 || sw != 0 {
		t.Errorf("hardware frames %d, cores %d", hw, sw)
	}
	if h.closes != 1 || !bytes.HasPrefix(h.cfgs[0], startCode) {
		t.Errorf("closes %d cfg %x", h.closes, h.cfgs[0])
	}
	if st := f.State(); st.Err != "" {
		t.Error(st.Err)
	}
}

func TestHWFailsBeforeTheFirstFrameThenCores(t *testing.T) {
	for name, tc := range map[string]struct {
		packets string
		h       *fakeHW
		open    error
	}{
		"open refused":  {"30", &fakeHW{}, syscall.EIO},
		"decode fails":  {"30", &fakeHW{failAt: 1, failErr: syscall.EIO}, nil},
		"not matroska":  {"garbage", &fakeHW{}, nil},
		"helper broken": {"30", &fakeHW{}, errors.New("vdec: no reply in time")},
	} {
		t.Run(name, func(t *testing.T) {
			f := hwFake(t, tc.packets, tc.h, tc.open)
			if _, err := f.Play(Request{URL: "http://198.51.100.20/a.mp4"}); err != nil {
				t.Fatal(err)
			}
			hw, sw := pump(t, f)
			if hw != 0 || sw == 0 {
				t.Errorf("hardware %d, cores %d", hw, sw)
			}
			if st := f.State(); st.Err != "" || st.Failed != 0 {
				t.Errorf("an error showed: %+v", st)
			}
		})
	}
}

func TestHWFailsMidStreamThenCoresWithNoError(t *testing.T) {
	h := &fakeHW{failAt: 6, failErr: syscall.EIO}
	f := hwFake(t, "30", h, nil)
	id, err := f.Play(Request{URL: "http://198.51.100.20/a.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	hw, sw := pump(t, f)
	if sw == 0 {
		t.Errorf("hardware %d, cores %d: want cores after", hw, sw)
	}
	if st := f.State(); st.Err != "" || st.Failed != 0 || st.Ended != id {
		t.Errorf("state %+v", st)
	}
	if h.closes != 1 {
		t.Errorf("the stream was closed %d times", h.closes)
	}
}

func TestHWReopensOnceWhenThePictureChanges(t *testing.T) {
	h := &fakeHW{failAt: 5, failErr: syscall.ESTALE}
	f := hwFake(t, "30", h, nil)
	if _, err := f.Play(Request{URL: "http://198.51.100.20/a.mp4"}); err != nil {
		t.Fatal(err)
	}
	hw, sw := pump(t, f)
	if sw != 0 || hw == 0 || h.opens != 2 {
		t.Errorf("hardware %d, cores %d, opens %d", hw, sw, h.opens)
	}
	if !bytes.HasPrefix(h.cfgs[1], startCode) || h.cfgs[1][4] != 0x67 {
		t.Errorf("reopened with %x", h.cfgs[1])
	}
}

// An adaptive stream steps up and then down again: a new stream at each change, all on the hardware.
func TestHWReopensAtEachPictureChange(t *testing.T) {
	h := &fakeHW{staleAt: []int{5, 12}}
	f := hwFake(t, "30", h, nil)
	id, err := f.Play(Request{URL: "http://198.51.100.20/a.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	hw, sw := pump(t, f)
	if sw != 0 || hw == 0 || h.opens != 3 || h.closes != 3 {
		t.Errorf("hardware %d, cores %d, opens %d, closes %d: want 3 opens and closes, no cores", hw, sw, h.opens, h.closes)
	}
	for i, c := range h.cfgs {
		if !bytes.HasPrefix(c, startCode) {
			t.Errorf("open %d with %x", i, c)
		}
	}
	if st := f.State(); st.Err != "" || st.Failed != 0 || st.Ended != id {
		t.Errorf("state %+v", st)
	}
}

// A new stream that takes access units but makes no picture before the picture changes again is not
// reopened a third time: the cores take it.
func TestHWReopenNeedsAFrameFromTheLastStream(t *testing.T) {
	h := &fakeHW{staleAt: []int{5, 9}, empty: []int{6, 7, 8}}
	f := hwFake(t, "30", h, nil)
	if _, err := f.Play(Request{URL: "http://198.51.100.20/a.mp4"}); err != nil {
		t.Fatal(err)
	}
	_, sw := pump(t, f)
	if sw == 0 || h.opens != 2 {
		t.Errorf("cores %d, opens %d: want 2 opens, then the cores", sw, h.opens)
	}
}

// A new stream that is refused at once, as the old one was, is not reopened again: the cores take it.
func TestHWReopenRefusedAtOnceGoesToTheCores(t *testing.T) {
	h := &fakeHW{staleAt: []int{5, 6}}
	f := hwFake(t, "30", h, nil)
	id, err := f.Play(Request{URL: "http://198.51.100.20/a.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	hw, sw := pump(t, f)
	if sw == 0 || h.opens != 2 {
		t.Errorf("hardware %d, cores %d, opens %d: want 2 opens, then the cores", hw, sw, h.opens)
	}
	if st := f.State(); st.Err != "" || st.Failed != 0 || st.Ended != id {
		t.Errorf("state %+v", st)
	}
}

// A reopened stream whose picture is past what the decoder takes goes to the cores, not to the hardware.
func TestHWReopenPastTheDecodersSizeGoesToTheCores(t *testing.T) {
	h := &fakeHW{staleAt: []int{5}, bigPic: true}
	f := hwFake(t, "30", h, nil)
	if _, err := f.Play(Request{URL: "http://198.51.100.20/a.mp4"}); err != nil {
		t.Fatal(err)
	}
	if _, sw := pump(t, f); sw == 0 || h.opens != 2 {
		t.Errorf("cores %d, opens %d: want the cores after the reopen", sw, h.opens)
	}
}

// A decoder that hangs in its close once the video is stopped is aborted by the stuck watch, which is
// still running through the close, rather than holding the one stream for ever.
func TestHWCloseThatHangsIsAborted(t *testing.T) {
	saved := stuckGrace.Swap(int64(50 * time.Millisecond))
	t.Cleanup(func() { stuckGrace.Store(saved) })
	h := &fakeHW{hangClose: make(chan struct{})}
	f := hwFake(t, "400", h, nil)
	if _, err := f.Play(Request{URL: "http://198.51.100.20/a.mp4"}); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if fr, _, _ := f.Next(); fr != nil {
			f.Done(fr)
			break
		}
	}
	f.Stop()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		h.mu.Lock()
		done := h.aborted
		h.mu.Unlock()
		if done {
			return
		}
	}
	h.Abort(nil) // let the test end
	t.Fatal("the close that hung was never aborted")
}

func TestParamNALs(t *testing.T) {
	au := []byte{0, 0, 0, 1, 0x09, 0xF0, 0, 0, 1, 0x67, 1, 2, 0, 0, 0, 1, 0x68, 9, 0, 0, 1, 0x65, 8, 8}
	want := []byte{0, 0, 0, 1, 0x67, 1, 2, 0, 0, 0, 1, 0x68, 9}
	if got := paramNALs(vdec.H264, au); !bytes.Equal(got, want) {
		t.Errorf("%x", got)
	}
	hev := []byte{0, 0, 0, 1, 0x40, 1, 0, 0, 1, 0x42, 1, 0, 0, 1, 0x44, 1, 0, 0, 1, 0x26, 1}
	if got := paramNALs(vdec.HEVC, hev); !bytes.Equal(got, []byte{0, 0, 0, 1, 0x40, 1, 0, 0, 0, 1, 0x42, 1, 0, 0, 0, 1, 0x44, 1}) {
		t.Errorf("%x", got)
	}
	if paramNALs(vdec.H264, []byte{1, 2, 3}) != nil {
		t.Error("parameter sets out of nothing")
	}
}

// The picture's queue holds ten seconds, by the frame rate, and no more than its share of memory; one that
// does not say its rates is given what a 1080p film may need. A video with no sound has nothing to wait for.
func TestThePicturesQueue(t *testing.T) {
	for _, tc := range []struct {
		fps  float64
		rate int
		want int
	}{
		{24, 5_000_000, 240},
		{59.94, 5_000_000, 600},
		{24, 80_000_000, 61},
		{24, 0, 240},
		{30, 0, 300},
		{0, 0, 600},
		{240, 1000, 600},
		{1, 900_000_000, 8},
	} {
		if got := pictureQueue(Info{FPS: tc.fps, BitRate: tc.rate}); got != tc.want {
			t.Errorf("at %v frames and %d bits a second: %d pictures, want %d", tc.fps, tc.rate, got, tc.want)
		}
	}
	d := Decoding{URL: "http://198.51.100.20/a.ts", Info: Info{VideoCodec: "h264", FPS: 24, BitRate: 5_000_000}}
	if a := strings.Join(DemuxArgs(d), " "); !strings.Contains(a, "-dn -thread_queue_size 240 -c:v copy") {
		t.Errorf("no queue for the picture in %s", a)
	}
	d.Info.AudioIndex = -1
	if a := strings.Join(DemuxArgs(d), " "); strings.Contains(a, "-thread_queue_size") {
		t.Errorf("a queue with no sound to wait for in %s", a)
	}
}

func TestDemuxArgs(t *testing.T) {
	d := Decoding{URL: "http://198.51.100.20/a.mp4", Info: Info{VideoCodec: "hevc", VideoIndex: 0, AudioIndex: 0}, Start: 90 * time.Second}
	a := strings.Join(DemuxArgs(d), " ")
	for _, want := range []string{"-c:v copy", "-bsf:v hevc_mp4toannexb,extract_extradata", "-f matroska pipe:3", "-copyts", "aresample=48000,aresample=48000:async=1:first_pts=4320000", "-f s16le pipe:1"} {
		if !strings.Contains(a, want) {
			t.Errorf("missing %q in %s", want, a)
		}
	}
	d.Start = 0
	a = strings.Join(DemuxArgs(d), " ")
	if strings.Contains(a, "-copyts") || !strings.Contains(a, soundFilter) {
		t.Errorf("no seek, but %s", a)
	}
	if strings.Join(DecodeArgs(d), " ") == a {
		t.Error("the same")
	}
}

func TestColorAndVariantChoice(t *testing.T) {
	if b, full := colorOf("tv, bt709, progressive", "yuv420p", 480); !b || full {
		t.Error("tagged bt709")
	}
	if b, _ := colorOf("", "yuv420p", 480); b {
		t.Error("untagged SD is 601")
	}
	if b, _ := colorOf("", "yuv420p", 1080); !b {
		t.Error("untagged HD is 709")
	}
	if _, full := colorOf("pc", "yuvj420p", 720); !full {
		t.Error("full range")
	}
	two := "  Stream #0:0: Video: vp9 (Profile 0), yuv420p(tv, progressive), 1280x720, 30 fps\n  Stream #0:1: Video: h264 (High), yuv420p(tv, progressive), 854x480, 30 fps\n"
	hwProbe = func() bool { return true }
	t.Cleanup(func() { hwProbe = func() bool { return false } })
	savedV := decodesVPx
	decodesVPx = func() bool { return true }
	t.Cleanup(func() { decodesVPx = savedV })
	if i, err := ParseProbe(two); err != nil || i.VideoCodec != "h264" {
		t.Errorf("with the hardware: %v %v", i.VideoCodec, err)
	}
	hwProbe = func() bool { return false }
	if i, err := ParseProbe(two); err != nil || i.VideoCodec != "vp9" {
		t.Errorf("without: %v %v", i.VideoCodec, err)
	}
}

func TestPaintNV12(t *testing.T) {
	m := gpu.MM21{BufW: 4, BufH: 2, Crop: image.Rect(0, 0, 4, 2), Dst: image.Rect(2, 1, 6, 3), Linear: true}
	pix := []byte{16, 16, 235, 235, 16, 16, 235, 235, 128, 128, 128, 128}
	img := image.NewRGBA(image.Rect(0, 0, 8, 4))
	PaintNV12(img, &Frame{Pix: pix, NV12: &m})
	if p := img.RGBAAt(2, 1); p.R != 0 || p.A != 255 {
		t.Errorf("black %v", p)
	}
	if p := img.RGBAAt(5, 2); p.R != 255 || p.G != 255 {
		t.Errorf("white %v", p)
	}
	if p := img.RGBAAt(0, 0); p.A != 0 {
		t.Errorf("outside the destination %v", p)
	}
}

// A 44.1 kHz source seeked to 60 s: the sound comes out as the rest of the file, not padded with a minute
// of silence (first_pts in the wrong rate would be).
func TestSeekedSoundOfAnOddRate(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	src := filepath.Join(t.TempDir(), "a.mka")
	if out, err := exec.Command(ff, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=44100:duration=64",
		"-c:a", "flac", src).CombinedOutput(); err != nil {
		t.Skipf("%v %s", err, out)
	}
	out, err := exec.Command(ff, "-hide_banner", "-loglevel", "error", "-ss", "60", "-copyts", "-start_at_zero", "-i", src, "-vn",
		"-af", seekSound(60*time.Second), "-ac", "2", "-ar", "48000", "-f", "s16le", "pipe:1").Output()
	if err != nil {
		t.Fatal(err)
	}
	secs := float64(len(out)) / (48000 * 4)
	if secs < 3.5 || secs > 4.5 {
		t.Errorf("%.2f seconds of sound after a seek to 60 of 64", secs)
	}
	// And it starts with the tone, not silence.
	var peak int
	for i := 0; i+1 < 4000 && i+1 < len(out); i += 2 {
		v := int(int16(uint16(out[i]) | uint16(out[i+1])<<8))
		peak = max(peak, v, -v)
	}
	if peak < 1000 {
		t.Errorf("starts with silence (peak %d)", peak)
	}
}

func TestHWSilentDemuxerFallsBackToTheCores(t *testing.T) {
	h := &fakeHW{}
	f := hwFake(t, "silent", h, nil)
	saved := hwStartWithin
	hwStartWithin = 300 * time.Millisecond
	t.Cleanup(func() { hwStartWithin = saved })
	if _, err := f.Play(Request{URL: "http://198.51.100.20/a.mp4"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	sw := 0
	for sw == 0 && time.Now().Before(deadline) {
		if fr, _, _ := f.Next(); fr != nil {
			if fr.NV12 == nil {
				sw++
			}
			f.Done(fr)
		}
		time.Sleep(3 * time.Millisecond)
	}
	if sw == 0 {
		t.Fatal("no frame from the cores after the hardware path timed out")
	}
	if st := f.State(); st.Err != "" {
		t.Error(st.Err)
	}
}

func testSession(t *testing.T) *session {
	s := newSession(1, Request{}, &url.URL{Scheme: "http", Host: "198.51.100.1"}, Screen{W: 16, H: 8}, 8, 16)
	s.changed = func() {}
	return s
}

// After a reopen the old stream's frames still queued count against the new one's: no new buffer is
// made while the queue is full, one is once a frame was taken off it.
func TestQueuedOldFramesHoldBackNewBuffers(t *testing.T) {
	s := testSession(t)
	s.gen, s.most, s.made = 1, 2, 0
	s.ready = []*Frame{{gen: 0}, {gen: 0}}
	s.lastMove = time.Now() // the clock moves: no stuck-clock drop
	made := 0
	s.newFrame = func() *Frame { made++; return &Frame{gen: 1} }
	got := make(chan *Frame, 1)
	go func() { got <- s.buffer() }()
	select {
	case fr := <-got:
		t.Fatalf("a new buffer with the queue full: %+v", fr)
	case <-time.After(200 * time.Millisecond):
	}
	s.mu.Lock()
	s.ready[0] = nil
	s.ready = s.ready[1:]
	s.cond.Broadcast()
	s.mu.Unlock()
	select {
	case fr := <-got:
		if fr == nil || made != 1 {
			t.Errorf("buffer %v, made %d", fr, made)
		}
	case <-time.After(2 * time.Second):
		s.cancel()
		t.Fatal("no buffer once the queue had room")
	}
}

// After a reopen, a frame of the old stream is never a buffer for the new one, not even by the stuck-clock
// drop that takes the oldest ready frame.
func TestOldGenerationFramesAreNotBuffers(t *testing.T) {
	s := testSession(t)
	s.gen, s.most, s.made = 1, 1, 1
	s.ready = []*Frame{{gen: 0, slot: &vdec.Slot{Index: 7}}}
	s.lastMove = time.Now().Add(-time.Hour)
	go func() { time.Sleep(300 * time.Millisecond); s.cancel() }()
	if fr := s.buffer(); fr != nil {
		t.Fatalf("got a buffer: gen %d slot %d", fr.gen, fr.slot.Index)
	}
	if len(s.ready) != 0 {
		t.Error("the old frame stayed queued")
	}
	// And the frame given back late by the screen is not reused either.
	s.recycleLocked(&Frame{gen: 0})
	if len(s.free) != 0 {
		t.Error("an old frame went to the free list")
	}
}

// A session stopped before its first frame starts no sound track.
func TestNoSoundTrackAfterStop(t *testing.T) {
	s := testSession(t)
	s.sound = true
	s.cancel()
	r := &hwRun{s: s, stats: time.NewTicker(time.Hour)}
	defer r.stats.Stop()
	r.publish(&Frame{}, 0)
	if s.sound0() != nil {
		t.Error("a sound source was made for a stopped session")
	}
}

func TestHoldReaderEndsOnClose(t *testing.T) {
	pr, pw, _ := os.Pipe()
	h := newHold(pr, 1)
	go func() { // more than the queue holds
		for i := 0; i < 5; i++ {
			pw.Write(make([]byte, 100))
			time.Sleep(10 * time.Millisecond)
		}
	}()
	time.Sleep(100 * time.Millisecond)
	h.Close()
	select {
	case <-h.quit:
	default:
		t.Fatal("quit not closed")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := <-h.ch; !ok {
			return // the reader goroutine ended and closed the queue
		}
	}
	t.Error("the hold's reader did not end")
}

// A live stream's sound is queued ahead as its picture is, so a stall of its server is not heard at once; one
// with a length is not.
func TestDemuxArgsLiveSoundQueue(t *testing.T) {
	d := Decoding{URL: "http://198.51.100.20/live.m3u8", Info: Info{Width: 1280, Height: 720, FPS: 25, VideoCodec: "h264"}}
	want := "-ar 48000 -thread_queue_size " + strconv.Itoa(liveSoundQueue) + " -f s16le pipe:1"
	if a := strings.Join(DemuxArgs(d), " "); !strings.Contains(a, want) {
		t.Errorf("live: %s", a)
	}
	d.Info.Duration = time.Minute
	if a := strings.Join(DemuxArgs(d), " "); !strings.Contains(a, "-ar 48000 -f s16le pipe:1") {
		t.Errorf("with a length: %s", a)
	}
}
