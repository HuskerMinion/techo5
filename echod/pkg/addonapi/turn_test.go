package addonapi

import (
	"strings"
	"testing"
)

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
		"over misspelt":  {Place: TurnAbove, Over: "Rain bow", Phases: ok.Phases},
		"over too long":  {Place: TurnAbove, Over: "a123456789012345678901234567890123", Phases: ok.Phases},
		"shade on plain": {Place: TurnAbove, Shade: shade(0.5), Phases: ok.Phases},
		"shade too dark": {Place: TurnAbove, Over: TurnOverRainbow, Shade: shade(1.5), Phases: ok.Phases},
		"at on plain":    {Place: TurnAbove, Over: TurnOverPlain, At: &TurnAt{X: 0.5, Y: 0.5, Size: 0.5}, Phases: ok.Phases},
		"at off screen":  {Place: TurnAbove, Over: TurnOverCue, At: &TurnAt{X: 1.2, Y: 0.5, Size: 0.5}, Phases: ok.Phases},
		"at too small":   {Place: TurnAbove, Over: TurnOverCue, At: &TurnAt{X: 0.5, Y: 0.5, Size: 0.01}, Phases: ok.Phases},
		"ring over":      {Over: TurnOverRainbow, Ring: map[string]TurnRing{TurnListening: {Frames: [][]string{ring12("4fc3f7")}, FPS: 1}}},
	}
	for what, p := range bad {
		if err := ValidTurnPack(&p, nil); err == nil {
			t.Errorf("%s: taken", what)
		}
	}
	// Over a turn screen that leaves the page up, one of a later version's too, or the page alone, with
	// a shade and a place of its own or without; over the turn's own page said or left out.
	for what, p := range map[string]TurnPack{
		"over rainbow":       {Place: TurnBeside, Over: TurnOverRainbow, Phases: ok.Phases},
		"over rainbow shade": {Place: TurnAbove, Over: TurnOverRainbow, Shade: shade(0), Phases: ok.Phases},
		"over captions at":   {Place: TurnAbove, Over: TurnOverCaptions, At: &TurnAt{X: 0, Y: 1, Size: 1}, Phases: ok.Phases},
		"over cue":           {Place: TurnAbove, Over: TurnOverCue, Phases: ok.Phases},
		"over page":          {Place: TurnAbove, Over: TurnOverPage, Shade: shade(1), Phases: ok.Phases},
		"over a later one":   {Place: TurnAbove, Over: "aurora_2031", Phases: ok.Phases},
		"over plain":         {Place: TurnAbove, Over: TurnOverPlain, Phases: ok.Phases},
	} {
		if err := ValidTurnPack(&p, nil); err != nil {
			t.Errorf("%s: %v", what, err)
		}
		if p.OverPage() != (p.Over != TurnOverPlain) {
			t.Errorf("%s: over a page %v", what, p.OverPage())
		}
	}
	if ok.OverPage() || ok.ShadeOr() != DefaultTurnShade {
		t.Errorf("a pack that says nothing: over a page %v, shade %v", ok.OverPage(), ok.ShadeOr())
	}
	if p := (TurnPack{Shade: shade(0.25)}); p.ShadeOr() != 0.25 {
		t.Errorf("a pack's own shade reads %v", p.ShadeOr())
	}
	if err := ValidTurnPack(&ok, func(n string) bool { return n != "n" }); err == nil {
		t.Error("a night frame never put was taken")
	}
	if got := ok.Names(); len(got) != 6 {
		t.Errorf("names %v", got)
	}
}

func shade(v float64) *float64 { return &v }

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

