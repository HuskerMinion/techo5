//go:build !dot && !panel

package video

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/vdec"
)

func TestStreamDemuxArgs(t *testing.T) {
	got := StreamDemuxArgs("h264")
	want := []string{
		"-hide_banner", "-loglevel", "error",
		"-max_pixels", maxPixels,
		"-protocol_whitelist", "pipe",
		"-f", "mp4",
		"-i", "pipe:0",
		"-map", "0:v:0", "-an", "-sn", "-dn",
		"-c:v", "copy",
		"-copyts",
		"-bsf:v", "h264_mp4toannexb,extract_extradata",
		"-f", "matroska",
		"pipe:3",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("StreamDemuxArgs(h264) =\n%v\nwant:\n%v", got, want)
	}
	if slices.Contains(got, "-nostdin") {
		t.Fatal("StreamDemuxArgs must not pass -nostdin because ffmpeg reads pipe:0")
	}
	for _, forbidden := range []string{"http", "https", "tcp", "tls", "-http_proxy"} {
		if slices.Contains(got, forbidden) {
			t.Fatalf("StreamDemuxArgs must not include network arg %q", forbidden)
		}
	}
}

// offsetHW wraps fakeHW to add a large PTS offset (simulating mid-video fMP4 tfdt).
type offsetHW struct {
	*fakeHW
	offset time.Duration
}

func (o *offsetHW) Decode(au []byte, pts time.Duration, slot int) (vdec.Result, error) {
	res, err := o.fakeHW.Decode(au, pts, slot)
	if res.Has {
		res.PTS += o.offset
	}
	return res, err
}

func TestPlayStreamHardwarePipeAnchorAndNoCPUFallback(t *testing.T) {
	// Non-zero starting PTS (120s, e.g. mid-video YouTube join): wall clock anchors at the first
	// frame so frames display right away without waiting 120 seconds.
	base := &fakeHW{}
	f := hwFake(t, "5", base, nil)
	origOpen := hwOpen
	hwOpen = func(codec int, cfg []byte) (hwStream, error) {
		st, err := origOpen(codec, cfg)
		if err != nil {
			return nil, err
		}
		return &offsetHW{fakeHW: st.(*fakeHW), offset: 2 * time.Minute}, nil
	}

	var endMu sync.Mutex
	var endErr error
	var endItself bool
	ended := make(chan struct{})

	id, err := f.PlayStream(StreamRequest{
		Codec:     "h264",
		Container: "fmp4",
		Width:     854,
		Height:    480,
		FPS:       30,
		Title:     "Live Stream",
		Input:     io.NopCloser(bytes.NewReader([]byte("ftypmoovmoofmdat"))),
		OnEnd: func(_ uint64, err error, itself bool) {
			endMu.Lock()
			endErr, endItself = err, itself
			endMu.Unlock()
			close(ended)
		},
	})
	if err != nil {
		t.Fatalf("PlayStream: %v", err)
	}
	if id == 0 {
		t.Fatal("PlayStream returned id 0")
	}

	hw, sw := pump(t, f)
	<-ended
	f.runs.Wait()

	if hw == 0 || sw != 0 {
		t.Fatalf("frames hw=%d sw=%d, want hw>0 and sw==0", hw, sw)
	}
	if base.slots > 6 {
		t.Fatalf("video.stream allocated %d NV12 slots, want <= 6", base.slots)
	}
	endMu.Lock()
	gotErr, gotItself := endErr, endItself
	endMu.Unlock()
	if gotErr != nil || !gotItself {
		t.Fatalf("OnEnd = (err=%v, itself=%v), want (nil, true)", gotErr, gotItself)
	}

	// Hardware decode failure must NOT fall back to CPU ffmpeg: it must end with an error.
	h2 := &fakeHW{failAt: 2, failErr: errors.New("vdec crashed")}
	f2 := hwFake(t, "5", h2, nil)
	ended2 := make(chan struct{})
	var err2 error
	var itself2 bool
	_, err = f2.PlayStream(StreamRequest{
		Codec:     "h264",
		Container: "fmp4",
		Width:     854,
		Height:    480,
		FPS:       30,
		Input:     io.NopCloser(bytes.NewReader([]byte("ftypmoovmoofmdat"))),
		OnEnd: func(_ uint64, err error, itself bool) {
			err2, itself2 = err, itself
			close(ended2)
		},
	})
	if err != nil {
		t.Fatalf("second PlayStream: %v", err)
	}
	_, sw2 := pump(t, f2)
	<-ended2
	f2.runs.Wait()
	if sw2 != 0 {
		t.Fatalf("hardware stream fell back to CPU (%d sw frames)", sw2)
	}
	if err2 == nil || itself2 {
		t.Fatalf("OnEnd on decode failure = (err=%v, itself=%v), want (non-nil, false)", err2, itself2)
	}
	// Stream failures must NOT pollute TECHO5's Failed/Err state (so TECHO5 never flashes "This
	// video can't be played" after an add-on falls back to software decode).
	if st := f2.State(); st.Failed != 0 || st.Err != "" {
		t.Fatalf("stream failure polluted Feature.State(): %+v", st)
	}
}

