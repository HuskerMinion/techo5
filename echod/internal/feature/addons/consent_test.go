package addons

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Every capability is either ordinary or in bold, decided here by name: one added later fails this test
// until somebody decides, and is bold in the meantime.
func TestEveryCapabilityIsOrdinaryOrBold(t *testing.T) {
	bold := []string{addonapi.CapScreenHold, addonapi.CapPanel, addonapi.CapVoiceTranscripts, addonapi.CapMicListen,
		addonapi.CapWakeDetect, addonapi.CapHARead, addonapi.CapHACall, addonapi.CapLibraryRead,
		addonapi.CapAssistant, addonapi.CapAnswerEntities, addonapi.CapAnswerControl, addonapi.CapCameraView,
		addonapi.CapListenLonger, addonapi.CapTalk, addonapi.CapBLEConnect}
	for _, c := range addonapi.Capabilities {
		if OrdinaryCapability(c) == slices.Contains(bold, c) {
			t.Errorf("%s: ordinary %v, in the bold list %v", c, OrdinaryCapability(c), slices.Contains(bold, c))
		}
	}
	if OrdinaryCapability("something.new") {
		t.Error("a capability nobody decided on is ordinary")
	}
}

func TestOnlyOrdinary(t *testing.T) {
	before := catalog.Asks{Ports: []catalog.Port{{Proto: "tcp", Port: 1}}, Capabilities: []string{"commands", "ha.read"},
		Commands: []string{"x"}, HARead: []string{"a.b"}, Files: []catalog.FilePin{{Name: "f", SHA256: "1"}}}
	with := func(f func(a *catalog.Asks)) catalog.Asks {
		a := before
		a.Capabilities, a.Commands, a.HARead = slices.Clone(a.Capabilities), slices.Clone(a.Commands), slices.Clone(a.HARead)
		f(&a)
		return a
	}
	calls := func(a *catalog.Asks) {
		a.Capabilities, a.HACall = append(a.Capabilities, "ha.call"), []string{"light.turn_on"}
	}
	for _, c := range []struct {
		name string
		now  catalog.Asks
		want bool
	}{
		{"nothing new", before, false},
		{"a command", with(func(a *catalog.Asks) { a.Commands = append(a.Commands, "y") }), true},
		{"entities", with(func(a *catalog.Asks) {
			a.Capabilities, a.Entities = append(a.Capabilities, "entities"), []string{"sensor.y"}
		}), true},
		{"a read", with(func(a *catalog.Asks) { a.HARead = append(a.HARead, "c.d") }), true},
		{"an ordinary capability", with(func(a *catalog.Asks) { a.Capabilities = append(a.Capabilities, "screen.face") }), true},
		{"a bold one beside it", with(func(a *catalog.Asks) { a.Capabilities = append(a.Capabilities, "screen.face", "mic.listen") }), false},
		{"an unknown one", with(func(a *catalog.Asks) { a.Capabilities = append(a.Capabilities, "something.new") }), false},
		{"a port", with(func(a *catalog.Asks) { a.Ports = []catalog.Port{{Proto: "tcp", Port: 2}} }), false},
		{"root", with(func(a *catalog.Asks) { a.Root = true }), false},
		{"a new file", with(func(a *catalog.Asks) { a.Files = []catalog.FilePin{{Name: "g", SHA256: "1"}} }), false},
		{"a changed file", with(func(a *catalog.Asks) { a.Files = []catalog.FilePin{{Name: "f", SHA256: "2"}} }), false},
		{"a library folder", with(func(a *catalog.Asks) { a.Libraries = []string{"games: games"} }), false},
		{"actions", with(calls), false},
	} {
		if got := c.now.OnlyOrdinary(before, OrdinaryCapability); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
	// With actions agreed to before, a command is ordinary, and a read, which is a new target for them, is not.
	agreed := with(calls)
	now := agreed
	now.Commands = []string{"x", "y"}
	if !now.OnlyOrdinary(agreed, OrdinaryCapability) {
		t.Error("a command for an add-on with actions is not ordinary")
	}
	now.HARead = []string{"a.b", "lock.front"}
	if now.OnlyOrdinary(agreed, OrdinaryCapability) {
		t.Error("a read for an add-on with actions is ordinary")
	}
}

// ordinaryExtra is an update that adds a command and an ordinary capability.
func ordinaryExtra(v *catalog.Version) {
	v.Capabilities, v.Commands = append(v.Capabilities, "commands", "events"), []string{"refresh"}
}

// The summary says a new capability in the words of its consent line, and Install agrees to all of it.
func TestAnUpdateAddingOrdinaryThingsInstallsFromHomeAssistant(t *testing.T) {
	r := haReadRig(t, ordinaryExtra)
	s := r.state("techo5-plex")
	if s.Update == nil || !s.Update.ByHA || s.Update.OnlyReads {
		t.Fatalf("offered: %+v", s.Update)
	}
	f := &Feature{summarized: map[string]string{}}
	st := f.stateFor(s)
	want := "New in this version: sends events of its own to Home Assistant; the command refresh; " +
		"reading input_text.techo5_weather_hourly from Home Assistant. Install here agrees to it."
	if st.Title != s.Name || st.ReleaseSummary != want {
		t.Errorf("entity: title=%q summary=%q", st.Title, st.ReleaseSummary)
	}
	if err := r.m.Update(context.Background(), "techo5-plex", "stale", false, true); !errors.Is(err, ErrChanged) {
		t.Fatalf("a listing that is not the one summarized: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		done <- r.m.Update(context.Background(), "techo5-plex", f.summarized["techo5-plex"], false, true)
	}()
	eventually(t, "the new version to start", func() bool { return r.procs.count() == 2 })
	r.clock.waitPending(t, 1, trialFor)
	r.clock.Advance(trialFor)
	if err := <-done; err != nil {
		t.Fatalf("from Home Assistant: %v", err)
	}
	r.waitState("techo5-plex", StateRunning)
	if got := r.m.addons["techo5-plex"].rec.Agreed; !slices.Contains(got.Capabilities, "events") || !slices.Equal(got.Commands, []string{"refresh"}) {
		t.Errorf("agreed: %+v", got)
	}
}

// A list that does not fit in what Home Assistant keeps goes to the setup page, never cut short.
func TestOrdinaryThingsThatDoNotFitGoToTheSetupPage(t *testing.T) {
	o := &Offer{Version: "0.2.0", Ordinary: true, More: []string{"the device.state capability", "the screen capability"}}
	text, byHA := updateSummary(o)
	if byHA || !strings.Contains(text, "setup page") || strings.Contains(text, "Install here") || len([]rune(text)) > maxSummary {
		t.Errorf("by Home Assistant %v: %q", byHA, text)
	}
	o.More = []string{"the calendar.read capability"}
	if text, byHA = updateSummary(o); !byHA || !strings.Contains(text, "reads the calendars this device shows") {
		t.Errorf("by Home Assistant %v: %q", byHA, text)
	}
}

// What the voice assistant may call, what that sends out, and the entities an answer is about are agreed to
// on the setup page alone, also where only the list or the words changed; now playing is ordinary.
func TestAssistantAndAnswersAreNotOrdinary(t *testing.T) {
	before := catalog.Asks{Capabilities: []string{addonapi.CapCommands, addonapi.CapAssistant}, Commands: []string{"look", "note"},
		Assistant: []string{"look"}, Sends: "a picture, to nobody"}
	with := func(change func(*catalog.Asks)) catalog.Asks {
		a := before
		a.Capabilities = slices.Clone(before.Capabilities)
		change(&a)
		return a
	}
	for name, c := range map[string]struct {
		asks catalog.Asks
		want bool
	}{
		"a command more for the assistant": {with(func(a *catalog.Asks) { a.Assistant = []string{"look", "note"} }), false},
		"other words for what it sends":    {with(func(a *catalog.Asks) { a.Sends = "a picture, to a service" }), false},
		"a command, and the assistant's": {with(func(a *catalog.Asks) {
			a.Commands, a.Assistant = []string{"look", "note", "scan"}, []string{"look", "scan"}
		}), false},
		"a command of its own": {with(func(a *catalog.Asks) { a.Commands = []string{"look", "note", "scan"} }), true},
		"answers":              {with(func(a *catalog.Asks) { a.Capabilities = append(a.Capabilities, addonapi.CapAnswerEntities) }), false},
		"control":              {with(func(a *catalog.Asks) { a.Capabilities = append(a.Capabilities, addonapi.CapAnswerControl) }), false},
		"now playing":          {with(func(a *catalog.Asks) { a.Capabilities = append(a.Capabilities, addonapi.CapNowPlaying) }), true},
	} {
		if got := c.asks.OnlyOrdinary(before, OrdinaryCapability); got != c.want {
			t.Errorf("%s: ordinary %v, want %v", name, got, c.want)
		}
	}
	first := catalog.Asks{Capabilities: []string{addonapi.CapCommands}, Commands: []string{"look"}}
	if before.OnlyOrdinary(first, OrdinaryCapability) {
		t.Error("the assistant itself is ordinary")
	}
}
