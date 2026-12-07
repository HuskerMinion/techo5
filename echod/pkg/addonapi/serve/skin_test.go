package serve

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// skinSink counts what the display was told, and has the fonts named in fonts.
type skinSink struct {
	mu      sync.Mutex
	changed map[string]int
	fonts   []string
}

func (k *skinSink) SkinChanged(id string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.changed == nil {
		k.changed = map[string]int{}
	}
	k.changed[id]++
}

func (k *skinSink) SkinFont(name string) bool {
	for _, f := range k.fonts {
		if f == name {
			return true
		}
	}
	return false
}

func (k *skinSink) count(id string) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.changed[id]
}

// skinClock makes skinPackEvery pass between any two packs a test gives, unless it holds the clock
// still itself (TestSkinPackOverAndOver).
func skinClock(t *testing.T) *time.Time {
	at := time.Unix(1000, 0)
	skinNow = func() time.Time { at = at.Add(time.Hour); return at }
	t.Cleanup(func() { skinNow = time.Now })
	return &at
}

// paperPack is a light pack with a card texture, readable on it (lightPNG).
const paperPack = `{"skin": 1, "id": "paper", "name": "Paper",
	"colors": {"ground": "#f6f1e3", "accent": "#1f4fa8", "text": "#1d2430", "dim": "#4a5260", "rules": "#d9d1c4"},
	"font": "%s",
	"card": {"fill": "texture", "texture": "grain.png", "radius": 12}}`

func paper(font string) []byte { return []byte(strings.Replace(paperPack, "%s", font, 1)) }

// A pack names files the add-on put; the display reads it parsed, is told when it comes and when it
// goes with the add-on's last connection, and a font the device lacks is set aside with a warning.
func TestSkinPack(t *testing.T) {
	skinClock(t)
	r := newRig(t, everything)
	k := &skinSink{fonts: []string{"inter"}}
	r.s.SetSkin(k)
	c := r.dial()

	if _, err := c.SetSkinPack(ctx(t), paper("inter")); code(err) != addonapi.CodeBadRequest || !strings.Contains(err.Error(), "grain.png") {
		t.Fatalf("a pack naming a file never put: %v", err)
	}
	if _, err := c.PutSkinFile(ctx(t), "grain.png", lightPNG(t, 64, 64)); err != nil {
		t.Fatal(err)
	}
	if k.count("meals") != 0 {
		t.Error("a file with no pack told the display")
	}
	warn, err := c.SetSkinPack(ctx(t), paper("comic"))
	if err != nil {
		t.Fatal(err)
	}
	if len(warn) != 1 || !strings.Contains(warn[0], "comic") {
		t.Errorf("a font the device lacks: warnings %q", warn)
	}
	got, ok := r.s.SkinPack("meals")
	if !ok || got.Pack.Name != "Paper" || got.Pack.Font != "" || len(got.Pack.Files["grain.png"]) == 0 {
		t.Fatalf("the pack as the display reads it: %v %+v", ok, got.Pack)
	}
	if k.count("meals") != 1 {
		t.Errorf("the display was told %d times of the pack", k.count("meals"))
	}

	c.Close()
	eventually(t, "the pack goes with the last connection", func() bool {
		_, ok := r.s.SkinPack("meals")
		return !ok && k.count("meals") == 2
	})
}

