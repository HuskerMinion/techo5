//go:build !panel

package setup

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Every capability of the add-on API has its line on the consent screen, word for word: changing one
// is a decision, and this test is where that shows.
func TestEveryCapabilityHasItsConsentLine(t *testing.T) {
	want := map[string]string{
		"commands":          "Adds commands Home Assistant and voice can call: next, start cooking.",
		"assistant":         "Lets this device's voice assistant run these commands by itself, and gives their answers to the AI service it uses: start cooking.",
		"events":            "Sends events of its own to Home Assistant.",
		"speak":             "Says words on this device.",
		"sound":             "Plays short sounds on this device.",
		"timers":            "Sets timers that ring on this device (silent in quiet hours).",
		"keepawake":         "Keeps the screen on while you use it.",
		"settings":          "Has settings of its own on this page.",
		"entities":          "Adds entities to Home Assistant: sensor.step.",
		"media":             "Plays video and audio from the network on this device.",
		"radio.control":     "Sees this device's radio stations and plays them on its radio.",
		"screen":            "Shows a page of its own under the Add-ons tab, and a small card over the clock, which may stay over the night clock, dimmed.",
		"screen.full":       "Can show its page on the whole screen, without the name bar; the × in its corner and a swipe down from the top always leave it.",
		"screen.hold":       "Holds the screen on its page when Home Assistant asks, with touches going only to its page and swipes nowhere; hold both volume buttons for 5 seconds or use this page to end it.",
		"panel":             "Takes the whole screen to run its own display, receiving touches and playing audio through this device; swipe down from the top edge, hold both volume buttons for 5 seconds, or use this page to leave it.",
		"video.stream":      "Streams video from its panel through this device's hardware video decoder.",
		"turn.style":        "Adds its own look for voice turns, on the screen or the light ring, shown while you talk to this device. It never sees what is said.",
		"screen.skin":       "Adds its own skin for the whole screen: colors, cards and a picture behind them, chosen with the Skin setting. It sees nothing on the screen.",
		"screen.face":       "Can be chosen as the home screen, shown instead of the clock when nothing else is on the screen.",
		"screen.standin":    "Can show its page in place of TECHO5's forecast page, if you choose it.",
		"library.read":      "Reads the files in the folders of your network libraries that you choose for it: Your game collection; Saved games.",
		"camera.view":       "Shows the cameras you choose on this screen, and takes still pictures from them while they are shown.",
		"ble.connect":       "Connects to these Bluetooth devices when they are near this device, and talks to them: ES-SNG01, Flower care.",
		"listen.longer":     "Can keep the device listening for a while after an answer, without the wake word. What is said near it in that time goes to your voice service.",
		"voice.events":      "Knows when somebody talks to this device (listening, thinking, answering), never what is said.",
		"voice.transcripts": "Gets the words of everything said to this device, and its answers, as text: what anyone near it says to it reaches this add-on's code.",
		"answer.entities":   "Is told which Home Assistant entities an answer is about, whichever they are, the rooms they are in, and the state they are in for two minutes: lights, locks, temperatures and the like, never cameras, people or calendars, and never what was said.",
		"answer.control":    "Controls the Home Assistant entities an answer is about when somebody touches its page or card, and is told their state for as long as that goes on: lights, switches, fans, humidifiers, heating and cooling, blinds, playback and volume. Never locks, alarms, scenes or scripts, and it opens nothing Home Assistant has as a door, garage, gate or window.",
		"mic.listen":        "Hears the room through this device's microphones, all the time, as audio: anything said or played near it reaches this add-on's code.",
		"wake.detect":       "Adds wake words to this device and starts a voice turn whenever it reports hearing a wake word you chose from it.",
		"talk":              "Answers a wake word you choose for it. From then until the conversation ends, everything said near this device goes to this add-on as sound, and it can send it to an internet service.",
		"ha.read":           "Reads these from Home Assistant, as they change: light.example, weather.example (its temperature).",
		"ha.call":           "Asks Home Assistant to run these actions, on the entities it reads and no others: light.turn_on, light.turn_off.",
		"buttons":           "Is told when this device's buttons are pressed; the device still does what it always does.",
		"buttons.claim":     "Takes presses of this device's action button for itself; the device then leaves those presses to it.",
		"sound.tone":        "Changes the tone of everything this device plays, with up to 5 filters, within 6 dB.",
		"volume.set":        "Changes the volume of this device and mutes or unmutes its speaker.",
		"device.state":      "Knows whether the microphones are muted, the volume, whether the speaker is muted, the screen, night, Do not disturb and quiet hours, and whether Home Assistant and Wi-Fi are connected, with the signal's strength.",
		"alarms.read":       "Sees the alarms and timers set on this device.",
		"weather.read":      "Reads this device's weather and forecast: now, today's high and low, and the next few hours.",
		"calendar.read":     "Reads the calendars this device shows: the titles and times of events now and in the next two weeks.",
		"sound.upload":      "Plays sounds you upload for it on this page.",
		"audio.play":        "Plays its own audio on this device's speaker, whenever it runs, and is told when the device needs the speaker (a call, a voice request, an alarm).",
		"nowplaying":        "Shows what it plays on this device and gets the play, pause and skip buttons pressed for it.",
	}
	l := plexListing(true, "", false)
	l.Version.API, l.Version.Capabilities = 1, addonapi.Capabilities
	l.Version.Commands, l.Version.Entities = []string{"next", "start_cooking"}, []string{"sensor.step"}
	l.Version.HARead, l.Version.HACall = []string{"light.example", "weather.example:temperature"}, []string{"light.turn_on", "light.turn_off"}
	l.Version.Assistant = &addonapi.Assistant{Commands: []addonapi.AssistantCommand{{Name: "start_cooking", Description: "Starts a recipe."}},
		Sends: "Sends the recipe's name to <Example AI>"}
	l.Version.Talk = &addonapi.TalkTerms{Sends: "To <Example AI>, which bills you"}
	l.Version.Libraries = []addonapi.LibraryUse{{ID: "roms", For: "Your game collection"}, {ID: "saves", For: "Saved games"}}
	l.Version.BLE = []string{"ES-SNG01", "Flower care"}
	for _, c := range addonapi.Capabilities {
		if got := capabilityLine(c, l.Version); got != want[c] {
			t.Errorf("%s says %q, not %q", c, got, want[c])
		}
	}
	if len(want) != len(addonapi.Capabilities) {
		t.Errorf("%d lines checked for %d capabilities", len(want), len(addonapi.Capabilities))
	}
	// They are on the card above the box, with the rest of what it asks.
	w := httptest.NewRecorder()
	addonsAvailable(w, "tok", []addons.Listing{l})
	body := strings.Join(strings.Fields(w.Body.String()), " ")
	for _, line := range want {
		i := strings.Index(body, escaped(line))
		if i < 0 || i > strings.Index(body, "Add-ons run on this device") {
			t.Errorf("the line %q is not above the warning:\n%s", line, body)
		}
	}
	// Holding the screen, the transcripts' line and what reaches into the rest of the home are in bold,
	// as root is, and no other capability's line is.
	for _, c := range []string{addonapi.CapScreenHold, addonapi.CapPanel, addonapi.CapVoiceTranscripts, addonapi.CapAnswerEntities, addonapi.CapAnswerControl, addonapi.CapMicListen, addonapi.CapWakeDetect, addonapi.CapHARead, addonapi.CapHACall,
		addonapi.CapLibraryRead, addonapi.CapAssistant, addonapi.CapBLEConnect} {
		if !strings.Contains(body, "<li><strong>"+escaped(want[c])+"</strong></li>") {
			t.Errorf("the %s line is not in bold:\n%s", c, body)
		}
	}
	// What the assistant's commands send out is a line of its own, bold too, in the author's words.
	if !strings.Contains(body, "<li><strong>What it sends out, in its author's words: Sends the recipe&#39;s name to &lt;Example AI&gt;</strong></li>") {
		t.Errorf("what it sends out is not said in bold:\n%s", body)
	}
	if !strings.Contains(body, "<li><strong>Where the sound goes, in its author's words: To &lt;Example AI&gt;, which bills you</strong></li>") {
		t.Errorf("where the sound goes is not said in bold:\n%s", body)
	}
	if n := strings.Count(body, "<li><strong>"); n != 17 {
		t.Errorf("%d lines in bold", n)
	}
	// A listing without the API says nothing of it.
	w = httptest.NewRecorder()
	addonsAvailable(w, "tok", []addons.Listing{plexListing(true, "", false)})
	if strings.Contains(w.Body.String(), "Home Assistant and voice") {
		t.Error("a listing without the API shows a capability")
	}
}