func TestPlayStreamReopenKeepsPTSAnchor(t *testing.T) {
	// Mid-stream SPS/resolution change (ESTALE -> reopen) on a stream starting at tfdt = 120s must
	// keep s.hwBase = 120s instead of resetting it to 0 and freezing output for 2 minutes.
	base := &fakeHW{staleAt: []int{3}}
	f := hwFake(t, "12", base, nil)
	origOpen := hwOpen
	hwOpen = func(codec int, cfg []byte) (hwStream, error) {
		st, err := origOpen(codec, cfg)
		if err != nil {
			return nil, err
		}
		return &offsetHW{fakeHW: st.(*fakeHW), offset: 2 * time.Minute}, nil
	}

	ended := make(chan struct{})
	var endErr error
	var endItself bool
	_, err := f.PlayStream(StreamRequest{
		Codec:     "h264",
		Container: "fmp4",
		Width:     854,
		Height:    480,
		FPS:       30,
		Input:     io.NopCloser(bytes.NewReader([]byte("ftypmoovmoofmdat"))),
		OnEnd: func(_ uint64, err error, itself bool) {
			endErr, endItself = err, itself
			close(ended)
		},
	})
	if err != nil {
		t.Fatalf("PlayStream: %v", err)
	}

	// Pump with a tight deadline: if hwBase reset to 0 on reopen, frames after frame 3 would have
	// PTS >= 120s and pump would time out instead of finishing in milliseconds.
	done := make(chan struct{})
	var hw, sw int
	go func() {
		hw, sw = pump(t, f)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		f.StopID(1)
		t.Fatal("mid-stream reopen stalled playback (hwBase was reset to 0)")
	}
	<-ended
	f.runs.Wait()

	if hw == 0 || sw != 0 || base.opens < 2 {
		t.Fatalf("hw=%d sw=%d opens=%d, want hw>0 sw=0 opens>=2", hw, sw, base.opens)
	}
	if endErr != nil || !endItself {
		t.Fatalf("OnEnd = (err=%v, itself=%v), want (nil, true)", endErr, endItself)
	}
}

func TestPlayStreamIsolatedFromExternalVideoCalls(t *testing.T) {
	base := &fakeHW{}
	f := hwFake(t, "400", base, nil)
	pr, pw := io.Pipe()
	defer pw.Close()

	ended := make(chan struct{})
	var endErr error
	var endItself bool
	id, err := f.PlayStream(StreamRequest{
		Codec:     "h264",
		Container: "fmp4",
		Width:     854,
		Height:    480,
		FPS:       30,
		Input:     pr,
		OnEnd: func(_ uint64, err error, itself bool) {
			endErr, endItself = err, itself
			close(ended)
		},
	})
	if err != nil {
		t.Fatalf("PlayStream: %v", err)
	}

	// Wait for the first frame so the stream is Playing.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if st := f.State(); st.ID == id && st.Frames {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	// External Play must be refused with ErrBusy without clobbering the active stream.
	if _, err := f.Play(Request{URL: "http://198.51.100.20/a.mp4", Origin: FromHomeAssistant}); !errors.Is(err, ErrBusy) {
		t.Fatalf("external Play during stream = %v, want ErrBusy", err)
	}
	// External Pause, Covered, Stop must NOT pause or stop the active stream, and Running is false.
	f.Pause()
	f.Covered(true)
	f.Stop()
	if f.Running() {
		t.Fatal("Running() returned true for add-on video.stream")
	}
	if st := f.State(); st.ID != id || st.Phase != Playing || !st.Stream {
		t.Fatalf("external calls disturbed active stream: state = %+v", st)
	}
	select {
	case <-ended:
		t.Fatal("external Stop/Pause/Play ended the active video.stream")
	default:
	}

	// StopID(id) stops the stream cleanly.
	f.StopID(id)
	<-ended
	f.runs.Wait()
	if endErr != nil || endItself {
		t.Fatalf("StopID OnEnd = (err=%v, itself=%v), want (nil, false)", endErr, endItself)
	}
}

