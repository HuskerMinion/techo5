//go:build !dot && !spot

package display

import "github.com/HuskerMinion/techo5/echod/internal/feature/home"

// pageStyles are the two home pages that aren't clocks: what plays (the music) and what to buy
// (the shopping list). They join the swipe and the auto-cycle as any face does (style_cycle.go)
// and draw like the Agenda does, a page of their own across the screen (render_pages.go).
func pageStyles() []clockStyleChoice {
	return []clockStyleChoice{
		{"Music", styleMusic},
		{"Shopping", styleShopping},
	}
}

// musicFaceWanted is whether the music page has something to say: a song or station playing,
// waiting to start, or resting paused. The swipe and the auto-cycle drop the face while it has
// nothing (style_cycle.go).
func musicFaceWanted(rd home.Radio) bool {
	return rd.Playing || rd.Paused || rd.Title != "" || radioStarting(rd) != ""
}
