//go:build !dot

package display

import (
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
)

func styleValues(list []clockStyleChoice) []string {
	out := make([]string, len(list))
	for i, c := range list {
		out[i] = c.value
	}
	return out
}

// Default (empty) swipe rotation keeps every installed face in default order; custom order and
// exclusions filter and reorder them, removed faces are skipped, newly installed faces are appended,
// and duplicate saved keys are ignored.
func TestSwipeClockStylesOrderAndAddons(t *testing.T) {
	installed := []clockStyleChoice{
		{label: "Classic", value: styleClassic},
		{label: "Big", value: styleBig},
		{label: "Words", value: styleWords},
		{label: "Radio (Add-on)", value: "addon:radio"},
		{label: "Weather (Add-on)", value: "addon:weather"},
	}

	// Empty config leaves installed untouched (exact default order).
	if got := swipeClockStyles(installed, nil, nil); !slices.Equal(got, installed) {
		t.Fatalf("empty config = %v, want %v", got, installed)
	}

	// Subset in custom order, skipping a removed face, ignoring duplicate keys, and appending a face
	// installed after the list was saved ("addon:weather").
	order := []string{"addon:radio", "addon:gone", config.ClassicSwipeKey, "addon:radio", styleBig, styleWords}
	exclude := []string{styleBig, "addon:also_gone"}
	got := swipeClockStyles(installed, order, exclude)
	want := []string{"addon:radio", styleClassic, styleWords, "addon:weather"}
	if !slices.Equal(styleValues(got), want) {
		t.Fatalf("custom subset = %q, want %q", styleValues(got), want)
	}

	// Excluding every installed face leaves an empty rotation.
	allKeys := []string{config.ClassicSwipeKey, styleBig, styleWords, "addon:radio", "addon:weather"}
	if got := swipeClockStyles(installed, allKeys, allKeys); len(got) != 0 {
		t.Fatalf("all excluded = %q, want empty", styleValues(got))
	}
}

// stepSwipeStyle steps forward and backward with wrap-around, keeps a current face outside the list
// until a swipe sends it to the first listed face, and reports no-op on empty or single-face lists.
func TestStepSwipeStyleAndCurrentOutsideList(t *testing.T) {
	fh, d, _ := useFaceHost(t)
	t.Cleanup(clearCycleStyle)

	fh.mu.Lock()
	fh.addons = []addonhost.FaceAddon{
		{ID: "radio", Name: "Radio"},
		{ID: "clocky", Name: "Clocky"},
	}
	fh.mu.Unlock()
	refreshAddonFaces()

	// swipeFaceOptions lists built-ins with Classic keyed as "classic", followed by installed add-ons.
	opts := swipeFaceOptions()
	if len(opts) != len(clockStyles)+2 || opts[0].Key != config.ClassicSwipeKey || opts[len(opts)-2].Key != "addon:radio" || opts[len(opts)-1].Key != "addon:clocky" {
		t.Fatalf("swipeFaceOptions = %+v", opts)
	}

	subset := []clockStyleChoice{
		{label: "Words", value: styleWords},
		{label: "Radio (Add-on)", value: "addon:radio"},
		{label: "Classic", value: styleClassic},
	}

	// Stepping from a face outside the list goes to list[0] in either direction.
	for _, step := range []int{+1, -1} {
		next, ok := stepSwipeStyle(subset, styleBig, step)
		if !ok || next.value != styleWords {
			t.Fatalf("stepSwipeStyle(outside, %d) = (%q, %v), want (%q, true)", step, next.value, ok, styleWords)
		}
	}

	// Forward and backward wrap-around inside the list.
	if next, ok := stepSwipeStyle(subset, styleClassic, +1); !ok || next.value != styleWords {
		t.Fatalf("forward wrap = (%q, %v), want (%q, true)", next.value, ok, styleWords)
	}
	if next, ok := stepSwipeStyle(subset, styleWords, -1); !ok || next.value != styleClassic {
		t.Fatalf("backward wrap = (%q, %v), want (%q, true)", next.value, ok, styleClassic)
	}

	// Empty list is a no-op; a single-face list always lands on that face so a swipe keeps showing
	// its name whether or not it was already active.
	if _, ok := stepSwipeStyle(nil, styleClassic, +1); ok {
		t.Error("empty list returned ok=true")
	}
	one := subset[:1]
	if next, ok := stepSwipeStyle(one, styleWords, +1); !ok || next.value != styleWords {
		t.Fatalf("single-face list already on that face = (%q, %v), want (%q, true)", next.value, ok, styleWords)
	}
	if next, ok := stepSwipeStyle(one, styleBig, +1); !ok || next.value != styleWords {
		t.Fatalf("single-face list from outside = (%q, %v), want (%q, true)", next.value, ok, styleWords)
	}

	// End-to-end stepClockStyle: exclude everything except Words, Radio (Add-on) and Classic in that
	// order, then pick Big directly. Big must stay active until swiped, and the first swipe goes to
	// Words, then Radio (Add-on), then Classic, then wraps to Words.
	var exclude []string
	for _, f := range opts {
		if f.Key != styleWords && f.Key != "addon:radio" && f.Key != config.ClassicSwipeKey {
			exclude = append(exclude, f.Key)
		}
	}
	order := []string{styleWords, "addon:gone", "addon:radio", config.ClassicSwipeKey}
	if err := config.Set().Screen().SwipeFaces(order, exclude); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Screen().ClockStyle(styleBig); err != nil {
		t.Fatal(err)
	}
	if got := clockStyle(); got != styleBig {
		t.Fatalf("current face outside list changed on its own: got %q, want %q", got, styleBig)
	}

	for _, want := range []string{styleWords, "addon:radio", styleClassic, styleWords} {
		d.stepClockStyle(+1)
		if got := clockStyle(); got != want {
			t.Fatalf("after swipe +1: got %q, want %q", got, want)
		}
	}
	d.stepClockStyle(-1)
	if got := clockStyle(); got != styleClassic {
		t.Fatalf("after swipe -1: got %q, want %q", got, styleClassic)
	}

	// Removing "radio" skips it cleanly, and installing a new add-on ("news") appends it.
	fh.mu.Lock()
	fh.addons = []addonhost.FaceAddon{
		{ID: "clocky", Name: "Clocky"},
		{ID: "news", Name: "News"},
	}
	fh.mu.Unlock()
	refreshAddonFaces()
	if err := config.Set().Screen().ClockStyle(styleWords); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{styleClassic, "addon:news", styleWords} {
		d.stepClockStyle(+1)
		if got := clockStyle(); got != want {
			t.Fatalf("after add-on removal/install, swipe +1: got %q, want %q", got, want)
		}
	}

	// Single-face list: a swipe keeps that face and still shows its name for styleNameFor.
	var onlyWordsExclude []string
	for _, f := range swipeFaceOptions() {
		if f.Key != styleWords {
			onlyWordsExclude = append(onlyWordsExclude, f.Key)
		}
	}
	if err := config.Set().Screen().SwipeFaces([]string{styleWords}, onlyWordsExclude); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Screen().ClockStyle(styleWords); err != nil {
		t.Fatal(err)
	}
	d.stepClockStyle(+1)
	if got := clockStyle(); got != styleWords {
		t.Fatalf("single-face swipe changed style to %q, want %q", got, styleWords)
	}
	wantName := clockStyleNameFor(clockStyleChoice{value: styleWords, label: "Words"})
	if got := d.styleName(time.Now()); got != wantName {
		t.Fatalf("single-face swipe styleName = %q, want %q", got, wantName)
	}
	if got := d.styleName(time.Now().Add(styleNameFor + time.Second)); got != "" {
		t.Fatalf("single-face swipe styleName did not clear after %v: got %q", styleNameFor, got)
	}
}