func TestPlayStreamRefusedWhenAllowFalseKeepsActiveVideo(t *testing.T) {
	base := &fakeHW{}
	f := hwFake(t, "400", base, nil)
	pr, pw := io.Pipe()
	defer pw.Close()

	// Install a non-stream video (as if HA started a video after preemption reclaimed the panel)
	// and also a pending DLNA ask.
	f.mu.Lock()
	existing := newSession(99, Request{URL: "http://198.51.100.20/ha.mp4", Title: "HA Video", Origin: FromHomeAssistant}, nil, f.scr, f.panelW, f.panelH)
	f.cur = existing
	f.ask = &ask{id: 100, req: Request{URL: "http://198.51.100.21/dlna.mp4", Origin: FromDLNA, From: "198.51.100.21"}, until: time.Now().Add(time.Minute)}
	f.mu.Unlock()

	_, err := f.PlayStream(StreamRequest{
		Codec:     "h264",
		Container: "fmp4",
		Width:     854,
		Height:    480,
		FPS:       30,
		Input:     pr,
		Allow:     func() bool { return false },
	})
	if err == nil {
		t.Fatal("PlayStream succeeded despite Allow() returning false")
	}

	f.mu.Lock()
	cur, pendingAsk := f.cur, f.ask
	f.mu.Unlock()
	if cur != existing || existing.ctx.Err() != nil {
		t.Fatalf("refused PlayStream disturbed active HA video: cur=%v ctxErr=%v", cur, existing.ctx.Err())
	}
	if pendingAsk == nil || pendingAsk.id != 100 {
		t.Fatalf("refused PlayStream cleared pending DLNA ask: %+v", pendingAsk)
	}
}

