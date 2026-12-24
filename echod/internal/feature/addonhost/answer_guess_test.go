package addonhost

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

func TestWhatARecognizedSentenceShows(t *testing.T) {
	areas := []hass.Area{{ID: "hall", Name: "Hall"}, {ID: "bath", Name: "Bath", Temp: "sensor.bath_temperature"}}
	for _, c := range []struct{ name, result, own, want string }{
		{"the lights of the room", `{"match":true,"source":"builtin","intent":{"name":"HassTurnOff"},"slots":{"area":"Hall","domain":"light"},
			"targets":{"light.b":{"matched":true},"light.a":{"matched":true}}}`, "", "light.a light.b"},
		{"no match", `{"match":false,"intent":{"name":"HassTurnOff"},"slots":{"name":"x"},"targets":{"light.a":{"matched":true}}}`, "", ""},
		{"an automation's sentence", `{"match":true,"source":"trigger"}`, "", ""},
		{"a room and nothing more", `{"match":true,"intent":{"name":"HassTurnOff"},"slots":{"area":"Hall"},"targets":{"light.a":{"matched":true},"switch.b":{"matched":true}}}`, "", ""},
		{"a brightness in a room", `{"match":true,"intent":{"name":"HassLightSet"},"slots":{"area":"Hall","brightness":40},
			"targets":{"light.a":{"matched":true},"switch.b":{"matched":true}}}`, "", "light.a"},
		{"which are on", `{"match":true,"intent":{"name":"HassGetState"},"slots":{"domain":"light","state":"on"},
			"targets":{"light.a":{"matched":false},"light.b":{"matched":true}}}`, "", "light.b"},
		{"is it on, and it is not", `{"match":true,"intent":{"name":"HassGetState"},"slots":{"name":"A","state":"on"},"targets":{"light.a":{"matched":false}}}`, "", "light.a"},
		{"somebody's place", `{"match":true,"intent":{"name":"HassGetState"},"slots":{"name":"Someone"},"targets":{"person.someone":{"matched":true}}}`, "", ""},
		{"how warm, by the room's sensor", `{"match":true,"intent":{"name":"HassClimateGetTemperature"},"slots":{"area":"Bath"},
			"targets":{"light.c":{"matched":true},"climate.bath":{"matched":true},"sensor.bath_temperature":{"matched":true}}}`, "", "sensor.bath_temperature"},
		{"how warm, by the thermostat", `{"match":true,"intent":{"name":"HassClimateGetTemperature"},"slots":{"area":"Hall"},
			"targets":{"light.c":{"matched":true},"climate.hall":{"matched":true},"sensor.cpu":{"matched":true}}}`, "", "climate.hall"},
		{"how warm, in this room", `{"match":true,"intent":{"name":"HassClimateGetTemperature"},"slots":{},"targets":{}}`, "bath", "sensor.bath_temperature"},
		{"how warm, in a room without", `{"match":true,"intent":{"name":"HassClimateGetTemperature"},"slots":{},"targets":{}}`, "hall", ""},
	} {
		var r hass.Recognized
		if err := json.Unmarshal([]byte(c.result), &r); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(recognizedIDs(r, areas, c.own), " "); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// guessRig is an answerRig whose Home Assistant says each sentence is about light.example, once let.
func guessRig(t *testing.T) (*hostRig, *addonapi.Client, chan struct{}) {
	t.Helper()
	r, _, c := answerRig(t, addonapi.CapVoiceEvents, addonapi.CapAnswerEntities)
	let := make(chan struct{}, 10)
	r.h.answers.about = func(ctx context.Context, _ string) ([]string, error) {
		select {
		case <-let:
			return []string{"light.example"}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return r, c, let
}

// What Home Assistant answers by itself is shown as the reply begins, whichever is known first, and once.
func TestATurnWithoutTheActionIsShown(t *testing.T) {
	r, c, let := guessRig(t)
	for _, early := range []bool{true, false} {
		r.h.voiceChanged(voice.State{Phase: addonapi.VoiceListening})
		r.h.voiceChanged(voice.State{Phase: addonapi.VoiceThinking, Heard: "the light"})
		if early {
			let <- struct{}{}
			noAnswer(t, c)
		}
		r.h.voiceChanged(voice.State{Phase: addonapi.VoiceReplying, Heard: "the light", Reply: "on"})
		if !early {
			let <- struct{}{}
		}
		if a, _ := nextAnswer(t, c); a == nil || !a.Voice || len(a.Entities) != 1 || a.Entities[0] != "light.example" {
			t.Fatalf("early %v: %+v", early, a)
		}
		nextAnswer(t, c)
		r.h.voiceChanged(voice.State{Phase: addonapi.VoiceReplying, Heard: "the light", Reply: "on", Audio: true})
		noAnswer(t, c)
		r.h.voiceChanged(voice.State{Phase: addonapi.VoiceIdle})
	}
}

// The action says what the answer was about: nothing worked out from the words comes after it, and one that
// was shown before it is replaced and not added to.
func TestTheActionGoesBeforeTheWords(t *testing.T) {
	r, c, let := guessRig(t)
	r.h.voiceChanged(voice.State{Phase: addonapi.VoiceThinking, Heard: "how warm"})
	_ = r.h.answers.show("sensor.warm", "ctx", 0)
	nextAnswer(t, c)
	nextAnswer(t, c)
	let <- struct{}{}
	r.h.voiceChanged(voice.State{Phase: addonapi.VoiceReplying, Heard: "how warm", Reply: "21"})
	noAnswer(t, c)

	// The follow-up, listened for with no pause, is a turn of its own.
	r.h.voiceChanged(voice.State{Phase: addonapi.VoiceListening})
	r.h.voiceChanged(voice.State{Phase: addonapi.VoiceThinking, Heard: "and now"})
	let <- struct{}{}
	r.h.voiceChanged(voice.State{Phase: addonapi.VoiceReplying, Heard: "and now", Reply: "21"})
	if a, _ := nextAnswer(t, c); a == nil || a.Entities[0] != "light.example" {
		t.Fatalf("the words' answer is %+v", a)
	}
	nextAnswer(t, c)
	_ = r.h.answers.show("sensor.warm", "ctx", 0)
	if a, _ := nextAnswer(t, c); a == nil || len(a.Entities) != 1 || a.Entities[0] != "sensor.warm" {
		t.Fatalf("the action's answer is %+v", a)
	}
}

// An automation's answer that comes in a turn stays: nothing worked out from the words takes its place.
func TestAnAutomationsAnswerInATurnStays(t *testing.T) {
	r, c, let := guessRig(t)
	automation := func() {
		t.Helper()
		if err := r.h.answers.show("sensor.warm", "", 0); err != nil {
			t.Fatal(err)
		}
		if a, _ := nextAnswer(t, c); a == nil || a.Voice || a.Entities[0] != "sensor.warm" {
			t.Fatalf("the automation's answer is %+v", a)
		}
		nextAnswer(t, c)
	}
	for _, while := range []string{addonapi.VoiceThinking, addonapi.VoiceReplying} {
		r.h.voiceChanged(voice.State{Phase: addonapi.VoiceListening})
		r.h.voiceChanged(voice.State{Phase: addonapi.VoiceThinking, Heard: "the light"})
		if while == addonapi.VoiceThinking {
			automation()
		}
		r.h.voiceChanged(voice.State{Phase: addonapi.VoiceReplying, Heard: "the light", Reply: "on"})
		if while == addonapi.VoiceReplying {
			automation()
		}
		r.h.voiceChanged(voice.State{Phase: addonapi.VoiceReplying, Heard: "the light", Reply: "on", Audio: true})
		let <- struct{}{} // the words' answer comes late
		noAnswer(t, c)
		r.h.voiceChanged(voice.State{Phase: addonapi.VoiceIdle})
	}

	// The next turn's words are shown again.
	r.h.voiceChanged(voice.State{Phase: addonapi.VoiceListening})
	r.h.voiceChanged(voice.State{Phase: addonapi.VoiceThinking, Heard: "the light"})
	r.h.voiceChanged(voice.State{Phase: addonapi.VoiceReplying, Heard: "the light", Reply: "on"})
	let <- struct{}{}
	if a, _ := nextAnswer(t, c); a == nil || !a.Voice || a.Entities[0] != "light.example" {
		t.Fatalf("the next turn's answer is %+v", a)
	}
}

// A question Home Assistant asks of its own is said as a reply is, straight from idle, and is no turn.
func TestAQuestionFromHomeAssistantIsNoTurn(t *testing.T) {
	r, c, let := guessRig(t)
	r.h.voiceChanged(voice.State{Phase: addonapi.VoiceReplying, Reply: "shall I?"})
	r.h.voiceChanged(voice.State{Phase: addonapi.VoiceReplying, Reply: "shall I?", Audio: true})
	if err := r.h.answers.show("sensor.warm", "ctx", 0); err != nil {
		t.Fatal(err)
	}
	noAnswer(t, c) // a turn elsewhere
	if err := r.h.answers.show("sensor.warm", "", 0); err != nil {
		t.Fatal(err)
	}
	if a, _ := nextAnswer(t, c); a == nil || a.Voice {
		t.Fatalf("an automation's answer is %+v", a)
	}
	nextAnswer(t, c)

	// What answers it is a turn like any other.
	r.h.voiceChanged(voice.State{Phase: addonapi.VoiceListening})
	r.h.voiceChanged(voice.State{Phase: addonapi.VoiceThinking, Heard: "the light"})
	r.h.voiceChanged(voice.State{Phase: addonapi.VoiceReplying, Heard: "the light", Reply: "on"})
	let <- struct{}{}
	if a, _ := nextAnswer(t, c); a == nil || !a.Voice || a.Entities[0] != "light.example" {
		t.Fatalf("the turn's answer is %+v", a)
	}
}

// With Send voice text off the words are asked about nowhere.
func TestWordsThatAreKeptAreNotAskedAbout(t *testing.T) {
	r, c, let := guessRig(t)
	was := wordsSent
	wordsSent = func() bool { return false }
	defer func() { wordsSent = was }()
	let <- struct{}{}
	r.h.voiceChanged(voice.State{Phase: addonapi.VoiceThinking, Heard: "the light"})
	r.h.voiceChanged(voice.State{Phase: addonapi.VoiceReplying, Heard: "the light", Reply: "on"})
	noAnswer(t, c)
	if len(let) != 1 {
		t.Error("the words were asked about")
	}
}
