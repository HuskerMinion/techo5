package hass

import (
	"context"
	"encoding/json"
	"slices"
)

// Recognized is what Home Assistant's own sentences make of something said: the intent, the words it took
// for names, areas and kinds, and the entities it is about. Nothing is carried out by asking.
type Recognized struct {
	Match  bool   `json:"match"`
	Source string `json:"source"` // "trigger" for an automation's sentence, which names no entity
	Intent struct {
		Name string `json:"name"`
	} `json:"intent"`
	Slots   map[string]any `json:"slots"`
	Targets map[string]struct {
		Matched bool `json:"matched"` // false for one a question about a state is not true of
	} `json:"targets"`
}

// Has is whether the sentence named this: "name", "area", "domain".
func (r Recognized) Has(slot string) bool { return r.Slots[slot] != nil }

// IDs is the entities it is about, in order of their ids, as Home Assistant gives them in none.
func (r Recognized) IDs() []string {
	out := make([]string, 0, len(r.Targets))
	for id := range r.Targets {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// Recognize asks Home Assistant what its own sentences make of text said to the device with this registry
// id, whose room counts where none is named; the id may be empty. language is the sentences to try, as
// "de"; empty leaves it to Home Assistant, which takes its system language. No match is the zero
// Recognized. Any signed-in user may ask, and a language model takes no part in it.
func (c *Client) Recognize(ctx context.Context, text, device, language string) (Recognized, error) {
	cmd := map[string]any{"type": "conversation/agent/homeassistant/debug", "sentences": []string{text}}
	if device != "" {
		cmd["device_id"] = device
	}
	if language != "" {
		cmd["language"] = language
	}
	raw, err := c.wsCall(ctx, cmd)
	if err != nil {
		return Recognized{}, err
	}
	var res struct {
		Results []*Recognized `json:"results"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return Recognized{}, err
	}
	if len(res.Results) == 0 || res.Results[0] == nil {
		return Recognized{}, nil
	}
	return *res.Results[0], nil
}

// Areas is the house's areas.
func (c *Client) Areas(ctx context.Context) ([]Area, error) {
	raw, err := c.wsCall(ctx, map[string]any{"type": "config/area_registry/list"})
	if err != nil {
		return nil, err
	}
	var out []Area
	err = json.Unmarshal(raw, &out)
	return out, err
}
