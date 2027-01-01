//go:build linux && dot && cannoli && brownie && !laser

package update

import "github.com/HuskerMinion/techo5/echod/internal/layout"

func init() { withClock = layout.WithClock() }
