package setup

import (
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

func screenForm(style, slideshow string, art bool) url.Values {
	v := url.Values{"clockstyle": {style}, "slideshow": {slideshow}, "art": {""}}
	if art {
		v.Set("art", config.SlideshowArtInstead)
	}
	return v
}

// The screen's section saves the clock style through the display's own choice (which tells Home
// Assistant), the slideshow's mode, and weather art; what the device does not have is refused.
func TestTheScreenSectionSaves(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	chosen := 0
	SetScreen(&ScreenChoices{Styles: []string{"Classic", "Big", "Words"}, Current: func() int { return chosen }, Choose: func(i int) { chosen = i }})
	t.Cleanup(func() { SetScreen(nil) })

	if p := saveScreen(form(screenForm("2", config.SlideshowBackground, true))); p != "" {
		t.Fatal(p)
	}
	if chosen != 2 || home.Get().SlideshowMode() != config.SlideshowBackground || home.Get().SlideshowArtMode() != config.SlideshowArtInstead {
		t.Errorf("saved style %d, slideshow %q, art %q", chosen, home.Get().SlideshowMode(), home.Get().SlideshowArtMode())
	}
	if p := saveScreen(form(screenForm("2", "", true))); p != "" || home.Get().SlideshowMode() != "" {
		t.Errorf("choosing Off with the art already set left the slideshow %q (%s)", home.Get().SlideshowMode(), p)
	}
	for _, bad := range []url.Values{screenForm("9", "", false), screenForm("x", "", false), screenForm("0", "sideways", false)} {
		if p := saveScreen(form(bad)); p == "" {
			t.Errorf("%v was saved", bad)
		}
	}
}

func TestWeatherArtSelectOnSetupPage(t *testing.T) {
	t.Cleanup(config.UseWithRestore(filepath.Join(t.TempDir(), "state.json")))
	SetScreen(&ScreenChoices{Styles: []string{"Classic"}, Current: func() int { return 0 }, Choose: func(int) {}})
	t.Cleanup(func() { SetScreen(nil) })

	// Default renders the select with Off selected.
	w := httptest.NewRecorder()
	screenSection(w, "tok")
	body := w.Body.String()
	for _, want := range []string{
		`<label for="art">Weather art</label><select id="art" name="art">`,
		`<option value="" selected>Off</option>`,
		`<option value="instead">Instead of photos</option>`,
		`<option value="between">Between photos</option>`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in screen section", want)
		}
	}

	// Saving Between photos with slideshow off turns slideshow on behind the clock.
	v := screenForm("0", "", false)
	v.Set("art", config.SlideshowArtBetween)
	if p := saveScreen(form(v)); p != "" {
		t.Fatal(p)
	}
	if home.Get().SlideshowArtMode() != config.SlideshowArtBetween || home.Get().SlideshowMode() != config.SlideshowBackground {
		t.Fatalf("saved art=%q mode=%q, want between/background", home.Get().SlideshowArtMode(), home.Get().SlideshowMode())
	}

	// Summary reflects Between photos in both background and screensaver modes.
	if got := strings.Join(screenSummaryName("Classic", config.SlideshowBackground, config.SlideshowArtBetween), " · "); got != "Classic clock · photos and weather art behind the clock" {
		t.Errorf("background summary = %q", got)
	}
	if got := strings.Join(screenSummaryName("Classic", config.SlideshowScreensaver, config.SlideshowArtBetween), " · "); got != "Classic clock · photos and weather art as a screensaver" {
		t.Errorf("screensaver summary = %q", got)
	}

	// Unknown values are rejected without changing the saved setting.
	bad := screenForm("0", config.SlideshowBackground, false)
	bad.Set("art", "sometimes")
	if p := saveScreen(form(bad)); p == "" || home.Get().SlideshowArtMode() != config.SlideshowArtBetween {
		t.Fatalf("bad art accepted: err=%q mode=%q", p, home.Get().SlideshowArtMode())
	}

	// A page loaded before the three-way choice sends the old switch's "yes": kept as instead of photos.
	old := screenForm("0", config.SlideshowBackground, false)
	old.Set("art", "yes")
	if p := saveScreen(form(old)); p != "" || home.Get().SlideshowArtMode() != config.SlideshowArtInstead {
		t.Fatalf("old page's art=yes: err=%q mode=%q, want instead", p, home.Get().SlideshowArtMode())
	}
	back := screenForm("0", config.SlideshowBackground, false)
	back.Set("art", config.SlideshowArtBetween)
	if p := saveScreen(form(back)); p != "" {
		t.Fatal(p)
	}

	// A form omitting the art field leaves the saved mode alone.
	omitted := url.Values{"clockstyle": {"0"}, "slideshow": {config.SlideshowScreensaver}}
	if p := saveScreen(form(omitted)); p != "" || home.Get().SlideshowArtMode() != config.SlideshowArtBetween {
		t.Fatalf("omitted art changed mode: err=%q mode=%q", p, home.Get().SlideshowArtMode())
	}
}

