//go:build spot

package display

import (
	"bytes"
	_ "embed"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"log/slog"
)

// The picture the Spot's bootloader shows (techo5-spot, logo/spot-boot-480.png).
//
//go:embed assets/spot-boot-480.png
var bootStillPNG []byte

// BootStill draws the bootloader's picture on dst: what the screen shows from early in a start until the
// daemon's clock takes over (`techo5 tools boot-splash`, boot.sh).
func BootStill(dst *image.RGBA) {
	draw.Draw(dst, dst.Rect, image.NewUniform(color.Black), image.Point{}, draw.Src)
	src, err := png.Decode(bytes.NewReader(bootStillPNG))
	if err != nil {
		slog.Error("decoding the boot picture failed", "err", err)
		return
	}
	at := dst.Rect.Min.Add(dst.Rect.Size().Sub(src.Bounds().Size()).Div(2))
	draw.Draw(dst, src.Bounds().Sub(src.Bounds().Min).Add(at), src, src.Bounds().Min, draw.Src)
}
