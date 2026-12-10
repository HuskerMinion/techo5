package serve

import (
	"sync"
	"testing"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// volumeSink records what the server asks of the speaker's volume.
type volumeSink struct {
	mu    sync.Mutex
	level []int
	muted []bool
}

func (k *volumeSink) SetLevel(percent int) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.level = append(k.level, percent)
}

func (k *volumeSink) SetMuted(muted bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.muted = append(k.muted, muted)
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