// A device without a screen shows no such section, and refuses a save of it.
func TestNoScreenNoSection(t *testing.T) {
	SetScreen(nil)
	w := httptest.NewRecorder()
	screenSection(w, "tok")
	if strings.Contains(w.Body.String(), "Clock style") {
		t.Error("a device with no screen offered a clock style")
	}
	if saveScreen(form(screenForm("0", "", false))) == "" {
		t.Error("a device with no screen saved one")
	}
}

// The World style's places are saved as typed, a space taken for the underscore; an unknown zone or
// one too many is refused with the rest of the form, and an empty field is the style's own places.
func TestTheScreenSectionSavesWorldPlaces(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	chosen := 0
	SetScreen(&ScreenChoices{Styles: []string{"Classic", "World"}, Current: func() int { return chosen }, Choose: func(i int) { chosen = i },
		Places: 2})
	t.Cleanup(func() { SetScreen(nil) })
	with := func(style, world string) url.Values {
		v := screenForm(style, "", false)
		v.Set("world", world)
		return v
	}

	if p := saveScreen(form(with("1", " Europe/Paris,America/Los Angeles ,, UTC"))); p != "" {
		t.Fatal(p)
	}
	want := []string{"Europe/Paris", "America/Los_Angeles", "UTC"}
	if got := config.Get().Screen.WorldClocks; !slices.Equal(got, want) || chosen != 1 {
		t.Errorf("saved %q (style %d), want %q", got, chosen, want)
	}

	for _, bad := range []string{"Europe/Atlantis", "Local", "Asia/Tokyo, Mars/Olympus", "UTC, Europe/Paris, Asia/Tokyo, Europe/Berlin"} {
		p := saveScreen(form(with("0", bad)))
		if p == "" {
			t.Errorf("%q was saved", bad)
		}
		if got := config.Get().Screen.WorldClocks; !slices.Equal(got, want) || chosen != 1 {
			t.Errorf("after %q the places are %q and the style %d", bad, got, chosen)
		}
	}
	if p := saveScreen(form(with("1", "Mars/Olympus"))); !strings.Contains(p, "Mars/Olympus") {
		t.Errorf("the refusal %q does not name the zone", p)
	}

	// A form without the field (an older page) leaves the places alone.
	if p := saveScreen(form(screenForm("1", "", false))); p != "" {
		t.Fatal(p)
	}
	if got := config.Get().Screen.WorldClocks; !slices.Equal(got, want) {
		t.Errorf("a form without the field changed the places to %q", got)
	}

	if p := saveScreen(form(with("1", "  "))); p != "" {
		t.Fatal(p)
	}
	if got := config.Get().Screen.WorldClocks; len(got) != 0 {
		t.Errorf("an empty field left %q", got)
	}
}

// The section shows the places saved, says how many fit here, and escapes what it shows.
func TestTheScreenSectionShowsWorldPlaces(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	SetScreen(&ScreenChoices{Styles: []string{"Classic"}, Current: func() int { return 0 }, Choose: func(int) {}, Places: 2})
	t.Cleanup(func() { SetScreen(nil) })
	if err := config.Set().Screen().WorldClocks([]string{"Europe/Paris", `"><b>`}); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	screenSection(w, "tok")
	body := w.Body.String()
	for _, want := range []string{"World clock places", `value="Europe/Paris, &#34;&gt;&lt;b&gt;"`, "shows the first 2"} {
		if !strings.Contains(body, want) {
			t.Errorf("the section has no %q", want)
		}
	}
	if strings.Contains(body, `"><b>`) {
		t.Error("the places were not escaped")
	}
}

// The swipe setting on the setup page: ticked on a new device, and saved unticked.
func TestTheSwipeSettingOnTheSetupPage(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	set := false
	SetScreen(&ScreenChoices{Styles: []string{"Classic"}, Current: func() int { return 0 }, Choose: func(int) {},
		Swipe: func(on bool) { set = true; _ = config.Set().Screen().NoStyleSwipe(!on) }})
	t.Cleanup(func() { SetScreen(nil) })
	w := httptest.NewRecorder()
	screenSection(w, "tok")
	if !strings.Contains(w.Body.String(), `name="swipe" value="yes" style="width:auto" checked`) {
		t.Error("not ticked on a new device")
	}
	if p := saveScreen(form(screenForm("0", "", false))); p != "" {
		t.Fatal(p)
	}
	if !set || !config.Get().Screen.NoStyleSwipe {
		t.Error("unticking it did not turn it off")
	}
}

// Swipe for volume on the setup page (#243): ticked on a new device, saved unticked, and back on when
// ticked again.
func TestTheVolumeSwipeSettingOnTheSetupPage(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	set := 0
	SetScreen(&ScreenChoices{Styles: []string{"Classic"}, Current: func() int { return 0 }, Choose: func(int) {},
		VolumeSwipe: func(on bool) { set++; _ = config.Set().Screen().NoVolumeSwipe(!on) }})
	t.Cleanup(func() { SetScreen(nil) })
	w := httptest.NewRecorder()
	screenSection(w, "tok")
	if !strings.Contains(w.Body.String(), `name="volumeswipe" value="yes" style="width:auto" checked`) {
		t.Error("not ticked on a new device")
	}
	if p := saveScreen(form(screenForm("0", "", false))); p != "" {
		t.Fatal(p)
	}
	if set != 1 || !config.Get().Screen.NoVolumeSwipe {
		t.Error("unticking it did not turn it off")
	}
	on := screenForm("0", "", false)
	on.Set("volumeswipe", "yes")
	if p := saveScreen(form(on)); p != "" {
		t.Fatal(p)
	}
	if set != 2 || config.Get().Screen.NoVolumeSwipe {
		t.Error("ticking it did not turn it back on")
	}
	if p := saveScreen(form(on)); p != "" || set != 2 {
		t.Errorf("a save that left it as it was set it again (%s)", p)
	}
}

