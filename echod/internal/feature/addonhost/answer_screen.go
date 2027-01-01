//go:build !dot

package addonhost

import "github.com/HuskerMinion/techo5/echod/internal/component"

func init() {
	component.Register(component.Network, &answerAction{show: Get().answers.show}, component.Order(99))
}
