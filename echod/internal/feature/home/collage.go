package home

import (
	"errors"
	"image"
	"image/draw"
	"strconv"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
	"github.com/HuskerMinion/techo5/echod/internal/lib/picscale"
)

// CollageTitle formats the title strip for a memories collage in lang: "On this day · 2018 · 2015",
// with years newest first.
func CollageTitle(lang string, years []int) string {
	head := locale.OnThisDay(lang)
	if len(years) == 0 {
		return head
	}
	parts := make([]string, 0, len(years)+1)
	parts = append(parts, head)
	for _, y := range years {
		if y > 0 {
			parts = append(parts, strconv.Itoa(y))
		}
	}
	return strings.Join(parts, " · ")
}

// collageStripHeight is the top band reserved for the collage title strip so it never covers faces
// at the top of tiles.
func collageStripHeight(h int, round bool) int {
	if round {
		return max(h*18/100, 82)
	}
	return max(h*9/100, 40)
}

// collageGapSize is the thin dark gap between collage tiles, scaled gently with panel width.
func collageGapSize(w int) int {
	return max(w/200, 4)
}

// collageLayout returns tile rectangles for a collage of len(aspects) photos on a w×h panel.
// On rectangular screens (Show), count and photo orientations pick the arrangement:
// 2: side by side; 3: one large + two stacked; 4: 2×2; 5–6: mosaic.
// On round screens (Spot), two photos sit side by side under the title, so the circle cuts them
// into a left and a right half; photos past the second are not used.
func collageLayout(w, h int, round bool, aspects []float64) []image.Rectangle {
	n := len(aspects)
	if n < 2 || w <= 0 || h <= 0 {
		return nil
	}
	gap := collageGapSize(w)
	top := collageStripHeight(h, round)
	if round {
		return splitHorizontal(image.Rect(0, top, w, h), 2, gap)
	}
	if n > 6 {
		n = 6
	}
	area := image.Rect(0, top, w, h)
	switch n {
	case 2:
		return splitHorizontal(area, 2, gap)
	case 3:
		// One large tile on the left and two stacked on the right. A portrait lead photo gets a
		// narrower left column so less of it is cropped; a landscape lead gets a wider left column.
		leftW := (area.Dx() - gap) * 58 / 100
		if aspects[0] > 0 && aspects[0] < 0.95 {
			leftW = (area.Dx() - gap) * 42 / 100
		}
		left := image.Rect(area.Min.X, area.Min.Y, area.Min.X+leftW, area.Max.Y)
		rightArea := image.Rect(left.Max.X+gap, area.Min.Y, area.Max.X, area.Max.Y)
		right := splitVertical(rightArea, 2, gap)
		return []image.Rectangle{left, right[0], right[1]}
	case 4:
		rows := splitVertical(area, 2, gap)
		topRow := splitHorizontal(rows[0], 2, gap)
		botRow := splitHorizontal(rows[1], 2, gap)
		return []image.Rectangle{topRow[0], topRow[1], botRow[0], botRow[1]}
	case 5:
		// Mostly portrait photos (or a portrait lead with tall companions) use a tall left column
		// plus a 2×2 grid on the right; otherwise a 2-over-3 mosaic fills the wide screen evenly.
		portraits := 0
		for _, a := range aspects[:5] {
			if a > 0 && a < 0.95 {
				portraits++
			}
		}
		if portraits >= 3 || (aspects[0] > 0 && aspects[0] < 0.95 && (portraits >= 2 || aspects[1] == 0)) {
			leftW := (area.Dx() - gap) * 38 / 100
			left := image.Rect(area.Min.X, area.Min.Y, area.Min.X+leftW, area.Max.Y)
			rightArea := image.Rect(left.Max.X+gap, area.Min.Y, area.Max.X, area.Max.Y)
			rows := splitVertical(rightArea, 2, gap)
			r0 := splitHorizontal(rows[0], 2, gap)
			r1 := splitHorizontal(rows[1], 2, gap)
			return []image.Rectangle{left, r0[0], r0[1], r1[0], r1[1]}
		}
		rows := splitVertical(area, 2, gap)
		r0 := splitHorizontal(rows[0], 2, gap)
		r1 := splitHorizontal(rows[1], 3, gap)
		return []image.Rectangle{r0[0], r0[1], r1[0], r1[1], r1[2]}
	default: // 6
		rows := splitVertical(area, 2, gap)
		r0 := splitHorizontal(rows[0], 3, gap)
		r1 := splitHorizontal(rows[1], 3, gap)
		return []image.Rectangle{r0[0], r0[1], r0[2], r1[0], r1[1], r1[2]}
	}
}