// Screen ignores room light commands on the setup page (#179): unticked on a new device, so nothing
// changes on an update, saved ticked, not set again by a save that leaves it as it is, and not offered by
// a screen that has not handed in the way to set it.
func TestTheRoomLightsSettingOnTheSetupPage(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	var got []bool
	SetScreen(&ScreenChoices{Styles: []string{"Classic"}, Current: func() int { return 0 }, Choose: func(int) {},
		IgnoreRoomLights: func(on bool) { got = append(got, on); _ = config.Set().Screen().IgnoreRoomLights(on) }})
	t.Cleanup(func() { SetScreen(nil) })
	w := httptest.NewRecorder()
	screenSection(w, "tok")
	if !strings.Contains(w.Body.String(), `name="roomlights" value="yes" style="width:auto">`) {
		t.Error("not offered unticked on a new device")
	}
	if p := saveScreen(form(screenForm("0", "", false))); p != "" {
		t.Fatal(p)
	}
	if len(got) != 0 {
		t.Errorf("a save that left it unticked set it %v", got)
	}
	ticked := screenForm("0", "", false)
	ticked.Set("roomlights", "yes")
	if p := saveScreen(form(ticked)); p != "" {
		t.Fatal(p)
	}
	if len(got) != 1 || !got[0] || !config.Get().Screen.IgnoreRoomLights {
		t.Errorf("ticking it: set %v, ignored %v; want it set on once", got, config.Get().Screen.IgnoreRoomLights)
	}
	w = httptest.NewRecorder()
	screenSection(w, "tok")
	if !strings.Contains(w.Body.String(), `name="roomlights" value="yes" style="width:auto" checked`) {
		t.Error("not ticked once it is on")
	}

	SetScreen(&ScreenChoices{Styles: []string{"Classic"}, Current: func() int { return 0 }, Choose: func(int) {}})
	w = httptest.NewRecorder()
	screenSection(w, "tok")
	if strings.Contains(w.Body.String(), `name="roomlights"`) {
		t.Error("offered without a way to set it")
	}
}

// The note tying swiping to Tap on the clock shows only where there is a Tap on the clock (the Show,
// not the Spot).
func TestTheSwipeNoteOnlyWithATapOnTheClock(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	t.Cleanup(func() { SetScreen(nil) })
	const note = "Tap on the clock is Nothing"
	for _, c := range []struct {
		name string
		taps []string
	}{{"no Tap on the clock", nil}, {"a Tap on the clock", []string{"Assist", "Nothing"}}} {
		SetScreen(&ScreenChoices{Styles: []string{"Classic"}, Current: func() int { return 0 }, Choose: func(int) {},
			Swipe: func(bool) {}, Taps: c.taps, TapNow: func() int { return 0 }, ChooseTap: func(int) {}})
		w := httptest.NewRecorder()
		screenSection(w, "tok")
		if got, want := strings.Contains(w.Body.String(), note), c.taps != nil; got != want {
			t.Errorf("%s: the note shown %v, want %v", c.name, got, want)
		}
	}
}

// Photo countdown on the setup page (#656): in with the screensaver's own choices, unticked on a new
// device, saved ticked and saved unticked again; a form from before it had the screensaver's rows leaves
// it as it is.
func TestThePhotoCountdownOnTheSetupPage(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	SetScreen(&ScreenChoices{Styles: []string{"Classic"}, Current: func() int { return 0 }, Choose: func(int) {}})
	t.Cleanup(func() { SetScreen(nil) })
	shown := func() string {
		w := httptest.NewRecorder()
		screenSection(w, "tok")
		s := w.Body.String()
		saver := s[strings.Index(s, `<div class="saveronly">`):]
		return saver[:strings.Index(saver, `</div>`)]
	}
	if !strings.Contains(shown(), `name="savercountdown" value="yes" style="width:auto">`) {
		t.Error("not offered unticked with the screensaver's choices on a new device")
	}
	ticked := screenForm("0", config.SlideshowScreensaver, false)
	ticked.Set("saverclock", "")
	ticked.Set("savercountdown", "yes")
	if p := saveScreen(form(ticked)); p != "" {
		t.Fatal(p)
	}
	if !home.Get().SlideshowCountdown() {
		t.Fatal("ticking it did not turn it on")
	}
	if !strings.Contains(shown(), `name="savercountdown" value="yes" style="width:auto" checked`) {
		t.Error("not ticked once it is on")
	}
	if p := saveScreen(form(screenForm("0", config.SlideshowScreensaver, false))); p != "" || !home.Get().SlideshowCountdown() {
		t.Errorf("a form without the screensaver's rows turned it off (%s)", p)
	}
	ticked.Del("savercountdown")
	if p := saveScreen(form(ticked)); p != "" || home.Get().SlideshowCountdown() {
		t.Errorf("unticking it left it on (%s)", p)
	}
}

