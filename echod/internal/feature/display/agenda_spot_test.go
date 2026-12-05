//go:build spot

package display

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// The Agenda on the round face shows the coming events that fit and, when more are coming, the next
// ones in turn, each set for agendaTurn and back to the first after the last; with SPOT_PREVIEW set,
// the face is written there at its first two turns.
func TestSpotAgendaTurns(t *testing.T) {
	at := time.Unix(1796400000, 0) // a turn starts here
	var events []hass.Event
	for i := range 8 {
		start := at.Add(time.Duration(3*(i+1)) * time.Hour)
		events = append(events, hass.Event{Summary: fmt.Sprintf("Event %d", i+1), Calendar: "calendar.family", Start: start, End: start.Add(time.Hour)})
	}
	summaries := func(es []hass.Event) []string {
		var out []string
		for _, e := range es {
			out = append(out, e.Summary)
		}
		return out
	}
	for _, c := range []struct {
		events []hass.Event
		n      int
		after  time.Duration
		want   []hass.Event
	}{
		{events, 4, 0, events[:4]},
		{events, 4, agendaTurn - time.Second, events[:4]},
		{events, 4, agendaTurn, events[4:]},
		{events, 4, 2 * agendaTurn, events[:4]},
		// Three at a time under a timer: the last set is the two left.
		{events, 3, agendaTurn, events[3:6]},
		{events, 3, 2 * agendaTurn, events[6:]},
		{events, 3, 3 * agendaTurn, events[:3]},
		{events[:5], 4, agendaTurn, events[4:5]},
		// As many as fit: nothing turns.
		{events[:4], 4, agendaTurn, events[:4]},
		{nil, 4, agendaTurn, nil},
	} {
		got := agendaPage(c.events, c.n, at.Add(c.after))
		if fmt.Sprint(summaries(got)) != fmt.Sprint(summaries(c.want)) {
			t.Errorf("%d events, %d at a time, %v on: %q, want %q", len(c.events), c.n, c.after, summaries(got), summaries(c.want))
		}
	}

	config.Use(filepath.Join(t.TempDir(), "state.json"))
	previewFont(t)
	face := func(next []hass.Event, now time.Time) *image.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, side, side))
		facts := styleFacts{kind: styleAgenda, chosen: true, next: next, calOrder: []string{"calendar.family"}}
		newRoundRenderer(img).draw(roundScene{now: now, phase: "idle", style: facts})
		return img
	}
	first, second := face(events, at), face(events, at.Add(agendaTurn))
	if bytes.Equal(first.Pix, second.Pix) {
		t.Error("eight events: the face did not turn")
	}
	if !bytes.Equal(face(events[:4], at).Pix, face(events[:4], at.Add(agendaTurn)).Pix) {
		t.Error("four events: the face turned with nothing more to show")
	}
	dir := os.Getenv("SPOT_PREVIEW")
	if dir == "" {
		return
	}
	for name, img := range map[string]*image.RGBA{"style-Agenda-turn1.png": first, "style-Agenda-turn2.png": second} {
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
}
