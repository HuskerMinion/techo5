//go:build spot

package display

import (
	"image"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
)

// On the Spot the header is at the top of the face, inside the rim and above the ring, in every phase
// and over a failed request's line too; it says what the ring is doing and nothing of what was heard or
// answered.
func TestTheSpotsJarvisHeader(t *testing.T) {
	at := time.Date(2026, 12, 10, 20, 0, 0, 0, time.Local)
	l, p := eqVoice(0.6, 2)
	top := image.Rect(center-110, 40, center+110, 100)
	seen := map[string]bool{}
	for _, c := range []struct{ phase, failed string }{
		{"listening", ""}, {"thinking", ""}, {"replying", ""}, {"lingering", ""}, {"lingering", voice.FailedTimeout},
	} {
		frame := func(heard, reply string) *image.RGBA {
			img := image.NewRGBA(image.Rect(0, 0, side, side))
			jarvisState.set = false
			newRoundRenderer(img).draw(roundScene{now: at, phase: c.phase, heard: heard, reply: reply, failed: c.failed,
				eq: &eqView{level: l, peak: p, style: "jarvis", phase: c.phase}})
			return img
		}
		img := frame("Turn on the porch light", "The porch light is on.")
		lit := 0
		for y := top.Min.Y; y < top.Max.Y; y++ {
			for x := top.Min.X; x < top.Max.X; x++ {
				if c := img.RGBAAt(x, y); c.B > 120 || c.R > 160 {
					lit++
				}
			}
		}
		if lit < 40 {
			t.Errorf("%s %s: the header has %d pixels lit", c.phase, c.failed, lit)
		}
		strip := string(img.Pix[img.PixOffset(0, top.Min.Y):img.PixOffset(0, top.Max.Y)])
		if seen[strip] {
			t.Errorf("%s %s: the header says what another phase said", c.phase, c.failed)
		}
		seen[strip] = true
		if c.failed == "" && string(img.Pix) != string(frame("", "").Pix) {
			t.Errorf("%s: the words are on the face", c.phase)
		}
	}
}
