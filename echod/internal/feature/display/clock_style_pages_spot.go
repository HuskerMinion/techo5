//go:build spot

package display

import "github.com/HuskerMinion/techo5/echod/internal/feature/home"

// The Spot keeps no to-do lists of its own and already gives the music its face, so neither page
// is a Spot face: its list of styles goes without them.
func pageStyles() []clockStyleChoice { return nil }

// musicFaceWanted keeps the Spot's list as it is: it has no music page to drop.
func musicFaceWanted(home.Radio) bool { return true }
