//go:build spot

package display

import (
	"image"
	"math"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

func modesFace(m home.PlayModes) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, side, side))
	newRoundRenderer(img).draw(roundScene{now: time.Date(2026, 10, 9, 14, 7, 0, 0, time.Local), phase: "idle", nowPlaying: true, playing: true,
		radio: home.Radio{Playing: true, Title: "Song", Artist: "Band", Now: "Music Assistant", Music: true, Modes: m}})
	return img
}

func modesOfSpot(shuffle, repeat bool, on bool, rep string) home.PlayModes {
	return home.PlayModes{Entity: "media_player.kitchen", CanShuffle: shuffle, CanRepeat: repeat, Shuffle: on, Repeat: rep}
}

func modesDiffer(a, b *image.RGBA) (image.Rectangle, bool) {
	var box image.Rectangle
	found := false
	for y := 0; y < side; y++ {
		for x := 0; x < side; x++ {
			if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
				box = box.Union(image.Rect(x, y, x+1, y+1))
				found = true
			}
		}
	}
	return box, found
}

func TestSpotShuffleAndRepeatAreShownPerBitAndShowState(t *testing.T) {
	bare := modesFace(home.PlayModes{})
	if _, ch := modesDiffer(modesFace(modesOfSpot(false, false, true, "one")), bare); ch {
		t.Error("a player with neither bit changed the face")
	}
	shufOnly, repOnly := modesFace(modesOfSpot(true, false, false, "off")), modesFace(modesOfSpot(false, true, false, "off"))
	if box, ch := modesDiffer(shufOnly, bare); !ch || box.Min.X > int(shuffleX) || box.Max.X > int(center) {
		t.Errorf("shuffle's bit changed %v, want the left of the face", box)
	}
	if box, ch := modesDiffer(repOnly, bare); !ch || box.Max.X < int(repeatX) || box.Min.X < int(center) {
		t.Errorf("repeat's bit changed %v, want the right of the face", box)
	}
	off := modesFace(modesOfSpot(true, true, false, "off"))
	if _, ch := modesDiffer(modesFace(modesOfSpot(true, true, true, "off")), off); !ch {
		t.Error("shuffle on looks like shuffle off")
	}
	all, one := modesFace(modesOfSpot(true, true, false, "all")), modesFace(modesOfSpot(true, true, false, "one"))
	if _, ch := modesDiffer(all, off); !ch {
		t.Error("repeat all looks like repeat off")
	}
	if box, ch := modesDiffer(one, all); !ch || !box.In(image.Rect(int(repeatX)-40, int(modeY)-40, int(repeatX)+40, int(modeY)+40)) {
		t.Errorf("repeat one has no 1 badge on the repeat button: %v", box)
	}
}

// The two keep clear of the picture, Done, play and the star, inside the ring at the rim, and are
// tapped where they are drawn.
func TestSpotShuffleAndRepeatKeepClear(t *testing.T) {
	for name, x := range map[string]float64{"shuffle": shuffleX, "repeat": repeatX} {
		if far := math.Hypot(x-center, modeY-center) + modeR; far >= 222 {
			t.Errorf("%s reaches %.0f px from the center, into the ring", name, far)
		}
		if d := math.Hypot(x-center, modeY-200); d < 72+3+modeR {
			t.Errorf("%s is %.0f px from the picture's middle, on the picture", name, d)
		}
		for what, p := range map[string][2]float64{"Done": {doneX, doneY}, "the star": {starX, starY}, "play": {center, playY}, "the speaker": {speakerX, speakerY}} {
			if math.Hypot(x-p[0], modeY-p[1]) < modeR+25+8 {
				t.Errorf("%s overlaps the tap of %s", name, what)
			}
		}
	}
	if !onShuffle(int(shuffleX), int(modeY)) || !onRepeat(int(repeatX), int(modeY)) || onShuffle(int(repeatX), int(modeY)) {
		t.Error("a button is not tapped at its own middle")
	}
	if onPlay(int(shuffleX), int(modeY)) || onPlay(int(repeatX), int(modeY)) {
		t.Error("play is tapped on a mode button")
	}
}

// Repeat's tap area and the speaker's slack no longer fight over a finger: where both reach, the finger is
// Repeat's only when it is nearer Repeat's middle (the tap handler asks Repeat first), so the speaker keeps
// every point nearer its own.
func TestSpotRepeatAndSpeakerTapAreasDoNotOverlap(t *testing.T) {
	for y := 150; y < 300; y++ {
		for x := 280; x < 420; x++ {
			if !onRepeat(x, y) {
				continue
			}
			if math.Hypot(float64(x)-repeatX, float64(y)-modeY) > math.Hypot(float64(x)-speakerX, float64(y)-speakerY) {
				t.Fatalf("a tap at %d,%d nearer the speaker is repeat's", x, y)
			}
		}
	}
	if !onRepeat(int(repeatX), int(modeY)) || !onSpeaker(int(speakerX), int(speakerY)) {
		t.Error("a button is not tapped at its own middle")
	}
	// The slack away from the speaker is as it was.
	if !onRepeat(int(repeatX), int(modeY)+int(modeR)+7) || !onRepeat(int(repeatX)+int(modeR)+7, int(modeY)) {
		t.Error("repeat lost its slack away from the speaker")
	}
}

// An audiobook or a podcast has neither button on the face.
func TestSpotSpokenWordHasNoShuffleOrRepeat(t *testing.T) {
	m := modesOfSpot(true, true, true, "one")
	m.Spoken = true
	if _, ch := modesDiffer(modesFace(m), modesFace(home.PlayModes{})); ch {
		t.Error("an audiobook face has shuffle or repeat")
	}
}

// This device's own Music Assistant player's buttons come only from OwnModes, never from Radio: taps go
// by the buttons the frame drew, so Shuffle and Repeat answer for the own player too.
func TestSpotOwnPlayerShuffleAndRepeatAreTapped(t *testing.T) {
	if m := home.Get().Radio().Modes; m.ShuffleShown() || m.RepeatShown() {
		t.Fatalf("Radio carries modes %+v with no player followed", m)
	}
	own := home.PlayModes{Entity: "media_player.spot", CanShuffle: true, CanRepeat: true, Repeat: home.RepeatOff}
	d := &Display{}
	d.noteModes(true, own)
	d.mu.Lock()
	m := d.showingModes
	d.mu.Unlock()
	if got := musicTapAt(m, int(shuffleX), int(modeY)); got != tapShuffle {
		t.Errorf("a tap on the own player's Shuffle is %v, want Shuffle", got)
	}
	if got := musicTapAt(m, int(repeatX), int(modeY)); got != tapRepeat {
		t.Errorf("a tap on the own player's Repeat is %v, want Repeat", got)
	}
	// Once the face is not Now Playing the buttons are gone, and the same places play or pause.
	d.noteModes(false, own)
	d.mu.Lock()
	m = d.showingModes
	d.mu.Unlock()
	if got := musicTapAt(m, int(shuffleX), int(modeY)); got != tapPlay {
		t.Errorf("a tap where Shuffle was is %v with the face gone, want play", got)
	}
}
