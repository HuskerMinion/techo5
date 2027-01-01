package setup

import (
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

func TestSpeakerGainFormValidation(t *testing.T) {
	for _, tc := range []struct {
		value, was              string
		available, changed, bad bool
	}{
		{"5", "0", true, true, false}, {"0", "5", true, true, false},
		{"6", "0", true, true, false}, {"5", "5", true, false, false},
		{"7", "0", true, false, true}, {"10", "0", true, false, true},
		{"11", "0", true, false, true}, {"-1", "0", true, false, true},
		{"1.5", "0", true, false, true}, {"NaN", "0", true, false, true},
		{"5", "0", false, false, true},
	} {
		form := url.Values{"gain": {tc.value}, "was_gain": {tc.was}}
		r := httptest.NewRequest("POST", "/setup/save", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		_ = r.ParseForm()
		_, changed, problem := gainLevel(r, tc.available)
		if changed != tc.changed || (problem != "") != tc.bad {
			t.Errorf("gain=%q was=%q supported=%t: changed=%t problem=%q", tc.value, tc.was, tc.available, changed, problem)
		}
	}
}

// Speaker and voice changes what was changed on the page and leaves the rest as it now stands.
func TestSpeakerAndVoiceSavesOnlyWhatChanged(t *testing.T) {
	f, c := in(t)
	quiet := media.Get().QuietChoices()
	if len(quiet) < 2 {
		t.Fatalf("quiet hours offer %v", quiet)
	}
	vol := strconv.Itoa(media.Get().Volume())
	to := post(t, f, c, url.Values{"what": {"speaker"}, "tab": {"sound"},
		"volume": {vol}, "was_volume": {vol},
		"quiet": {quiet[1]}, "was_quiet": {quiet[0]},
		"dnd": {"yes"}, "was_dnd": {"false"}})
	if to.Query().Get("problem") != "" {
		t.Fatalf("saving said %q", to.Query().Get("problem"))
	}
	if got := media.Get().Quiet(); got != quiet[1] {
		t.Errorf("quiet hours are %q, want %q", got, quiet[1])
	}
	if !config.Get().Home.DoNotDisturb {
		t.Error("do not disturb did not turn on")
	}

	// The same page saved again, with do not disturb now off elsewhere: what it showed is not put back.
	if err := config.Set().Home().DoNotDisturb(false); err != nil {
		t.Fatal(err)
	}
	post(t, f, c, url.Values{"what": {"speaker"}, "tab": {"sound"}, "quiet": {quiet[1]}, "was_quiet": {quiet[1]},
		"dnd": {"yes"}, "was_dnd": {"true"}})
	if config.Get().Home.DoNotDisturb {
		t.Error("a save that did not change do not disturb turned it back on")
	}

	if to := post(t, f, c, url.Values{"what": {"speaker"}, "tab": {"sound"}, "quiet": {"Sometimes"}, "was_quiet": {quiet[0]}}); to.Query().Get("problem") == "" {
		t.Error("quiet hours took a choice that is not offered")
	}
}

// Quiet hours of somebody's own: the times count when they are changed or Custom is chosen, a choice from the
// list wins over them, and times that cannot be used save nothing at all.
func TestQuietHoursOfYourOwnFromThePage(t *testing.T) {
	f, c := in(t)
	save := func(quiet, was, start, end string) string {
		t.Helper()
		to := post(t, f, c, url.Values{"what": {"speaker"}, "tab": {"sound"}, "quiet": {quiet}, "was_quiet": {was},
			"quietstart": {start}, "was_quietstart": {"22:00"}, "quietend": {end}, "was_quietend": {"07:00"},
			"dnd": {"yes"}, "was_dnd": {"false"}})
		return to.Query().Get("problem")
	}
	off, preset := media.Get().QuietChoices()[0], media.Get().QuietChoices()[2]
	for _, s := range []struct{ quiet, was, start, end, want string }{
		{off, off, "22:00", "07:00", ""},
		{off, off, "21:30", "07:00", "21:30-07:00"},
		{media.QuietCustom, off, "19:00", "07:00", "19-7"},
		{preset, off, "21:30", "07:00", "22-6"},
	} {
		if err := config.Set().Speaker().QuietHours(""); err != nil {
			t.Fatal(err)
		}
		if problem := save(s.quiet, s.was, s.start, s.end); problem != "" {
			t.Fatalf("%+v: %s", s, problem)
		}
		if got := config.Get().Speaker.QuietHours; got != s.want {
			t.Errorf("%+v saved %q", s, got)
		}
	}
	if err := config.Set().Home().DoNotDisturb(false); err != nil {
		t.Fatal(err)
	}
	for _, end := range []string{"19:00", ""} {
		if save(media.QuietCustom, off, "19:00", end) == "" || config.Get().Speaker.QuietHours != "22-6" || config.Get().Home.DoNotDisturb {
			t.Errorf("19:00 to %q: quiet hours %q, do not disturb %v", end, config.Get().Speaker.QuietHours, config.Get().Home.DoNotDisturb)
		}
	}
}

// Choosing a wake word that is not set up saves the rest of the form, says which word is used instead, and
// the page shows that word as the one chosen.
func TestSavingAWordNotSetUpSaysWhatIsHeardInstead(t *testing.T) {
	f, c := in(t)
	const alexa, nabu = "vendor_alexa", "okay_nabu"
	wake.Lib().SetVendorWords([]wake.Model{{ID: alexa, Phrase: "Alexa (Amazon, not set up)", NotSetUp: true}, {ID: nabu, Phrase: "Okay Nabu"}})
	t.Cleanup(func() { wake.Lib().SetVendorWords(nil) })
	voice.Get().OnWakeWord(func([]string) []string { return []string{nabu} }, nil)
	const hint, chosen = "listens to Okay Nabu for now", `<option value="okay_nabu" selected>`

	to := post(t, f, c, url.Values{"what": {"speaker"}, "tab": {"sound"},
		"wakeword": {alexa}, "was_wakeword": {"hey_jarvis"},
		"dnd": {"yes"}, "was_dnd": {"false"}})
	page := get(f, "/setup?"+to.RawQuery, c).Body.String()
	for _, want := range []string{"Saved. ", hint, chosen} {
		if !strings.Contains(page, want) {
			t.Errorf("the page after saving does not have %q", want)
		}
	}
	if !config.Get().Home.DoNotDisturb {
		t.Error("do not disturb did not turn on")
	}

	// Saved while the engine was still there: the page shows the word heard, and saving something else
	// leaves the saved word, which loads once the engine is back.
	if err := config.Set().Wake(0).Choice(alexa, ""); err != nil {
		t.Fatal(err)
	}
	if page = get(f, "/setup?tab=sound", c).Body.String(); !strings.Contains(page, chosen) {
		t.Error("the page does not show the word that is heard")
	}
	to = post(t, f, c, url.Values{"what": {"speaker"}, "tab": {"sound"},
		"wakeword": {nabu}, "was_wakeword": {nabu}, "dnd": {}, "was_dnd": {"true"}})
	if page = get(f, "/setup?"+to.RawQuery, c).Body.String(); strings.Contains(page, hint) {
		t.Error("saving something else speaks of the wake word")
	}
	if got := config.Get().Wake.Slot(0).ID; got != alexa {
		t.Errorf("saving something else left the wake word %q, want %q", got, alexa)
	}
}

// Bass, treble and Speaker EQ are on the Sound tab, and a save changes only the ones changed there.
func TestSpeakerToneAndEQ(t *testing.T) {
	f, c := in(t)
	haveTone(t, true)
	media.Get().SetBass(2)
	media.Get().SetTreble(-1)
	t.Cleanup(func() { media.Get().SetBass(0); media.Get().SetTreble(0) })
	page := get(f, "/setup?tab=sound", c).Body.String()
	for _, want := range []string{`name="was_bass" value="2"`, `name="was_treble" value="-1"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the Sound tab does not have %q", want)
		}
	}
	if has, want := strings.Contains(page, `name="eq"`), media.Get().EQAvailable(); has != want {
		t.Errorf("Speaker EQ on the Sound tab: %v, want %v", has, want)
	}
	eq := media.Get().SpeakerEQ()
	form := url.Values{"what": {"speaker"}, "tab": {"sound"}, "bass": {"-4"}, "was_bass": {"2"},
		"treble": {"3"}, "was_treble": {"3"}, "was_eq": {strconv.FormatBool(eq)}}
	if !eq {
		form.Set("eq", "yes")
	}
	if to := post(t, f, c, form); to.Query().Get("problem") != "" {
		t.Fatalf("saving said %q", to.Query().Get("problem"))
	}
	if s := config.Get().Speaker; s.Bass != -4 || s.Treble != -1 || s.ASPWanted() == eq {
		t.Errorf("bass %v, treble %v, EQ %v; want -4, the -1 it had, %v", s.Bass, s.Treble, s.ASPWanted(), !eq)
	}
	if has := strings.Contains(get(f, "/setup?tab=sound", c).Body.String(), "Needs Speaker EQ"); has != (eq && media.Get().ToneNeedsEQ()) {
		t.Errorf("the page says bass and treble need Speaker EQ: %v, with it %v", has, !eq)
	}
	media.Get().SetSpeakerEQ(eq)

	// Out of range saves nothing, the other field included.
	to := post(t, f, c, url.Values{"what": {"speaker"}, "tab": {"sound"}, "bass": {"1"}, "was_bass": {"-4"},
		"treble": {"99"}, "was_treble": {"-1"}})
	if to.Query().Get("problem") == "" || config.Get().Speaker.Bass != -4 {
		t.Errorf("treble 99: problem %q, bass %v", to.Query().Get("problem"), config.Get().Speaker.Bass)
	}
}

// haveTone makes Bass and Treble work, or not, whatever this build's board.
func haveTone(t *testing.T, there bool) {
	was := speaker.ToneAvailable
	speaker.ToneAvailable = func() bool { return there }
	t.Cleanup(func() { speaker.ToneAvailable = was })
}

// Where bass and treble would do nothing, the Sound tab leaves them out, and a page from before that still
// saves the rest without them (#1339).
func TestSpeakerToneHiddenWhereItDoesNothing(t *testing.T) {
	f, c := in(t)
	media.Get().SetBass(2)
	t.Cleanup(func() { media.Get().SetBass(0) })
	haveTone(t, false)
	page := get(f, "/setup?tab=sound", c).Body.String()
	for _, gone := range []string{`name="bass"`, `name="treble"`} {
		if strings.Contains(page, gone) {
			t.Errorf("the Sound tab still has %s", gone)
		}
	}
	if !strings.Contains(page, `name="volume"`) {
		t.Error("the Sound tab lost its volume")
	}
	to := post(t, f, c, url.Values{"what": {"speaker"}, "tab": {"sound"}, "bass": {"5"}, "was_bass": {"2"}})
	if to.Query().Get("problem") != "" || config.Get().Speaker.Bass != 2 {
		t.Errorf("a stale page: problem %q, bass %v, want the 2 it had", to.Query().Get("problem"), config.Get().Speaker.Bass)
	}
}
