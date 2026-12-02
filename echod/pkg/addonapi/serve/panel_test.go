package serve

import (
	"bytes"
	"context"
	"io"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

type fakePanel struct {
	mu          sync.Mutex
	takes       []string
	releases    []string
	preempted   []bool
	takeErr     error
	onTake      func()
	waitRelease <-chan struct{}
	inRelease   chan struct{}
	audio       bytes.Buffer
	audioDone   chan struct{}
}

func (p *fakePanel) Take(id string, _ uint32) (addonapi.PanelLease, error) {
	p.mu.Lock()
	p.takes = append(p.takes, id)
	hook := p.onTake
	err := p.takeErr
	p.mu.Unlock()
	if hook != nil {
		hook()
	}
	if err != nil {
		return addonapi.PanelLease{}, err
	}
	return addonapi.PanelLease{
		Kind:       addonapi.PanelDRM,
		Device:     "/dev/dri/card0",
		RenderNode: "/dev/dri/renderD128",
		Connector:  "DSI-1",
		Width:      800,
		Height:     1280,
		Rotation:   270,
	}, nil
}

func (p *fakePanel) Release(id string, _ uint32, preempted bool) {
	p.mu.Lock()
	inRel := p.inRelease
	waitRel := p.waitRelease
	p.mu.Unlock()
	if inRel != nil {
		select {
		case <-inRel:
		default:
			close(inRel)
		}
	}
	if waitRel != nil {
		<-waitRel
	}
	p.mu.Lock()
	p.releases = append(p.releases, id)
	p.preempted = append(p.preempted, preempted)
	p.mu.Unlock()
}

func (p *fakePanel) AudioStream(ctx context.Context, _ string, r io.Reader) {
	buf := make([]byte, 512)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			p.mu.Lock()
			p.audio.Write(buf[:n])
			p.mu.Unlock()
		}
		if err != nil || ctx.Err() != nil {
			break
		}
	}
	p.mu.Lock()
	ch := p.audioDone
	p.mu.Unlock()
	if ch != nil {
		select {
		case <-ch:
		default:
			close(ch)
		}
	}
}

