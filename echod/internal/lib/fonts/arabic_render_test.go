package fonts

import (
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"testing"

	"golang.org/x/image/math/fixed"
)

func TestArabicRendering(t *testing.T) {
	face := arabicFace(t, 42)
	img := image.NewRGBA(image.Rect(0, 0, 1200, 540))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	ink := image.NewUniform(color.Black)
	lines := []string{"\u0645\u0631\u062d\u0628\u0627 \u0628\u0643\u0645", "\u0627\u0644\u0633\u064e\u0651\u0644\u064e\u0627\u0645\u064f \u0639\u064e\u0644\u064e\u064a\u0652\u0643\u064f\u0645\u0652", "\u062f\u0631\u062c\u0629 \u0627\u0644\u062d\u0631\u0627\u0631\u0629 31", "\u062f\u0631\u062c\u0629 \u0627\u0644\u062d\u0631\u0627\u0631\u0629 \u0663\u0661", "\u062d\u0627\u0644\u0629 Home Assistant \u0645\u0645\u062a\u0627\u0632\u0629", "\u0647\u0644 \u062f\u0631\u062c\u0629 \u0627\u0644\u062d\u0631\u0627\u0631\u0629 \u0662\u0663\u066b\u0665\u061f", "\u0645\u0631\u062d\u0628\u0627 (\u0628\u0643\u0645)", "123 \u0645\u0631\u062d\u0628\u0627"}
	for i, line := range lines {
		start := fixed.P(30, 55+i*65)
		end := DrawString(img, ink, face, start, line)
		bounds, advance := BoundString(face, line)
		if bounds.Empty() || advance <= 0 || advance != MeasureString(face, line) || end.X-start.X != advance {
			t.Errorf("inconsistent rendering for %q", line)
		}
	}
	if path := os.Getenv("TECHO5_ARABIC_PNG"); path != "" {
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}
}
