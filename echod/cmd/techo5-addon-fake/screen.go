package main

import (
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/display"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// fakeScreen is the fake's side of the add-on screen (serve.Screen): it says what the add-on's page and
// card now hold, and, having nothing more pressing to show, brings the page up as soon as it is asked
// and shows every card at once. What it is told, the device's display would be told.
type fakeScreen struct{ d *fake }

func (f fakeScreen) PageChanged(id string) { f.changed(id, addonapi.OnPage) }

func (f fakeScreen) CardChanged(id string) {
	f.changed(id, addonapi.OnCard)
	if _, ok := f.d.srv.Scene(id, addonapi.OnCard); ok {
		f.d.srv.Shown(id, addonapi.OnCard, true)
	}
}

func (f fakeScreen) Open(id string) {
	f.d.mu.Lock()
	for_ := !f.d.standinAt.IsZero() && !f.d.standinOpened && time.Since(f.d.standinAt) <= addonapi.StandInFallback
	if for_ {
		f.d.standinOpened = true
	}
	took := time.Since(f.d.standinAt).Round(time.Millisecond)
	f.d.mu.Unlock()
	if for_ {
		f.d.say("the add-on opened its page for page.show after %s, in time", took)
	}
	f.d.say("brings the page up")
	f.d.srv.Shown(id, addonapi.OnPage, true)
}

func (f fakeScreen) OpenAnswer(id string) { f.Open(id) }

func (f fakeScreen) Hold(id string) {
	f.d.say("brings the page up and holds the screen on it (type unhold to end the hold)")
	f.d.srv.Shown(id, addonapi.OnPage, true)
	if sc, ok := f.d.srv.Scene(id, addonapi.OnPage); ok {
		f.d.drawScene(addonapi.OnPage, sc)
	}
}

func (f fakeScreen) Release(id string) {
	f.d.say("lets its hold on the screen go")
	if sc, ok := f.d.srv.Scene(id, addonapi.OnPage); ok {
		f.d.drawScene(addonapi.OnPage, sc)
	}
}

func (f fakeScreen) Close(id string) {
	f.d.say("puts the page away")
	f.d.srv.Shown(id, addonapi.OnPage, false)
}

// Dropped is everything of the add-on's gone with its last connection: the device lets go of its
// pictures; the fake has none to let go.
func (f fakeScreen) Dropped(string) {
	f.d.say("the add-on's scenes and images are gone with its connection")
}

func (f fakeScreen) changed(id, on string) {
	sc, ok := f.d.srv.Scene(id, on)
	if !ok {
		f.d.say("the %s is gone", on)
		return
	}
	b, _ := addonapi.Marshal(sc.Root)
	f.d.say("the %s is now %d blocks, %d bytes (type scene %s to see it)", on, countBlocks(sc.Root), len(b), on)
	f.d.drawScene(on, sc)
}

// drawing is where the fake draws the add-on's page and card as PNGs (-png), and for which screen
// (-size): "" draws nothing.
type drawing struct {
	to, size string
}

// pngFor is where the page (or the card) is drawn: the -png path, and the card beside it as
// NAME-card.png.
func (w drawing) pngFor(on string) string {
	if on == addonapi.OnPage {
		return w.to
	}
	ext := filepath.Ext(w.to)
	return strings.TrimSuffix(w.to, ext) + "-card" + ext
}

// drawScene draws the add-on's page or card to its PNG with the device's own layout code
// (display.RenderAddonScene), at the -size screen's size, its images as the device has them: one by
// address is drawn once it has been fetched, which draws the scene again.
func (d *fake) drawScene(on string, sc serve.Scene) {
	if d.draw.to == "" {
		return
	}
	d.drawMu.Lock()
	defer d.drawMu.Unlock()
	held := on == addonapi.OnPage && d.srv.Holding() == d.id
	g, _ := d.srv.Grant(d.id)
	full := on == addonapi.OnPage && g.Has(addonapi.CapScreenFull)
	// A face-only canvas (screen.face without screen.full) has no ordinary name-bar page: draw it
	// as a home face to both -png and -face.png so authors using -png always see their canvas.
	if on == addonapi.OnPage && sc.Root.Type == addonapi.BlockCanvas && !full && g.Has(addonapi.CapScreenFace) {
		img, err := display.RenderAddonFace(d.draw.size, d.name, d.faceTime, time.Now(), sc.Root,
			func(b *addonapi.Block) ([]byte, string, bool) { return d.srv.Image(d.id, b) }, d.timerLeft)
		if err != nil {
			d.say("the home face could not be drawn: %v", err)
			return
		}
		for _, path := range []string{d.draw.pngFor(on), d.draw.pngForFace()} {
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
		}
		d.say("drew the home face, as a %s draws it, to %s", d.draw.size, d.draw.pngFor(on))
		return
	}
	img, err := display.RenderAddonSceneAs(d.draw.size, d.name, on, sc.Form, held, full, sc.Root,
		func(b *addonapi.Block) ([]byte, string, bool) { return d.srv.Image(d.id, b) }, d.timerLeft)
	if err != nil {
		d.say("the %s could not be drawn: %v", on, err)
		return
	}
	path := d.draw.pngFor(on)
	f, err := os.Create(path)
	if err == nil {
		err = png.Encode(f, img)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}
	if err != nil {
		d.say("the %s could not be written: %v", on, err)
		return
	}
	d.say("drew the %s, as a %s draws it, to %s", on, d.draw.size, path)
	if on == addonapi.OnPage && g.Has(addonapi.CapScreenFace) {
		d.drawFaceLocked(sc)
	}
}

// timerLeft is one of the add-on's timers as the fake keeps it: how long is left, of how long.
func (d *fake) timerLeft(id string) (time.Duration, time.Duration, bool) {
	for _, t := range d.Timers(d.id) {
		if t.ID == id {
			return time.Duration(t.Left * float64(time.Second)), time.Duration(t.Total * float64(time.Second)), true
		}
	}
	return 0, 0, false
}

func countBlocks(b addonapi.Block) int {
	n := 1 + len(b.Bar)
	for _, c := range b.Children {
		n += countBlocks(c)
	}
	for _, s := range b.Slots {
		n += countBlocks(s.Block)
	}
	for _, s := range b.Sections {
		for _, it := range s.Items {
			n += countBlocks(it)
		}
	}
	return n
}

// screenKeys is the keyboard's screen commands: what the owner does with the add-on's page and card.
func (d *fake) screenKeys(verb, rest string) {
	if d.family == "dot" {
		d.say("a dot has no screen")
		return
	}
	args := strings.Fields(rest)
	arg := func(i int, def string) string {
		if i < len(args) {
			return args[i]
		}
		return def
	}
	switch verb {
	case "tile":
		// As a device's Add-ons tab: the tap opens the page, and asks something of the add-on, so it
		// may bring its page up itself for a moment after. Opened before the add-on has set one, the
		// page is in view the moment it does, as on a device.
		d.say("a tap on the add-on's tile")
		d.srv.Asked(d.id)
		fakeScreen{d}.Open(d.id)
	case "touch":
		on := arg(1, addonapi.OnPage)
		sc, _ := d.srv.Scene(d.id, on) // the fake's finger is on the scene as it is now
		if len(args) == 0 || !d.srv.Touch(d.id, on, args[0], sc.Rev) {
			d.say("touch takes the id of a button, a chip or a pressed image slot on the %s in view: touch ID [page|card]", on)
		}
	case "change":
		// A tap on a stepper's − or + (the number it makes it), on a toggle (on or off) or on one of page
		// dots (the dot's number, from 0).
		on := arg(2, addonapi.OnPage)
		sc, _ := d.srv.Scene(d.id, on)
		var v any
		switch x := arg(1, ""); x {
		case "on", "true":
			v = true
		case "off", "false":
			v = false
		default:
			if n, err := strconv.ParseFloat(x, 64); err == nil {
				v = n
			}
		}
		if len(args) == 0 || v == nil || !d.srv.Change(d.id, on, args[0], sc.Rev, v) {
			d.say("change takes a stepper's id and a number, a toggle's and on or off, or page dots' and a dot's number, on the %s in view: change ID VALUE [page|card]", on)
		}
	case "swipe":
		if !d.srv.Swipe(d.id, arg(0, "")) {
			d.say("swipe takes left or right, on the page in view")
		}
	case "back":
		if !d.srv.Back(d.id) {
			d.say("back is for the page in view; the add-on has none up (open it with shown page on)")
		}
	case "shown":
		on, state := arg(0, ""), arg(1, "")
		if !addonapi.ValidTarget(on) || (state != "on" && state != "off") {
			d.say("shown takes page or card, and on or off")
			return
		}
		d.srv.Shown(d.id, on, state == "on")
	case "dismiss":
		d.srv.DismissCard(d.id)
	case "close":
		if d.srv.Holding() == d.id {
			d.say("the add-on holds the screen: the name bar has no way out (type unhold to end the hold)")
			return
		}
		// The name bar's way out: the page goes, and what an earlier tap allowed is used up.
		d.srv.Left(d.id)
		fakeScreen{d}.Close(d.id)
	case "unhold":
		if d.srv.ReleaseScreen(d.id) == "" {
			d.say("the add-on is not holding the screen")
			return
		}
		d.say("ended the add-on's hold on the screen, as holding both volume buttons or the setup page does")
	case "scene":
		on := arg(0, addonapi.OnPage)
		sc, ok := d.srv.Scene(d.id, on)
		if !ok {
			d.say("the add-on has no %s", on)
			return
		}
		b, _ := addonapi.Marshal(sc.Root)
		d.say("the %s (revision %d): %s", on, sc.Rev, b)
	default:
		d.say("no such screen command %q", verb)
	}
}
