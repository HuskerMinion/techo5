//go:build !dot

package display

import (
	"image"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// fakeFaceHost is the add-on host as add-on home faces read and update it.
type fakeFaceHost struct {
	mu     sync.Mutex
	addons []addonhost.FaceAddon
	loaded bool
	audio  map[string]bool
	radio  map[string]bool
	states []addonFaceFrame
}

func (h *fakeFaceHost) FaceAddons() []addonhost.FaceAddon {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.addons)
}

func (h *fakeFaceHost) FacesLoaded() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.loaded
}

func (h *fakeFaceHost) SetFaceState(chosenID string, shown bool, reason string) {
	h.mu.Lock()
	h.states = append(h.states, addonFaceFrame{chosen: chosenID, shown: shown, reason: reason})
	h.mu.Unlock()
}

func (h *fakeFaceHost) OwnsAudio(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.audio[id]
}

func (h *fakeFaceHost) HasRadioControl(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.radio[id]
}

func (h *fakeFaceHost) lastState() (addonFaceFrame, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.states) == 0 {
		return addonFaceFrame{}, false
	}
	return h.states[len(h.states)-1], true
}

func useFaceHost(t *testing.T) (*fakeFaceHost, *Display, *esphome.Select) {
	t.Helper()
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	h := &fakeFaceHost{loaded: true, audio: map[string]bool{}, radio: map[string]bool{}}
	d := &Display{poke: make(chan struct{}, 1)}
	sel := clockStyleSelect(d)
	d.clockStyleSel = sel
	oldHost, oldRe := addonFaceHost, turnReconnect
	addonFaceHost = func() faceHost { return h }
	turnReconnect = func() {}
	addonFace.mu.Lock()
	addonFace.opts, addonFace.wake = component.NewOptions(sel), d.wake
	addonFace.mu.Unlock()
	t.Cleanup(func() {
		addonFaceHost, turnReconnect = oldHost, oldRe
		addonFacesNow.Store(nil)
		addonFace.mu.Lock()
		addonFace.opts, addonFace.wake = nil, nil
		addonFace.mu.Unlock()
		_ = config.Set().Screen().ClockStyle("")
		_ = config.Set().Screen().NoStyleSwipe(false)
	})
	return h, d, sel
}

// sampleFacePage is a minimal radio-like page used across face1 tests.
func sampleFacePage() addonapi.Block {
	return addonapi.Column(
		addonapi.Title("KXYZ 101.1 FM"),
		addonapi.Text("Take It Easy · Eagles"),
		addonapi.Row(
			addonapi.Button("prev", "Prev", ""),
			addonapi.Button("play", "Play", ""),
			addonapi.Button("next", "Next", ""),
		),
	)
}

// Installed add-ons granted screen.face appear at the end of Clock style as "Name (Add-on)", keep
// the choice while installed, are never reset before add-ons finish loading from disk, and reset to
// Classic when removed or when screen.face is taken back.
func TestAddonFaceChoiceAndReset(t *testing.T) {
	fh, d, sel := useFaceHost(t)
	refreshAddonFaces()
	if !slices.Equal(clockStyleList(), clockStyles) {
		t.Fatal("with no face add-ons, Clock style does not match built-in styles")
	}

	// Saved choice survives startup before add-ons finish loading from disk.
	fh.mu.Lock()
	fh.loaded = false
	fh.mu.Unlock()
	if err := config.Set().Screen().ClockStyle("addon:radio"); err != nil {
		t.Fatal(err)
	}
	refreshAddonFaces()
	if got := config.Get().Screen.ClockStyle; got != "addon:radio" {
		t.Fatalf("saved add-on face was reset before add-ons loaded: got %q", got)
	}

	// Once loaded with radio installed, it is listed at the end as "Radio (Add-on)".
	fh.mu.Lock()
	fh.loaded = true
	fh.addons = []addonhost.FaceAddon{{ID: "radio", Name: "Radio", ShowTime: true}}
	fh.mu.Unlock()
	refreshAddonFaces()
	opts := component.OptionsOf(sel)
	if len(opts) != len(clockStyles)+1 || opts[len(opts)-1] != "Radio (Add-on)" {
		t.Fatalf("Clock style options = %q", opts)
	}
	if clockStyle() != "addon:radio" || sel.Get() != "Radio (Add-on)" {
		t.Fatalf("chosen style = %q, select = %q", clockStyle(), sel.Get())
	}
	if !addonFaceShowTime("radio") {
		t.Error("addonFaceShowTime(radio) = false, want true")
	}

	// Choosing via Home Assistant select and on-screen picker label both save "addon:radio".
	sel.OnCommand("Classic")
	if clockStyle() != styleClassic {
		t.Fatalf("after choosing Classic, style = %q", clockStyle())
	}
	if !d.setClockStyleDrawn("Radio (Add-on)") || clockStyle() != "addon:radio" {
		t.Fatalf("setClockStyleDrawn failed: style = %q", clockStyle())
	}

	// Colliding add-on names are disambiguated by id.
	fh.mu.Lock()
	fh.addons = []addonhost.FaceAddon{
		{ID: "radio-a", Name: "Radio"},
		{ID: "radio-b", Name: "Radio"},
	}
	fh.mu.Unlock()
	refreshAddonFaces()
	opts = component.OptionsOf(sel)
	n := len(opts)
	if opts[n-2] != "Radio (Add-on)" || opts[n-1] != "Radio (Add-on) [radio-b]" {
		t.Fatalf("disambiguated labels = %q, %q", opts[n-2], opts[n-1])
	}
	// Earlier "addon:radio" was removed -> reset to Classic once loaded.
	if got := config.Get().Screen.ClockStyle; got != styleClassic {
		t.Fatalf("removed add-on did not reset ClockStyle to Classic: got %q", got)
	}
	if sel.Get() != "Classic" {
		t.Fatalf("HA select after reset = %q, want Classic", sel.Get())
	}
}

