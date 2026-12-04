package yzrs

import (
	"bytes"
	"image"
	"testing"
	"time"

	"golang.org/x/image/font"
)

func TestVisualFontCoverageAndFit(t *testing.T) {
	r, err := NewRenderer()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for ch := rune(32); ch <= 126; ch++ {
		if _, _, ok := r.latin.GlyphBounds(ch); !ok {
			t.Errorf("missing ASCII glyph %q", ch)
		}
	}
	for _, text := range []string{"日本語の活動", "10月10日", "F8を押して話す"} {
		if r.faceFor(text, r.normal) != r.normal {
			t.Errorf("Japanese fallback changed: %q", text)
		}
	}
	for _, text := range []string{"99,999,999", "UNAVAILABLE", "OFFLINE / LKG", "CODEX TEMP"} {
		base := r.small
		if text == "99,999,999" || text == "UNAVAILABLE" {
			base = r.normal
		}
		face := r.faceFor(text, base)
		if face == base {
			t.Fatalf("ASCII face not selected: %q", text)
		}
		if width := font.MeasureString(face, text).Ceil(); width > hudWidth {
			t.Errorf("HUD clips %q: %d", text, width)
		}
	}
	// Phase 1 size kept in phase 2: the digit glyph itself (not the font size)
	// must be 130-150px tall, now centred in the kinari clock zone.
	zero, _ := font.BoundString(r.large, "0")
	if h := (zero.Max.Y - zero.Min.Y).Ceil(); h < 130 || h > 150 {
		t.Errorf("clock digit height %dpx, want 130-150", h)
	}
	birdBottom := birdOrigin.Y + r.bird.Bounds().Dy()
	for _, text := range []string{"00:00", "08:35", "11:11", "12:34", "17:38", "23:59"} {
		bounds, advance := font.BoundString(r.large, text)
		left := max(0, (railLeft-advance.Ceil())/2)
		// Curved digits may extend below the baseline; validate the actual
		// clock area between the header and the date line.
		if left+bounds.Min.X.Floor() < 12 || left+bounds.Max.X.Ceil() > railLeft-12 ||
			clockBaseline+bounds.Min.Y.Floor() < max(80, birdBottom) || clockBaseline+bounds.Max.Y.Ceil() >= dateBaseline-24 {
			t.Errorf("clock glyph bounds do not fit: %q %v", text, bounds)
		}
	}
}

func TestBirdMarkSizeAndPalette(t *testing.T) {
	r, err := NewRenderer()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	// The bird is only ever scaled down from the sheet crop, to a 64px frame.
	if b := r.bird.Bounds(); b.Dx() > 109 || b.Dx() < 85 || b.Dy() < 85 {
		t.Fatalf("bird scaled to %v", b)
	}
	img := image.NewRGBA(image.Rect(0, 0, 960, 480))
	r.Draw(img, Frame{Now: fixtureTime, Data: View{Status: "NO DATA"}})
	if img.RGBAAt(5, 300) != paper || img.RGBAAt(railLeft-1, 470) != paper || img.RGBAAt(railLeft, 470) != navy {
		t.Fatal("CLOCK is not kinari on the left and navy on the right")
	}
	// The phase 1 left rail stays gone: under the weather line the left side is
	// empty down to the status block and the tabs.
	for y := 350; y < 410; y++ {
		for x := 24; x < 220; x++ {
			if img.RGBAAt(x, y) != paper {
				t.Fatalf("left rail remnant at %d,%d", x, y)
			}
		}
	}
	other := image.NewRGBA(img.Bounds())
	r.Draw(other, Frame{Now: fixtureTime, Mode: ModeVoice, Data: View{Status: "NO DATA"}})
	// The bird is the CLOCK face only: below the name label other tabs stay clear.
	for y := 50; y < 78; y++ {
		for x := 0; x < 100; x++ {
			if other.RGBAAt(x, y) != paper {
				t.Fatalf("bird drawn outside CLOCK at %d,%d", x, y)
			}
		}
	}
	birdSeen := false
	for y := 50; y < 78 && !birdSeen; y++ {
		for x := 0; x < 100; x++ {
			if img.RGBAAt(x, y) != paper {
				birdSeen = true
				break
			}
		}
	}
	if !birdSeen {
		t.Fatal("bird missing from CLOCK")
	}
}

func TestVaultFreshnessLabelsAndLayout(t *testing.T) {
	r, err := NewRenderer()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for _, tc := range []struct{ internal, shown string }{
		{"LIVE", "VAULT OK"},
		{"STALE", "VAULT STALE"},
		{"OFFLINE / LKG", "OFFLINE / LKG"},
		{"NO DATA", "NO DATA"},
	} {
		if got := vaultHUDStatus(tc.internal); got != tc.shown {
			t.Fatalf("Vault HUD status %q -> %q, want %q", tc.internal, got, tc.shown)
		}
		if width := font.MeasureString(r.faceFor(tc.shown, r.small), tc.shown).Ceil(); width > hudWidth {
			t.Fatalf("status does not fit HUD: %q %dpx", tc.shown, width)
		}
	}
	for _, tc := range []struct {
		generated time.Time
		stamp     string
	}{
		{time.Date(2026, 10, 10, 23, 55, 0, 0, JST), "SNAP 10/10 23:55"},
		{time.Date(2026, 1, 1, 8, 0, 0, 0, JST), "SNAP 01/01 08:00"},
	} {
		s := &Snapshot{Generated: tc.generated}
		if got := snapshotLabel(s); got != tc.stamp {
			t.Fatalf("wrong SNAP label: %q", got)
		}
		if width := font.MeasureString(r.faceFor(tc.stamp, r.small), tc.stamp).Ceil(); width > hudWidth {
			t.Fatalf("date label clips: %q width=%d", tc.stamp, width)
		}
	}
}

func TestVoicePresentationPreservesPTTAndIgnoresDeck(t *testing.T) {
	r, err := NewRenderer()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	frame := Frame{Now: fixtureTime, Mode: ModeVoice, Data: View{Status: "NO DATA"}, Voice: PTTView{Connected: true, Phase: "IDLE"}, Deck: "UNAVAILABLE"}
	draw := func(f Frame) []byte {
		img := image.NewRGBA(image.Rect(0, 0, 960, 480))
		r.Draw(img, f)
		return img.Pix
	}
	idle := draw(frame)
	frame.Deck = "PAIRED PC READY"
	if !bytes.Equal(idle, draw(frame)) {
		t.Fatal("Deck still affects VOICE presentation")
	}
	for _, phase := range []string{"LISTENING", "TRANSCRIBING"} {
		frame.Voice.Phase = phase
		if bytes.Equal(idle, draw(frame)) {
			t.Errorf("PTT phase %s is not visible", phase)
		}
	}
	frame.Voice = PTTView{Phase: "IDLE"}
	if bytes.Equal(idle, draw(frame)) {
		t.Fatal("PC connection status is not visible")
	}
}

func BenchmarkVisualDraw(b *testing.B) {
	r, err := NewRenderer()
	if err != nil {
		b.Fatal(err)
	}
	defer r.Close()
	img := image.NewRGBA(image.Rect(0, 0, 960, 480))
	frame := Frame{Now: fixtureTime, Data: View{Status: "OFFLINE / LKG"}, Mode: 0}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		frame.Mode = i % len(Modes)
		r.Draw(img, frame)
	}
}
