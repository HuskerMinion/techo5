//go:build !(dot && cannoli && brownie && laser) && !(dot && octave)

package speaker

import "github.com/HuskerMinion/techo5/echod/internal/lib/asp"

// boardSplit is nothing: every driver of this board plays a channel of its own (paths_laser.go has one
// that does not).
func boardSplit() ([]int, *asp.Split) { return nil, nil }