func TestValidTurnPackTurn2(t *testing.T) {
	base := map[string]TurnPhase{
		TurnListening: {Frames: []string{"a"}},
		TurnThinking:  {Frames: []string{"b"}, FPS: 12},
		TurnReplying:  {Loud: []string{"m0", "m1"}},
	}
	good := TurnPack{
		Place: TurnBeside,
		FPS:   6,
		Font:  "Comic Neue",
		Heading: &TurnHeading{
			Position: TurnHeadingAbove,
			Phases: map[string]TurnHeadingPhase{
				TurnListening: {PhaseName: true},
				TurnThinking:  {Text: "Hold on"},
				TurnReplying:  {PhaseName: true},
			},
		},
		Words: &TurnWords{
			HeardColor:    "#88aacc",
			ReplyColor:    "#ffe082",
			Weight:        TurnWeightBold,
			LetterSpacing: 3,
			Align:         TurnAlignTop,
		},
		Phases: base,
	}
	if err := ValidTurnPack(&good, nil); err != nil {
		t.Fatalf("valid turn2 pack refused: %v", err)
	}
	if got := good.PhaseFPS(TurnListening); got != 6 {
		t.Errorf("listening inherits pack fps: got %d, want 6", got)
	}
	if got := good.PhaseFPS(TurnThinking); got != 12 {
		t.Errorf("thinking overrides pack fps: got %d, want 12", got)
	}
	if got := good.PhaseFPS(TurnDone); got != 6 {
		t.Errorf("done borrows replying (loud-only) then falls back to pack fps: got %d, want 6", got)
	}
	if got := good.Heading.PositionOr(); got != TurnHeadingAbove {
		t.Errorf("heading position: %q", got)
	}
	if got := (&TurnHeading{}).PositionOr(); got != TurnHeadingAbove {
		t.Errorf("omitted heading position: %q", got)
	}

	// JSON round-trip for both words object and words "none".
	raw, err := Marshal(good)
	if err != nil {
		t.Fatalf("marshal turn2 pack: %v", err)
	}
	var decoded TurnPack
	if err := Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal turn2 pack: %v", err)
	}
	if err := ValidTurnPack(&decoded, nil); err != nil {
		t.Fatalf("round-tripped turn2 pack refused: %v", err)
	}
	if decoded.FPS != 6 || decoded.Font != "Comic Neue" || decoded.Words == nil || decoded.Words.ReplyColor != "#ffe082" ||
		decoded.Words.LetterSpacing != 3 || decoded.Words.Align != TurnAlignTop || decoded.Heading == nil ||
		!decoded.Heading.Phases[TurnListening].PhaseName || decoded.Heading.Phases[TurnThinking].Text != "Hold on" {
		t.Fatalf("round-tripped pack lost fields: %+v", decoded)
	}

	picOnly := TurnPack{
		Place:  TurnAbove,
		FPS:    4,
		Words:  &TurnWords{None: true},
		Phases: map[string]TurnPhase{TurnListening: {Frames: []string{"a"}}},
	}
	if err := ValidTurnPack(&picOnly, nil); err != nil {
		t.Fatalf("words none pack refused: %v", err)
	}
	if !picOnly.WordsNone() {
		t.Error("WordsNone returned false for picture-only pack")
	}
	noneJSON, err := Marshal(picOnly)
	if err != nil {
		t.Fatalf("marshal words none: %v", err)
	}
	if !strings.Contains(string(noneJSON), `"words":"none"`) {
		t.Errorf("words none JSON = %s", noneJSON)
	}
	var decNone TurnPack
	if err := Unmarshal(noneJSON, &decNone); err != nil {
		t.Fatalf("unmarshal words none: %v", err)
	}
	if !decNone.WordsNone() {
		t.Errorf("decoded words none = %+v", decNone.Words)
	}

	// Strict decoding rejects bad string words values and unknown fields inside words.
	for name, js := range map[string]string{
		"bad words string":  `{"place":"above","words":"hide","phases":{"listening":{"frames":["a"],"fps":1}}}`,
		"unknown words key": `{"place":"above","words":{"color":"#ffffff"},"phases":{"listening":{"frames":["a"],"fps":1}}}`,
		"uppercase key":     `{"place":"above","words":{"Weight":"bold"},"phases":{"listening":{"frames":["a"],"fps":1}}}`,
	} {
		var p TurnPack
		if err := Unmarshal([]byte(js), &p); err == nil {
			t.Errorf("%s: unmarshaled without error", name)
		}
	}

	// Validation rejects every invalid turn2 field.
	bad := map[string]TurnPack{
		"pack fps negative":  {Place: TurnAbove, FPS: -1, Phases: map[string]TurnPhase{TurnListening: {Frames: []string{"a"}, FPS: 1}}},
		"pack fps too high":  {Place: TurnAbove, FPS: MaxTurnFPS + 1, Phases: map[string]TurnPhase{TurnListening: {Frames: []string{"a"}}}},
		"phase fps negative": {Place: TurnAbove, FPS: 4, Phases: map[string]TurnPhase{TurnListening: {Frames: []string{"a"}, FPS: -2}}},
		"phase fps too high": {Place: TurnAbove, FPS: 4, Phases: map[string]TurnPhase{TurnListening: {Frames: []string{"a"}, FPS: MaxTurnFPS + 1}}},
		"heading bad position": {Place: TurnAbove, FPS: 2, Heading: &TurnHeading{
			Position: "left", Phases: map[string]TurnHeadingPhase{TurnListening: {PhaseName: true}},
		}, Phases: base},
		"heading empty": {Place: TurnAbove, FPS: 2, Heading: &TurnHeading{}, Phases: base},
		"heading done phase": {Place: TurnAbove, FPS: 2, Heading: &TurnHeading{
			Phases: map[string]TurnHeadingPhase{TurnDone: {Text: "Done"}},
		}, Phases: base},
		"heading both text and phase_name": {Place: TurnAbove, FPS: 2, Heading: &TurnHeading{
			Phases: map[string]TurnHeadingPhase{TurnListening: {Text: "Hi", PhaseName: true}},
		}, Phases: base},
		"heading empty entry": {Place: TurnAbove, FPS: 2, Heading: &TurnHeading{
			Phases: map[string]TurnHeadingPhase{TurnListening: {}},
		}, Phases: base},
		"heading blank text": {Place: TurnAbove, FPS: 2, Heading: &TurnHeading{
			Phases: map[string]TurnHeadingPhase{TurnListening: {Text: "   "}},
		}, Phases: base},
		"heading too long": {Place: TurnAbove, FPS: 2, Heading: &TurnHeading{
			Phases: map[string]TurnHeadingPhase{TurnListening: {Text: strings.Repeat("a", MaxTurnHeading+1)}},
		}, Phases: base},
		"heading hidden char": {Place: TurnAbove, FPS: 2, Heading: &TurnHeading{
			Phases: map[string]TurnHeadingPhase{TurnListening: {Text: "ok\u202ebad"}},
		}, Phases: base},
		"heading newline": {Place: TurnAbove, FPS: 2, Heading: &TurnHeading{
			Phases: map[string]TurnHeadingPhase{TurnListening: {Text: "line1\nline2"}},
		}, Phases: base},
		"words none with color":  {Place: TurnAbove, FPS: 2, Words: &TurnWords{None: true, ReplyColor: "#ffffff"}, Phases: base},
		"words bad heard color":  {Place: TurnAbove, FPS: 2, Words: &TurnWords{HeardColor: "ffffff"}, Phases: base},
		"words short color":      {Place: TurnAbove, FPS: 2, Words: &TurnWords{ReplyColor: "#fff"}, Phases: base},
		"words non-hex color":    {Place: TurnAbove, FPS: 2, Words: &TurnWords{ReplyColor: "#12345g"}, Phases: base},
		"words bad weight":       {Place: TurnAbove, FPS: 2, Words: &TurnWords{Weight: "heavy"}, Phases: base},
		"words spacing negative": {Place: TurnAbove, FPS: 2, Words: &TurnWords{LetterSpacing: -1}, Phases: base},
		"words spacing too wide": {Place: TurnAbove, FPS: 2, Words: &TurnWords{LetterSpacing: MaxTurnLetterSpacing + 1}, Phases: base},
		"words bad align":        {Place: TurnAbove, FPS: 2, Words: &TurnWords{Align: "left"}, Phases: base},
		"font blank":             {Place: TurnAbove, FPS: 2, Font: "   ", Phases: base},
		"font too long":          {Place: TurnAbove, FPS: 2, Font: strings.Repeat("f", MaxTurnFont+1), Phases: base},
		"font hidden char":       {Place: TurnAbove, FPS: 2, Font: "Font\x00Name", Phases: base},
		"ring only with fps":     {FPS: 4, Ring: map[string]TurnRing{TurnListening: {Frames: [][]string{ring12("4fc3f7")}, FPS: 1}}},
		"ring only with font":    {Font: "Comic Neue", Ring: map[string]TurnRing{TurnListening: {Frames: [][]string{ring12("4fc3f7")}, FPS: 1}}},
		"ring only with words":   {Words: &TurnWords{None: true}, Ring: map[string]TurnRing{TurnListening: {Frames: [][]string{ring12("4fc3f7")}, FPS: 1}}},
		"ring only with heading": {Heading: &TurnHeading{Phases: map[string]TurnHeadingPhase{TurnListening: {PhaseName: true}}},
			Ring: map[string]TurnRing{TurnListening: {Frames: [][]string{ring12("4fc3f7")}, FPS: 1}}},
	}
	for what, p := range bad {
		if err := ValidTurnPack(&p, nil); err == nil {
			t.Errorf("%s: taken", what)
		}
	}

	// Turn1 compatibility: a phase without frames ignores any stray fps value.
	for name, fps := range map[string]int{"above max": MaxTurnFPS + 5, "negative": -1} {
		stray := TurnPack{
			Place: TurnBeside,
			Phases: map[string]TurnPhase{
				TurnListening: {Frames: []string{"a"}, FPS: 5},
				TurnReplying:  {Loud: []string{"m0", "m1"}, FPS: fps},
			},
		}
		if err := ValidTurnPack(&stray, nil); err != nil {
			t.Errorf("turn1 frameless phase with stray fps (%s): %v", name, err)
		}
	}
}
