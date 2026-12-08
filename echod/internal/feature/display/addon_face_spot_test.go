//go:build spot

package display

import (
	"image"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// On the Spot: a chosen add-on face draws its page scene on the round screen (with optional top
// time), falls back to Classic when no scene is set, suppresses its own card while allowing another
// add-on's card, and yields to rings, Now Playing, night clock and screen off with face.state.
func TestAddonFaceSpotBehavior(t *testing.T) {
	previewFont(t)
	fh, d, _ := useFaceHost(t)
	sh := &fakeHost{tiles: []addonhost.ScreenTile{
		{ID: "radio", Name: "Radio"},
		{ID: "meals", Name: "Meals"},
	}}
	useHost(t, sh)

	fh.mu.Lock()
	fh.addons = []addonhost.FaceAddon{{ID: "radio", Name: "Radio", ShowTime: true}}
	fh.mu.Unlock()
	refreshAddonFaces()
	if err := config.Set().Screen().ClockStyle("addon:radio"); err != nil {
		t.Fatal(err)
	}

	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)

	// Fallback: no scene yet -> Classic clock drawn, choice kept.
	d.addonFrameBegin()
	sFallback := roundScene{now: at, phase: "idle", style: styleFactsFor(clockStyle(), at)}
	d.addonFaceSceneSpot(&sFallback, at)
	d.addonSettle()
	if sFallback.addonFace != nil {
		t.Fatal("Spot face without scene populated s.addonFace")
	}
	imgClassic := image.NewRGBA(image.Rect(0, 0, side, side))
	newRoundRenderer(imgClassic).draw(roundScene{now: at, phase: "idle", style: styleFactsFor(styleClassic, at)})
	imgFallback := image.NewRGBA(image.Rect(0, 0, side, side))
	newRoundRenderer(imgFallback).draw(sFallback)
	if string(imgFallback.Pix) != string(imgClassic.Pix) {
		t.Error("Spot fallback did not match Classic clock")
	}

	// Scene set -> face draws, own card suppressed, other add-on's card allowed.
	sh.set("radio", addonapi.OnPage, sampleFacePage(), at)
	sh.set("radio", addonapi.OnCard, addonapi.Text("Radio own card"), at.Add(time.Second))
	sh.set("meals", addonapi.OnCard, addonapi.Text("Meals card"), at)

	d.addonFrameBegin()
	sFace := roundScene{now: at, phase: "idle", style: styleFactsFor(clockStyle(), at)}
	d.addonFaceSceneSpot(&sFace, at)
	d.addonCardSceneSpot(&sFace)
	d.addonSettle()
	if sFace.addonFace == nil || !sFace.addonFace.showTime {
		t.Fatalf("Spot sFace.addonFace = %+v", sFace.addonFace)
	}
	if sFace.addonCard == nil || sFace.addonCard.id != "meals" {
		t.Fatalf("Spot addonCard over radio face = %+v, want meals", sFace.addonCard)
	}
	if st, ok := fh.lastState(); !ok || !st.shown || st.reason != addonapi.FaceReasonShown {
		t.Fatalf("Spot face.state when shown = %+v", st)
	}
	imgFace := image.NewRGBA(image.Rect(0, 0, side, side))
	newRoundRenderer(imgFace).draw(sFace)
	if string(imgFace.Pix) == string(imgClassic.Pix) {
		t.Error("Spot add-on face matched Classic clock")
	}

	// Outranked by ring -> preempted.
	d.addonFrameBegin()
	sRing := roundScene{now: at, phase: "idle", ringing: ringing{alarm: &alarm.Ring{Label: "Wake"}}}
	d.addonFaceSceneSpot(&sRing, at)
	d.addonSettle()
	if sRing.addonFace != nil {
		t.Error("Spot ring did not outrank the face")
	}
	if st, ok := fh.lastState(); !ok || st.shown || st.reason != addonapi.FaceReasonPreempted {
		t.Fatalf("Spot face.state under ring = %+v", st)
	}

	// Outranked by Now Playing -> preempted.
	d.addonFrameBegin()
	sMusic := roundScene{now: at, phase: "idle", nowPlaying: true}
	d.addonFaceSceneSpot(&sMusic, at)
	d.addonSettle()
	if sMusic.addonFace != nil {
		t.Error("Spot Now Playing did not outrank the face")
	}

	// Outranked by night clock -> night.
	d.addonFrameBegin()
	sNight := roundScene{now: at, phase: "idle", redClock: true}
	d.addonFaceSceneSpot(&sNight, at)
	d.addonSettle()
	if sNight.addonFace != nil {
		t.Error("Spot night clock did not outrank the face")
	}
	if st, ok := fh.lastState(); !ok || st.shown || st.reason != addonapi.FaceReasonNight {
		t.Fatalf("Spot face.state under night clock = %+v", st)
	}

	// Screen off -> off.
	d.addonFrameBegin()
	d.addonFaceOff()
	d.addonSettle()
	if st, ok := fh.lastState(); !ok || st.shown || st.reason != addonapi.FaceReasonOff {
		t.Fatalf("Spot face.state when screen off = %+v", st)
	}
}
