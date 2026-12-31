//go:build !dot && !spot

package display

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// The music and shopping pages are choices on Clock style, so the swipe and the auto-cycle take
// them as any face; they are pages of their own, not corner styles.
func TestPageStylesInList(t *testing.T) {
	list := clockStyleList()
	for _, want := range []string{styleMusic, styleShopping} {
		if !slices.ContainsFunc(list, func(c clockStyleChoice) bool { return c.value == want }) {
			t.Errorf("%s is not a choice on Clock style", want)
		}
	}
	if cornerStyle(styleMusic) || cornerStyle(styleShopping) {
		t.Error("the pages keep the whole screen, they have no corner version")
	}
	if got := clockStyleNameFor(clockStyleChoice{"Music", styleMusic}); got != "Music" {
		t.Errorf("the music page is named %q", got)
	}
	if got := clockStyleNameFor(clockStyleChoice{"Shopping", styleShopping}); got != "Shopping" {
		t.Errorf("the shopping page is named %q", got)
	}
}

func TestMusicSlideIdle(t *testing.T) {
	m := musicSlide(scene{now: time.Now()})
	if m.label != "Nothing playing" || m.title != "" || m.dur != 0 {
		t.Errorf("nothing playing: %+v", m)
	}
}

func TestMusicSlideSong(t *testing.T) {
	now := time.Now()
	s := scene{now: now, playing: true, radio: home.Radio{
		Now: "Rock FM", Title: "Sultans of Swing", Artist: "Dire Straits",
	}}
	s.musicPosition = media.Position{At: now, Pos: 30 * time.Second, Dur: 4 * time.Minute, Rate: 1}
	m := musicSlide(s)
	if m.label != "Playing  ·  Rock FM" || m.title != "Sultans of Swing" || m.sub != "Dire Straits" {
		t.Errorf("song: %+v", m)
	}
	if m.pos != 30*time.Second || m.dur != 4*time.Minute {
		t.Errorf("song position %v of %v", m.pos, m.dur)
	}
}

func TestMusicSlidePausedStation(t *testing.T) {
	s := scene{now: time.Now(), paused: true, radio: home.Radio{Now: "Rock FM"}}
	m := musicSlide(s)
	if m.label != "Paused" || m.title != "Rock FM" || m.sub != "" {
		t.Errorf("paused station: %+v", m)
	}
}

// A station asked for and not playing yet is the one the page says is starting, as the Now Playing
// page says it.
func TestMusicSlideStarting(t *testing.T) {
	s := scene{now: time.Now(), radio: home.Radio{Now: "Rock FM", Chosen: "Jazz FM"}}
	m := musicSlide(s)
	if m.label != "Starting…" || m.title != "Jazz FM" {
		t.Errorf("starting: %+v", m)
	}
}

func TestShoppingRows(t *testing.T) {
	sections := []todoSection{
		{name: "Shopping", read: true, items: []hass.TodoItem{{Summary: "Milk"}, {Summary: "Bread", Done: true}, {Summary: "Eggs"}}},
		{name: "Work", read: false},
		{name: "Empty", read: true},
		{name: "All done", read: true, items: []hass.TodoItem{{Summary: "Bins", Done: true}}},
	}
	var got []string
	for _, row := range shoppingRows(sections) {
		switch {
		case row.heading != "":
			got = append(got, "head:"+row.heading)
		case row.note == "Loading…":
			got = append(got, "loading")
		case row.note != "":
			got = append(got, "empty")
		default:
			got = append(got, row.item.Summary)
		}
	}
	want := []string{"head:Shopping", "Milk", "Eggs", "head:Work", "loading", "head:Empty", "empty", "head:All done", "empty"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("rows %q, want %q", got, want)
	}
}

// A list can hold hundreds of items; the page only ever measures its first few.
func TestShoppingRowsKept(t *testing.T) {
	items := make([]hass.TodoItem, shoppingRowsKept+20)
	for i := range items {
		items[i] = hass.TodoItem{Summary: fmt.Sprint("item", i)}
	}
	rows := shoppingRows([]todoSection{{name: "Big", read: true, items: items}})
	if len(rows) != shoppingRowsKept+1 { // the heading and the items kept
		t.Errorf("%d rows, want %d", len(rows), shoppingRowsKept+1)
	}
}

// The music page leaves the swipe and the cycle while nothing plays, and comes back with the
// music. The face stood on stays in the list whatever plays, so a step from a gone quiet music
// page goes to the next face rather than to the first.
func TestSwipeFacesSkipsQuietMusic(t *testing.T) {
	order := []string{config.ClassicSwipeKey, styleMusic, styleAgenda}
	quiet := styleValues(swipeFaces(order, nil, styleClassic, false))
	if slices.Contains(quiet, styleMusic) {
		t.Errorf("quiet: the music page is in %q", quiet)
	}
	if got := styleValues(swipeFaces(order, nil, styleClassic, true)); !slices.Contains(got, styleMusic) {
		t.Errorf("playing: the music page is missing from %q", got)
	}
	if got := styleValues(swipeFaces(order, nil, styleMusic, false)); !slices.Contains(got, styleMusic) {
		t.Errorf("stood on the music page: the page is missing from %q", got)
	}
}