func TestPanelTakeReleaseInputAndAudio(t *testing.T) {
	r := newRig(t, everything)
	k := &sink{}
	p := &fakePanel{audioDone: make(chan struct{})}
	r.s.SetScreen(k)
	r.s.SetPanel(p)
	c := r.dial()
	ch := c.WatchPanel()

	// Unprompted panel.take is refused as busy.
	if _, err := c.PanelTake(ctx(t)); addonapi.CodeOf(err) != addonapi.CodeBusy {
		t.Fatalf("unprompted PanelTake err = %v, want busy", err)
	}

	// User tap on the add-on's tile allows panel.take once within ScreenOpenWindow.
	r.s.Asked("meals")
	lease, err := c.PanelTake(ctx(t))
	if err != nil {
		t.Fatalf("PanelTake: %v", err)
	}
	if lease.Kind != addonapi.PanelDRM || lease.Rotation != 270 || lease.AudioSocket == "" ||
		lease.AudioRate != addonapi.PanelAudioRate || lease.AudioCh != addonapi.PanelAudioChannels {
		t.Fatalf("unexpected lease: %+v", lease)
	}
	if got := r.s.PanelOwner(); got != "meals" {
		t.Fatalf("PanelOwner() = %q, want meals", got)
	}
	if awake, _ := r.d.awakeNow(); !awake {
		t.Fatal("keep-awake was not turned on by PanelTake")
	}

	ev := <-ch
	if ev.Event != addonapi.EventPanelState || !ev.State.Active {
		t.Fatalf("first panel event = %+v, want active state", ev)
	}

	// Touch and Back events stream while the panel is owned.
	if !r.s.PanelTouch("meals", 0, addonapi.PanelTouchDown, 120, 80) {
		t.Fatal("PanelTouch refused while active")
	}
	if !r.s.PanelTouch("meals", 1, addonapi.PanelTouchDown, 300, 200) {
		t.Fatal("second-finger PanelTouch refused while active")
	}
	if !r.s.PanelKey("meals", addonapi.PanelKeyBack) {
		t.Fatal("PanelKey refused while active")
	}
	ev = <-ch
	if ev.Event != addonapi.EventPanelTouch || ev.Touch.ID != 0 || ev.Touch.Phase != addonapi.PanelTouchDown || ev.Touch.X != 120 || ev.Touch.Y != 80 {
		t.Fatalf("touch event = %+v", ev)
	}
	ev = <-ch
	if ev.Event != addonapi.EventPanelTouch || ev.Touch.ID != 1 || ev.Touch.Phase != addonapi.PanelTouchDown || ev.Touch.X != 300 || ev.Touch.Y != 200 {
		t.Fatalf("second touch event = %+v", ev)
	}
	ev = <-ch
	if ev.Event != addonapi.EventPanelKey || ev.Key.Key != addonapi.PanelKeyBack {
		t.Fatalf("key event = %+v", ev)
	}

	// Stream raw S16_LE stereo PCM over audio.sock.
	aconn, err := net.Dial("unix", lease.AudioSocket)
	if err != nil {
		t.Fatalf("dial audio.sock: %v", err)
	}
	payload := bytes.Repeat([]byte{0x01, 0x02, 0x03, 0x04}, 64)
	if _, err := aconn.Write(payload); err != nil {
		t.Fatalf("write audio: %v", err)
	}
	_ = aconn.Close()
	<-p.audioDone
	p.mu.Lock()
	gotAudio := p.audio.Bytes()
	p.mu.Unlock()
	if !bytes.Equal(gotAudio, payload) {
		t.Fatalf("audio bytes = %d, want %d", len(gotAudio), len(payload))
	}

	// Voluntary release gives the panel back and clears keep-awake.
	if err := c.PanelRelease(ctx(t)); err != nil {
		t.Fatalf("PanelRelease: %v", err)
	}
	ev = <-ch
	if ev.Event != addonapi.EventPanelState || ev.State.Active || ev.State.Reason != addonapi.PanelReasonAddon {
		t.Fatalf("release event = %+v", ev)
	}
	if awake, _ := r.d.awakeNow(); awake {
		t.Fatal("keep-awake stayed on after PanelRelease")
	}
	if r.s.PanelTouch("meals", 0, addonapi.PanelTouchDown, 10, 10) {
		t.Fatal("PanelTouch succeeded after release")
	}
}

func TestPanelCapabilityPreemptionAndDisconnectCleanup(t *testing.T) {
	// Without CapPanel, panel.take is denied.
	noPanel := newRig(t, func(dir string) Grant {
		g := everything(dir)
		g.Caps = slices.DeleteFunc(slices.Clone(g.Caps), func(s string) bool { return s == addonapi.CapPanel })
		return g
	})
	noPanel.s.SetPanel(NopPanel{})
	cNo := noPanel.dial()
	if _, err := cNo.PanelTake(ctx(t)); addonapi.CodeOf(err) != addonapi.CodeDenied {
		t.Fatalf("without CapPanel: %v, want denied", err)
	}

	// Device-side preemption and disconnect cleanup both mark preempted=true and clear keep-awake.
	r := newRig(t, everything)
	r.freeze()
	p := &fakePanel{}
	r.s.SetScreen(&sink{})
	r.s.SetPanel(p)
	c := r.dial()
	ch := c.WatchPanel()

	r.s.Asked("meals")
	if _, err := c.PanelTake(ctx(t)); err != nil {
		t.Fatal(err)
	}
	<-ch // active: true

	if id := r.s.ReleasePanel("", addonapi.PanelReasonVoice); id != "meals" {
		t.Fatalf("ReleasePanel = %q, want meals", id)
	}
	ev := <-ch
	if ev.State.Active || ev.State.Reason != addonapi.PanelReasonVoice {
		t.Fatalf("preempt event = %+v", ev)
	}

	// Take again and disconnect without releasing: panelDrop reclaims automatically.
	r.advance(addonapi.ScreenOpenEvery)
	r.s.Asked("meals")
	if _, err := c.PanelTake(ctx(t)); err != nil {
		t.Fatal(err)
	}
	_ = c.Close()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && (r.s.PanelOwner() != "" || r.s.PanelReleasing()) {
		time.Sleep(10 * time.Millisecond)
	}
	if r.s.PanelOwner() != "" || r.s.PanelReleasing() {
		t.Fatal("panel stayed owned or releasing after last connection closed")
	}
	p.mu.Lock()
	rels := len(p.releases)
	preempts := append([]bool(nil), p.preempted...)
	p.mu.Unlock()
	if rels != 2 || !preempts[0] || !preempts[1] {
		t.Fatalf("releases=%d preempted=%v, want 2 true", rels, preempts)
	}
}

