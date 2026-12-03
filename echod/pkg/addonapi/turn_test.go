package addonapi

import "testing"

func TestValidTurnPack(t *testing.T) {
	ok := TurnPack{Place: TurnBeside, Phases: map[string]TurnPhase{
		TurnListening: {Frames: []string{"a"}, FPS: 5},
		TurnReplying:  {Loud: []string{"m0", "m1", "m2"}},
		TurnDone:      {Frames: []string{"a", "b"}, FPS: 2, Once: true, Night: []string{"n"}},
	}}
	if err := ValidTurnPack(&ok, nil); err != nil {
		t.Fatal(err)
	}
	bad := map[string]TurnPack{
		"no place":       {Phases: ok.Phases},
		"no listening":   {Place: TurnAbove, Phases: map[string]TurnPhase{TurnThinking: {Frames: []string{"a"}, FPS: 1}}},
		"unknown phase":  {Place: TurnAbove, Phases: map[string]TurnPhase{TurnListening: {Frames: []string{"a"}, FPS: 1}, "waking": {Frames: []string{"a"}, FPS: 1}}},
		"no fps":         {Place: TurnAbove, Phases: map[string]TurnPhase{TurnListening: {Frames: []string{"a"}}}},
		"too fast":       {Place: TurnAbove, Phases: map[string]TurnPhase{TurnListening: {Frames: []string{"a"}, FPS: MaxTurnFPS + 1}}},
		"empty phase":    {Place: TurnAbove, Phases: map[string]TurnPhase{TurnListening: {}}},
		"loud thinking":  {Place: TurnAbove, Phases: map[string]TurnPhase{TurnListening: {Frames: []string{"a"}, FPS: 1}, TurnThinking: {Loud: []string{"a", "b"}}}},
		"one loud":       {Place: TurnAbove, Phases: map[string]TurnPhase{TurnListening: {Loud: []string{"a"}}}},
		"night alone":    {Place: TurnAbove, Phases: map[string]TurnPhase{TurnListening: {Loud: []string{"a", "b"}, Night: []string{"n"}}}},
		"bad frame name": {Place: TurnAbove, Phases: map[string]TurnPhase{TurnListening: {Frames: []string{"A b"}, FPS: 1}}},
	}
	for what, p := range bad {
		if err := ValidTurnPack(&p, nil); err == nil {
			t.Errorf("%s: taken", what)
		}
	}
	if err := ValidTurnPack(&ok, func(n string) bool { return n != "n" }); err == nil {
		t.Error("a night frame never put was taken")
	}
	if got := ok.Names(); len(got) != 6 {
		t.Errorf("names %v", got)
	}
}

func ring12(c string) []string {
	out := make([]string, RingSegments)
	for i := range out {
		out[i] = c
	}
	return out
}

func TestRingLook(t *testing.T) {
	p := TurnPack{Ring: map[string]TurnRing{
		TurnListening: {Frames: [][]string{ring12("4fc3f7"), ring12("000000")}, FPS: 4},
		TurnReplying:  {Frames: [][]string{ring12("69f0ae")}, FPS: 1, Once: true},
	}}
	if err := ValidTurnPack(&p, nil); err != nil {
		t.Fatal(err)
	}
	if r, ok := p.RingPhase(TurnThinking); !ok || len(r.Frames) != 2 {
		t.Errorf("thinking borrows listening: %v %+v", ok, r)
	}
	if r, g, b, ok := RingColor("4fc3f7"); !ok || r != 0x4f || g != 0xc3 || b != 0xf7 {
		t.Error("a color does not read")
	}
	many := TurnPack{Ring: map[string]TurnRing{TurnListening: {FPS: 1}}}
	for range MaxRingFrames + 1 {
		ph := many.Ring[TurnListening]
		ph.Frames = append(ph.Frames, ring12("ffffff"))
		many.Ring[TurnListening] = ph
	}
	if err := ValidTurnPack(&many, nil); CodeOf(err) != CodeTooLarge {
		t.Errorf("too many ring frames: %v", err)
	}
}
