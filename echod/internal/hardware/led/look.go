package led

import (
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
)

func init() {
	component.LookLabel = func(value string) (string, bool) {
		for _, l := range lookChoices() {
			if l.value == value {
				return l.label, true
			}
		}
		return "", false
	}
	component.LookValue = func(label string) (string, bool) {
		for _, l := range lookChoices() {
			if l.label == label {
				return l.value, true
			}
		}
		return "", false
	}
}

type lookChoice struct{ label, value string }

// lookChoices is the installed looks as a turn's effect lists offer them: by the add-on's name, with
// "(add-on)" after a name an effect of the device's own has (Pulse, say), or the lists' own words.
func lookChoices() []lookChoice {
	if InstalledLooks == nil {
		return nil
	}
	looks := InstalledLooks()
	names := map[string]int{}
	for _, l := range looks {
		names[l.Name]++
	}
	used := map[string]bool{}
	var out []lookChoice
	for _, l := range looks {
		label := l.Name
		if _, taken := byName[label]; taken || label == component.EffectNone || label == component.EffectDefault {
			label += " (add-on)"
		}
		if names[l.Name] > 1 {
			// Two add-ons share a name: the id tells them apart, so each choice stores its own.
			label += " (" + l.ID + ")"
		}
		for used[label] {
			label += " (" + l.ID + ")" // a name that happens to read like another's label
		}
		used[label] = true
		out = append(out, lookChoice{label: label, value: LookPrefix + l.ID})
	}
	return out
}

// LookOptions is the installed looks' names, as a turn's effect lists offer them after the device's
// own effects.
func LookOptions() []string {
	var out []string
	for _, l := range lookChoices() {
		out = append(out, l.label)
	}
	return out
}

// Looks from add-ons (turn1, pkg/addonapi/turn.go): an add-on granted turn.style may give the ring a
// look for a voice turn, frames of twelve colors for listening, thinking and replying. The add-on host
// hands them here as they come (SetLook) and takes them away as the add-on goes (DropLook). A look is
// chosen where a turn's effects are (the wake word, thinking and replying effects), stored as
// LookPrefix and the add-on's id, and played as an effect is: by name, with the turn's phase added
// (LookFor), so one choice shows each phase its own way. Only a turn's effects offer looks: the light,
// a failure, a muted microphone and the rest stay the device's own.
//
// A look whose add-on is not running (stopped, restarting, its frames not given yet) plays the
// default wake effect, Pulse, so the ring still says the device is listening.

// LookPrefix starts the name of an add-on's look: "addon:<id>".
const LookPrefix = component.LookPrefix

// lookPhaseSep joins a look's name and the phase it is played for.
const lookPhaseSep = "@"

// LookPhase is one phase of a look: frames of Segments colors, played FPS a second over and over, or
// once and the last held.
type LookPhase struct {
	Frames [][]Color
	FPS    int
	Once   bool
}

// Look is an installed add-on that may give the ring a look, by its id and the name its listing gives
// it, as the turn's effect lists offer it.
type Look struct {
	ID, Name string
}

// InstalledLooks is the installed add-ons that may give the ring a look, for the effect lists: set by
// the add-on host, nil where add-ons do not run.
var InstalledLooks func() []Look

// LooksChanged is told when an add-on's look comes or goes, so the effect lists can offer it.
var LooksChanged hook.Hook[struct{}]

var looks struct {
	mu sync.RWMutex
	m  map[string]map[string]LookPhase // by add-on id, then phase
}

// SetLook gives the ring an add-on's look, by phase ("listening", "thinking", "replying"; a phase
// left out borrows listening's).
func SetLook(id string, phases map[string]LookPhase) {
	looks.mu.Lock()
	if looks.m == nil {
		looks.m = map[string]map[string]LookPhase{}
	}
	looks.m[id] = phases
	looks.mu.Unlock()
	LooksChanged.Emit(struct{}{})
}

// DropLook takes an add-on's look away: its choice plays the default wake effect until it is back.
func DropLook(id string) {
	looks.mu.Lock()
	_, had := looks.m[id]
	delete(looks.m, id)
	looks.mu.Unlock()
	if had {
		LooksChanged.Emit(struct{}{})
	}
}

// IsLook is whether an effect name is an add-on's look.
func IsLook(name string) bool { return strings.HasPrefix(name, LookPrefix) }

// LookFor is the name to play for an effect in a turn's phase: a look's with the phase added, so it
// shows that phase's frames, and so for an effect with a motion of its own for the phase (Reactor); any
// other name as it is.
func LookFor(name, phase string) string {
	phased := name + lookPhaseSep + phase
	if _, ok := byName[phased]; ok || IsLook(name) && !strings.Contains(name, lookPhaseSep) {
		return phased
	}
	return name
}

// lookFrame is the frame function of a look played for a phase, and false when the look is not here:
// its add-on is not running, or gave no frames.
func lookFrame(name string) (Frame, bool) {
	id, phase, _ := strings.Cut(strings.TrimPrefix(name, LookPrefix), lookPhaseSep)
	looks.mu.RLock()
	phases := looks.m[id]
	looks.mu.RUnlock()
	ph, ok := phases[phase]
	if !ok {
		ph, ok = phases["listening"]
	}
	if !ok || len(ph.Frames) == 0 {
		return nil, false
	}
	fps := max(ph.FPS, 1)
	return func(elapsed time.Duration) []Color {
		i := int(elapsed.Milliseconds() * int64(fps) / 1000)
		if ph.Once {
			i = min(i, len(ph.Frames)-1)
		} else {
			i %= len(ph.Frames)
		}
		out := make([]Color, Segments)
		copy(out, ph.Frames[max(i, 0)])
		return out
	}, true
}