func escaped(s string) string { return strings.ReplaceAll(s, "'", "&#39;") }

// An add-on's secret setting is never kept in a refused form, whatever it is called.
func TestAnAddonsSecretIsLeftOutOfTheStash(t *testing.T) {
	var s rejectedForms
	s.keep("tok", "addon-settings", url.Values{addonhost.SecretPrefix + "token": {"s3cret"}, addonhost.FieldPrefix + "address": {"http://x"}, "id": {"meals"}})
	got := s.byID["tok"].fields
	if got.Get(addonhost.SecretPrefix+"token") != "" || got.Get(addonhost.FieldPrefix+"address") != "http://x" {
		t.Errorf("kept %v", got)
	}
}

// A secret is never put back in the page: its field is empty, and says whether one is set.
func TestAnAddonsSettingsFormNeverShowsASecret(t *testing.T) {
	schema := &addonapi.Settings{Test: true, Fields: []addonapi.Setting{
		{Key: "address", Label: "Mealie address", Type: addonapi.TypeString, Max: 200},
		{Key: "token", Label: "API token", Type: addonapi.TypeSecret},
		{Key: "loud", Label: "Read aloud", Type: addonapi.TypeBool},
		{Key: "size", Label: "Servings", Type: addonapi.TypeNumber, Min: 1, Max: 12, Step: 1},
		{Key: "unit", Label: "Units", Type: addonapi.TypeSelect, Options: []string{"metric", "US"}},
	}}
	w := httptest.NewRecorder()
	addonSettingsForm(w, "tok", "meals", schema, map[string]any{"address": "http://mealie.local", "token": "s3cret",
		"loud": true, "size": 4.0, "unit": "US"})
	body := w.Body.String()
	if strings.Contains(body, "s3cret") {
		t.Fatalf("the secret is in the page:\n%s", body)
	}
	for _, want := range []string{`value="addon-settings"`, `name="set_address" value="http://mealie.local" maxlength="200"`,
		`type="password" name="secret_token" value=""`, "set; leave empty to keep it", `name="clear_token"`,
		`name="set_loud" value="yes" checked`, `name="set_size" value="4" min="1" max="12" step="1"`,
		`<option value="US" selected>`, `name="test" value="yes"`} {
		if !strings.Contains(body, want) {
			t.Errorf("lacks %q:\n%s", want, body)
		}
	}
}