// A pack that fails the readability check is refused whole, with the colors named, and the one in
// force stays.
func TestSkinPackUnreadable(t *testing.T) {
	skinClock(t)
	r := newRig(t, everything)
	r.s.SetSkin(&skinSink{})
	c := r.dial()
	if _, err := c.PutSkinFile(ctx(t), "grain.png", lightPNG(t, 16, 16)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SetSkinPack(ctx(t), paper("")); err != nil {
		t.Fatal(err)
	}
	gray := strings.Replace(string(paper("")), `"text": "#1d2430"`, `"text": "#c0c0c0"`, 1)
	_, err := c.SetSkinPack(ctx(t), []byte(gray))
	if code(err) != addonapi.CodeBadRequest || !strings.Contains(err.Error(), "#c0c0c0") || !strings.Contains(err.Error(), "4.5") {
		t.Fatalf("pale words on paper: %v", err)
	}
	if got, ok := r.s.SkinPack("meals"); !ok || got.Pack.Colors.Text != 0x1d2430 {
		t.Error("a refused pack took the place of the one in force")
	}
}

// The same pack given again is answered as it was, not checked or drawn anew; another, too soon after
// the last, or while one is being checked, is refused for now.
func TestSkinPackOverAndOver(t *testing.T) {
	at := skinClock(t)
	skinNow = func() time.Time { return *at } // held still
	r := newRig(t, everything)
	k := &skinSink{fonts: []string{"inter"}}
	r.s.SetSkin(k)
	c := r.dial()
	if _, err := c.PutSkinFile(ctx(t), "grain.png", lightPNG(t, 16, 16)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SetSkinPack(ctx(t), paper("comic")); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		warn, err := c.SetSkinPack(ctx(t), paper("comic"))
		if err != nil || len(warn) != 1 {
			t.Fatalf("the same pack again: %q %v", warn, err)
		}
	}
	if k.count("meals") != 1 {
		t.Errorf("the same pack again told the display %d times", k.count("meals"))
	}
	if _, err := c.SetSkinPack(ctx(t), paper("inter")); code(err) != addonapi.CodeRateLimited {
		t.Fatalf("another pack at once: %v", err)
	}
	// A file put since makes the same pack a new one, held to the same wait.
	if _, err := c.PutSkinFile(ctx(t), "grain.png", lightPNG(t, 32, 32)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SetSkinPack(ctx(t), paper("comic")); code(err) != addonapi.CodeRateLimited {
		t.Fatalf("the pack again after a file was put, at once: %v", err)
	}
	*at = at.Add(skinPackEvery)
	if _, err := c.SetSkinPack(ctx(t), paper("inter")); err != nil {
		t.Fatalf("another pack after the wait: %v", err)
	}
	if k.count("meals") != 2 {
		t.Errorf("the display was told %d times, want 2", k.count("meals"))
	}
}

// skin.clear lets the pack and files go; files are held to their names, headers, count and budget.
func TestSkinClearAndLimits(t *testing.T) {
	skinClock(t)
	r := newRig(t, everything)
	k := &skinSink{}
	r.s.SetSkin(k)
	c := r.dial()
	if _, err := c.PutSkinFile(ctx(t), "grain.png", lightPNG(t, 16, 16)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SetSkinPack(ctx(t), paper("")); err != nil {
		t.Fatal(err)
	}
	if err := c.ClearSkin(ctx(t)); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.s.SkinPack("meals"); ok || k.count("meals") != 2 {
		t.Errorf("skin.clear kept the pack, or did not tell the display (%d)", k.count("meals"))
	}

	// The device checks as the client does: sent around the client's own check.
	for name, data := range map[string][]byte{
		"Grain.png": pngBytes(t, 8, 8), // capital
		"grain.gif": pngBytes(t, 8, 8), // not a kind a pack has
		"grain.jpg": pngBytes(t, 8, 8), // a PNG called a JPEG
		"big.png":   pngBytes(t, 2600, 8),
	} {
		err := c.Call(ctx(t), addonapi.OpSkinFile, addonapi.SkinFile{Name: name, Data: data}, nil)
		if code(err) != addonapi.CodeBadRequest {
			t.Errorf("%s: %v", name, err)
		}
	}
	// 1500×1000 is 6 MB counted; the third passes 16 MB.
	for _, n := range []string{"a.png", "b.png"} {
		if _, err := c.PutSkinFile(ctx(t), n, pngBytes(t, 1500, 1000)); err != nil {
			t.Fatal(n, err)
		}
	}
	if _, err := c.PutSkinFile(ctx(t), "c.png", pngBytes(t, 1500, 1000)); code(err) != addonapi.CodeTooLarge {
		t.Errorf("a file past the budget: %v", err)
	}
	if _, err := c.PutSkinFile(ctx(t), "a.png", pngBytes(t, 1500, 1000)); err != nil {
		t.Errorf("a file put again in its own place: %v", err)
	}
}

// Without the capability, or on a device with no screen, the ops are refused.
func TestSkinRefused(t *testing.T) {
	skinClock(t)
	r := newRig(t, func(dir string) Grant {
		g := everything(dir)
		g.Caps = []string{addonapi.CapCommands}
		return g
	})
	r.s.SetSkin(&skinSink{})
	c := r.dial()
	if _, err := c.PutSkinFile(ctx(t), "a.png", pngBytes(t, 10, 10)); code(err) != addonapi.CodeDenied {
		t.Errorf("a file without screen.skin: %v", err)
	}

	r2 := newRig(t, everything)
	c2 := r2.dial()
	if _, err := c2.PutSkinFile(ctx(t), "a.png", pngBytes(t, 10, 10)); code(err) != addonapi.CodeUnavailable {
		t.Errorf("a file on a device with no screen: %v", err)
	}
}

// lightPNG is a PNG of a light paper color, w by h.
func lightPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Rect, image.NewUniform(color.RGBA{0xf0, 0xea, 0xda, 0xff}), image.Point{}, draw.Src)
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
