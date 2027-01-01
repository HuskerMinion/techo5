//go:build spot

package camera

import (
	"image/png"
	"net/http"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/display"
	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
)

// registerScreen adds /screen.png: what the round panel shows, as last drawn. Off unless the Screen
// web access switch is on, and then answers only to its key (?key=, from the setup page) or a browser
// the setup page has let in: see screenRefused. ?sheet= puts the settings screen up first ("settings" for its categories,
// a category's name, or "off"), ?list= a row's list of choices on it, and ?demo=1 placeholders for the
// owner's details, for screenshots that will be published. Those three work the screen rather than
// read it, so they need the setup page's press, which the key does not stand in for.
func (f *Feature) registerScreen() {
	web.Handle("/screen.png", "Screen", screenOpen, func(w http.ResponseWriter, r *http.Request) {
		if why := screenRefused(r); why != "" {
			http.Error(w, why, http.StatusForbidden)
			return
		}
		q := r.URL.Query()
		if q.Get("demo") != "" {
			// A frame drawn after the placeholders went in: a frame already under way when they did read
			// the owner's details first, and answering with it showed them (an open Privacy sheet's
			// Setup page address on the Spot). None in time, nothing is sent rather than the owner's.
			if !display.Get().Demo(20*time.Second, 3*time.Second) {
				http.Error(w, "the screen did not draw the placeholders in time; try again", http.StatusServiceUnavailable)
				return
			}
		}
		if name := q.Get("sheet"); name != "" && display.Get().OpenSheet(name) {
			time.Sleep(500 * time.Millisecond)
		}
		if list := q.Get("list"); list != "" && display.Get().OpenList(list) {
			time.Sleep(700 * time.Millisecond)
		}
		img := display.Get().Screenshot()
		if img == nil {
			http.Error(w, "the screen is not open", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		png.Encode(w, img)
	})
}

func screenOpen() bool { return config.Get().Security.Screen }
