//go:build !dot

package display

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/lib/fonts"
)

// Choosing a font saves it, tells Home Assistant, and is what the setting row and the picker show; an
// index past the list changes nothing, and a font this build does not have reads as Go.
func TestChoosingTheFont(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	d := &Display{}
	d.fontSel, d.fontOpts = fontSelect(d)
	if screenFont() != fonts.Go || fontRow().value != "Go" {
		t.Fatalf("a new device draws in %q (%q)", screenFont(), fontRow().value)
	}
	i := fonts.Index("comicneue")
	d.setFont(i)
	if got := config.Get().Screen.Font; got != "comicneue" {
		t.Errorf("saved %q", got)
	}
	if fontRow().value != "Comic Neue" {
		t.Errorf("the row says %q", fontRow().value)
	}
	if p, ok := fontPicker(); !ok || p.cur != i || len(p.opts) != len(fonts.Families()) {
		t.Errorf("the picker is %+v", p)
	}
	d.setFont(len(fonts.Families()))
	if screenFont() != "comicneue" {
		t.Error("an index past the list changed the font")
	}
	// From Home Assistant, by the option's name.
	d.fontSel.OnCommand("Open Sans")
	if screenFont() != "opensans" {
		t.Errorf("Home Assistant's choice left %q", screenFont())
	}
	if err := config.Set().Screen().Font("from-a-newer-build"); err != nil {
		t.Fatal(err)
	}
	if screenFont() != fonts.Go || fontIndex() != 0 {
		t.Error("an unknown font is not Go")
	}
}

// The settings screen's faces are kept per font and per generation of one's own fonts: a change of
// either is a new set, and asking again is the same set.
func TestSheetFacesPerFont(t *testing.T) {
	a := facesFor(fontKey{fonts.Go, 0, 100})
	b := facesFor(fontKey{"inter", 0, 100})
	if a.label == b.label {
		t.Error("Inter's settings faces are Go's")
	}
	if facesFor(fontKey{"inter", 0, 100}).label != b.label {
		t.Error("asking again made the faces again")
	}
	if facesFor(fontKey{"inter", 1, 100}).label == b.label {
		t.Error("a new generation kept the old faces")
	}
}

