package main

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/display"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// paperSkinPack is a readable light skin pack with a card texture, matching lightSkinPNG.
const paperSkinPack = `{
	"skin": 1,
	"id": "paper",
	"name": "Paper",
	"colors": {
		"ground": "#f6f1e3",
		"accent": "#1f4fa8",
		"text": "#1d2430",
		"dim": "#4a5260",
		"rules": "#d9d1c4"
	},
	"font": "inter",
	"card": {
		"fill": "texture",
		"texture": "grain.png",
		"radius": 12
	}
}`

// lightSkinPNG encodes a solid light paper PNG of size w by h that meets the 4.5:1 readability rule
// under dark ink.
func lightSkinPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Rect, image.NewUniform(color.RGBA{0xf0, 0xea, 0xda, 0xff}), image.Point{}, draw.Src)
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// A skin pack goes over the socket as a device takes it: a light file, a readable pack logged with
// its details, a pale pack refused for 4.5:1 contrast, and ClearSkin clearing it.
func TestTheFakeTakesASkin(t *testing.T) {
	if len(display.AddonScreens) == 0 {
		t.Skip("a Dot's build draws no screen")
	}
	c, keys, out, done := fakeWith(t, `"screen.skin"`, "show")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := c.PutSkinFile(ctx, "grain.png", lightSkinPNG(t, 32, 32)); err != nil {
		t.Fatal(err)
	}
	warnings, err := c.SetSkinPack(ctx, []byte(paperSkinPack))
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) > 0 {
		t.Errorf("unexpected warnings for known font: %v", warnings)
	}
	waitFor(t, out, `the skin is set: "Paper" (paper)`)

	// As on a device, an add-on's packs are checked at most once a second.
	pale := strings.Replace(paperSkinPack, `"text": "#1d2430"`, `"text": "#c0c0c0"`, 1)
	if _, err := c.SetSkinPack(ctx, []byte(pale)); addonapi.CodeOf(err) != addonapi.CodeRateLimited {
		t.Errorf("another pack at once: %v", err)
	}
	time.Sleep(time.Second)
	if _, err := c.SetSkinPack(ctx, []byte(pale)); addonapi.CodeOf(err) != addonapi.CodeBadRequest || !strings.Contains(err.Error(), "4.5") {
		t.Errorf("pale text on light ground: %v", err)
	}

	if err := c.ClearSkin(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, out, "the skin is gone; the screen wears no skin")

	_, _ = io.WriteString(keys, "quit\n")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// With -png, the fake draws the skin pack's four views beside the -png path at the Show 8 size.
func TestTheFakeDrawsASkin(t *testing.T) {
	if _, err := display.RenderSkinPack("show8", nil); err != nil && strings.Contains(err.Error(), "Show's build") {
		t.Skip(err.Error())
	}
	dir := t.TempDir()
	to := filepath.Join(dir, "preview.png")
	c, keys, out, done := fakeDrawing(t, `"screen.skin"`, "show", drawing{to: to})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := c.PutSkinFile(ctx, "grain.png", lightSkinPNG(t, 32, 32)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SetSkinPack(ctx, []byte(paperSkinPack)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, out, "drew the skin's views, as a show8 draws them")

	for _, view := range []string{"clock", "dashboard", "settings", "drawer"} {
		path := filepath.Join(dir, "preview-skin-"+view+".png")
		f, err := os.Open(path)
		if err != nil {
			t.Fatalf("open %s: %v", path, err)
		}
		got, err := png.Decode(f)
		f.Close()
		if err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		if got.Bounds().Dx() != 1280 || got.Bounds().Dy() != 800 {
			t.Errorf("%s: size %dx%d, want 1280x800", path, got.Bounds().Dx(), got.Bounds().Dy())
		}
	}

	_, _ = io.WriteString(keys, "quit\n")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// A Dot has no screen, so the fake refuses all skin ops as unavailable.
func TestTheFakeDotRefusesSkin(t *testing.T) {
	c, keys, _, done := fakeWith(t, `"screen.skin"`, "dot")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := c.PutSkinFile(ctx, "grain.png", lightSkinPNG(t, 16, 16)); addonapi.CodeOf(err) != addonapi.CodeUnavailable {
		t.Errorf("PutSkinFile on dot: %v", err)
	}
	if _, err := c.SetSkinPack(ctx, []byte(paperSkinPack)); addonapi.CodeOf(err) != addonapi.CodeUnavailable {
		t.Errorf("SetSkinPack on dot: %v", err)
	}
	if err := c.ClearSkin(ctx); addonapi.CodeOf(err) != addonapi.CodeUnavailable {
		t.Errorf("ClearSkin on dot: %v", err)
	}

	_, _ = io.WriteString(keys, "quit\n")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
