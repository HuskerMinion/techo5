package skinpack

import (
	"fmt"
	"image"
	"math"

	"github.com/HuskerMinion/techo5/echod/internal/lib/palette"
)

// contrastGrid is the number of cells per side when checking contrast across a texture or
// background image.
const contrastGrid = 16

type namedColor struct {
	name  string
	value uint32
}

// foregrounds returns the three roles that carry readable text or indicators.
func foregrounds(c Colors) [3]namedColor {
	return [3]namedColor{
		{"text", c.Text},
		{"dim", c.Dim},
		{"accent", c.Accent},
	}
}

// checkSolidContrast verifies text, dim, and accent against ground, card, and (when card.fill is
// "gradient") the gradient's second stop, reporting every failing pair.
func checkSolidContrast(c Colors, card Card, gradientOK bool) []error {
	surfaces := []namedColor{
		{"the ground", c.Ground},
		{"the card", c.Card},
	}
	var gradErrs []error
	if card.Fill == "gradient" && gradientOK {
		// The card is drawn from its color to the second stop, a channel at a time, so every color on
		// the way is under the words somewhere: two stops either side of the words' own lightness each
		// read, while the middle of the card is the words' color itself.
		// Only the worst color on the way is reported, not each one.
		stops := make([]uint32, gradientSteps)
		for i := range stops {
			stops[i] = mixColor(c.Card, card.Gradient, float64(i+1)/gradientSteps)
		}
		gradErrs = checkCellsContrast(foregrounds(c), "the card gradient", stops)
	}

	errs := gradErrs
	fgs := foregrounds(c)
	for _, bg := range surfaces {
		for _, fg := range fgs {
			if ratio := palette.Contrast(fg.value, bg.value); ratio < MinContrast {
				errs = append(errs, contrastError(fg.name, fg.value, bg.name, bg.value, ratio))
			}
		}
	}
	return errs
}

// checkImageContrast decodes each validated texture and background image, divides it into a 16 by
// 16 grid of cells, and verifies text, dim, and accent against every cell mean.
func checkImageContrast(pack *Pack, validImages map[string][]byte) []error {
	var errs []error
	decoded := map[string]image.Image{}

	load := func(name string) (image.Image, error) {
		if img, ok := decoded[name]; ok {
			return img, nil
		}
		img, err := decodeImage(name, validImages[name])
		if err != nil {
			return nil, err
		}
		decoded[name] = img
		return img, nil
	}

	fgs := foregrounds(pack.Colors)

	if name := pack.Card.Texture; name != "" {
		if _, ok := validImages[name]; ok {
			img, err := load(name)
			if err != nil {
				errs = append(errs, err)
			} else {
				means := cellMeans(img, pack.Colors.Card)
				surface := fmt.Sprintf("the texture %q", name)
				errs = append(errs, checkCellsContrast(fgs, surface, means)...)
			}
		}
	}

	if name := pack.Background.Image; name != "" {
		if _, ok := validImages[name]; ok {
			img, err := load(name)
			if err != nil {
				errs = append(errs, err)
			} else {
				means := cellMeans(img, pack.Colors.Ground)
				surface := fmt.Sprintf("the background image %q", name)
				errs = append(errs, checkCellsContrast(fgs, surface, means)...)
			}
		}
	}

	return errs
}

// checkCellsContrast verifies each foreground color against all cell means, reporting the worst
// failing cell for each failing foreground color.
func checkCellsContrast(fgs [3]namedColor, surface string, means []uint32) []error {
	var errs []error
	for _, fg := range fgs {
		worstRatio := -1.0
		var worstBg uint32
		for _, bg := range means {
			ratio := palette.Contrast(fg.value, bg)
			if ratio < MinContrast && (worstRatio < 0 || ratio < worstRatio) {
				worstRatio = ratio
				worstBg = bg
			}
		}
		if worstRatio >= 0 {
			errs = append(errs, contrastError(fg.name, fg.value, surface, worstBg, worstRatio))
		}
	}
	return errs
}

// cellMeans divides img into a contrastGrid by contrastGrid grid (or fewer cells along any axis
// shorter than contrastGrid) and returns the mean 0xRRGGBB color of each cell. Semi-transparent
// pixels are composited over backdrop so translucent textures reflect what sits behind them.
func cellMeans(img image.Image, backdrop uint32) []uint32 {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	cols := min(w, contrastGrid)
	rows := min(h, contrastGrid)

	bgR := uint64(backdrop>>16&0xff) * 0x101
	bgG := uint64(backdrop>>8&0xff) * 0x101
	bgB := uint64(backdrop&0xff) * 0x101

	means := make([]uint32, 0, rows*cols)
	for gy := 0; gy < rows; gy++ {
		y0 := b.Min.Y + gy*h/rows
		y1 := b.Min.Y + (gy+1)*h/rows
		for gx := 0; gx < cols; gx++ {
			x0 := b.Min.X + gx*w/cols
			x1 := b.Min.X + (gx+1)*w/cols
			var sumR, sumG, sumB, count uint64
			for y := y0; y < y1; y++ {
				for x := x0; x < x1; x++ {
					r, g, bl, a := img.At(x, y).RGBA()
					r64, g64, b64 := uint64(r), uint64(g), uint64(bl)
					if a < 0xffff {
						inv := uint64(0xffff - a)
						r64 = min(r64+(bgR*inv+0x7fff)/0xffff, 0xffff)
						g64 = min(g64+(bgG*inv+0x7fff)/0xffff, 0xffff)
						b64 = min(b64+(bgB*inv+0x7fff)/0xffff, 0xffff)
					}
					sumR += r64 >> 8
					sumG += g64 >> 8
					sumB += b64 >> 8
					count++
				}
			}
			mr := uint32((sumR + count/2) / count)
			mg := uint32((sumG + count/2) / count)
			mb := uint32((sumB + count/2) / count)
			means = append(means, mr<<16|mg<<8|mb)
		}
	}
	return means
}

// contrastError formats a readability failure naming both colors, the measured ratio, and the
// required minimum.
func contrastError(fgName string, fg uint32, bgName string, bg uint32, ratio float64) error {
	return fmt.Errorf("%s #%06x on %s #%06x reads at %.2f:1; %.1f is needed",
		fgName, fg&0xffffff, bgName, bg&0xffffff, ratio, MinContrast)
}

// gradientSteps is how many colors along a card's gradient are checked, its second stop the last.
const gradientSteps = 16

// mixColor is a moved t of the way to b, a channel at a time, as the screen draws a gradient.
func mixColor(a, b uint32, t float64) uint32 {
	ch := func(x, y uint32) uint32 {
		return uint32(math.Round(float64(x&0xff) + (float64(y&0xff)-float64(x&0xff))*t))
	}
	return ch(a>>16, b>>16)<<16 | ch(a>>8, b>>8)<<8 | ch(a, b)
}
