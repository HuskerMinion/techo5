package polarui

import (
	"errors"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

// showPage puts one of the pages up that the assistant or Home Assistant may ask for.
func (u *UI) showPage(name string) bool {
	switch name {
	case "calendar":
		if len(home.Get().Calendars()) == 0 {
			return false
		}
	case "todo":
		if len(home.Get().TodoLists()) == 0 {
			return false
		}
	case "weather", "radar":
	default:
		return false
	}
	u.mu.Lock()
	on, pct := u.on, u.ceiling
	u.mu.Unlock()
	if !on {
		u.apply(true, pct, false)
	}
	u.open(name)
	return true
}

// Actions are what Home Assistant can ask the screen to show.
func (u *UI) Actions() []*esphome.Action {
	var actions []*esphome.Action
	for _, name := range []string{"calendar", "todo", "weather", "radar"} {
		actions = append(actions, &esphome.Action{
			Name: name + "_show",
			Run: func(esphome.Call) (any, error) {
				if !u.showPage(name) {
					return nil, errors.New(name + ": there is nothing set up to show")
				}
				return nil, nil
			},
		})
	}
	return actions
}
