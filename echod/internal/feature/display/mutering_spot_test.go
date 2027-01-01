//go:build spot

package display

import (
	"image"
	"image/color"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// The subtle muted ring is thinner than the full one and darker, and both still say muted.
func TestSubtleMuteRingIsThinAndDim(t *testing.T) {
	at := time.Date(2026, 10, 4, 22, 0, 0, 0, time.Local)
	draw := func(subtle bool) *image.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, side, side))
		newRoundRenderer(img).draw(roundScene{now: at, phase: "idle", muted: true, mutedSubtle: subtle})
		return img
	}
	full, soft := draw(false), draw(true)
	inner := (rimIn + rimOut - mutedSoftWidth) / 2 // in the full ring, inside the subtle one
	edge := rimOut - 2                             // in both
	at2 := func(img *image.RGBA, r int) color.RGBA { return img.RGBAAt(center, center-r) }

	if c := at2(full, inner); c != colMuted {
		t.Errorf("full ring at %d from the center is %v, want %v", inner, c, colMuted)
	}
	if c := at2(soft, inner); c == colMuted || c == colMutedSoft {
		t.Errorf("subtle ring reaches %d from the center (%v), the full ring's width", inner, c)
	}
	if c := at2(soft, edge); c != colMutedSoft {
		t.Errorf("subtle ring at its edge is %v, want %v", c, colMutedSoft)
	}
	if c := at2(full, edge); c != colMuted {
		t.Errorf("full ring at its edge is %v, want %v", c, colMuted)
	}
	if colMutedSoft.R >= colMuted.R || colMutedSoft.R <= colMutedSoft.G {
		t.Errorf("subtle red %v is not a dimmer red than %v", colMutedSoft, colMuted)
	}
}

// On the Spot, turning Show Microphone off off hides MICROPHONE OFF over the clock while keeping the red
// muted ring around the screen, and both rows toggle from Settings -> Display.
func TestSpotShowMicrophoneOffHidesWordButKeepsRim(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	was := micOffPillHidden.Load()
	t.Cleanup(func() { micOffPillHidden.Store(was) })

	at := time.Date(2026, 10, 4, 22, 0, 0, 0, time.Local)
	draw := func(showWord bool) *image.RGBA {
		micOffPillHidden.Store(!showWord)
		img := image.NewRGBA(image.Rect(0, 0, side, side))
		newRoundRenderer(img).draw(roundScene{now: at, phase: "idle", muted: true})
		return img
	}
	shown, hidden := draw(true), draw(false)
	// Rim stays bright red in both.
	for name, img := range map[string]*image.RGBA{"shown": shown, "hidden": hidden} {
		if got := img.RGBAAt(center, center-(rimOut-2)); got != colMuted {
			t.Errorf("%s: rim edge is %v, want %v", name, got, colMuted)
		}
	}
	// The red MICROPHONE OFF band above the clock differs when hidden.
	sameWord := true
	for y := 100; y <= 165 && sameWord; y++ {
		for x := 120; x <= 360; x++ {
			if shown.RGBAAt(x, y) != hidden.RGBAAt(x, y) {
				sameWord = false
				break
			}
		}
	}
	if sameWord {
		t.Error("turning Show Microphone off off did not change the status line above the clock")
	}

	d := &Display{
		micOffSw: micOffPillSwitch(func() {}),
		muteRing: muteRingSwitch(func() {}),
		poke:     make(chan struct{}, 1),
	}
	setMicOffPill(d.micOffSw, true)
	setMuteRingSubtle(d.muteRing, false)
	d.rowTap("micoff", partMain, 0)
	d.rowTap("mutering", partMain, 0)
	if !config.Get().Screen.NoMicOffPill || !config.Get().Screen.MuteRingSubtle || d.micOffSw.Get() || !d.muteRing.Get() {
		t.Fatalf("after tapping both rows: screen=%+v micOffSw=%v muteRing=%v", config.Get().Screen, d.micOffSw.Get(), d.muteRing.Get())
	}
}
