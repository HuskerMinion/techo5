//go:build dot

package addonhost

import "github.com/HuskerMinion/techo5/echod/internal/component"

// A Dot takes show_entities and does nothing with it: nothing is read from Home Assistant.
func init() {
	component.Register(component.Network, &answerAction{show: func(string, string, int) error { return nil }}, component.Order(99))
}