func TestPanelEmitBeforeReleaseMidTakeCancelAndHoldExclusion(t *testing.T) {
	r := newRig(t, everything)
	r.freeze()
	k := &sink{}
	unblockRel := make(chan struct{})
	inRel := make(chan struct{})
	p := &fakePanel{waitRelease: unblockRel, inRelease: inRel}
	r.s.SetScreen(k)
	r.s.SetPanel(p)
	c := r.dial()
	ch := c.WatchPanel()

	// 1. EventPanelState{Active: false} must arrive BEFORE p.Release finishes so the add-on's
	// compositor can close /dev/dri/card0 inside preemptGrace without getting SIGKILLed.
	r.s.Asked("meals")
	if _, err := c.PanelTake(ctx(t)); err != nil {
		t.Fatal(err)
	}
	<-ch // active: true

	relDone := make(chan string, 1)
	go func() {
		relDone <- r.s.ReleasePanel("", addonapi.PanelReasonVoice)
	}()
	<-inRel
	select {
	case ev := <-ch:
		if ev.State.Active || ev.State.Reason != addonapi.PanelReasonVoice {
			t.Fatalf("event while Release blocked = %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("panel.state{active: false} did not arrive before p.Release completed")
	}
	close(unblockRel)
	if id := <-relDone; id != "meals" {
		t.Fatalf("ReleasePanel = %q, want meals", id)
	}

	// 2. Preemption during an in-flight p.Take cancels the handoff and releases the panel cleanly.
	p.mu.Lock()
	p.waitRelease = nil
	p.inRelease = nil
	p.onTake = func() {
		if got := r.s.PanelTaking(); got != "meals" {
			t.Errorf("PanelTaking() inside Take = %q, want meals", got)
		}
		r.s.ReleasePanel("", addonapi.PanelReasonVoice)
	}
	p.mu.Unlock()
	r.advance(addonapi.ScreenOpenEvery)
	r.s.Asked("meals")
	if _, err := c.PanelTake(ctx(t)); addonapi.CodeOf(err) != addonapi.CodeBusy {
		t.Fatalf("preempted mid-take PanelTake err = %v, want busy", err)
	}
	if r.s.PanelOwner() != "" || r.s.PanelTaking() != "" {
		t.Fatalf("leftover owner=%q taking=%q", r.s.PanelOwner(), r.s.PanelTaking())
	}

	// 3. Same-add-on screen.hold and panel.take are mutually exclusive.
	p.mu.Lock()
	p.onTake = nil
	p.mu.Unlock()
	if err := c.SetScene(ctx(t), addonapi.OnPage, addonapi.Block{Type: addonapi.BlockText, Text: "hi"}); err != nil {
		t.Fatal(err)
	}
	r.advance(addonapi.ScreenOpenEvery)
	if _, err := r.s.Command(ctx(t), "meals", "next", nil, "button", false); err != nil {
		t.Fatal(err)
	}
	if err := c.HoldScreen(ctx(t)); err != nil {
		t.Fatalf("HoldScreen: %v", err)
	}
	if r.s.Holding() != "meals" {
		t.Fatalf("Holding() = %q, want meals", r.s.Holding())
	}
	r.advance(addonapi.ScreenOpenEvery)
	r.s.Asked("meals")
	if _, err := c.PanelTake(ctx(t)); err != nil {
		t.Fatalf("PanelTake over own hold: %v", err)
	}
	<-ch // active: true
	if r.s.Holding() != "" || r.s.PanelOwner() != "meals" {
		t.Fatalf("after PanelTake: holding=%q panelOwner=%q", r.s.Holding(), r.s.PanelOwner())
	}
	r.advance(addonapi.ScreenOpenEvery)
	if _, err := r.s.Command(ctx(t), "meals", "next", nil, "button", false); err != nil {
		t.Fatal(err)
	}
	if err := c.HoldScreen(ctx(t)); err != nil {
		t.Fatalf("HoldScreen over own panel: %v", err)
	}
	ev := <-ch
	if ev.State.Active || r.s.PanelOwner() != "" || r.s.Holding() != "meals" {
		t.Fatalf("after HoldScreen: ev=%+v panelOwner=%q holding=%q", ev, r.s.PanelOwner(), r.s.Holding())
	}
}

func TestPanelTakeFromVoiceCommandRetriesCleanlyAfterTurnEnds(t *testing.T) {
	r := newRig(t, everything)
	r.freeze()
	p := &fakePanel{takeErr: addonapi.Errorf(addonapi.CodeBusy, "the screen is busy (voice)")}
	r.s.SetScreen(&sink{})
	r.s.SetPanel(p)
	c := r.dial()
	ch := c.WatchPanel()

	// Voice turn is thinking when Home Assistant triggers an add-on command ("open YouTube").
	r.s.Voice(addonapi.VoiceEvent{State: addonapi.VoiceThinking})
	if _, err := r.s.Command(ctx(t), "meals", "next", nil, "voice", false); err != nil {
		t.Fatal(err)
	}
	r.s.Voice(addonapi.VoiceEvent{State: addonapi.VoiceReplying, Reply: "Opening YouTube."})

	// Retrying panel.take every 800 ms across an 8s spoken reply (> 5s ScreenOpenWindow and > 3 burst)
	// returns CodeBusy each time without consuming the ask window, spending rate tokens, or striking.
	for i := range 10 {
		if _, err := c.PanelTake(ctx(t)); addonapi.CodeOf(err) != addonapi.CodeBusy {
			t.Fatalf("retry %d during voice turn: err = %v, want busy", i, err)
		}
		r.advance(800 * time.Millisecond)
	}

	// Once the voice turn returns to idle, a fresh 5s window opens from idle and the next retry succeeds.
	p.mu.Lock()
	p.takeErr = nil
	p.mu.Unlock()
	r.s.Voice(addonapi.VoiceEvent{State: addonapi.VoiceIdle})
	r.advance(300 * time.Millisecond)

	lease, err := c.PanelTake(ctx(t))
	if err != nil || lease.Kind != addonapi.PanelDRM {
		t.Fatalf("PanelTake after VoiceIdle: lease=%+v err=%v", lease, err)
	}
	ev := <-ch
	if !ev.State.Active {
		t.Fatalf("expected active panel.state, got %+v", ev)
	}

	// Releasing and trying again without a new ask is refused: the successful take consumed askedAt.
	if err := c.PanelRelease(ctx(t)); err != nil {
		t.Fatalf("PanelRelease: %v", err)
	}
	<-ch // active: false
	r.advance(addonapi.ScreenOpenEvery)
	if _, err := c.PanelTake(ctx(t)); addonapi.CodeOf(err) != addonapi.CodeBusy {
		t.Fatalf("second PanelTake without new ask: err = %v, want busy", err)
	}
}
