package serve

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// volumeSink records what the server asks of the speaker's volume.
type volumeSink struct {
	mu    sync.Mutex
	level []int
	muted []bool
	order []string
	saves int
	hold  chan struct{} // when set, SetLevel waits for it
	held  chan struct{} // told when SetLevel starts waiting
}

func (k *volumeSink) SetLevel(percent int) {
	if k.hold != nil {
		k.held <- struct{}{}
		<-k.hold
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.level = append(k.level, percent)
	k.order = append(k.order, fmt.Sprintf("level %d", percent))
}

func (k *volumeSink) Save() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.saves++
}

func (k *volumeSink) saved() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.saves
}

func (k *volumeSink) SetMuted(muted bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.muted = append(k.muted, muted)
	k.order = append(k.order, fmt.Sprintf("muted %v", muted))
}

func (k *volumeSink) calls() (level []int, muted []bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return append([]int(nil), k.level...), append([]bool(nil), k.muted...)
}

// volume.set sets the level and the mute, each alone or both, and nothing else.
func TestVolumeSetReachesSpeaker(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapVolumeSet))
	sink := &volumeSink{}
	r.s.SetVolume(sink)
	c := r.dial()

	if err := c.SetVolume(ctx(t), 40); err != nil {
		t.Fatalf("SetVolume: %v", err)
	}
	if err := c.SetMuted(ctx(t), true); err != nil {
		t.Fatalf("SetMuted: %v", err)
	}
	// Level 0 is a level, not a mute, and both in one call are both set.
	zero, off := 0, false
	if err := c.Call(ctx(t), addonapi.OpVolumeSet, addonapi.VolumeSet{Level: &zero, Muted: &off}, nil); err != nil {
		t.Fatalf("level and muted: %v", err)
	}
	level, muted := sink.calls()
	if len(level) != 2 || level[0] != 40 || level[1] != 0 {
		t.Errorf("levels = %v, want [40 0]", level)
	}
	if len(muted) != 2 || !muted[0] || muted[1] {
		t.Errorf("mutes = %v, want [true false]", muted)
	}
}

// volume.set refuses a level out of range and a request that sets nothing, and touches nothing then.
func TestVolumeSetRefusesBadRequests(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapVolumeSet))
	sink := &volumeSink{}
	r.s.SetVolume(sink)
	c := r.dial()

	low, high := -1, 101
	for name, req := range map[string]any{
		"below 0":      addonapi.VolumeSet{Level: &low},
		"above 100":    addonapi.VolumeSet{Level: &high},
		"nothing":      addonapi.VolumeSet{},
		"unknown":      map[string]any{"level": 10, "loud": true},
		"not a number": map[string]any{"level": "loud"},
	} {
		if err := c.Call(ctx(t), addonapi.OpVolumeSet, req, nil); code(err) != addonapi.CodeBadRequest {
			t.Errorf("%s: err=%v, want CodeBadRequest", name, err)
		}
	}
	if err := c.SetVolume(ctx(t), 101); code(err) != addonapi.CodeBadRequest {
		t.Errorf("SetVolume(101): err=%v, want CodeBadRequest", err)
	}
	if level, muted := sink.calls(); len(level) != 0 || len(muted) != 0 {
		t.Errorf("a refused request reached the speaker: %v %v", level, muted)
	}
}

// An add-on without volume.set is refused, and one with it on a device that has no volume sink is told
// so.
func TestVolumeSetNeedsCapabilityAndSink(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapTimers))
	sink := &volumeSink{}
	r.s.SetVolume(sink)
	c := r.dial()
	if err := c.SetVolume(ctx(t), 40); code(err) != addonapi.CodeDenied {
		t.Errorf("without volume.set: err=%v, want CodeDenied", err)
	}
	if level, muted := sink.calls(); len(level) != 0 || len(muted) != 0 {
		t.Errorf("an add-on without volume.set reached the speaker: %v %v", level, muted)
	}

	r = newRig(t, voiceGrant(addonapi.CapVolumeSet))
	c = r.dial()
	if err := c.SetVolume(ctx(t), 40); code(err) != addonapi.CodeUnavailable {
		t.Errorf("with no sink: err=%v, want CodeUnavailable", err)
	}
}

// A mute goes to the speaker before the level sent with it, and an unmute after.
func TestVolumeSetMutesBeforeTheLevel(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapVolumeSet))
	sink := &volumeSink{}
	r.s.SetVolume(sink)
	c := r.dial()
	on, off, level := true, false, 80
	for _, req := range []addonapi.VolumeSet{{Level: &level, Muted: &on}, {Level: &level, Muted: &off}} {
		if err := c.Call(ctx(t), addonapi.OpVolumeSet, req, nil); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"muted true", "level 80", "level 80", "muted false"}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if !slices.Equal(sink.order, want) {
		t.Errorf("sink calls %q, want %q", sink.order, want)
	}
}

// A second volume.set does not reach the speaker while an earlier one is still in it.
func TestVolumeSetCallsAreSerialized(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapVolumeSet))
	sink := &volumeSink{hold: make(chan struct{}), held: make(chan struct{}, 1)}
	r.s.SetVolume(sink)
	c1, c2 := r.dial(), r.dial()
	first, second := make(chan error, 1), make(chan error, 1)
	cx := ctx(t)
	go func() { first <- c1.SetVolume(cx, 40) }()
	<-sink.held
	go func() { second <- c2.SetMuted(cx, true) }()
	select {
	case err := <-second:
		t.Errorf("the second request went through beside the first: %v", err)
		second <- err
	case <-time.After(200 * time.Millisecond):
	}
	close(sink.hold)
	for _, ch := range []chan error{first, second} {
		if err := <-ch; err != nil {
			t.Fatal(err)
		}
	}
}

// volume.set is rate-limited per add-on, and going past the limit is a strike.
func TestVolumeSetRateLimit(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapVolumeSet))
	r.freeze()
	sink := &volumeSink{}
	r.s.SetVolume(sink)
	c := r.dial()
	for i := range addonapi.VolumeSetBurst {
		if err := c.SetVolume(ctx(t), i); err != nil {
			t.Fatalf("volume.set #%d within the burst: %v", i+1, err)
		}
	}
	if err := c.SetVolume(ctx(t), 50); code(err) != addonapi.CodeRateLimited {
		t.Fatalf("volume.set past the burst: err=%v, want CodeRateLimited", err)
	}
	r.s.mu.Lock()
	strikes := len(r.s.addons["meals"].strikes)
	r.s.mu.Unlock()
	if strikes != 1 {
		t.Errorf("%d strikes, want 1", strikes)
	}
	if level, _ := sink.calls(); len(level) != addonapi.VolumeSetBurst {
		t.Errorf("%d levels reached the speaker, want %d", len(level), addonapi.VolumeSetBurst)
	}
	r.advance(time.Second)
	if err := c.SetVolume(ctx(t), 50); err != nil {
		t.Errorf("a second later: %v", err)
	}
}

// An add-on that goes leaves no level unsaved.
func TestVolumeSavedWhenAddonDisconnects(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapVolumeSet))
	sink := &volumeSink{}
	r.s.SetVolume(sink)
	c := r.dial()
	if err := c.SetVolume(ctx(t), 40); err != nil {
		t.Fatalf("SetVolume: %v", err)
	}
	if n := sink.saved(); n != 0 {
		t.Fatalf("saved %d times while connected", n)
	}
	c.Close()
	for end := time.Now().Add(5 * time.Second); sink.saved() == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("not saved on disconnect")
		}
	}
}
