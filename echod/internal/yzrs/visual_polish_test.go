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
	// The digit glyph itself (not the font size) must be 120-150px tall, and
	// every clock reading must sit inside the clock zone, between the header and
	// the date line.
	zero, _ := font.BoundString(r.large, "0")
	if h := (zero.Max.Y - zero.Min.Y).Ceil(); h < 120 || h > 150 {
		t.Errorf("clock digit height %dpx, want 120-150", h)
	}
	for _, text := range []string{"00:00", "08:35", "11:11", "12:34", "17:38", "23:59"} {
		bounds, advance := font.BoundString(r.large, text)
		left := zoneLeft + max(0, (zoneRight-zoneLeft-advance.Ceil())/2)
		// Curved digits may extend below the baseline.
		if left+bounds.Min.X.Floor() < zoneLeft-4 || left+bounds.Max.X.Ceil() > zoneRight+4 ||
			clockBaseline+bounds.Min.Y.Floor() < 70 || clockBaseline+bounds.Max.Y.Ceil() >= dateBaseline-24 {
			t.Errorf("clock glyph bounds do not fit: %q %v", text, bounds)
		}
	}
}

// 2026-12-21: no bird; the small ya mark (kinari on the dark ground) is the
// header mark on both tabs, and the left side below the weather stays empty.
func TestHeaderMarkAndLeftSide(t *testing.T) {
	r, err := NewRenderer()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if b := r.mark.Bounds(); b.Dx() != markSize || b.Dy() != markSize {
		t.Fatalf("header mark is %v", b)
	}
	for _, mode := range []int{ModeClock, ModeVoice} {
		img := image.NewRGBA(image.Rect(0, 0, 960, 480))
		r.drawScreen(img, Frame{Now: fixtureTime, Mode: mode, Data: View{Status: "NO DATA"}})
		seen := false
		for y := 10; y < 50 && !seen; y++ {
			for x := hudLeft; x < hudLeft+markSize; x++ {
				if img.RGBAAt(x, y) != ground {
					seen = true
					break
				}
			}
		}
		if !seen {
			t.Fatalf("header mark missing on mode %d", mode)
		}
		if img.RGBAAt(5, 300) != ground {
			t.Fatal("the left margin is not the ground")
		}
	}
	// Under the weather line the left side is empty down to the Vault block.
	img := image.NewRGBA(image.Rect(0, 0, 960, 480))
	r.drawScreen(img, Frame{Now: fixtureTime, Data: View{Status: "NO DATA"}})
	for y := 350; y < 410; y++ {
		for x := 24; x < 220; x++ {
			if img.RGBAAt(x, y) != ground {
				t.Fatalf("left rail remnant at %d,%d", x, y)
			}
		}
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
