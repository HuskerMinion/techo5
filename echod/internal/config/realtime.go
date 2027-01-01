package config

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Realtime is speech-to-speech voice (feature/voice, lib/realtime): a wake word slot chosen for it is
// answered by a model at OpenAI, xAI or Google, the voice going to them as it is heard and the answer
// coming back as speech. Nothing uses it until a slot is chosen for it (WakeWord.Realtime), on the setup
// page; Home Assistant has no switch for it.
type Realtime struct {
	Provider string `json:"provider,omitempty"` // openai, xai or gemini
	Key      string `json:"key,omitempty"`
	// Endpoint is a relay on the home network to use in place of the provider's own address, which can
	// hold the key itself.
	Endpoint string `json:"endpoint,omitempty"`
	Model    string `json:"model,omitempty"`
	Voice    string `json:"voice,omitempty"`

	// MCPToken is a Home Assistant token, of a user of its own with no administrator rights, for Home
	// Assistant's MCP server: the house's tools, as Assist has them. Empty offers the model the device's
	// own tools only.
	MCPToken string `json:"mcp_token,omitempty"`
	// HouseTools are the names of Home Assistant's tools, as its MCP server lists them, that the owner
	// says only act in the house and answer with nothing written by anyone outside it: a script that
	// starts a scene, say. One of them does not count as bringing outside words into a turn, so more may
	// run after it (feature/voice, rtTurn.bringsOutside). Empty, every tool that is not one of Home
	// Assistant's own intents counts.
	HouseTools []string `json:"house_tools,omitempty"`

	// DailyMinutes is the most minutes a day realtime sessions may be open, which the provider bills by;
	// zero is DefaultDailyMinutes. UsedDay and UsedSeconds are this day's, by the device's clock.
	DailyMinutes int    `json:"daily_minutes,omitempty"`
	UsedDay      string `json:"used_day,omitempty"`
	UsedSeconds  int    `json:"used_seconds,omitempty"`
}

const (
	DefaultDailyMinutes = 30
	MaxDailyMinutes     = 600

	// MaxHouseTools is how many house tools there can be, and MaxHouseToolName how long a name.
	MaxHouseTools    = 50
	MaxHouseToolName = 100
)

// Providers that realtime voice speaks.
var RealtimeProviders = []string{"openai", "xai", "gemini"}

// Ready is whether realtime voice can be used: a provider, and a key or an endpoint of its own.
func (r Realtime) Ready() bool {
	known := false
	for _, p := range RealtimeProviders {
		known = known || r.Provider == p
	}
	return known && (r.Key != "" || r.Endpoint != "")
}

// Daily is the day's cap in minutes.
func (r Realtime) Daily() int {
	if r.DailyMinutes <= 0 {
		return DefaultDailyMinutes
	}
	return min(r.DailyMinutes, MaxDailyMinutes)
}

// SecondsLeft is how many seconds of the day's cap are left on the day of now.
func (r Realtime) SecondsLeft(now time.Time) int {
	used := 0
	if r.UsedDay == now.Format(time.DateOnly) {
		used = r.UsedSeconds
	}
	return max(r.Daily()*60-used, 0)
}

// ParseHouseTools reads house tools as they are written, one name a line: empty lines are left out and a
// name written twice is kept once. A name is what Home Assistant's MCP server calls a tool, so letters,
// digits, _, - and . only: anything else is a line that could never match one, and is refused rather than
// kept as if it did something.
func ParseHouseTools(text string) ([]string, error) {
	return houseTools(strings.Split(text, "\n"))
}

// houseTools is the list those names make. It stops at the first name over the most there can be, so what
// it looks through for a name written twice stays that short however much it is given.
func houseTools(from []string) ([]string, error) {
	var names []string
	for _, name := range from {
		name = strings.TrimSpace(name)
		if name == "" || slices.Contains(names, name) {
			continue
		}
		if err := checkHouseTool(name); err != nil {
			return nil, err
		}
		if len(names) == MaxHouseTools {
			return nil, fmt.Errorf("config: more than %d house tools", MaxHouseTools)
		}
		names = append(names, name)
	}
	return names, nil
}

func checkHouseTool(name string) error {
	if name == "" || len(name) > MaxHouseToolName {
		return fmt.Errorf("config: a house tool's name is 1 to %d characters", MaxHouseToolName)
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-', r == '.':
		default:
			return fmt.Errorf("config: %q is not a tool's name: letters, digits, _, - and . only", name)
		}
	}
	return nil
}

type RealtimeWriter struct{ st *Store }

// Set sets everything but the key and the token, which only SetKey and SetMCPToken change: a form that
// shows them empty does not clear them by being saved.
func (w RealtimeWriter) Set(provider, endpoint, model, voice string, dailyMinutes int) error {
	return w.st.Update(func(c *Config) {
		r := &c.Realtime
		if r.Provider != provider || r.Endpoint != endpoint {
			// Another provider or another relay: the key was for the one before, and is not sent on.
			r.Key = ""
		}
		r.Provider, r.Endpoint, r.Model, r.Voice = provider, endpoint, model, voice
		r.DailyMinutes = min(max(dailyMinutes, 0), MaxDailyMinutes)
	})
}

func (w RealtimeWriter) SetKey(key string) error {
	return w.st.Update(func(c *Config) { c.Realtime.Key = key })
}

func (w RealtimeWriter) SetMCPToken(token string) error {
	return w.st.Update(func(c *Config) { c.Realtime.MCPToken = token })
}

// SetHouseTools sets the tools that only act in the house, each name held to what ParseHouseTools holds a
// line to: one with a line's end in it is refused, not taken as two. No names clears the list, as leaving
// Home Assistant does and being given another's address or signed in with another: the names are of that Home Assistant's tools, and
// the next one's tool of the same name may be another thing.
func (w RealtimeWriter) SetHouseTools(names []string) error {
	names, err := houseTools(names)
	if err != nil {
		return err
	}
	return w.st.Update(func(c *Config) { c.Realtime.HouseTools = names })
}

// Used adds seconds to the day's count, starting it over on a new day.
func (w RealtimeWriter) Used(seconds int, now time.Time) error {
	return w.st.Update(func(c *Config) {
		day := now.Format(time.DateOnly)
		if c.Realtime.UsedDay != day {
			c.Realtime.UsedDay, c.Realtime.UsedSeconds = day, 0
		}
		c.Realtime.UsedSeconds += max(seconds, 0)
	})
}

// Realtime chooses realtime voice for this slot, or its usual assistant.
func (w WakeWriter) Realtime(on bool) error {
	// A slot with no wake word is not made for it: it would be one with no word to wake it. The first
	// is there whether or not it has been written.
	if w.slot < 0 {
		return errSlot(w.slot)
	}
	none := false
	conflict := false
	err := w.st.Update(func(c *Config) {
		switch {
		case on && w.slot < len(c.Wake.Words) && (c.Wake.Words[w.slot].CallContact != "" || c.Wake.Words[w.slot].Talk != ""):
			conflict = true
		case w.slot > 0 && w.slot < len(c.Wake.Words) && on && c.Wake.Words[w.slot].ID == "":
			none = true // a slot with no word in it: nothing would wake it
		case w.slot < len(c.Wake.Words):
			c.Wake.Words[w.slot].Realtime = on
		case w.slot == 0:
			c.Wake.Words = append(c.Wake.Words, DefaultWakeWord())
			c.Wake.Words[0].Realtime = on
		default:
			none = true
		}
	})
	if err == nil && conflict {
		return errWakeMode
	}
	if err == nil && none {
		err = errSlot(w.slot)
	}
	return err
}
