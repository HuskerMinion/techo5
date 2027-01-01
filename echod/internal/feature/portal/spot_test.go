//go:build spot && !dot

package portal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The Echo Spot's bcmdhd says two channels at once, but keeps ap0 on the link's: the hotspot is made on
// the link's own 5 GHz channel, not channel 6.
func TestSpotRadioSharesChannel(t *testing.T) {
	tp := newTestPortal()
	tp.f.noAP = true
	tp.f.iwList = "Wiphy phy0\n\tSupported interface modes:\n\t\t * IBSS\n\t\t * managed\n\t\t * AP\n\t\t * P2P-client\n\t\t * P2P-GO\n\t\t * P2P-device\n" +
		"\tvalid interface combinations:\n\t\t * #{ AP } <= 2, #{ managed } <= 4, #{ P2P-client, P2P-GO } <= 2, #{ P2P-device } <= 1, #{ IBSS } <= 1,\n" +
		"\t\t   total <= 5, #channels <= 2\n"
	tp.detected(t)
	if !tp.State().Capable {
		t.Fatal("the Spot's radio was not offered the hotspot")
	}
	pl, err := tp.plan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !pl.makeAP || pl.channel != 36 || !pl.band5 || !strings.Contains(pl.hostapdConfig(), "hw_mode=a\nchannel=36\n") {
		t.Fatalf("plan %+v", pl)
	}
}

// The hotspot is offered only once boot.sh has marked the driver as running with proptx off.
func TestSpotHotspotNeedsMarker(t *testing.T) {
	was := spotAPReady
	t.Cleanup(func() { spotAPReady = was })
	spotAPReady = filepath.Join(t.TempDir(), "wifi-ap-ready")
	if spotHotspot() {
		t.Fatal("offered without the mark")
	}
	if err := os.WriteFile(spotAPReady, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if !spotHotspot() {
		t.Fatal("not offered with the mark")
	}
}