func splitHorizontal(area image.Rectangle, n, gap int) []image.Rectangle {
	out := make([]image.Rectangle, n)
	avail := area.Dx() - gap*(n-1)
	x := area.Min.X
	for i := range n {
		w := avail / (n - i)
		avail -= w
		x2 := x + w
		if i == n-1 {
			x2 = area.Max.X
		}
		out[i] = image.Rect(x, area.Min.Y, x2, area.Max.Y)
		x = x2 + gap
	}
	return out
}

func splitVertical(area image.Rectangle, n, gap int) []image.Rectangle {
	out := make([]image.Rectangle, n)
	avail := area.Dy() - gap*(n-1)
	y := area.Min.Y
	for i := range n {
		h := avail / (n - i)
		avail -= h
		y2 := y + h
		if i == n-1 {
			y2 = area.Max.Y
		}
		out[i] = image.Rect(area.Min.X, y, area.Max.X, y2)
		y = y2 + gap
	}
	return out
}

// drawCropToFill scales src to fill tile with center cropping, drawing directly into dst without
// allocating an intermediate tile buffer.
func drawCropToFill(dst *image.RGBA, tile image.Rectangle, src image.Image) {
	tile = tile.Intersect(dst.Rect)
	if tile.Empty() {
		return
	}
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw <= 0 || sh <= 0 {
		return
	}
	w, h := tile.Dx(), tile.Dy()
	tw, th := w, sh*w/sw
	if th < h {
		tw, th = sw*h/sh, h
	}
	target := image.Rect(tile.Min.X+(w-tw)/2, tile.Min.Y+(h-th)/2, tile.Min.X+(w-tw)/2+tw, tile.Min.Y+(h-th)/2+th)
	sub := dst.SubImage(tile).(*image.RGBA)
	picscale.CatmullRom.Scale(sub, target, src, sb, draw.Over)
}

// clipCircle clears pixels outside the inscribed circle of img so a round-screen collage stays
// clipped cleanly inside the circular panel.
func clipCircle(img *image.RGBA) {
	b := img.Bounds()
	cx, cy := float64(b.Min.X+b.Max.X)/2, float64(b.Min.Y+b.Max.Y)/2
	r := float64(min(b.Dx(), b.Dy()))/2 - 1
	r2 := r * r
	for y := b.Min.Y; y < b.Max.Y; y++ {
		dy := float64(y) + 0.5 - cy
		dy2 := dy * dy
		rowOff := img.PixOffset(b.Min.X, y)
		for x := b.Min.X; x < b.Max.X; x++ {
			dx := float64(x) + 0.5 - cx
			if dx*dx+dy2 > r2 {
				o := rowOff + (x-b.Min.X)*4
				img.Pix[o] = 0
				img.Pix[o+1] = 0
				img.Pix[o+2] = 0
				img.Pix[o+3] = 255
			}
		}
	}
}

// composeCollage builds a collage for ids by decoding one photo at a time and scaling each photo
// directly into its tile before moving on, keeping peak memory near one full photo. If a photo
// cannot be fetched or decoded it is dropped and the remaining photos are laid out cleanly. When
// the layout has fewer tiles than ids (Spot), the extra ids stand in for photos that fail.
func composeCollage(ids []string, w, h int, round bool, fetch func(string) (image.Image, error)) (*image.RGBA, []string, []image.Rectangle, error) {
	if len(ids) < 2 {
		return nil, nil, nil, errors.New("collage needs at least two photos")
	}
	// Work on a copy so a failed photo can be dropped without mutating the caller's slice.
	pending := append([]string(nil), ids...)
	for len(pending) >= 2 {
		out := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.Draw(out, out.Rect, image.Black, image.Point{}, draw.Src)
		aspects := make([]float64, len(pending))
		var tiles []image.Rectangle
		failed := -1
		for i, id := range pending {
			if tiles != nil && i >= len(tiles) {
				break
			}
			src, err := fetch(id)
			if err != nil {
				failed = i
				break
			}
			sb := src.Bounds()
			if sb.Dx() > 0 && sb.Dy() > 0 {
				aspects[i] = float64(sb.Dx()) / float64(sb.Dy())
			}
			if i == 0 {
				// Pick the layout once photo 0's orientation is known so photo 0 is scaled and
				// released immediately without holding multiple decoded images in memory.
				tiles = collageLayout(w, h, round, aspects)
				if len(tiles) < 2 || len(tiles) > len(pending) {
					return nil, nil, nil, errors.New("collage layout mismatch")
				}
			}
			drawCropToFill(out, tiles[i], src)
			// src is no longer referenced after this iteration, keeping peak memory near one photo.
		}
		if failed >= 0 {
			pending = append(pending[:failed], pending[failed+1:]...)
			continue
		}
		if round {
			clipCircle(out)
		}
		return out, pending[:len(tiles)], tiles, nil
	}
	return nil, nil, nil, errors.New("not enough readable photos for collage")
}
