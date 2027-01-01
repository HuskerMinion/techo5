//go:build !dot && !panel

package video

import "image"

// PaintNV12 draws a hardware decoder's frame (fr.NV12 set) onto img, a canvas, as the GPU puts it on the
// panel: its crop scaled (nearest) to its place, converted with the frame's matrix and range. It is for
// screenshots; the panel never goes through here.
func PaintNV12(img *image.RGBA, fr *Frame) {
	m := fr.NV12
	if m == nil || m.Dst.Dx() <= 0 || m.Dst.Dy() <= 0 || len(fr.Pix) < m.BufW*m.BufH*3/2 {
		return
	}
	kr, kgb, kgr, kb := 1.402, 0.344136, 0.714136, 1.772
	if m.BT709 {
		kr, kgb, kgr, kb = 1.5748, 0.1873, 0.4681, 1.8556
	}
	area := m.Dst.Intersect(img.Rect)
	cw, ch := m.Crop.Dx(), m.Crop.Dy()
	uv := m.BufW * m.BufH
	for y := area.Min.Y; y < area.Max.Y; y++ {
		sy := min(m.Crop.Min.Y+(y-m.Dst.Min.Y)*ch/m.Dst.Dy(), m.BufH-1)
		for x := area.Min.X; x < area.Max.X; x++ {
			sx := min(m.Crop.Min.X+(x-m.Dst.Min.X)*cw/m.Dst.Dx(), m.BufW-1)
			yy := float64(fr.Pix[sy*m.BufW+sx])
			o := uv + sy/2*m.BufW + sx/2*2
			cb, cr := float64(fr.Pix[o])-128, float64(fr.Pix[o+1])-128
			if m.FullRange {
				// as it is
			} else {
				yy = (yy - 16) * 255 / 219
				cb, cr = cb*255/224, cr*255/224
			}
			i := img.PixOffset(x, y)
			img.Pix[i] = clamp8(yy + kr*cr)
			img.Pix[i+1] = clamp8(yy - kgb*cb - kgr*cr)
			img.Pix[i+2] = clamp8(yy + kb*cb)
			img.Pix[i+3] = 255
		}
	}
}

func clamp8(v float64) uint8 {
	switch {
	case v <= 0:
		return 0
	case v >= 255:
		return 255
	}
	return uint8(v + 0.5)
}
