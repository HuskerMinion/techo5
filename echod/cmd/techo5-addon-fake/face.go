package main

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/display"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// pngForFace is where the home face is drawn beside the -png path: NAME-face.png.
func (w drawing) pngForFace() string {
	ext := filepath.Ext(w.to)
	return strings.TrimSuffix(w.to, ext) + "-face" + ext
}

// drawFaceLocked draws the add-on's page as a home face (whole screen, no name bar, no ×, with the
// optional small time overlay when addon.json sets "face": {"time": true}) to NAME-face.png.
// Caller holds d.drawMu.
func (d *fake) drawFaceLocked(sc serve.Scene) {
	if d.draw.to == "" {
		return
	}
	img, err := display.RenderAddonFace(d.draw.size, d.name, d.faceTime, time.Now(), sc.Root,
		func(b *addonapi.Block) ([]byte, string, bool) { return d.srv.Image(d.id, b) }, d.timerLeft)
	if err != nil {
		d.say("the home face could not be drawn: %v", err)
		return
	}
	path := d.draw.pngForFace()
	f, err := os.Create(path)
	if err == nil {
		err = png.Encode(f, img)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}
	if err != nil {
		d.say("the home face could not be written: %v", err)
		return
	}
	d.say("drew the home face, as a %s draws it, to %s", d.draw.size, path)
}

// faceKeys is the keyboard's face command: chooses or unchooses the add-on as the home screen and
// moves it between shown, preempted, night and off, sending face.state as a device does.
func (d *fake) faceKeys(rest string) {
	if d.family == "dot" {
		d.say("a dot has no screen")
		return
	}
	g, _ := d.srv.Grant(d.id)
	if !g.Has(addonapi.CapScreenFace) {
		d.say("the manifest does not grant %s", addonapi.CapScreenFace)
		return
	}
	state := strings.TrimSpace(rest)
	switch state {
	case addonapi.FaceReasonUnchosen:
		d.srv.SetFaceState("", false, addonapi.FaceReasonUnchosen)
		d.say("home face is now unchosen")
	case addonapi.FaceReasonShown:
		d.srv.SetFaceState(d.id, true, addonapi.FaceReasonShown)
		d.say("home face is now shown")
		if sc, ok := d.srv.Scene(d.id, addonapi.OnPage); ok {
			d.drawMu.Lock()
			d.drawFaceLocked(sc)
			d.drawMu.Unlock()
		}
	case addonapi.FaceReasonPreempted, addonapi.FaceReasonNight, addonapi.FaceReasonOff:
		d.srv.SetFaceState(d.id, false, state)
		d.say("home face is chosen, not shown (%s)", state)
	default:
		d.say("face takes shown, preempted, night, off or unchosen")
	}
}