// ownFontDir points the fonts folder at a fresh one holding Comic Neue's regular cut, for a test.
func ownFontDir(t *testing.T) {
	t.Helper()
	old := fonts.Dir
	fonts.Dir = filepath.Join(t.TempDir(), "fonts")
	t.Cleanup(func() { fonts.Dir = old; fonts.Rescan() })
	if err := os.MkdirAll(fonts.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(filepath.Join("..", "..", "lib", "fonts", "files", "comicneue", "Regular.ttf"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := fonts.AddOwn("extra.ttf", f); err != nil {
		t.Fatal(err)
	}
}

// previewFont draws a preview test's pages in the font PREVIEW_FONT names (lib/fonts' value, such as
// "inter"), with the fonts of one's own in the folder PREVIEW_FONTS_DIR names, when they are set, so
// each font's pages can be looked at as SHOW_PREVIEW and SPOT_PREVIEW write them.
func previewFont(t *testing.T) {
	t.Helper()
	v, dir := os.Getenv("PREVIEW_FONT"), os.Getenv("PREVIEW_FONTS_DIR")
	if v == "" && dir == "" {
		return
	}
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Screen().Font(v); err != nil {
		t.Fatal(err)
	}
	if dir != "" {
		old := fonts.Dir
		fonts.Dir = dir
		t.Cleanup(func() { fonts.Dir = old; fonts.Rescan() })
	}
	fonts.Rescan()
}

// The big dashboard tiles' faces of a font no longer in use are let go when the new font's are made,
// so a font file of one's own removed or replaced is not kept open by them.
func TestTileFacesOfAnOldFontGo(t *testing.T) {
	p := &paint{sNum: 1, sDen: 1}
	p.font, p.fontGen = "inter", 7
	if p.textFace(false, 40) == nil || p.textFace(true, 50) == nil {
		t.Fatal("no face")
	}
	p.fontGen = 8
	p.textFace(false, 40)
	textFaces.Range(func(k, _ any) bool {
		if k.(textKey).font != (fontKey{"inter", 8, 0}) {
			t.Errorf("a face of %+v is still kept", k)
		}
		return true
	})
}

// Uploaded fonts of the owner's own appear in Screen font across the screen, setup page and Home
// Assistant, persist across restarts, relist when added or removed, and fall back to Go if deleted (#839).
func TestOwnFontOfferedRestoredAndRemoved(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	oldDir := fonts.Dir
	fonts.Dir = filepath.Join(t.TempDir(), "fonts")
	t.Cleanup(func() { fonts.Dir = oldDir; fonts.Rescan() })
	if err := os.MkdirAll(fonts.Dir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Simulate an already-uploaded font on /data/fonts and saved in state.json before reboot/Restore.
	raw, err := os.ReadFile(filepath.Join("..", "..", "lib", "fonts", "files", "comicneue", "Regular.ttf"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fonts.Dir, "custom.ttf"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fonts.Dir, "zz-noto-emoji.ttf"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	wantVal := fonts.OwnValue("custom.ttf")
	if err := config.Set().Screen().Font(wantVal); err != nil {
		t.Fatal(err)
	}

	addonRefreshesAwaited(t)
	var relists int
	t.Cleanup(component.Relist.Listen(func(struct{}) { relists++ }))

	d := &Display{}
	d.fontSel, d.fontOpts = fontSelect(d)
	d.restoreFonts()

	if got := screenFont(); got != wantVal {
		t.Fatalf("after restore, screenFont() = %q, want %q", got, wantVal)
	}
	if relists != 0 {
		t.Fatalf("restore triggered %d relists, want 0", relists)
	}
	for _, fam := range fonts.Families() {
		if fam.Value == fonts.OwnValue("zz-noto-emoji.ttf") {
			t.Fatal("auto-fetched helper font was offered in Screen font")
		}
	}

	// Uploading another font after startup updates options and triggers Relist.
	openRaw, err := os.Open(filepath.Join("..", "..", "lib", "fonts", "files", "opensans", "Regular.ttf"))
	if err != nil {
		t.Fatal(err)
	}
	defer openRaw.Close()
	if err := d.addOwnFont("second.ttf", openRaw); err != nil {
		t.Fatal(err)
	}
	if relists == 0 {
		t.Fatal("adding a custom font after startup did not trigger component.Relist")
	}
	secondName := fonts.Names()[fonts.Index(fonts.OwnValue("second.ttf"))]
	d.fontSel.OnCommand(secondName)
	if got := screenFont(); got != fonts.OwnValue("second.ttf") {
		t.Fatalf("selecting uploaded font from HA left %q", got)
	}
	if f := fontFace(screenFont(), true, 28); f == nil {
		t.Fatal("bold face for single-cut uploaded font returned nil")
	}

	// Removing the active custom font resets Screen.Font cleanly to Go.
	relists = 0
	if err := d.removeOwnFont("second.ttf"); err != nil {
		t.Fatal(err)
	}
	if got := config.Get().Screen.Font; got != fonts.Go {
		t.Fatalf("removing active custom font left Screen.Font = %q, want Go", got)
	}
	if screenFont() != fonts.Go || fontRow().value != "Go" {
		t.Fatalf("after removing active custom font: screenFont=%q row=%q", screenFont(), fontRow().value)
	}
	if relists == 0 {
		t.Fatal("removing a custom font did not trigger component.Relist")
	}
}

// addonRefreshesAwaited keeps a relist this test asks for from reaching past it. Once the shared
// Display is built (by any test before this one), each relist has the add-on hosts tell it the add-ons
// may have changed, and it rebuilds its Clock style, Screen skin and Weather page choices on goroutines
// of their own, which read the hosts' test hooks a later test changes. Here the hooks have no host, so
// those goroutines end at once, and the test waits for every one before it ends.
func addonRefreshesAwaited(t *testing.T) {
	t.Helper()
	var called atomic.Int64
	face, skin, standin := addonFaceHost, addonSkinHost, addonStandInHost
	addonFaceHost = func() faceHost { called.Add(1); return nil }
	addonSkinHost = func() skinHost { called.Add(1); return nil }
	addonStandInHost = func() standinHost { called.Add(1); return nil }
	var told atomic.Int64
	count := func(struct{}) { told.Add(1) }
	stop := []func(){addonhost.FacesChanged.Listen(count), addonhost.SkinsChanged.Listen(count),
		addonhost.StandInsChanged.Listen(count)}
	t.Cleanup(func() {
		for _, f := range stop {
			f()
		}
		// Each of the three listens only on the shared Display, and only where add-ons run.
		want := int64(0)
		if shared != nil && addons.Here {
			want = told.Load()
		}
		for end := time.Now().Add(10 * time.Second); called.Load() < want && time.Now().Before(end); {
			time.Sleep(time.Millisecond)
		}
		if got := called.Load(); got < want {
			t.Errorf("%d of the %d add-on refreshes a relist started had not run after 10 s", want-got, want)
		}
		addonFaceHost, addonSkinHost, addonStandInHost = face, skin, standin
	})
}