// The sunrise and sunset entities are on the Screen tab under the clock style, saved tidied, emptied to
// go back to the worked-out times, and refused when they are not entity IDs; a form from before them
// leaves them as they are.
func TestTheSunEntitiesSave(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	SetScreen(&ScreenChoices{Styles: []string{"Classic", "Sun"}, Current: func() int { return 1 }, Choose: func(int) {}})
	t.Cleanup(func() { SetScreen(nil) })

	v := screenForm("1", "", false)
	v.Set("sunrise", " Sensor.Sunrise_Effective ")
	v.Set("sunset", "sensor.sunset_effective")
	if p := saveScreen(form(v)); p != "" {
		t.Fatal(p)
	}
	if h := config.Get().Home; h.SunriseEntity != "sensor.sunrise_effective" || h.SunsetEntity != "sensor.sunset_effective" {
		t.Errorf("saved %q and %q", h.SunriseEntity, h.SunsetEntity)
	}
	w := httptest.NewRecorder()
	screenSection(w, "tok")
	page := w.Body.String()
	style, rise := strings.Index(page, `name="clockstyle"`), strings.Index(page, `value="sensor.sunrise_effective"`)
	if style < 0 || rise < style || !strings.Contains(page, `<label for="sunset">Sunset entity</label>`) {
		t.Error("the sunrise and sunset entities are not shown under the clock style")
	}

	if p := saveScreen(form(screenForm("1", "", false))); p != "" || config.Get().Home.SunriseEntity == "" {
		t.Errorf("a form without the rows changed them (%s)", p)
	}
	bad := screenForm("1", "", false)
	bad.Set("sunrise", "seven o'clock")
	if p := saveScreen(form(bad)); p == "" || config.Get().Home.SunriseEntity != "sensor.sunrise_effective" {
		t.Errorf("a sunrise that is not an entity was taken (%s)", p)
	}
	v.Set("sunrise", "")
	v.Set("sunset", "")
	if p := saveScreen(form(v)); p != "" {
		t.Fatal(p)
	}
	if h := config.Get().Home; h.SunriseEntity != "" || h.SunsetEntity != "" {
		t.Errorf("emptied, they are %q and %q", h.SunriseEntity, h.SunsetEntity)
	}
}

// Night light brightness (1 to 10) sits on the Screen tab for every screen device (#840), saves only when
// changed from was_nightglow so an open browser tab does not overwrite a change made on the screen, and
// rejects out-of-range values.
func TestTheScreenSectionSavesNightLightBrightness(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	glow := 6
	SetScreen(&ScreenChoices{
		Styles: []string{"Classic"}, Current: func() int { return 0 }, Choose: func(int) {},
		GlowNow: func() int { return glow }, SetGlow: func(v int) { glow = v },
	})
	t.Cleanup(func() { SetScreen(nil) })

	w := httptest.NewRecorder()
	screenSection(w, "tok")
	body := w.Body.String()
	for _, want := range []string{`id="nightglow" name="nightglow" type="number" min="1" max="10" step="1" value="6"`, `name="was_nightglow" value="6"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in %s", want, body)
		}
	}

	v := screenForm("0", "", false)
	v.Set("nightglow", "2")
	v.Set("was_nightglow", "6")
	if p := saveScreen(form(v)); p != "" || glow != 2 {
		t.Fatalf("saving nightglow=2: glow=%d err=%q", glow, p)
	}

	// Simulate the device changing glow to 8 while an old browser tab still had 6/was_6: saving another
	// setting must leave glow at 8.
	glow = 8
	v = screenForm("0", "", false)
	v.Set("nightglow", "6")
	v.Set("was_nightglow", "6")
	if p := saveScreen(form(v)); p != "" || glow != 8 {
		t.Fatalf("unchanged nightglow clobbered external change: glow=%d err=%q", glow, p)
	}

	for _, bad := range []string{"0", "11", "-1", "abc", ""} {
		v = screenForm("0", "", false)
		v.Set("nightglow", bad)
		v.Set("was_nightglow", "8")
		if p := saveScreen(form(v)); p == "" || glow != 8 {
			t.Errorf("bad nightglow=%q accepted (glow=%d, err=%q)", bad, glow, p)
		}
	}
}

// Show Microphone off and Subtle mute ring sit on the Screen tab where offered, save through their
// callbacks, and stay as they are when a form without has_micoff / has_mutering is posted.
func TestTheScreenSectionSavesMuteIndicators(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	here := false
	SetScreen(&ScreenChoices{
		Styles: []string{"Classic"}, Current: func() int { return 0 }, Choose: func(int) {},
		ShowMicOffHere: func() bool { return here },
		ShowMicOff:     func(on bool) { _ = config.Set().Screen().NoMicOffPill(!on) },
	})
	t.Cleanup(func() { SetScreen(nil) })

	w := httptest.NewRecorder()
	screenSection(w, "tok")
	if strings.Contains(w.Body.String(), `name="micoff"`) {
		t.Fatal("micoff offered when ShowMicOffHere is false")
	}

	here = true
	SetScreen(&ScreenChoices{
		Styles: []string{"Classic"}, Current: func() int { return 0 }, Choose: func(int) {},
		ShowMicOffHere: func() bool { return here },
		ShowMicOff:     func(on bool) { _ = config.Set().Screen().NoMicOffPill(!on) },
		SubtleMuteRing: func(on bool) { _ = config.Set().Screen().MuteRingSubtle(on) },
	})
	w = httptest.NewRecorder()
	screenSection(w, "tok")
	body := w.Body.String()
	for _, want := range []string{`name="micoff" value="yes" style="width:auto" checked`, `name="has_micoff" value="1"`, `name="mutering" value="yes"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in %s", want, body)
		}
	}

	// Posting an older form without has_micoff / has_mutering leaves both untouched.
	if p := saveScreen(form(screenForm("0", "", false))); p != "" || config.Get().Screen.NoMicOffPill || config.Get().Screen.MuteRingSubtle {
		t.Fatalf("legacy form changed mute settings: err=%q screen=%+v", p, config.Get().Screen)
	}

	v := screenForm("0", "", false)
	v.Set("has_micoff", "1") // unchecked -> off
	v.Set("has_mutering", "1")
	v.Set("mutering", "yes")
	if p := saveScreen(form(v)); p != "" || !config.Get().Screen.NoMicOffPill || !config.Get().Screen.MuteRingSubtle {
		t.Fatalf("saving micoff=off mutering=on failed: err=%q screen=%+v", p, config.Get().Screen)
	}
}