// Now Playing yields to the face for audio started by the face's add-on (OwnsAudio) and via the
// radio1 hook (faceKeepsRadio), while other media and a face with no active scene still yield to
// Now Playing.
func TestAddonFaceMediaExceptionAndRadioHook(t *testing.T) {
	fh, _, _ := useFaceHost(t)
	sh := &fakeHost{tiles: []addonhost.ScreenTile{{ID: "radio", Name: "Radio"}}}
	useHost(t, sh)
	oldRadio := faceKeepsRadio
	t.Cleanup(func() { faceKeepsRadio = oldRadio })

	fh.mu.Lock()
	fh.addons = []addonhost.FaceAddon{{ID: "radio", Name: "Radio"}}
	fh.mu.Unlock()
	refreshAddonFaces()
	_ = config.Set().Screen().ClockStyle("addon:radio")

	// Other media (neither OwnsAudio nor faceKeepsRadio): Now Playing wins.
	if faceKeepsMedia("radio") || faceShowsMedia("radio") {
		t.Fatal("other media kept the face instead of letting Now Playing win")
	}

	// Own media started via media.play: keeps the face once the face has a scene, not without one.
	fh.mu.Lock()
	fh.audio["radio"] = true
	fh.mu.Unlock()
	if !faceKeepsMedia("radio") {
		t.Fatal("own media did not keep the face in faceKeepsMedia")
	}
	if faceShowsMedia("radio") {
		t.Fatal("face with no scene still suppressed Now Playing")
	}
	sh.set("radio", addonapi.OnPage, sampleFacePage(), time.Now())
	if !faceShowsMedia("radio") {
		t.Fatal("own media with active face scene did not suppress Now Playing")
	}

	// radio1 hook: when OwnsAudio is false, faceKeepsRadio keeps the face for built-in radio.
	fh.mu.Lock()
	fh.audio["radio"] = false
	fh.mu.Unlock()
	faceKeepsRadio = func(id string) bool { return id == "radio" }
	if !faceKeepsMedia("radio") || !faceShowsMedia("radio") {
		t.Fatal("faceKeepsRadio hook did not keep the face")
	}
	if faceKeepsMedia("other") {
		t.Fatal("faceKeepsRadio hook matched another add-on")
	}
}

// faceKeepsRadio returns true only when the face add-on is granted radio.control AND what plays is
// the built-in radio, keeping its face over Now Playing once it has an active scene.
func TestFaceKeepsRadio(t *testing.T) {
	fh, _, _ := useFaceHost(t)
	sh := &fakeHost{tiles: []addonhost.ScreenTile{{ID: "radio", Name: "Radio"}}}
	useHost(t, sh)

	active := false
	oldActive := builtInRadioActive
	builtInRadioActive = func() bool { return active }
	t.Cleanup(func() { builtInRadioActive = oldActive })

	// Granted radio.control, but built-in radio is not active -> false.
	fh.mu.Lock()
	fh.radio["radio"] = true
	fh.mu.Unlock()
	if faceKeepsRadio("radio") || faceKeepsMedia("radio") {
		t.Fatal("faceKeepsRadio returned true while built-in radio was inactive")
	}

	// Built-in radio active, but add-on lacks radio.control -> false.
	active = true
	fh.mu.Lock()
	fh.radio["radio"] = false
	fh.mu.Unlock()
	if faceKeepsRadio("radio") || faceKeepsMedia("radio") {
		t.Fatal("faceKeepsRadio returned true without radio.control")
	}

	// Built-in radio active and add-on has radio.control -> true for that add-on only.
	fh.mu.Lock()
	fh.radio["radio"] = true
	fh.mu.Unlock()
	if !faceKeepsRadio("radio") || !faceKeepsMedia("radio") {
		t.Fatal("faceKeepsRadio returned false with radio.control and active built-in radio")
	}
	if faceKeepsRadio("") || faceKeepsRadio("other") {
		t.Fatal("faceKeepsRadio matched empty or ungranted add-on")
	}
	// Without a scene, Now Playing still shows; with a scene, the face stays over Now Playing.
	if faceShowsMedia("radio") {
		t.Fatal("faceShowsMedia suppressed Now Playing without a face scene")
	}
	sh.set("radio", addonapi.OnPage, sampleFacePage(), time.Now())
	if !faceShowsMedia("radio") {
		t.Fatal("faceShowsMedia did not keep the face over Now Playing for built-in radio")
	}
}

