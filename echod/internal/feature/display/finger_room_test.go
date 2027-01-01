//go:build !dot && !spot

package display

import (
	"image"
	"testing"
)

// The strip's X is taken by a finger in its corner of the strip, not only on the mark, and never by
// one on the button beside it.
func TestTheStripsCloseHasAFingersRoom(t *testing.T) {
	for _, panel := range showPanels() {
		r := newRenderer(image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high)))
		_, _, next, x := r.stripButtons(false)
		hit := r.stripCloseHit()
		if !x.In(hit) {
			t.Errorf("%s: the X %v is outside where it is tapped %v", panel.name, x, hit)
		}
		if hit.Dx() < r.s(56) || hit.Dy() < r.s(50) {
			t.Errorf("%s: the X is tapped in %v, no more than the mark", panel.name, hit)
		}
		if !hit.In(r.stripRect()) {
			t.Errorf("%s: %v reaches off the strip %v", panel.name, hit, r.stripRect())
		}
		_, _, nextLib, _ := r.stripButtons(true)
		for name, b := range map[string]image.Rectangle{"forward": next, "forward beside the Library": nextLib,
			"the library": r.stripLibrary(), "the speaker": r.stripVolume()} {
			if hit.Overlaps(b) {
				t.Errorf("%s: the X's %v reaches %s at %v", panel.name, hit, name, b)
			}
		}
	}
}

// The strip's round buttons sit at its right end, each in the strip and clear of the next, with or without
// the Library, and leave the song's words the strip to the left of them: more than they had without it.
func TestTheStripsButtonsLeaveTheWordsTheirRoom(t *testing.T) {
	for _, panel := range showPanels() {
		r := newRenderer(image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high)))
		b := r.stripRect()
		for _, library := range []bool{false, true} {
			back, play, next, _ := r.stripButtons(library)
			row := []image.Rectangle{back, play, next}
			if library {
				row = append(row, r.stripLibrary())
			}
			row = append(row, r.stripVolume())
			for i, btn := range row {
				if !btn.In(b) {
					t.Errorf("%s library %v: button %d %v is off the strip %v", panel.name, library, i, btn, b)
				}
				if i > 0 && btn.Min.X < row[i-1].Max.X+r.s(8) {
					t.Errorf("%s library %v: button %d %v crowds the one before %v", panel.name, library, i, btn, row[i-1])
				}
			}
			// Where the words ended before, when the buttons stood from five eighths of the strip on.
			was := b.Min.X + b.Dx()*5/8 - r.s(86) - r.s(33) - r.s(8) - b.Min.X
			words := r.stripSong(library).Dx()
			// Without the Library the speaker's step is the words'; with it the row was already as long as
			// the strip had room for (its speaker reached into the X's corner), and stays about as it was.
			if want := was + r.s(60); !library && words < want {
				t.Errorf("%s: the words have %d px, want at least %d (%d before)", panel.name, words, want, was)
			}
			if want := was - r.s(20); library && words < want {
				t.Errorf("%s with the Library: the words have %d px, want at least %d (%d before)", panel.name, words, want, was)
			}
		}
	}
}

// Each of the now-playing page's buttons is taken a little way round it, and no two reach each other.
func TestNowPlayingButtonsHaveAFingersRoom(t *testing.T) {
	for _, panel := range showPanels() {
		r := newRenderer(image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high)))
		for _, modern := range []bool{false, true} {
			back, play, next := r.musicButtons(modern)
			fav, queue := r.musicSideButtons(true, false)
			all := map[string]image.Rectangle{
				"done": r.doneButton(), "star": fav, "library": r.libraryButton("Library", modern),
				"back": back, "play": play, "next": next, "queue": queue,
			}
			for a, ra := range all {
				if got := r.buttonReach(ra); !ra.In(got) || got.Dy() < ra.Dy()+r.s(20) {
					t.Errorf("%s modern %v: %s is tapped in %v, drawn in %v", panel.name, modern, a, got, ra)
				}
				for b, rb := range all {
					if a < b && !ra.Overlaps(rb) && r.buttonReach(ra).Overlaps(r.buttonReach(rb)) {
						t.Errorf("%s modern %v: %s and %s reach each other", panel.name, modern, a, b)
					}
				}
			}
		}
	}
}

// A finger just off a sheet's part is on the nearest one within the slop, and on none beyond it.
func TestASheetsPartsHaveSlop(t *testing.T) {
	card := image.Rect(0, 0, 400, 200)
	zones := []mediaZone{
		{r: image.Rect(20, 20, 120, 64), kind: mediaPartVolume, index: 1},
		{r: image.Rect(130, 20, 230, 64), kind: mediaPartVolume, index: 2},
	}
	for _, c := range []struct {
		x, y, slop, want int
	}{
		{122, 40, 5, 1}, {127, 40, 5, 2}, {125, 40, 5, 2}, // the gap between them: the nearer
		{60, 67, 5, 1}, {60, 72, 5, 0}, // below one: within the slop, then beyond it
		{122, 40, 0, 0}, // no slop, as before
	} {
		z, _, in := mediaHit(zones, card, c.x, c.y, c.slop)
		got := 0
		if z.kind == mediaPartVolume {
			got = z.index
		}
		if !in || got != c.want {
			t.Errorf("(%d,%d) slop %d: part %d (on the sheet %v), want %d", c.x, c.y, c.slop, got, in, c.want)
		}
	}
}