// Screen skin sits on the Screen tab where offered (Show and Spot), saves by name through the
// display's callback into config, skips stale was_skin values so an open browser tab does not
// overwrite a change made on the device, and rejects a name the device does not offer.
func TestTheScreenSectionSavesSkin(t *testing.T) {
	f, c := in(t)
	skins := []string{"None", "LCARS", "E-ink"}
	values := map[string]string{"None": "", "LCARS": "lcars", "E-ink": "eink"}
	chosen := "None"
	SetScreen(&ScreenChoices{
		Styles:     []string{"Classic"},
		Current:    func() int { return 0 },
		Choose:     func(int) {},
		Skins:      skins,
		SkinNow:    func() string { return chosen },
		ChooseSkin: func(l string) { chosen = l; _ = config.Set().Screen().Skin(values[l]) },
	})
	t.Cleanup(func() { SetScreen(nil) })

	w := httptest.NewRecorder()
	screenSection(w, "tok")
	body := w.Body.String()
	for _, want := range []string{
		`<label for="skin">Skin</label><select id="skin" name="skin">`,
		`<option value="None" selected>None</option>`,
		`<option value="LCARS">LCARS</option>`,
		`<option value="E-ink">E-ink</option>`,
		`<input type="hidden" name="was_skin" value="None">`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in screen section", want)
		}
	}
	if hasScreen {
		if page := get(f, "/setup?tab=screen", c).Body.String(); !strings.Contains(page, `<select id="skin" name="skin">`) {
			t.Fatal("screen tab did not render the skin select")
		}
	}

	v := screenForm("0", "", false)
	v.Set("what", "screen")
	v.Set("skin", "LCARS")
	v.Set("was_skin", "None")
	to := post(t, f, c, v)
	if to.Query().Get("tab") != formTab("screen") || to.Query().Get("saved") != "1" || to.Query().Get("at") != "screen" {
		t.Fatalf("unexpected redirect %s", to)
	}
	if chosen != "LCARS" || config.Get().Screen.Skin != "lcars" {
		t.Fatalf("saved skin %q config=%q, want LCARS / lcars", chosen, config.Get().Screen.Skin)
	}

	// Simulate an external change to E-ink while an older browser tab still had LCARS/was_skin=LCARS:
	// saving another screen setting must not overwrite E-ink.
	chosen = "E-ink"
	_ = config.Set().Screen().Skin("eink")
	v = screenForm("0", "", false)
	v.Set("skin", "LCARS")
	v.Set("was_skin", "LCARS")
	if p := saveScreen(form(v)); p != "" || chosen != "E-ink" || config.Get().Screen.Skin != "eink" {
		t.Fatalf("stale was_skin overwrote external change: chosen=%q config=%q err=%q", chosen, config.Get().Screen.Skin, p)
	}

	// A form from before skin was added leaves skin untouched.
	if p := saveScreen(form(screenForm("0", "", false))); p != "" || chosen != "E-ink" || config.Get().Screen.Skin != "eink" {
		t.Fatalf("legacy form changed skin: chosen=%q config=%q err=%q", chosen, config.Get().Screen.Skin, p)
	}

	// Names the device does not offer are rejected without changing skin.
	for _, bad := range []string{"1", "lcars", "Gone (Add-on)", ""} {
		v = screenForm("0", "", false)
		v.Set("skin", bad)
		v.Set("was_skin", "E-ink")
		if p := saveScreen(form(v)); p == "" || chosen != "E-ink" || config.Get().Screen.Skin != "eink" {
			t.Errorf("bad skin=%q accepted (chosen=%q config=%q err=%q)", bad, chosen, config.Get().Screen.Skin, p)
		}
	}

	// The list changing between the page and the save (an add-on's skin coming before LCARS) still
	// saves the skin picked, by its name, not the one now in its place.
	skins = []string{"None", "Paper (Field kit)", "LCARS", "E-ink"}
	values["Paper (Field kit)"] = "addon:fieldkit"
	SetScreen(&ScreenChoices{
		Styles: []string{"Classic"}, Current: func() int { return 0 }, Choose: func(int) {},
		Skins: skins[:1], SkinList: func() []string { return skins },
		SkinNow:    func() string { return chosen },
		ChooseSkin: func(l string) { chosen = l; _ = config.Set().Screen().Skin(values[l]) },
	})
	v = screenForm("0", "", false)
	v.Set("skin", "LCARS")
	v.Set("was_skin", "E-ink")
	if p := saveScreen(form(v)); p != "" || chosen != "LCARS" || config.Get().Screen.Skin != "lcars" {
		t.Fatalf("a changed list saved chosen=%q config=%q err=%q, want LCARS", chosen, config.Get().Screen.Skin, p)
	}

	// When no skins are offered, the control is not rendered.
	SetScreen(&ScreenChoices{Styles: []string{"Classic"}, Current: func() int { return 0 }, Choose: func(int) {}})
	w = httptest.NewRecorder()
	screenSection(w, "tok")
	if strings.Contains(w.Body.String(), `name="skin"`) {
		t.Error("skin offered when Skins is empty")
	}
}

