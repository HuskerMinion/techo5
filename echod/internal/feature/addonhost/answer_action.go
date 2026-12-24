package addonhost

import esphome "github.com/ygelfand/go-esphome-device"

// answerAction is the show_entities action. Every device takes it, so a script that calls all of them
// does not fail on one; a Dot does nothing with it.
type answerAction struct {
	show func(entities, turn string, seconds int) error
}

func (*answerAction) Name() string { return "entities to show" }

// Actions: Home Assistant requires every argument on every call, so this list is fixed for good.
func (a *answerAction) Actions() []*esphome.Action {
	return []*esphome.Action{{
		Name: "show_entities",
		Args: []esphome.Arg{
			{Name: "entity_ids", Type: esphome.ArgString},
			{Name: "turn", Type: esphome.ArgString},
			{Name: "seconds", Type: esphome.ArgInt},
		},
		Run: func(c esphome.Call) (any, error) {
			return nil, a.show(c.String("entity_ids"), c.String("turn"), c.Int("seconds"))
		},
	}}
}
