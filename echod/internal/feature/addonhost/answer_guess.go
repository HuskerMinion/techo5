package addonhost

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/lib/answerfilter"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Home Assistant answers many sentences by itself, with no language model that could call show_entities, and
// tells the device only what to say. So the device asks it, beside the turn, what its own sentences make of
// the words: a question that carries nothing out (hass.Recognize). What comes of it is shown once the reply
// begins, unless the action came in the turn; one that comes after it takes its place, as whoever calls it
// knows what the answer was about and this is worked out from the question.

// guessWait is how long Home Assistant is given to say what a sentence is about.
const guessWait = 5 * time.Second

// guess is what a turn's words are about.
type guess struct {
	turn uint64
	ids  []string
}

// askGuess works out what the turn's words are about, once a turn. The caller holds mu.
func (a *answers) askGuess(st voice.State) {
	if st.Heard == "" || a.asked == a.turns || !wordsSent() || !a.wanted() {
		return
	}
	a.asked = a.turns
	go func(turn uint64, heard string) {
		ctx, cancel := context.WithTimeout(context.Background(), guessWait)
		defer cancel()
		ids, err := a.about(ctx, heard)
		a.mu.Lock()
		defer a.mu.Unlock()
		if err != nil {
			// Said once, not at every turn while Home Assistant stays away or refuses.
			level := slog.LevelWarn
			if a.failing {
				level = slog.LevelDebug
			}
			a.failing = true
			slog.Log(context.Background(), level, "what a sentence is about could not be asked", "err", err)
			return
		}
		a.failing = false
		if turn != a.turns {
			return // late: a newer turn's words may be known already
		}
		a.guess = guess{turn: turn, ids: ids}
		a.showGuess()
	}(a.turns, st.Heard)
}

// showGuess shows what the turn's words are about, once that is known and the reply has begun, where
// nothing else was shown in the turn. The caller holds mu.
func (a *answers) showGuess() {
	if len(a.guess.ids) == 0 || a.guess.turn != a.turns || a.replied != a.turns || a.of == a.turns || a.acted == a.turns || !a.inTurn() || !a.wanted() {
		return
	}
	a.guessed = true
	a.start(a.guess.ids, a.turns, answerSeconds)
}

// aboutSentence is which entities a sentence said to this device is about, as Home Assistant's own sentences
// have it.
func aboutSentence(ctx context.Context, text string) ([]string, error) {
	if !hass.Get().Ready() {
		return nil, nil
	}
	own := home.OwnDevice(ctx)
	r, err := recognize(ctx, func(ctx context.Context, language string) (hass.Recognized, error) {
		return hass.Get().Recognize(ctx, text, own.ID, language)
	}, config.Get().Screen.Language)
	if err != nil {
		return nil, err
	}
	var areas []hass.Area
	if r.Match && r.Intent.Name == intentGetTemperature && !r.Has("name") {
		if areas, err = hass.Get().Areas(ctx); err != nil {
			return nil, err
		}
	}
	return recognizedIDs(r, areas, own.Area), nil
}

// recognize asks in Home Assistant's system language first, and where that finds nothing, once more in
// language, the screen's: a house may be set up in one language and spoken to in another. An empty
// language (none chosen) asks only once. The second question failing finds nothing, as the first did.
func recognize(ctx context.Context, ask func(context.Context, string) (hass.Recognized, error), language string) (hass.Recognized, error) {
	r, err := ask(ctx, "")
	// A regional form ("ca-valencia") is asked for by its language.
	language, _, _ = strings.Cut(language, "-")
	if err != nil || r.Match || language == "" {
		return r, err
	}
	again, err := ask(ctx, language)
	if err != nil {
		slog.Debug("what a sentence is about could not be asked in the screen's language", "language", language, "err", err)
		return r, nil
	}
	return again, nil
}

const intentGetTemperature = "HassClimateGetTemperature"

// intentDomains are the kinds an intent is about by itself. Its sentences need not name one, and Home
// Assistant then counts everything in the room as meant.
var intentDomains = map[string][]string{
	"HassLightSet":              {"light"},
	"HassFanSetSpeed":           {"fan"},
	"HassSetPosition":           {"cover", "valve"},
	"HassStopMoving":            {"cover", "valve"},
	"HassClimateSetTemperature": {"climate"},
	"HassHumidifierSetpoint":    {"humidifier"},
	"HassHumidifierMode":        {"humidifier"},
	"HassSetVolume":             {"media_player"},
	"HassSetVolumeRelative":     {"media_player"},
	"HassMediaPause":            {"media_player"},
	"HassMediaUnpause":          {"media_player"},
	"HassMediaNext":             {"media_player"},
	"HassMediaPrevious":         {"media_player"},
	"HassMediaPlayerMute":       {"media_player"},
	"HassMediaPlayerUnmute":     {"media_player"},
	"HassMediaSearchAndPlay":    {"media_player"},
	intentGetTemperature:        {"climate"},
}

// recognizedIDs is what of a recognized sentence to show: areas and own, the area this device is in, are for
// a question about how warm a room is.
func recognizedIDs(r hass.Recognized, areas []hass.Area, own string) []string {
	if !r.Match || r.Source == "trigger" {
		return nil
	}
	ids := r.IDs()
	if r.Intent.Name == intentGetTemperature && !r.Has("name") {
		// Home Assistant answers with the sensor the room's settings name, or else with its thermostat.
		for _, a := range areas {
			if a.Temp != "" && (slices.Contains(ids, a.Temp) || len(ids) == 0 && a.ID == own && !r.Has("area")) {
				return []string{a.Temp}
			}
		}
	}
	kinds, byIntent := intentDomains[r.Intent.Name]
	if !byIntent && !r.Has("name") && !r.Has("domain") && !r.Has("device_class") {
		return nil // a room and nothing more: everything in it
	}
	// Which lights are on: those that are, or all that were asked about when none is. Is this light on:
	// that one, on or not.
	some := false
	for _, t := range r.Targets {
		some = some || t.Matched
	}
	ids = slices.DeleteFunc(ids, func(id string) bool {
		return !answerfilter.Known(id) || some && !r.Targets[id].Matched || byIntent && !slices.Contains(kinds, answerfilter.Domain(id))
	})
	return ids[:min(len(ids), addonapi.MaxAnswerEntities)]
}