// Add-on home faces (face1) appear at the end of Clock style by name on the setup page, preserve
// the World option's class, save by name even if the list shifts, skip stale was_clockstyle, reject
// unknown names, and reflect a reset back to Classic.
func TestTheScreenSectionListsAndSavesAddonFaces(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	styles := []string{"Classic", "World", "Radio (Add-on)"}
	values := map[string]string{"Classic": "", "World": "world", "Radio (Add-on)": "addon:radio"}
	chosen := "Classic"
	SetScreen(&ScreenChoices{
		Styles:      styles,
		StyleList:   func() []string { return styles },
		StyleNow:    func() string { return chosen },
		ChooseStyle: func(l string) { chosen = l; _ = config.Set().Screen().ClockStyle(values[l]) },
	})
	t.Cleanup(func() { SetScreen(nil) })

	w := httptest.NewRecorder()
	screenSection(w, "tok")
	body := w.Body.String()
	for _, want := range []string{
		`<option value="Classic" selected>Classic</option>`,
		`<option value="World" class="world">World</option>`,
		`<option value="Radio (Add-on)">Radio (Add-on)</option>`,
		`<input type="hidden" name="was_clockstyle" value="Classic">`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in screen section:\n%s", want, body)
		}
	}

	// Choosing the add-on face saves it by name.
	v := screenForm("Radio (Add-on)", "", false)
	v.Set("was_clockstyle", "Classic")
	if p := saveScreen(form(v)); p != "" || chosen != "Radio (Add-on)" || config.Get().Screen.ClockStyle != "addon:radio" {
		t.Fatalf("saving Radio (Add-on): chosen=%q config=%q err=%q", chosen, config.Get().Screen.ClockStyle, p)
	}

	// Stale was_clockstyle from an older tab leaves an external reset to Classic alone.
	chosen = "Classic"
	_ = config.Set().Screen().ClockStyle("")
	v = screenForm("Radio (Add-on)", "", false)
	v.Set("was_clockstyle", "Radio (Add-on)")
	if p := saveScreen(form(v)); p != "" || chosen != "Classic" || config.Get().Screen.ClockStyle != "" {
		t.Fatalf("stale was_clockstyle overwrote reset: chosen=%q config=%q err=%q", chosen, config.Get().Screen.ClockStyle, p)
	}

	// Unknown or removed style names are rejected.
	v = screenForm("Removed (Add-on)", "", false)
	v.Set("was_clockstyle", "Classic")
	if p := saveScreen(form(v)); p == "" || chosen != "Classic" {
		t.Fatalf("unknown clock style accepted: chosen=%q err=%q", chosen, p)
	}

	// List shifting (a new add-on inserted ahead of Radio) still saves Radio by name.
	styles = []string{"Classic", "World", "Clocky (Add-on)", "Radio (Add-on)"}
	v = screenForm("Radio (Add-on)", "", false)
	v.Set("was_clockstyle", "Classic")
	if p := saveScreen(form(v)); p != "" || chosen != "Radio (Add-on)" || config.Get().Screen.ClockStyle != "addon:radio" {
		t.Fatalf("shifted list saved chosen=%q config=%q err=%q", chosen, config.Get().Screen.ClockStyle, p)
	}
}

