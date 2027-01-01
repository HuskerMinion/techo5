//go:build !dot && !spot

package display

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

const longReply = "The Apollo program was the United States human spaceflight program that landed the first humans on the Moon, from 1969 to 1972, with six successful landings and twelve astronauts walking on its surface. " +
	"It followed Mercury and Gemini, and it used the Saturn V, still among the most powerful rockets ever flown. The crews brought back 382 kilograms of rock and soil. " +
	"Apollo 8 was the first to carry people around the Moon, and Apollo 11 the first to land them there. Apollo 13 had to turn back after an oxygen tank burst, and its crew came home safely. The last landing was Apollo 17, in December 1972. " +
	"Three more flights were planned and then dropped, and their rockets went to the Skylab station and to museums. The samples are still being studied today, and some were kept sealed for decades so that later instruments could look at them."

// A finished Classic answer of several pages stays on the one the voice ended on, and sideways swipes
// turn its pages from there; each starts its time on the screen again. REVIEW_PREVIEW names a folder to
// write the pages to.
func TestAFinishedAnswerTurnsItsPages(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	d := &Display{poke: make(chan struct{}, 1), r: testRenderer()}
	answer := voice.State{Phase: "idle", Heard: "tell me about the Apollo program", Reply: longReply}
	d.changed(answer)
	mid, wide := d.r.w/2, d.r.w

	draw := func(name string) (at, pages int) {
		t.Helper()
		d.r.draw(scene{now: d.viewAt, since: d.viewAt, phase: "lingering", heard: answer.Heard, reply: answer.Reply, said: 1, reviewPage: d.reviewPage})
		if dir := os.Getenv("REVIEW_PREVIEW"); dir != "" {
			f, err := os.Create(filepath.Join(dir, name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, d.r.dst); err != nil {
				t.Fatal(err)
			}
		}
		return int(d.r.reviewAt.Load()), int(d.r.reviewPages.Load())
	}
	swipe := func(k touch.Kind, x int) bool {
		return d.reviewAnswerGesture(touch.Gesture{Kind: k, X: x, Y: 200}, d.viewAt.Add(time.Second))
	}

	at, last := draw("end")
	if last < 3 || at != last {
		t.Fatalf("page %d of %d, want the last of at least 3", at, last)
	}
	began := d.viewAt
	if !swipe(touch.SwipeRight, mid) {
		t.Fatal("a swipe back was not the answer's")
	}
	if at, _ := draw("back"); at != last-1 {
		t.Errorf("a swipe back: page %d, want %d", at, last-1)
	}
	if !d.viewAt.Equal(began.Add(time.Second)) {
		t.Error("a swipe did not start the answer's time again")
	}
	// Quicker than the screen draws, and past the first page.
	for range last + 2 {
		swipe(touch.SwipeRight, mid)
	}
	if at, _ := draw("first"); at != 1 {
		t.Errorf("back past the start: page %d, want 1", at)
	}
	swipe(touch.SwipeLeft, mid)
	if at, _ := draw("second"); at != 2 {
		t.Errorf("a swipe on: page %d, want 2", at)
	}

	// Swipes in from the sides are the dashboard's and the drawer's.
	if swipe(touch.SwipeRight, 0) || swipe(touch.SwipeLeft, wide-1) {
		t.Error("a swipe in from the side turned a page")
	}
	// The next turn's answer starts afresh, and a turn still going has no pages to turn.
	d.changed(voice.State{Phase: "replying", Heard: answer.Heard, Reply: longReply})
	if d.reviewPage != 0 || swipe(touch.SwipeRight, mid) {
		t.Errorf("a new turn kept page %d, or turned one", d.reviewPage)
	}
	// Nor has an answer that fits.
	answer.Reply = "It's noon."
	d.changed(answer)
	if at, pages := draw("short"); at != 1 || pages != 1 || swipe(touch.SwipeRight, mid) {
		t.Errorf("a short answer: page %d of %d, or its swipe was taken", at, pages)
	}
}