// RenderAddonFace draws the add-on's page on Show 5, Show 8 and Spot with no name bar and no ×,
// and draws the small time overlay in the top-left corner on Shows and at the top of the circle on
// Spot when showTime is true.
func TestRenderAddonFaceAndTimeOverlay(t *testing.T) {
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	root := addonapi.Column(addonapi.Spacer())
	for _, screen := range []string{"show5", "show8", "spot"} {
		plain, err := RenderAddonFace(screen, "Radio", false, at, root, nil, nil)
		if err != nil {
			t.Fatalf("%s plain: %v", screen, err)
		}
		withTime, err := RenderAddonFace(screen, "Radio", true, at, root, nil, nil)
		if err != nil {
			t.Fatalf("%s with time: %v", screen, err)
		}
		// Inspect the region where drawFaceTime draws: top-left on Shows, top-center on Spot.
		var area image.Rectangle
		if screen == "spot" {
			area = image.Rect(140, 24, 340, 68)
		} else {
			area = image.Rect(0, 0, plain.Rect.Dx()/3, plain.Rect.Dy()/4)
		}
		diff := 0
		for y := area.Min.Y; y < area.Max.Y; y++ {
			for x := area.Min.X; x < area.Max.X; x++ {
				if plain.RGBAAt(x, y) != withTime.RGBAAt(x, y) {
					diff++
				}
			}
		}
		if diff == 0 {
			t.Errorf("%s: showTime=true drew no pixels in %v", screen, area)
		}
	}
}

// Switching from one face add-on to another whose scene has the same Set resets face scroll
// offsets; keeping the same face add-on across patches keeps them until its Set changes.
func TestAddonFaceScrollResetsWhenAddonChanges(t *testing.T) {
	d := &Display{poke: make(chan struct{}, 1)}
	sh := &fakeHost{tiles: []addonhost.ScreenTile{
		{ID: "face_a", Name: "Face A"},
		{ID: "face_b", Name: "Face B"},
	}}
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	sh.set("face_a", addonapi.OnPage, sampleFacePage(), at)
	sh.set("face_b", addonapi.OnPage, sampleFacePage(), at)

	vA := d.addonFaceNow(sh, "face_a", at)
	if vA == nil || vA.scrolls[0] != 0 {
		t.Fatalf("initial face_a view = %+v", vA)
	}
	d.mu.Lock()
	d.addon.faceScrolls[0] = 120
	d.mu.Unlock()

	// Same face, same Set (including after a patch): scroll offset stays.
	sh.patch("face_a", addonapi.OnPage, sampleFacePage(), at.Add(time.Second))
	if v := d.addonFaceNow(sh, "face_a", at); v == nil || v.scrolls[0] != 120 {
		t.Fatalf("face_a after patch scrolls = %+v, want 120", v)
	}

	// Different face with the same Set (both Set == 1): scroll offset resets.
	vB := d.addonFaceNow(sh, "face_b", at)
	if vB == nil || vB.scrolls[0] != 0 {
		t.Fatalf("face_b with same Set kept face_a scroll: %+v", vB)
	}

	// Scrolling face_b and then setting a new scene (Set == 2) resets again.
	d.mu.Lock()
	d.addon.faceScrolls[0] = 80
	d.mu.Unlock()
	sh.set("face_b", addonapi.OnPage, sampleFacePage(), at.Add(2*time.Second))
	if v := d.addonFaceNow(sh, "face_b", at); v == nil || v.scrolls[0] != 0 {
		t.Fatalf("face_b after new Set kept scroll: %+v", v)
	}
}

// standInTurn counts the voice turns a tap would start.
func standInTurn(t *testing.T) *int {
	t.Helper()
	was, n := tapStartsTurn, 0
	tapStartsTurn = func() { n++ }
	t.Cleanup(func() { tapStartsTurn = was })
	return &n
}