// Swipe face selection, custom order (with touch-friendly Up/Down buttons and no-JS fallback),
// and optional auto-cycle live on the Screen tab next to Swipe between clock styles (#974).
func TestTheScreenSectionSwipeRotationAndAutoCycle(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	faces := []SwipeFace{
		{Key: config.ClassicSwipeKey, Label: "Classic"},
		{Key: "big", Label: "Big"},
		{Key: "words", Label: "Words"},
		{Key: "addon:radio", Label: `Radio <FM> (Add-on)`},
	}
	notified := 0
	SetScreen(&ScreenChoices{
		Styles:               []string{"Classic", "Big", "Words"},
		Current:              func() int { return 0 },
		Choose:               func(int) {},
		SwipeFaces:           func() []SwipeFace { return faces },
		SwipeRotationChanged: func() { notified++ },
	})
	t.Cleanup(func() { SetScreen(nil) })

	// Default render: every installed face is checked in default order, first Up and last Down are
	// disabled, a hidden default submit button precedes Up/Down, HTML is escaped, and auto-cycle is
	// off with the suggested 30-second dwell in its field.
	w := httptest.NewRecorder()
	screenSection(w, "tok")
	body := w.Body.String()
	for _, want := range []string{
		`<button type="submit" class="vh" tabindex="-1" aria-hidden="true"></button>`,
		`<input type="hidden" name="has_swipe_faces" value="1">`,
		`name="swipe_order" value="classic"`,
		`name="swipe_face" value="classic" style="width:auto" checked`,
		`value="up:classic" class="quiet swipe-up" aria-label="Move Classic up" disabled`,
		`value="down:addon:radio" class="quiet swipe-down" aria-label="Move Radio &lt;FM&gt; (Add-on) down" disabled`,
		`Radio &lt;FM&gt; (Add-on)`,
		`name="stylecycle" value="yes" style="width:auto">`,
		`<input id="stylecyclesec" name="stylecyclesec" type="number" min="10" max="86400" step="1" value="30">`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in screen section", want)
		}
	}
	if strings.Contains(body, `Radio <FM>`) {
		t.Error("add-on label was not HTML-escaped")
	}

	// Save a custom order and subset with auto-cycle on and a 300-second dwell.
	v := screenForm("0", "", false)
	v.Set("has_swipe_faces", "1")
	v["swipe_order"] = []string{"addon:radio", "words", config.ClassicSwipeKey, "big"}
	v["swipe_face"] = []string{"addon:radio", config.ClassicSwipeKey}
	v.Set("stylecycle", "yes")
	v.Set("stylecyclesec", "300")
	if p := saveScreen(form(v)); p != "" {
		t.Fatal(p)
	}
	sc := config.Get().Screen
	if !slices.Equal(sc.SwipeOrder, []string{"addon:radio", "words", config.ClassicSwipeKey, "big"}) {
		t.Errorf("SwipeOrder = %q", sc.SwipeOrder)
	}
	if !slices.Equal(sc.SwipeExclude, []string{"words", "big"}) {
		t.Errorf("SwipeExclude = %q", sc.SwipeExclude)
	}
	if sc.StyleCycleSeconds != 300 || notified != 1 {
		t.Errorf("StyleCycleSeconds = %d, notified = %d", sc.StyleCycleSeconds, notified)
	}

	// No-JS fallback: submitting swipe_move swaps adjacent rows before saving.
	v = screenForm("0", "", false)
	v.Set("has_swipe_faces", "1")
	v["swipe_order"] = []string{"addon:radio", "words", config.ClassicSwipeKey, "big"}
	v["swipe_face"] = []string{"addon:radio", config.ClassicSwipeKey}
	v.Set("swipe_move", "up:classic")
	v.Set("stylecycle", "yes")
	v.Set("stylecyclesec", "300")
	if p := saveScreen(form(v)); p != "" {
		t.Fatal(p)
	}
	if got := config.Get().Screen.SwipeOrder; !slices.Equal(got, []string{"addon:radio", config.ClassicSwipeKey, "words", "big"}) {
		t.Errorf("after swipe_move=up:classic, SwipeOrder = %q", got)
	}

	v["swipe_order"] = []string{"addon:radio", config.ClassicSwipeKey, "words", "big"}
	v.Set("swipe_move", "down:addon:radio")
	if p := saveScreen(form(v)); p != "" {
		t.Fatal(p)
	}
	if got := config.Get().Screen.SwipeOrder; !slices.Equal(got, []string{config.ClassicSwipeKey, "addon:radio", "words", "big"}) {
		t.Errorf("after swipe_move=down:addon:radio, SwipeOrder = %q", got)
	}

	// Rendering skips a saved face that was removed and appends a newly installed add-on ticked.
	faces = []SwipeFace{
		{Key: config.ClassicSwipeKey, Label: "Classic"},
		{Key: "big", Label: "Big"},
		{Key: "words", Label: "Words"},
		{Key: "addon:news", Label: "News (Add-on)"},
	}
	w = httptest.NewRecorder()
	screenSection(w, "tok")
	body = w.Body.String()
	if strings.Contains(body, `value="addon:radio"`) {
		t.Error("removed add-on face still appeared in the swipe list")
	}
	if !strings.Contains(body, `name="swipe_face" value="addon:news" style="width:auto" checked`) {
		t.Error("newly installed add-on face was not appended checked")
	}

	// Saving an older tab that did not know about addon:news keeps addon:news appended and enabled.
	v = screenForm("0", "", false)
	v.Set("has_swipe_faces", "1")
	v["swipe_order"] = []string{"words", config.ClassicSwipeKey, "big"}
	v["swipe_face"] = []string{"words", config.ClassicSwipeKey}
	v.Set("stylecycle", "yes")
	v.Set("stylecyclesec", "300")
	if p := saveScreen(form(v)); p != "" {
		t.Fatal(p)
	}
	sc = config.Get().Screen
	if !slices.Equal(sc.SwipeOrder, []string{"words", config.ClassicSwipeKey, "big", "addon:news"}) {
		t.Errorf("new add-on not appended on save: SwipeOrder = %q", sc.SwipeOrder)
	}
	if !slices.Equal(sc.SwipeExclude, []string{"big"}) {
		t.Errorf("new add-on was wrongly excluded: SwipeExclude = %q", sc.SwipeExclude)
	}

	// Invalid auto-cycle dwell is rejected without mutating saved config or notifying display.
	beforeNotify := notified
	for _, bad := range []string{"0", "9", "86401", "abc"} {
		v = screenForm("0", "", false)
		v.Set("has_swipe_faces", "1")
		v["swipe_order"] = []string{config.ClassicSwipeKey, "big", "words", "addon:news"}
		v["swipe_face"] = []string{config.ClassicSwipeKey, "big", "words", "addon:news"}
		v.Set("stylecycle", "yes")
		v.Set("stylecyclesec", bad)
		if p := saveScreen(form(v)); p == "" {
			t.Errorf("bad stylecyclesec=%q was accepted", bad)
		}
		if config.Get().Screen.StyleCycleSeconds != 300 || notified != beforeNotify {
			t.Fatalf("bad stylecyclesec=%q mutated config (%d) or notified (%d vs %d)",
				bad, config.Get().Screen.StyleCycleSeconds, notified, beforeNotify)
		}
	}

	// Unticking every face is refused without mutating the saved selection or notifying display.
	beforeOrder := slices.Clone(config.Get().Screen.SwipeOrder)
	beforeExclude := slices.Clone(config.Get().Screen.SwipeExclude)
	beforeNotify = notified
	v = screenForm("0", "", false)
	v.Set("has_swipe_faces", "1")
	v["swipe_order"] = []string{config.ClassicSwipeKey, "big", "words", "addon:news"}
	v.Set("stylecycle", "yes")
	v.Set("stylecyclesec", "300")
	if p := saveScreen(form(v)); p != tr("web_screen_swipe_faces_empty") {
		t.Fatalf("unticking every face returned %q, want %q", p, tr("web_screen_swipe_faces_empty"))
	}
	sc = config.Get().Screen
	if !slices.Equal(sc.SwipeOrder, beforeOrder) || !slices.Equal(sc.SwipeExclude, beforeExclude) ||
		sc.StyleCycleSeconds != 300 || notified != beforeNotify {
		t.Fatalf("empty swipe selection mutated config (order=%q exclude=%q cycle=%d) or notified (%d vs %d)",
			sc.SwipeOrder, sc.SwipeExclude, sc.StyleCycleSeconds, notified, beforeNotify)
	}

	// Legacy form without has_swipe_faces leaves swipe rotation and auto-cycle untouched.
	if p := saveScreen(form(screenForm("0", "", false))); p != "" {
		t.Fatal(p)
	}
	if config.Get().Screen.StyleCycleSeconds != 300 || len(config.Get().Screen.SwipeOrder) == 0 {
		t.Errorf("legacy form changed swipe settings: %+v", config.Get().Screen)
	}

	// Restoring all faces in default order with auto-cycle off normalizes saved fields back to
	// empty; the dwell survives the switch off, so it is still the one the owner set.
	v = screenForm("0", "", false)
	v.Set("has_swipe_faces", "1")
	v["swipe_order"] = []string{config.ClassicSwipeKey, "big", "words", "addon:news"}
	v["swipe_face"] = []string{config.ClassicSwipeKey, "big", "words", "addon:news"}
	if p := saveScreen(form(v)); p != "" {
		t.Fatal(p)
	}
	sc = config.Get().Screen
	if len(sc.SwipeOrder) != 0 || len(sc.SwipeExclude) != 0 || sc.StyleCycleOn || sc.StyleCycleSeconds != 300 {
		t.Errorf("default restoration left non-empty config: order=%q exclude=%q on=%v cycle=%d",
			sc.SwipeOrder, sc.SwipeExclude, sc.StyleCycleOn, sc.StyleCycleSeconds)
	}

	// Off, the seconds in the hidden field are not saved.
	v.Set("stylecyclesec", "30")
	if p := saveScreen(form(v)); p != "" {
		t.Fatal(p)
	}
	if sc := config.Get().Screen; sc.StyleCycleOn || sc.StyleCycleSeconds != 300 {
		t.Errorf("saved with auto-cycle off: on=%v seconds=%d, want the 300 there was", sc.StyleCycleOn, sc.StyleCycleSeconds)
	}

	// When SwipeFaces is not supplied, the controls are omitted.
	SetScreen(&ScreenChoices{Styles: []string{"Classic"}, Current: func() int { return 0 }, Choose: func(int) {}})
	w = httptest.NewRecorder()
	screenSection(w, "tok")
	if strings.Contains(w.Body.String(), `name="has_swipe_faces"`) || strings.Contains(w.Body.String(), `name="stylecycle"`) {
		t.Error("swipe rotation controls rendered when SwipeFaces is nil")
	}
}
