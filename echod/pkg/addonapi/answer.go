package addonapi

// Answers (answer1): which Home Assistant entities an answer is about, so an add-on can show them. Home
// Assistant says which, with the device's show_entities action, which a script the voice assistant may
// call runs, or when the device asks it what a sentence is about; the device reads their states with its
// own connection and passes both on.

// CapAnswerEntities ("answer1") has the add-on told the Home Assistant entities an answer is about and
// their states while the answer is fresh, whichever they are: they are not listed in addon.json, as
// ha.read's are. It is in bold, and needs CapVoiceEvents. What was said is never told.
const CapAnswerEntities = "answer.entities"

// CapAnswerControl ("answer1") lets the add-on do a few things with the entities of the last answer
// (OpAnswerCall): switch a light, set a thermostat. Only right after somebody touched one of its blocks on
// this device's screen. Nothing Home Assistant has as a lock, a valve, a door, a gate or a window is
// opened; what a switch is wired to is not known. It is in bold, and needs CapAnswerEntities and CapScreen.
const CapAnswerControl = "answer.control"

// OpAnswerCall runs an action on one of the last answer's entities (AnswerCall).
const OpAnswerCall = "answer.call"

// LevelAnswer1 is answer.entities and answer.control.
const LevelAnswer1 = "answer1"

const (
	// EventAnswerEntities says which entities an answer is about (AnswerEntities).
	EventAnswerEntities = "answer.entities"
	// EventAnswerState is the state of one of them (AnswerState), once after EventAnswerEntities and
	// again as it changes.
	EventAnswerState = "answer.state"
)

// MaxAnswerEntities is the most entities one answer names.
const MaxAnswerEntities = 12

// AnswerEntities is an answer.entities event.
type AnswerEntities struct {
	// Ask numbers the answers since the daemon started; an AnswerState carries its answer's. A higher one
	// replaces the one before it.
	Ask uint64 `json:"ask"`
	// Voice is whether it belongs to the voice turn the device is in or has just ended, rather than to an
	// automation.
	Voice bool `json:"voice,omitempty"`
	// Entities are the entity ids, as show_entities named them, or sorted by id where the device asked
	// about the sentence.
	Entities []string `json:"entities"`
	// Seconds is how long Home Assistant asks for them to be shown.
	Seconds int `json:"seconds"`
}

// AnswerState is an answer.state event: one entity as Home Assistant has it. An entity that went away is
// "unavailable". Attrs are the few the device passes on (docs/addon-api.md).
type AnswerState struct {
	Ask    uint64         `json:"ask"`
	Entity string         `json:"entity"`
	State  string         `json:"state"`
	Attrs  map[string]any `json:"attrs,omitempty"`
	// Area is the name of the room it is in, where Home Assistant has it in one.
	Area string `json:"area,omitempty"`
}

// AnswerCall is an answer.call: Action is one of the few its kind of entity has ("turn_on" for a light,
// docs/addon-api.md), without the domain, which is the entity's.
type AnswerCall struct {
	Ask    uint64         `json:"ask"`
	Entity string         `json:"entity"`
	Action string         `json:"action"`
	Data   map[string]any `json:"data,omitempty"`
}
