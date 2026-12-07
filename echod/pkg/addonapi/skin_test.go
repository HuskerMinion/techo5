package addonapi

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"testing"
)

// An add-on's tests hold its pack to ValidSkinPack, which checks it as the device does.
func TestValidSkinPack(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	draw.Draw(img, img.Rect, image.NewUniform(color.RGBA{0x14, 0x24, 0x33, 0xff}), image.Point{}, draw.Src)
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	pack := `{"skin": 1, "id": "harbor", "name": "Harbor",
		"colors": {"ground": "#0f1c26", "accent": "#e0b45c", "text": "#eef3f6", "dim": "#a9b8c4", "rules": "#2c4152"},
		"background": {"kind": "image", "image": "water.png"}}`
	files := map[string][]byte{"water.png": b.Bytes()}
	if _, err := ValidSkinPack([]byte(pack), files); err != nil {
		t.Fatal(err)
	}
	pale := strings.Replace(pack, `"dim": "#a9b8c4"`, `"dim": "#3a4a58"`, 1)
	if _, err := ValidSkinPack([]byte(pale), files); err == nil || !strings.Contains(err.Error(), "#3a4a58") {
		t.Errorf("dim words too dark on the water: %v", err)
	}
	if _, err := ValidSkinPack([]byte(pack), map[string][]byte{"Water.png": b.Bytes()}); err == nil {
		t.Error("a file named with a capital was taken")
	}
}
