//go:build !dot && !spot

package vapick

import (
	"fmt"
	"strconv"
	"strings"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
)

// The picker belongs to the devices with a screen that draws it: the Show. The Dot has no screen and
// the Spot's face has no room for a list of posters, so there the action is not offered at all
// rather than answering to a screen that would not change.
func init() { component.Register(component.Device, Get(), component.Order(40)) }

// Actions is the one call Home Assistant makes here: the Video Assistant integration's search found
// more than one thing that fits what was said, and this screen is where the choice is made.
func (f *Feature) Actions() []*esphome.Action {
	return []*esphome.Action{
		{
			// Searches Video Assistant for q and shows the results on this screen to be tapped. It
			// answers with how many there are, so the voice can say it; a server that cannot be
			// reached, or is not set up here, is an error on the action and the voice says that.
			Name:        "show_pick",
			Description: "Search Video Assistant for q and show the results on this screen to be chosen by a tap. Answers how many there are.",
			Args:        []esphome.Arg{{Name: "q", Type: esphome.ArgString}},
			Answers:     true,
			Run: func(c esphome.Call) (any, error) {
				q := strings.TrimSpace(c.String("q"))
				if q == "" {
					return nil, fmt.Errorf("vapick: nothing was asked for")
				}
				n, err := Get().Show(q)
				if err != nil {
					return nil, err
				}
				return map[string]string{"results": strconv.Itoa(n)}, nil
			},
		},
	}
}
