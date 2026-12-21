package config

// Media is what happens to a track that is playing when the device is spoken to.
type Media struct {
	// OnTurn is whether music carries on quietly under a turn or stops for it.
	OnTurn OnTurn `json:"on_turn"`

	// DuckDB is how far down, in dB, when it carries on. Negative.
	DuckDB int `json:"duck_db"`

	// DuckOnNearMiss lowers a playing track for a few seconds when the wake word was nearly heard and
	// did not fire. Over loud playback that is the only useful move left: the word already said cannot
	// be rescued, but the music can be out of the way for the next one.
	DuckOnNearMiss bool `json:"duck_on_near_miss"`

	// ReplyHushOn is which near misses turn the device's own reply down for a few seconds, so the word said
	// again is heard over it, and ReplyHushSteps how far, of the 30 volume steps.
	ReplyHushOn    ReplyHushOn `json:"reply_hush_on"`
	ReplyHushSteps int         `json:"reply_hush_steps"`
}

// ReplyHushOn is which near misses turn a reply down.
type ReplyHushOn string

const (
	// ReplyHushWakeOrStop is a wake word or the stop word: "stop" and "Alexa, stop" are both what is
	// said over a long answer.
	ReplyHushWakeOrStop ReplyHushOn = "wake_or_stop"

	// ReplyHushStop is the stop word alone, for a room where the reply itself nearly sets off the wake
	// word and would turn itself down.
	ReplyHushStop ReplyHushOn = "stop"

	// ReplyHushOff never turns a reply down.
	ReplyHushOff ReplyHushOn = "off"
)

// Label is how the setting is shown.
func (r ReplyHushOn) Label() string {
	switch r {
	case ReplyHushWakeOrStop:
		return "Wake word or stop"
	case ReplyHushStop:
		return "Stop word only"
	case ReplyHushOff:
		return "Off"
	}
	return string(r)
}

// OnTurn is what a turn does to music.
type OnTurn string

const (
	// OnTurnDuck lowers the track and keeps playing it.
	OnTurnDuck OnTurn = "duck"

	// OnTurnPause stops it and picks up where it left off.
	OnTurnPause OnTurn = "pause"
)

// Label is how the setting is shown.
func (o OnTurn) Label() string {
	switch o {
	case OnTurnDuck:
		return "Duck"
	case OnTurnPause:
		return "Pause"
	}
	return string(o)
}

const (
	DefaultOnTurn = OnTurnDuck

	// Far enough down that a reply wins, not so far that the track sounds stopped.
	DefaultDuckDB = -15

	DefaultReplyHushOn = ReplyHushWakeOrStop

	// Enough for the echo at the microphones to fall well under the word, still loud enough to follow.
	DefaultReplyHushSteps = 10
)

func defaultMedia() Media {
	return Media{
		OnTurn:         DefaultOnTurn,
		DuckDB:         DefaultDuckDB,
		DuckOnNearMiss: DefaultDuckOnNearMiss,
		ReplyHushOn:    DefaultReplyHushOn,
		ReplyHushSteps: DefaultReplyHushSteps,
	}
}

type MediaWriter struct{ st *Store }

func (w MediaWriter) OnTurn(v OnTurn) error {
	return w.st.Update(func(c *Config) { c.Media.OnTurn = v })
}

func (w MediaWriter) DuckDB(db int) error {
	return w.st.Update(func(c *Config) { c.Media.DuckDB = db })
}

func (w MediaWriter) DuckOnNearMiss(v bool) error {
	return w.st.Update(func(c *Config) { c.Media.DuckOnNearMiss = v })
}

func (w MediaWriter) ReplyHushOn(v ReplyHushOn) error {
	return w.st.Update(func(c *Config) { c.Media.ReplyHushOn = v })
}

func (w MediaWriter) ReplyHushSteps(v int) error {
	return w.st.Update(func(c *Config) { c.Media.ReplyHushSteps = v })
}
