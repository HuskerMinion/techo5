//go:build spot

package display

import (
	"image"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

// BenchmarkSpotSky is one frame of the Spot's weather art with rain, snow or fog falling over it and
// the analog face on top, one frame a step of the sky: what the screen draws up to eight times a second
// (#1006).
func BenchmarkSpotSky(b *testing.B) {
	config.Use(filepath.Join(b.TempDir(), "state.json"))
	for _, c := range []struct {
		name, cond string
		fx         skyFx
	}{{"fog", "fog", fxFog}, {"snow", "snowy", fxSnow}, {"rain", "rainy", fxRain}} {
		b.Run(c.name, func(b *testing.B) {
			at := time.Date(2026, 12, 8, 7, 10, 3, 0, time.Local)
			rise, set := at.Add(-30*time.Minute), at.Add(9*time.Hour)
			art := artFrame(at, c.cond, rise, set, true, artMoon{}, side, side)
			r := newRoundRenderer(image.NewRGBA(image.Rect(0, 0, side, side)))
			s := roundScene{now: at, phase: "idle", weather: home.Weather{Condition: c.cond, Temp: "28°"}, slideshow: art, artFx: c.fx,
				style: styleFacts{kind: styleAnalog, chosen: true, rise: rise, set: set, sunOK: true}}
			r.draw(s)
			b.ResetTimer()
			for i := range b.N {
				s.now = at.Add(time.Duration(i) * 125 * time.Millisecond)
				r.draw(s)
			}
		})
	}
}