// Auto-cycle advances on the exact configured interval (injected clock), pauses cleanly across
// ineligible periods without jumping, never writes flash or wakes a dark screen, and resets on
// explicit style picks or setup saves.
func TestStyleCycleTimingAndPause(t *testing.T) {
	base := time.Date(2026, 9, 16, 12, 0, 0, 0, time.UTC)

	// Off and invalid intervals never fire.
	var sc styleCycle
	for _, bad := range []int{0, -1, 3, 7, 60} {
		if sc.tick(base, true, bad) || sc.tick(base.Add(time.Hour), true, bad) {
			t.Errorf("interval %d fired", bad)
		}
	}

	// Every offered interval fires at its exact minute mark, not a second earlier.
	for _, mins := range config.StyleCycleIntervals {
		var c styleCycle
		dur := time.Duration(mins) * time.Minute
		if c.tick(base, true, mins) {
			t.Fatalf("%dm: fired on first tick", mins)
		}
		if c.tick(base.Add(dur-time.Second), true, mins) {
			t.Fatalf("%dm: fired 1s early", mins)
		}
		if !c.tick(base.Add(dur), true, mins) {
			t.Fatalf("%dm: did not fire at exact interval", mins)
		}
		// After firing, elapsed resets so another full interval is needed.
		if c.tick(base.Add(dur+dur-time.Second), true, mins) {
			t.Fatalf("%dm: second fire came 1s early", mins)
		}
		if !c.tick(base.Add(2*dur), true, mins) {
			t.Fatalf("%dm: did not fire a second time", mins)
		}
	}

	// Pausing (via eligible=false or pause()) freezes elapsed time across an arbitrarily long gap.
	var p styleCycle
	now := base
	p.tick(now, true, 2) // start at t=0
	now = now.Add(70 * time.Second)
	if p.tick(now, true, 2) {
		t.Fatal("fired at 70s of a 2m interval")
	}
	// Pause for an hour (e.g. sheet, Now Playing, night light, or screen off).
	now = now.Add(5 * time.Second)
	if p.tick(now, false, 2) {
		t.Fatal("fired while ineligible")
	}
	p.pause()
	now = now.Add(time.Hour)
	// First eligible frame after pause re-anchors without crediting the paused hour.
	if p.tick(now, true, 2) {
		t.Fatal("fired immediately on resuming after pause")
	}
	// 50s remain (120s - 70s). 49s later must not fire; 50s later must fire.
	if p.tick(now.Add(49*time.Second), true, 2) {
		t.Fatal("fired 1s early after pause")
	}
	if !p.tick(now.Add(50*time.Second), true, 2) {
		t.Fatal("did not fire once remaining 50s elapsed after pause")
	}

	// End-to-end Display.styleCycleStep: cycles through custom subset (including add-on home face),
	// leaves saved ClockStyle untouched (no flash wear), resets on swipe/setup change, and never
	// wakes a dark screen.
	fh, d, _ := useFaceHost(t)
	t.Cleanup(clearCycleStyle)
	fh.mu.Lock()
	fh.addons = []addonhost.FaceAddon{{ID: "radio", Name: "Radio"}}
	fh.mu.Unlock()
	refreshAddonFaces()

	var exclude []string
	for _, f := range swipeFaceOptions() {
		if f.Key != config.ClassicSwipeKey && f.Key != styleFlip && f.Key != "addon:radio" {
			exclude = append(exclude, f.Key)
		}
	}
	if err := config.Set().Screen().SwipeFaces([]string{config.ClassicSwipeKey, styleFlip, "addon:radio"}, exclude); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Screen().ClockStyle(styleClassic); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Screen().StyleCycleMinutes(2); err != nil {
		t.Fatal(err)
	}

	// Anchor at t=0; nothing changes yet.
	clk := base
	if d.styleCycleStep(clk, true) {
		t.Fatal("advanced on initial anchor frame")
	}
	if clockStyle() != styleClassic {
		t.Fatalf("style after anchor = %q, want classic", clockStyle())
	}

	// Step through Flip -> Radio (Add-on) -> Classic, checking that saved ClockStyle is never written.
	for _, want := range []string{styleFlip, "addon:radio", styleClassic} {
		clk = clk.Add(2 * time.Minute)
		if !d.styleCycleStep(clk, true) {
			t.Fatalf("did not advance to %q at %v", want, clk)
		}
		if got := clockStyle(); got != want {
			t.Fatalf("displayed style = %q, want %q", got, want)
		}
		if saved := config.Get().Screen.ClockStyle; saved != styleClassic {
			t.Fatalf("auto-cycle wrote saved ClockStyle = %q, want %q unchanged", saved, styleClassic)
		}
	}

	// Advance once to Flip, then verify swipeRotationChanged returns to saved ClockStyle and resets.
	clk = clk.Add(2 * time.Minute)
	if !d.styleCycleStep(clk, true) || clockStyle() != styleFlip {
		t.Fatalf("expected Flip before reset, got %q", clockStyle())
	}
	d.swipeRotationChanged()
	if got := clockStyle(); got != styleClassic {
		t.Fatalf("swipeRotationChanged left displayed style %q, want saved %q", got, styleClassic)
	}

	// Screen off / ineligible: pause() + ineligible ticks never advance and never set d.on = true.
	d.mu.Lock()
	d.on = false
	d.mu.Unlock()
	d.styleCycle.pause()
	if d.styleCycleStep(clk.Add(10*time.Minute), false) {
		t.Fatal("advanced while screen off / ineligible")
	}
	d.mu.Lock()
	stillOn := d.on
	d.mu.Unlock()
	if stillOn {
		t.Fatal("auto-cycle woke a dark screen")
	}

	// Turning auto-cycle off clears any transient cycled face immediately.
	clk = clk.Add(20 * time.Minute)
	d.styleCycleStep(clk, true)
	clk = clk.Add(2 * time.Minute)
	if !d.styleCycleStep(clk, true) || clockStyle() != styleFlip {
		t.Fatalf("expected Flip before turning off, got %q", clockStyle())
	}
	if err := config.Set().Screen().StyleCycleMinutes(0); err != nil {
		t.Fatal(err)
	}
	if got := clockStyle(); got != styleClassic {
		t.Fatalf("turning auto-cycle off left displayed style %q, want %q", got, styleClassic)
	}
	if d.styleCycleStep(clk.Add(10*time.Minute), true) {
		t.Fatal("advanced with auto-cycle off")
	}

	// Auto-cycle on a single-face list when already showing that face is a no-op.
	var onlyClassicExclude []string
	for _, f := range swipeFaceOptions() {
		if f.Key != config.ClassicSwipeKey {
			onlyClassicExclude = append(onlyClassicExclude, f.Key)
		}
	}
	if err := config.Set().Screen().SwipeFaces([]string{config.ClassicSwipeKey}, onlyClassicExclude); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Screen().StyleCycleMinutes(2); err != nil {
		t.Fatal(err)
	}
	clk = clk.Add(10 * time.Minute)
	d.styleCycleStep(clk, true)
	if d.styleCycleStep(clk.Add(2*time.Minute), true) {
		t.Fatal("auto-cycle reported a change on a single-face list already showing that face")
	}
}
