//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"math"

	"github.com/HuskerMinion/techo5/echod/internal/lib/rainbow"
)

// Rainbow and face, and Rainbow and anime face: Rainbow as it is (render_rainbow.go), the glow round
// the edge and the words on the card, and over the card, in the room between it and the top of the
// screen, the Face style's face (turn_face.go) or the anime face (turn_face_anime.go), wide-eyed as
// the device listens, squinting as it thinks, its mouth moving with the answer and smiling after.
// Rainbow and big face moves the card to the left and draws a larger, livelier face at the right
// (turn_face_big.go). Each comes and goes with Rainbow's light, so it is never on the screen
// without it, and is drawn after it, over a page Rainbow keeps from one frame to the next: nothing of
// it is kept with the page.
//
// The page under it can be anything, a photo or a dashboard as bright as paper, so the face sits in a
// soft shade of its own, darkest behind the face and gone well before the room's edge, and keeps its
// glowing strokes on it.

// How far the face reaches above and below the middle of its band, in shares of the band's side: the
// thinking dots' glow at the top (turn_face.go), the open mouth's glow at the foot.
const (
	rainbowFaceUp   = 0.64
	rainbowFaceDown = 0.44
)

// bigShade is how dark the shade behind the big face is at its middle, with the light on: deeper than
// the small faces', as the big one sits over more of the page.
const bigShade = 0.92

// rainbowFaceShade is how dark the shade behind the face is at its middle, 0 to 1, with the light on.
const rainbowFaceShade = 0.5

// rainbowFace draws the face over Rainbow's turn, if it is chosen and Rainbow's light is on; card is
// where Rainbow drew its card this frame, which the shade leaves as it is.
func (r *renderer) rainbowFace(s scene, card image.Rectangle) {
	if !rainbowFaceOn() {
		return
	}
	alpha := r.rainbow.Light()
	if alpha < 0.01 {
		return
	}
	// The turn's own phase; once it is over, as the light goes out, the face smiles.
	phase := s.cue
	if !cueLit(phase) {
		phase = "lingering"
	}
	if rainbowBigOn() {
		// The big face at the right of the screen, the card aside at the left (rainbowBegin): in a
		// square band as large as the room beside the card, in the middle of it, the face reaching a
		// little under 0.4 of the band from its middle even as it starts and hops.
		room := rainbow.RoomBeside(r.w, r.h)
		if room.Empty() {
			return
		}
		side := min(room.Dx(), room.Dy())
		cx, cy := (room.Min.X+room.Max.X)/2, (room.Min.Y+room.Max.Y)/2
		band := image.Rect(cx-side/2, cy-side/2, cx+side/2, cy+side/2)
		// The shade reaches further left, so the clock under it ends before the face's left eye does.
		shade := band.Inset(-side / 5)
		shade.Min.X -= side / 4
		faceShade(r.dst, shade, alpha*bigShade, 0.5, card)
		drawBigFace(r.dst, band, eqFor(phase, false, s.now), s.now, bigMood(s.reply, s.failed), alpha)
		return
	}
	room := rainbow.RoomAbove(r.w, r.h)
	if room.Empty() {
		return
	}
	// The face is drawn in a square band (drawFace), and reaches past it: the thinking dots and their
	// glow rise to rainbowFaceUp of its side above its middle, the mouth's glow to rainbowFaceDown below.
	// The band is as large as keeps all of that in the room.
	anime := rainbowAnimeOn()
	up, down := rainbowFaceUp, rainbowFaceDown
	if anime {
		up, down = animeUp, animeDown
	}
	u := float64(room.Dy()) / (up + down)
	cx, cy := float64(room.Min.X+room.Max.X)/2, float64(room.Min.Y)+up*u
	band := image.Rect(int(cx-u/2), int(cy-u/2), int(cx+u/2), int(cy+u/2))
	// The shade fills the room's height, a little wider than tall, round the face's middle.
	h := float64(room.Dy())
	faceShade(r.dst, image.Rect(int(cx-0.68*h), room.Min.Y, int(cx+0.68*h), room.Max.Y), alpha*rainbowFaceShade, 0, card)
	if anime {
		drawAnimeFace(r.dst, band, eqFor(phase, false, s.now), s.now, alpha)
		return
	}
	drawFaceFaded(r.dst, band, eqFor(phase, false, s.now), s.now, color.RGBA{0, 0, 0, 255}, alpha)
}

// faceShade darkens a soft oval patch filling patch, darkest (by most, 0 to 1) in the middle, fading
// to nothing at its edge; as dark as the middle out to flat (0 to 1, of the square of the way out).
// Worked out a row at a time from where the oval begins and ends on it, so only its pixels are
// touched. The pixels in except (the card) are left as they are, the shade fading out softly toward it.
func faceShade(dst *image.RGBA, patch image.Rectangle, most, flat float64, except image.Rectangle) {
	if most <= 0 {
		return
	}
	// How much of each pixel is kept, of 256, by how far in it is (the square of it, in 256 steps).
	var keep [257]uint32
	for i := range keep {
		f := clamp01((1 - float64(i)/256) / (1 - flat))
		keep[i] = uint32(256 * (1 - most*f*f*(3-2*f))) // eased, so the patch has no edge to see
	}
	// The shade fades out over feather pixels toward the card, eased.
	feather := max(1, dst.Rect.Dx()/48)
	soft := make([]uint32, feather+1)
	for i := range soft {
		soft[i] = uint32(256 * smooth01(float64(i)/float64(feather)))
	}
	cx, cy := float64(patch.Min.X+patch.Max.X)/2, float64(patch.Min.Y+patch.Max.Y)/2
	rx, ry := float64(patch.Dx())/2, float64(patch.Dy())/2
	area := patch.Intersect(dst.Rect)
	for y := area.Min.Y; y < area.Max.Y; y++ {
		dy := (float64(y) + 0.5 - cy) / ry
		if dy*dy >= 1 {
			continue
		}
		half := rx * math.Sqrt(1-dy*dy)
		x0, x1 := max(area.Min.X, int(cx-half)), min(area.Max.X, int(cx+half)+1)
		// How far the row is above or below the card, for the shade to fade out softly as it nears it.
		ey := max(except.Min.Y-y, y-except.Max.Y+1, 0)
		row := dst.Pix[y*dst.Stride:]
		for x := x0; x < x1; x++ {
			dx := (float64(x) + 0.5 - cx) / rx
			d := dx*dx + dy*dy // 0 in the middle, 1 at the edge
			if d >= 1 {
				continue
			}
			kp := keep[int(d*256)]
			if !except.Empty() {
				if ex := max(except.Min.X-x, x-except.Max.X+1, 0); ex < feather && ey < feather {
					// Near the card or on it: kept more, all of it on the card, so its words stay as
					// bright as Rainbow draws them and the shade has no edge round it.
					n := min(feather, int(math.Sqrt(float64(ex*ex+ey*ey))))
					kp = 256 - (256-kp)*soft[n]>>8
				}
			}
			p := row[x*4 : x*4+3 : x*4+3]
			p[0] = uint8(uint32(p[0]) * kp >> 8)
			p[1] = uint8(uint32(p[1]) * kp >> 8)
			p[2] = uint8(uint32(p[2]) * kp >> 8)
		}
	}
}

// smooth01 eases t, clamped to 0 to 1, in and out.
func smooth01(t float64) float64 {
	t = clamp01(t)
	return t * t * (3 - 2*t)
}
