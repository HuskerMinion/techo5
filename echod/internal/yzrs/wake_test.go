package yzrs

import (
	"image"
	"image/draw"
	"strings"
	"testing"
	"time"
)

// Phase 3B: a detection asks the PC to open a turn; the PC answers with the
// same start as F8, and only that turn shows the big listening sign.
func TestWakeOverPTT(t *testing.T) {
	frames := make(chan []int16, 1)
	p := &PTT{Token: strings.Repeat("a", 32), AllowedIP: "127.0.0.1",
		Listen: func() (<-chan []int16, func()) { return frames, func() {} }}
	if p.Wake(0.9) {
		t.Fatal("wake sent with no PC")
	}
	c, srv := dialPTT(t, p)
	defer srv.Close()
	defer c.Close()
	readOp(t, c, "ready")
	if !p.Wake(0.9314) {
		t.Fatal("wake refused")
	}
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	var w struct {
		Op    string  `json:"op"`
		ID    string  `json:"id"`
		Score float64 `json:"score"`
	}
	if err := c.ReadJSON(&w); err != nil || w.Op != "wake" || w.ID != "" || w.Score != 0.93 {
		t.Fatalf("wake message %+v %v", w, err)
	}
	id := strings.Repeat("c", 32)
	c.WriteJSON(command{"start", id})
	readOp(t, c, "started")
	if v := p.View(); !v.Wake || v.Phase != "LISTENING" {
		t.Fatalf("wake turn not shown: %+v", v)
	}
	// A detection during a turn is dropped: the next message is the stop's answer.
	p.Wake(0.95)
	time.Sleep(50 * time.Millisecond)
	c.WriteJSON(command{"stop", id})
	readOp(t, c, "stopped")
	if p.View().Wake {
		t.Fatal("listening sign stayed after the turn ended")
	}
	c.WriteJSON(command{"done", id})
	readOp(t, c, "idle")
	// An F8 turn is not a wake turn.
	id2 := strings.Repeat("d", 32)
	c.WriteJSON(command{"start", id2})
	readOp(t, c, "started")
	if p.View().Wake {
		t.Fatal("an F8 turn showed the wake sign")
	}
}

func TestWakeToggleAndListeningSign(t *testing.T) {
	if !WakeToggleAt(ModeVoice, 700, 170) || WakeToggleAt(ModeClock, 700, 170) || WakeToggleAt(ModeVoice, 300, 170) {
		t.Fatal("wake switch hit area")
	}
	r, err := NewRenderer()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	plain := image.NewRGBA(image.Rect(0, 0, 960, 480))
	sign := image.NewRGBA(image.Rect(0, 0, 960, 480))
	f := Frame{Now: fixtureTime, Mode: ModeClock}
	r.Draw(plain, f)
	f.Voice = PTTView{Connected: true, Phase: "LISTENING", Wake: true}
	r.Draw(sign, f)
	if plain.RGBAAt(400, 340) == sign.RGBAAt(400, 340) {
		t.Fatal("listening sign not drawn")
	}
	// The VOICE tab draws the switch in both states.
	on, off := image.NewRGBA(plain.Bounds()), image.NewRGBA(plain.Bounds())
	draw.Draw(on, on.Bounds(), image.Transparent, image.Point{}, draw.Src)
	r.Draw(on, Frame{Now: fixtureTime, Mode: ModeVoice, WakeOn: true, WakeWord: "Hey Jarvis"})
	r.Draw(off, Frame{Now: fixtureTime, Mode: ModeVoice})
	if on.RGBAAt(660, 160) == off.RGBAAt(660, 160) {
		t.Fatal("wake switch does not show its state")
	}
}

// 2026-12-09: the standby switch sits under the wake switch on VOICE only, and
// draws differently on and off.
func TestStandbyToggle(t *testing.T) {
	if !StandbyToggleAt(ModeVoice, 700, 280) || StandbyToggleAt(ModeClock, 700, 280) ||
		StandbyToggleAt(ModeVoice, 300, 280) || StandbyToggleAt(ModeVoice, 700, 170) {
		t.Fatal("standby switch hit area")
	}
	if !standbyToggle.Inset(-8).Intersect(wakeToggle.Inset(-8)).Empty() {
		t.Fatal("standby and wake switches overlap")
	}
	r, err := NewRenderer()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	off := image.NewRGBA(image.Rect(0, 0, 960, 480))
	on := image.NewRGBA(image.Rect(0, 0, 960, 480))
	f := Frame{Now: fixtureTime, Mode: ModeVoice}
	// drawScreen: the unshifted picture, so the switch is where it is tapped.
	r.drawScreen(off, f)
	f.Standby = true
	r.drawScreen(on, f)
	inside, outside := 0, 0
	for y := 0; y < 480; y++ {
		for x := 0; x < 960; x++ {
			if off.RGBAAt(x, y) != on.RGBAAt(x, y) {
				if image.Pt(x, y).In(standbyToggle) {
					inside++
				} else {
					outside++
				}
			}
		}
	}
	if inside == 0 || outside != 0 {
		t.Fatalf("standby drawn wrong: %d inside, %d outside", inside, outside)
	}
}
