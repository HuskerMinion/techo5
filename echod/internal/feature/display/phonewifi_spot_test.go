//go:build spot

package display

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/improv"
)

// The page over Bluetooth on the round panel; with SPOT_PREVIEW set, each is written there to look at.
func TestPhoneWifiSpotPreviews(t *testing.T) {
	previewFont(t)
	dir := os.Getenv("SPOT_PREVIEW")
	at := time.Date(2026, 11, 7, 9, 30, 0, 0, time.UTC)
	for name, st := range map[string]improv.Status{
		"phonewifi-spot-waiting": {Phase: improv.Waiting, Name: "Kitchen Spot"},
		"phonewifi-spot-failed":  {Phase: improv.Failed, Name: "Kitchen Spot"},
	} {
		img := image.NewRGBA(image.Rect(0, 0, side, side))
		newRoundRenderer(img).draw(roundScene{now: at, phase: "idle", phoneWifi: &st})
		if dir == "" {
			continue
		}
		out, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(out, img); err != nil {
			t.Fatal(err)
		}
		if err := out.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
