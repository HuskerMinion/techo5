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

// Auto-cycle advances on the exact configured dwell in seconds (injected clock), pauses cleanly
// across ineligible periods without jumping, never writes flash or wakes a dark screen, and resets
// on explicit style picks or setup saves.
func TestStyleCycleTimingAndPause(t *testing.T) {
	base := time.Date(2026, 9, 16, 12, 0, 0, 0, time.UTC)

	// Off and invalid dwells never fire.
	var sc styleCycle
	for _, bad := range []int{0, -1, 5, 9, config.MaxStyleCycleSeconds + 1} {
		if sc.tick(base, true, bad) || sc.tick(base.Add(time.Hour), true, bad) {
			t.Errorf("interval %d fired", bad)
		}
	}

	// Every offered dwell fires at its exact second mark, not a second earlier.
	for _, secs := range []int{10, 30, 60, 300, 1800} {
		var c styleCycle
		dur := time.Duration(secs) * time.Second
		if c.tick(base, true, secs) {
			t.Fatalf("%ds: fired on first tick", secs)
		}
		if c.tick(base.Add(dur-time.Second), true, secs) {
			t.Fatalf("%ds: fired 1s early", secs)
		}
		if !c.tick(base.Add(dur), true, secs) {
			t.Fatalf("%ds: did not fire at exact interval", secs)
		}
		// After firing, elapsed resets so another full interval is needed.
		if c.tick(base.Add(dur+dur-time.Second), true, secs) {
			t.Fatalf("%ds: second fire came 1s early", secs)
		}
		if !c.tick(base.Add(2*dur), true, secs) {
			t.Fatalf("%ds: did not fire a second time", secs)
		}
	}

	// Pausing (via eligible=false or pause()) freezes elapsed time across an arbitrarily long gap.
	var p styleCycle
	now := base
	p.tick(now, true, 120) // start at t=0
	now = now.Add(70 * time.Second)
	if p.tick(now, true, 120) {
		t.Fatal("fired at 70s of a 120s dwell")
	}
	// Pause for an hour (e.g. sheet, Now Playing, night light, or screen off).
	now = now.Add(5 * time.Second)
	if p.tick(now, false, 120) {
		t.Fatal("fired while ineligible")
	}
	p.pause()
	now = now.Add(time.Hour)
	// First eligible frame after pause re-anchors without crediting the paused hour.
	if p.tick(now, true, 120) {
		t.Fatal("fired immediately on resuming after pause")
	}
	// 50s remain (120s - 70s). 49s later must not fire; 50s later must fire.
	if p.tick(now.Add(49*time.Second), true, 120) {
		t.Fatal("fired 1s early after pause")
	}
	if !p.tick(now.Add(50*time.Second), true, 120) {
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
	if err := config.Set().Screen().StyleCycleOn(true); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Screen().StyleCycleSeconds(120); err != nil {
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
		clk = clk.Add(120 * time.Second)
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
	clk = clk.Add(120 * time.Second)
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
	clk = clk.Add(120 * time.Second)
	if !d.styleCycleStep(clk, true) || clockStyle() != styleFlip {
		t.Fatalf("expected Flip before turning off, got %q", clockStyle())
	}
	if err := config.Set().Screen().StyleCycleOn(false); err != nil {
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
	if err := config.Set().Screen().StyleCycleOn(true); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Screen().StyleCycleSeconds(120); err != nil {
		t.Fatal(err)
	}
	clk = clk.Add(10 * time.Minute)
	d.styleCycleStep(clk, true)
	if d.styleCycleStep(clk.Add(120*time.Second), true) {
		t.Fatal("auto-cycle reported a change on a single-face list already showing that face")
	}
}

// A 60-second dwell on a once-a-minute redraw (even waking slightly early at 59.99 s) must step
// every minute, overshoot remainder must carry into the next interval, pauses must keep freezing
// elapsed time, and styleCycleWait must cap frame sleep to the time remaining.
func TestStyleCycleMinuteRedrawAndWait(t *testing.T) {
	base := time.Date(2026, 9, 16, 12, 0, 0, 0, time.UTC)

	// Once-a-minute redraws with sub-second early wakes step every minute rather than taking two.
	var c styleCycle
	clk := base
	if c.tick(clk, true, 60) {
		t.Fatal("fired on initial anchor tick")
	}
	for i, step := range []time.Duration{
		59*time.Second + 990*time.Millisecond,
		59*time.Second + 990*time.Millisecond,
		59*time.Second + 600*time.Millisecond,
		time.Minute,
		59*time.Second + 990*time.Millisecond,
	} {
		clk = clk.Add(step)
		if !c.tick(clk, true, 60) {
			t.Fatalf("minute redraw %d (step %v): did not fire", i+1, step)
		}
	}

	// Late redraws carry the remainder into the next interval so the cadence does not drift.
	var carry styleCycle
	clk = base
	carry.tick(clk, true, 60)
	clk = clk.Add(63 * time.Second)
	if !carry.tick(clk, true, 60) {
		t.Fatal("did not fire at 63s")
	}
	if wait, ok := carry.nextWait(60); !ok || wait != 57*time.Second {
		t.Fatalf("nextWait after 63s = (%v, %v), want (57s, true)", wait, ok)
	}
	clk = clk.Add(56 * time.Second) // 3s carried + 56s = 59s < 59.5s
	if carry.tick(clk, true, 60) {
		t.Fatal("fired early with carried remainder")
	}
	clk = clk.Add(time.Second) // total 60s
	if !carry.tick(clk, true, 60) {
		t.Fatal("did not fire at 60s with carried remainder")
	}

	// A multi-interval jump fires once and starts the next interval afresh, without double-firing.
	var jump styleCycle
	clk = base
	jump.tick(clk, true, 60)
	clk = clk.Add(3*time.Minute + 5*time.Second)
	if !jump.tick(clk, true, 60) {
		t.Fatal("did not fire after 3m05s jump")
	}
	if wait, ok := jump.nextWait(60); !ok || wait != time.Minute {
		t.Fatalf("nextWait after 3m05s jump = (%v, %v), want (1m0s, true)", wait, ok)
	}
	if jump.tick(clk.Add(time.Second), true, 60) {
		t.Fatal("double-fired 1s after multi-interval jump")
	}

	// A stall just under two intervals (119.6 s) steps once; the 59.6 s left over would be within the
	// tolerance and step again at the next frame, skipping a face, so it is dropped.
	var stall styleCycle
	clk = base
	stall.tick(clk, true, 60)
	clk = clk.Add(119600 * time.Millisecond)
	if !stall.tick(clk, true, 60) {
		t.Fatal("did not fire after a 119.6s stall")
	}
	if stall.tick(clk.Add(10*time.Millisecond), true, 60) {
		t.Fatal("stepped again right after a 119.6s stall")
	}

	// Pauses freeze elapsed time and report no active wait until eligible ticks resume.
	var paused styleCycle
	if wait, ok := paused.nextWait(60); ok || wait != 0 {
		t.Fatalf("nextWait before anchor = (%v, %v), want (0, false)", wait, ok)
	}
	clk = base
	paused.tick(clk, true, 60)
	clk = clk.Add(25 * time.Second)
	if paused.tick(clk, true, 60) {
		t.Fatal("fired at 25s")
	}
	if wait, ok := paused.nextWait(60); !ok || wait != 35*time.Second {
		t.Fatalf("nextWait at 25s = (%v, %v), want (35s, true)", wait, ok)
	}
	paused.pause()
	if wait, ok := paused.nextWait(60); ok || wait != 0 {
		t.Fatalf("nextWait while paused = (%v, %v), want (0, false)", wait, ok)
	}
	clk = clk.Add(10 * time.Minute)
	if paused.tick(clk, true, 60) {
		t.Fatal("fired immediately on resuming after pause")
	}
	if wait, ok := paused.nextWait(60); !ok || wait != 35*time.Second {
		t.Fatalf("nextWait on resume = (%v, %v), want (35s, true)", wait, ok)
	}
	clk = clk.Add(34*time.Second + 600*time.Millisecond) // 25s + 34.6s = 59.6s >= 59.5s
	if !paused.tick(clk, true, 60) {
		t.Fatal("did not fire once remaining time elapsed after pause")
	}

	// End-to-end Display.styleCycleStep and styleCycleWait on a 60-second dwell with once-a-minute
	// redraws: steps every minute and caps frame sleep when a frame wakes slightly early.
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
	if err := config.Set().Screen().StyleCycleOn(true); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Screen().StyleCycleSeconds(60); err != nil {
		t.Fatal(err)
	}

	clk = base
	if d.styleCycleStep(clk, true) {
		t.Fatal("advanced on initial anchor")
	}
	for _, want := range []string{styleFlip, "addon:radio", styleClassic, styleFlip} {
		clk = clk.Add(59*time.Second + 990*time.Millisecond)
		if !d.styleCycleStep(clk, true) {
			t.Fatalf("did not advance to %q on 59.99s minute redraw", want)
		}
		if got := clockStyle(); got != want {
			t.Fatalf("displayed style = %q, want %q", got, want)
		}
	}

	// An early wake at 59s does not fire yet, and styleCycleWait caps a 60s sleep down to 1s.
	clk = clk.Add(59 * time.Second)
	if d.styleCycleStep(clk, true) {
		t.Fatal("advanced 1s early")
	}
	wait, ok := d.styleCycleWait(true)
	if !ok || wait != time.Second {
		t.Fatalf("styleCycleWait at 59s = (%v, %v), want (1s, true)", wait, ok)
	}
	if wait, ok := d.styleCycleWait(false); ok || wait != 0 {
		t.Fatalf("styleCycleWait while ineligible = (%v, %v), want (0, false)", wait, ok)
	}
	clk = clk.Add(min(time.Minute, wait))
	if !d.styleCycleStep(clk, true) || clockStyle() != "addon:radio" {
		t.Fatalf("did not advance to addon:radio after capped wait, got %q", clockStyle())
	}

	if err := config.Set().Screen().StyleCycleOn(false); err != nil {
		t.Fatal(err)
	}
	if wait, ok := d.styleCycleWait(true); ok || wait != 0 {
		t.Fatalf("styleCycleWait with cycling off = (%v, %v), want (0, false)", wait, ok)
	}
}

// While auto-cycle is on, a swipe across the clock only changes what is shown: the saved face
// stays as it is, no name is announced over the carousel, the countdown restarts so
// the face just swiped to gets its full dwell, and the cycle keeps stepping from it. Turning
// auto-cycle off afterwards leaves the saved face, and swipes save again (#1156).
func TestSwipeWhileAutoCycleOnDoesNotSave(t *testing.T) {
	base := time.Date(2026, 9, 16, 12, 0, 0, 0, time.UTC)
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
	if err := config.Set().Screen().StyleCycleOn(true); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Screen().StyleCycleSeconds(30); err != nil {
		t.Fatal(err)
	}

	// Anchor the cycle at t=0, then swipe: Classic turns to Flip on screen only.
	d.styleCycleStep(base, true)
	d.stepClockStyle(+1)
	if got := clockStyle(); got != styleFlip {
		t.Fatalf("swipe while cycling showed %q, want %q", got, styleFlip)
	}
	if saved := config.Get().Screen.ClockStyle; saved != styleClassic {
		t.Fatalf("swipe while cycling saved ClockStyle = %q, want %q unchanged", saved, styleClassic)
	}
	if name := d.styleName(time.Now()); name != "" {
		t.Fatalf("swipe while cycling said %q, want no name shown over the carousel", name)
	}

	// The swipe reset the countdown: the next step comes a full dwell after the swipe's next
	// frame, and it goes on from the face the swipe showed.
	if d.styleCycleStep(base.Add(30*time.Second), true) {
		t.Fatal("stepped a full dwell after the swipe's anchor")
	}
	if d.styleCycleStep(base.Add(59*time.Second), true) {
		t.Fatal("stepped before a full dwell after the swipe's anchor")
	}
	if !d.styleCycleStep(base.Add(60*time.Second), true) || clockStyle() != "addon:radio" {
		t.Fatalf("cycle did not continue from the swiped-to face: got %q", clockStyle())
	}
	if saved := config.Get().Screen.ClockStyle; saved != styleClassic {
		t.Fatalf("auto-cycle after a swipe saved ClockStyle = %q, want %q unchanged", saved, styleClassic)
	}

	// Turning auto-cycle off leaves the saved face, exactly as after the cycle's own steps.
	d.stepClockStyle(-1) // back to Flip, still transient
	if got := clockStyle(); got != styleFlip {
		t.Fatalf("swipe -1 while cycling showed %q, want %q", got, styleFlip)
	}
	if err := config.Set().Screen().StyleCycleOn(false); err != nil {
		t.Fatal(err)
	}
	if got := clockStyle(); got != styleClassic {
		t.Fatalf("turning auto-cycle off after a swipe left %q, want saved %q", got, styleClassic)
	}

	// With auto-cycle off again, a swipe saves the face as it always did.
	d.stepClockStyle(+1)
	if saved := config.Get().Screen.ClockStyle; saved != styleFlip {
		t.Fatalf("swipe with auto-cycle off saved %q, want %q", saved, styleFlip)
	}
}