// An update asking for a new capability says it as its consent line does.
func TestAnUpdateSaysANewCapabilityAsItsLine(t *testing.T) {
	got := moreWords([]string{"the speak capability", "the commands capability", "the command back", "port 4000/tcp"})
	want := []string{"Says words on this device", "Adds commands Home Assistant and voice can call", "the command back", "port 4000/tcp"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("said %q", got)
	}
	// The transcripts' and room audio lines are said whole: what follows their colons must not be lost.
	got = moreWords([]string{"the voice.transcripts capability", "the mic.listen capability"})
	want = []string{
		"Gets the words of everything said to this device, and its answers, as text: what anyone near it says to it reaches this add-on's code",
		"Hears the room through this device's microphones, all the time, as audio: anything said or played near it reaches this add-on's code",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("said %q", got)
	}
}

type fakeTranscriber struct{ on, words bool }

func (f fakeTranscriber) Transcribing(string) bool { return f.on }
func (f fakeTranscriber) WordsSent() bool          { return f.words }

// An add-on granted transcripts says on its card, in bold, that it gets the words said to the device
// while it is connected, or that it gets none while Send voice text is off; any other says nothing.
func TestAnAddonGettingTheWordsSaysSo(t *testing.T) {
	for _, c := range []struct {
		f    fakeTranscriber
		want string
	}{
		{fakeTranscriber{on: true, words: true}, "<strong>Connected, and getting the words said to this device.</strong>"},
		{fakeTranscriber{on: true}, "<strong>Connected; it gets no words while Send voice text is off.</strong>"},
		{fakeTranscriber{words: true}, ""},
	} {
		w := httptest.NewRecorder()
		addonTranscribing(w, "meals", c.f)
		if got := w.Body.String(); (c.want == "" && got != "") || !strings.Contains(got, c.want) {
			t.Errorf("%+v: %q", c.f, got)
		}
	}
}

type fakeHolder struct{ id string }

func (f fakeHolder) Holding() string { return f.id }

// While an add-on holds the screen, its card on the setup page says so in bold and offers a button to
// release the screen without stopping the add-on.
func TestAnAddonHoldingTheScreenShowsReleaseOnItsCard(t *testing.T) {
	w := httptest.NewRecorder()
	addonHoldingNote(w, "meals", fakeHolder{id: "meals"})
	addonReleaseForm(w, "tok", "meals", fakeHolder{id: "meals"})
	body := w.Body.String()
	for _, want := range []string{"<strong>Holding the screen on its page.</strong>", `value="addon-release"`, ">Release the screen</button>"} {
		if !strings.Contains(body, want) {
			t.Errorf("lacks %q:\n%s", want, body)
		}
	}
	w = httptest.NewRecorder()
	addonHoldingNote(w, "meals", fakeHolder{id: "other"})
	addonReleaseForm(w, "tok", "meals", fakeHolder{id: "other"})
	if w.Body.Len() != 0 {
		t.Errorf("non-holding add-on rendered %q", w.Body.String())
	}
}
