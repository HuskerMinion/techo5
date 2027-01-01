//go:build !dot && !spot && !panel

package speaker

import (
	"reflect"
	"slices"
	"testing"
	"time"
)

// checkers on 6.18 writes what it writes on 4.9, except that the amplifier is written off: its
// switch is active low, so "On". On 4.9 and every other board the sequence is untouched.
func TestCheckersRestSequence(t *testing.T) {
	old := showInit(true)
	if got := checkersRest(old, false); !reflect.DeepEqual(got, showInit(true)) {
		t.Errorf("4.9 changed: %+v", got)
	}
	got := checkersRest(old, true)
	want := showInit(true)
	if want[0].name != "Ext_Speaker_Amp_Switch" || want[0].value != "Off" {
		t.Fatalf("showInit starts with %+v", want[0])
	}
	want[0].value = "On"
	if !reflect.DeepEqual(got, want) {
		t.Errorf("6.18 = %+v, want %+v", got, want)
	}
	if old[0].value != "Off" {
		t.Error("the 4.9 sequence was written over")
	}
	if len(checkersRest(nil, true)) != 0 {
		t.Error("writes out of nothing")
	}
}

func TestRestingGate(t *testing.T) {
	if restingGate(nil, true) != nil {
		t.Error("a gate out of nothing")
	}
	if restingGate(showIdleGate(true), false).rest {
		t.Error("checkers on 4.9 rests its amplifier at the start")
	}
	if !restingGate(showIdleGate(true), true).rest {
		t.Error("checkers on 6.18 does not rest its amplifier")
	}
}

// amp(true) at a start, a change of output or Reopen: a resting gate with nothing to play writes the
// amplifier off and counts as asleep, so the write loop wakes it for the first sound. With something
// to play, or without rest (4.9), it is woken as before. On the jack the line-out's mute is left alone.
func TestAmpRest(t *testing.T) {
	var wrote []kctl
	was := gateWrite
	gateWrite = func(_ *Player, seq []kctl) bool { wrote = append(wrote, seq...); return true }
	t.Cleanup(func() { gateWrite = was })

	sleep := []kctl{{name: "OUT Playback Switch", level: 0}, {name: "Ext_Speaker_Amp_Switch", value: "On"}}
	player := func(rest bool, out Output) *Player {
		wrote = nil
		return &Player{gate: restingGate(showIdleGate(true), rest), out: out}
	}

	p := player(true, OutputSpeaker)
	p.amp(true)
	if !reflect.DeepEqual(wrote, sleep) || !p.idle.is(ampAsleep) {
		t.Errorf("resting: wrote %+v, asleep %v", wrote, p.idle.is(ampAsleep))
	}
	// The first sound wakes it, held until the amplifier is on.
	p.claimed.Store(true)
	if act, hold := p.idle.step(time.Now(), p.wanted(), idleAfterDefault); act != ampWake || !hold {
		t.Errorf("first sound: act %v, hold %v", act, hold)
	}

	p = player(true, OutputHeadphone)
	p.amp(true)
	if !reflect.DeepEqual(wrote, sleep[1:]) || !p.idle.is(ampAsleep) {
		t.Errorf("resting on the jack: wrote %+v", wrote)
	}

	for _, c := range []struct {
		name          string
		rest, claimed bool
	}{{"4.9", false, false}, {"6.18 with a sound waiting", true, true}} {
		p = player(c.rest, OutputSpeaker)
		p.claimed.Store(c.claimed)
		p.amp(true)
		if len(wrote) == 0 || !slices.ContainsFunc(wrote, func(k kctl) bool { return k.name == "Ext_Speaker_Amp_Switch" && k.value == "Off" }) || !p.idle.is(ampAwake) {
			t.Errorf("%s: wrote %+v, want the amplifier on", c.name, wrote)
		}
	}
}