// A stream whose add-on takes the device's controls: Pause, Resume, Seek and Stop become commands to
// the add-on (and the stream plays on until the add-on acts), a clock's duration makes it seekable,
// and State says it has controls.
func TestPlayStreamControlsReachTheAddon(t *testing.T) {
	base := &fakeHW{}
	f := hwFake(t, "400", base, nil)
	pr, pw := io.Pipe()
	defer pw.Close()
	var mu sync.Mutex
	var got []StreamCommand
	ended := make(chan struct{})
	id, err := f.PlayStream(StreamRequest{
		Codec: "h264", Container: "fmp4", Width: 854, Height: 480, FPS: 30, Input: pr,
		OnEnd: func(uint64, error, bool) { close(ended) },
		Control: func(c StreamCommand) bool {
			mu.Lock()
			got = append(got, c)
			mu.Unlock()
			return true
		},
	})
	if err != nil {
		t.Fatalf("PlayStream: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if st := f.State(); st.ID == id && st.Frames {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if st := f.State(); !st.Stream || !st.Controls {
		t.Fatalf("state %+v, want a stream with controls", st)
	}
	// No length yet: not seekable, and a seek is refused without a command.
	if ok, known := f.Seekable(id); ok || !known {
		t.Fatalf("Seekable before a duration = %v, %v", ok, known)
	}
	if err := f.Seek(id, time.Second); !errors.Is(err, ErrNotSeekable) {
		t.Fatalf("Seek before a duration = %v", err)
	}
	if !f.StreamClock(id, 5*time.Second, 10*time.Minute, false, 1) {
		t.Fatal("StreamClock refused")
	}
	if st := f.State(); st.Dur != 10*time.Minute {
		t.Fatalf("Dur = %v, want 10m", st.Dur)
	}
	if ok, known := f.Seekable(id); !ok || !known {
		t.Fatalf("Seekable with a duration = %v, %v", ok, known)
	}
	f.Pause()
	if st := f.State(); st.Phase != Paused {
		t.Fatalf("phase after Pause = %v, want Paused at once (before the add-on's report)", st.Phase)
	}
	f.Resume()
	if st := f.State(); st.Phase != Playing {
		t.Fatalf("phase after Resume = %v, want Playing", st.Phase)
	}
	if err := f.Seek(id, 2*time.Minute); err != nil {
		t.Fatalf("Seek: %v", err)
	}
	f.Stop()
	f.Home()
	mu.Lock()
	want := []StreamCommand{{Action: StreamPause}, {Action: StreamPlay}, {Action: StreamSeek, To: 2 * time.Minute}, {Action: StreamBrowse}, {Action: StreamHome}}
	if len(got) != len(want) {
		mu.Unlock()
		t.Fatalf("commands %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			mu.Unlock()
			t.Fatalf("command %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	mu.Unlock()
	select {
	case <-ended:
		t.Fatal("a command ended the stream: the add-on does that")
	default:
	}
	f.StopID(id)
	<-ended
	f.runs.Wait()
}

// A stream stopped for a seek keeps its place until the next one: the same id, Loading, Waiting, its
// length and where it goes, its controls going to the add-on; StopID ends the wait, and so does the
// next stream.
func TestStopForSeekWaitsWithTheControls(t *testing.T) {
	base := &fakeHW{}
	f := hwFake(t, "400", base, nil)
	pr, pw := io.Pipe()
	defer pw.Close()
	ended := make(chan struct{})
	id, err := f.PlayStream(StreamRequest{
		Codec: "h264", Container: "fmp4", Width: 854, Height: 480, FPS: 30, Input: pr, Title: "A film",
		OnEnd:   func(uint64, error, bool) { close(ended) },
		Control: func(StreamCommand) bool { return true },
	})
	if err != nil {
		t.Fatalf("PlayStream: %v", err)
	}
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if st := f.State(); st.ID == id && st.Frames {
			break
		}
	}
	f.StreamClock(id, 5*time.Second, 10*time.Minute, false, 1)
	var mu sync.Mutex
	var got []StreamCommand
	f.StopForSeek(id, 7*time.Minute, func(c StreamCommand) bool {
		mu.Lock()
		got = append(got, c)
		mu.Unlock()
		return true
	})
	<-ended
	st := f.State()
	if st.ID != id || !st.Waiting || !st.Stream || !st.Controls || st.Phase != Loading || st.Frames ||
		st.Pos != 7*time.Minute || st.Dur != 10*time.Minute || st.Title != "A film" {
		t.Fatalf("waiting state %+v", st)
	}
	if fr, _, ok := f.Next(); ok || fr != nil {
		t.Fatal("a waiting video has frames")
	}
	if ok, known := f.Seekable(id); !ok || !known {
		t.Fatalf("Seekable while waiting = %v, %v", ok, known)
	}
	f.Pause()
	if st := f.State(); st.Phase != Paused || !st.Waiting || st.Frames {
		t.Fatalf("state after Pause while waiting %+v", st)
	}
	f.Resume()
	if err := f.Seek(id, 3*time.Minute); err != nil {
		t.Fatalf("Seek while waiting: %v", err)
	}
	if st := f.State(); st.Pos != 3*time.Minute {
		t.Fatalf("Pos after a seek while waiting = %v", st.Pos)
	}
	f.Stop()
	f.Home()
	mu.Lock()
	want := []StreamCommand{{Action: StreamPause}, {Action: StreamPlay}, {Action: StreamSeek, To: 3 * time.Minute}, {Action: StreamBrowse}, {Action: StreamHome}}
	if !slices.Equal(got, want) {
		mu.Unlock()
		t.Fatalf("commands while waiting %+v, want %+v", got, want)
	}
	mu.Unlock()
	f.StopID(id + 1) // another id: the wait stays
	if !f.State().Waiting {
		t.Fatal("StopID of another id ended the wait")
	}
	f.StopID(id)
	if st := f.State(); st.Active() || st.Waiting {
		t.Fatalf("state after StopID %+v, want idle", st)
	}

	// The next stream ends a wait.
	f.mu.Lock()
	f.wait = &streamWait{id: 99}
	f.mu.Unlock()
	pr2, pw2 := io.Pipe()
	defer pw2.Close()
	ended2 := make(chan struct{})
	id2, err := f.PlayStream(StreamRequest{Codec: "h264", Container: "fmp4", Width: 854, Height: 480, FPS: 30, Input: pr2,
		OnEnd: func(uint64, error, bool) { close(ended2) }})
	if err != nil {
		t.Fatalf("PlayStream: %v", err)
	}
	if st := f.State(); st.Waiting || st.ID != id2 {
		t.Fatalf("state with the next stream %+v", st)
	}
	f.StopID(id2)
	<-ended2
	f.runs.Wait()
}

// A stream that ended by itself just before its seek's stop (its input closed first) still gets its
// place kept; one of another id does not.
func TestStopForSeekAfterTheStreamEnded(t *testing.T) {
	f := &Feature{}
	f.lastStream = &streamWait{id: 5, title: "A film", dur: 10 * time.Minute}
	f.StopForSeek(6, time.Minute, func(StreamCommand) bool { return true })
	if f.State().Waiting {
		t.Fatal("another id's place was kept")
	}
	f.StopForSeek(5, 2*time.Minute, func(StreamCommand) bool { return true })
	if st := f.State(); !st.Waiting || st.ID != 5 || st.Pos != 2*time.Minute || st.Dur != 10*time.Minute || st.Title != "A film" || !st.Controls {
		t.Fatalf("state %+v, want the ended stream's place", st)
	}
}

// Frames left at a stream's end that never go out (nothing takes them: a paused add-on clock, or one
// that never reaches them) end the stream within drainStuck instead of holding the decoder forever.
func TestPlayStreamEndsWhenItsLastFramesStandStill(t *testing.T) {
	old := drainStuck
	drainStuck = 300 * time.Millisecond
	t.Cleanup(func() { drainStuck = old })
	f := hwFake(t, "5", &fakeHW{}, nil)
	ended := make(chan struct{})
	var endErr error
	var itself bool
	_, err := f.PlayStream(StreamRequest{
		Codec: "h264", Container: "fmp4", Width: 854, Height: 480, FPS: 30,
		Input: io.NopCloser(bytes.NewReader([]byte("ftypmoovmoofmdat"))),
		OnEnd: func(_ uint64, err error, it bool) {
			endErr, itself = err, it
			close(ended)
		},
	})
	if err != nil {
		t.Fatalf("PlayStream: %v", err)
	}
	// No pump: nothing ever takes a frame.
	select {
	case <-ended:
	case <-time.After(drainStuck + 3*time.Second):
		t.Fatal("the stream never ended with its last frames standing still")
	}
	f.runs.Wait()
	if endErr != nil || !itself {
		t.Fatalf("OnEnd = (err=%v, itself=%v), want (nil, true)", endErr, itself)
	}
}

// While an add-on's stream waits for its restart after a seek (StopForSeek), the panel is still the
// add-on's: an external Play is refused as during the stream, and is allowed again once the wait ends.
func TestExternalPlayRefusedDuringSeekWait(t *testing.T) {
	f := hwFake(t, "400", &fakeHW{}, nil)
	pr, pw := io.Pipe()
	defer pw.Close()
	ended := make(chan struct{})
	id, err := f.PlayStream(StreamRequest{
		Codec: "h264", Container: "fmp4", Width: 854, Height: 480, FPS: 30, Input: pr,
		OnEnd: func(uint64, error, bool) { close(ended) },
	})
	if err != nil {
		t.Fatalf("PlayStream: %v", err)
	}
	f.StopForSeek(id, time.Minute, func(StreamCommand) bool { return true })
	<-ended
	f.runs.Wait()
	if st := f.State(); !st.Waiting {
		t.Fatalf("state %+v, want waiting for the seek's stream", st)
	}
	if _, err := f.Play(Request{URL: "http://198.51.100.20/a.mp4", Origin: FromHomeAssistant}); !errors.Is(err, ErrBusy) {
		t.Fatalf("external Play during a seek wait = %v, want ErrBusy", err)
	}
	f.StopID(id)
	if st := f.State(); st.Waiting {
		t.Fatalf("wait not ended by StopID: %+v", st)
	}
}

// A demuxer that ends with nothing out (an ffmpeg without the filters, as v1.6.86 shipped) ends the stream
// with what it said, not with "EOF".
func TestPlayStreamSaysWhyTheDemuxerEnded(t *testing.T) {
	f := hwFake(t, "nofilter", &fakeHW{}, nil)
	ended := make(chan struct{})
	var endErr error
	if _, err := f.PlayStream(StreamRequest{
		Codec: "h264", Container: "fmp4", Width: 854, Height: 480, FPS: 30,
		Input: io.NopCloser(bytes.NewReader([]byte("ftypmoov"))),
		OnEnd: func(_ uint64, err error, _ bool) {
			endErr = err
			close(ended)
		},
	}); err != nil {
		t.Fatalf("PlayStream: %v", err)
	}
	<-ended
	f.runs.Wait()
	if endErr == nil || !strings.Contains(endErr.Error(), "Bitstream filter not found") {
		t.Fatalf("OnEnd err = %v, want what the demuxer said", endErr)
	}
}
