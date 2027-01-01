//go:build !dot && !spot

package display

import (
	"fmt"
	"image"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

const (
	bitShuffle = 32768
	bitRepeat  = 262144
)

func modesFor(features int) home.PlayModes {
	return home.PlayModes{Entity: "media_player.kitchen", CanShuffle: features&bitShuffle != 0, CanRepeat: features&bitRepeat != 0, Repeat: "off"}
}

func rowOf(r *renderer, modern bool, m home.PlayModes, lib string) map[string]image.Rectangle {
	shuf, back, play, next, vol, rep := r.musicRow(modern, m, lib)
	return map[string]image.Rectangle{"shuffle": shuf, "back": back, "play": play, "next": next, "volume": vol, "repeat": rep}
}

// With no bit set the row is the one it always was, so every screen without the buttons is unchanged.
func TestTheRowIsUnchangedWithoutShuffleOrRepeat(t *testing.T) {
	for _, modern := range []bool{false, true} {
		for _, lib := range []string{"", "Library"} {
			r := testRenderer()
			row := rowOf(r, modern, modesFor(0), lib)
			back, play, next := r.musicButtons(modern)
			if row["back"] != back || row["play"] != play || row["next"] != next || row["volume"] != r.volumeButton(modern, lib) {
				t.Errorf("modern=%v lib=%q: the row moved with no buttons to add", modern, lib)
			}
			if !row["shuffle"].Empty() || !row["repeat"].Empty() {
				t.Errorf("modern=%v: a button without its bit", modern)
			}
		}
	}
}

// Each button is there for its own bit alone, in order, on the panel, clear of its neighbors and of
// Done, the star and Library; shuffle is the left end of the row and repeat the right.
func TestShuffleAndRepeatSitAtTheEndsOfTheRow(t *testing.T) {
	for _, panel := range []image.Point{{X: 960, Y: 480}, {X: 1280, Y: 800}} {
		for _, modern := range []bool{false, true} {
			for _, lib := range []string{"", "Library"} {
				for _, features := range []int{bitShuffle, bitRepeat, bitShuffle | bitRepeat} {
					name := fmt.Sprintf("%dx%d modern=%v lib=%q bits=%d", panel.X, panel.Y, modern, lib, features)
					screen := image.Rectangle{Max: panel}
					r := newRenderer(image.NewRGBA(screen))
					row := rowOf(r, modern, modesFor(features), lib)
					if row["shuffle"].Empty() != (features&bitShuffle == 0) || row["repeat"].Empty() != (features&bitRepeat == 0) {
						t.Errorf("%s: wrong buttons shown: %v", name, row)
						continue
					}
					order := []string{"shuffle", "back", "play", "next", "repeat", "volume"}
					prev := image.Rectangle{}
					for _, k := range order {
						b := row[k]
						if b.Empty() {
							continue
						}
						if !b.In(screen) {
							t.Errorf("%s: %s %v is off the panel", name, k, b)
						}
						if !prev.Empty() && (b.Min.X < prev.Max.X+r.s(10)) {
							t.Errorf("%s: %s %v is not clear of the one before %v", name, k, b, prev)
						}
						prev = b
						// Never smaller than the speaker button, the least of the row's buttons.
						if (k == "shuffle" || k == "repeat") && (b.Dx() < row["volume"].Dx() || b.Dy() < row["volume"].Dy()) {
							t.Errorf("%s: %s %v is smaller than the volume button %v", name, k, b, row["volume"])
						}
						if !modern {
							for what, other := range map[string]image.Rectangle{"Done": r.doneButton(), "star": r.favButton()} {
								if b.Overlaps(other) {
									t.Errorf("%s: %s %v overlaps %s %v", name, k, b, what, other)
								}
							}
							if lib != "" && b.Overlaps(r.libraryButton(lib, false)) {
								t.Errorf("%s: %s %v overlaps Library", name, k, b)
							}
						}
					}
					// Balanced: the row sits in the middle of the room it has.
					first, last := row["back"], row["volume"]
					if !row["shuffle"].Empty() {
						first = row["shuffle"]
					}
					if !row["repeat"].Empty() && row["repeat"].Min.X != row["next"].Max.X+(row["play"].Min.X-row["back"].Max.X) {
						t.Errorf("%s: repeat %v is not right beside next %v", name, row["repeat"], row["next"])
					}
					if lib == "" && !modern && last.Max.X > panel.X-r.margin-r.s(130) {
						t.Errorf("%s: the row reaches the playing word's corner", name)
					}
					if first.Min.X >= last.Max.X {
						t.Errorf("%s: the row runs backwards", name)
					}
				}
			}
		}
	}
}

func drawOn(modern bool, m home.PlayModes) *renderer {
	r := testRenderer()
	r.drawModes(scene{modernMusic: modern, radio: home.Radio{Modes: m}}, image.Rect(100, 300, 154, 354), image.Rect(700, 300, 754, 354))
	return r
}

// The state shows: on differs from off, and repeat-one differs from repeat-all by its badge.
func TestShuffleAndRepeatShowTheirState(t *testing.T) {
	for _, modern := range []bool{false, true} {
		both := modesFor(bitShuffle | bitRepeat)
		off := drawOn(modern, both)
		shufOn, repAll, repOne := both, both, both
		shufOn.Shuffle = true
		repAll.Repeat, repOne.Repeat = "all", "one"

		if _, drew := diffBox(off, testRenderer()); !drew {
			t.Fatalf("modern=%v: nothing drawn for the buttons", modern)
		}
		if box, ok := diffBox(drawOn(modern, shufOn), off); !ok || !box.In(image.Rect(80, 280, 176, 380)) {
			t.Errorf("modern=%v: shuffle on changes %v, want a change on the shuffle button alone", modern, box)
		}
		if box, ok := diffBox(drawOn(modern, repAll), off); !ok || !box.In(image.Rect(680, 280, 776, 380)) {
			t.Errorf("modern=%v: repeat all changes %v, want a change on the repeat button alone", modern, box)
		}
		box, ok := diffBox(drawOn(modern, repOne), drawOn(modern, repAll))
		if !ok {
			t.Errorf("modern=%v: repeat one looks like repeat all, with no 1 badge", modern)
		} else if !box.In(image.Rect(700, 300, 754, 354)) {
			t.Errorf("modern=%v: the badge %v is off the repeat button", modern, box)
		}
		// A button without its bit draws nothing.
		if _, drew := diffBox(drawOn(modern, modesFor(bitShuffle)), drawOn(modern, home.PlayModes{})); !drew {
			t.Errorf("modern=%v: shuffle with its bit drew nothing", modern)
		}
		if box, _ := diffBox(drawOn(modern, modesFor(bitShuffle)), drawOn(modern, modesFor(bitShuffle|bitRepeat))); box.Empty() {
			t.Errorf("modern=%v: repeat with its bit drew nothing", modern)
		}
	}
}

// The whole page: without the bits it is the page as it was; audiobooks and podcasts never have them.
func TestTheNowPlayingPageDrawsTheButtonsOnlyWithTheirBits(t *testing.T) {
	for _, modern := range []bool{false, true} {
		page := func(m home.PlayModes, spoken bool) *renderer {
			r := testRenderer()
			r.draw(scene{phase: "idle", nowPlaying: true, playing: true, modernMusic: modern, spoken: spoken,
				radio: home.Radio{Playing: true, Title: "Song", Artist: "Band", Now: "Music Assistant", Music: true, Modes: m}})
			return r
		}
		bare := page(home.PlayModes{}, false)
		if _, changed := diffBox(page(modesFor(0), false), bare); changed {
			t.Errorf("modern=%v: a player with neither bit changed the page", modern)
		}
		if _, changed := diffBox(page(modesFor(bitShuffle|bitRepeat), false), bare); !changed {
			t.Errorf("modern=%v: the buttons are not on the page", modern)
		}
		spoken := page(home.PlayModes{}, true)
		if _, changed := diffBox(page(modesFor(bitShuffle|bitRepeat), true), spoken); changed {
			t.Errorf("modern=%v: an audiobook page has shuffle or repeat", modern)
		}
	}
}

func TestTheModeIconsExist(t *testing.T) {
	for _, name := range []string{"shuffle-variant", "repeat"} {
		r := testRenderer()
		r.mdiIcon(name, 100, 100, 28, cream)
		if _, drew := diffBox(r, testRenderer()); !drew {
			t.Errorf("the font has no %q", name)
		}
	}
}
