//go:build spot

package display

import (
	"image"
	"image/color"
	"math"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/babymon"
	"github.com/HuskerMinion/techo5/echod/internal/feature/camstream"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/talkback"
)

// Cameras on the round screen: the Spot's own (Camera on the dial, "show this spot") and Home
// Assistant's ("show the front door", the home_show_camera action). The picture fills the circle,
// cropped from the middle; the Spot's own is mirrored, as a mirror would show it. A tap takes it down,
// a swipe sideways steps to the next camera on the list, and a long press opens the list of cameras as
// a ring to turn: a tap shows the one in the middle. While the sensor runs, whatever is on the screen,
// a green dot at the top of the rim says so.

const (
	// cameraShow is how long a camera stays up when asked for; one stepped to from the screen stays
	// for the Camera time setting (cameraScreenTime).
	cameraShow = 30 * time.Second

	// cameraListIdle is how long the camera list stays up untouched.
	cameraListIdle = 15 * time.Second
)

var colCameraOn = color.RGBA{60, 203, 127, 255}

// cameraView fills the circle with the camera's latest frame.
func (r *roundRenderer) cameraView(s roundScene) {
	r.clear()
	v := s.camera
	if f := v.Frame; f != nil {
		home.ReadFrame(func() { r.coverCircle(f, v.Entity == home.LocalCamera) })
	} else {
		msg := tr("drawer_connecting")
		if v.Error != "" {
			msg = tr("drawer_no_picture")
		}
		// The words only: an error can name the address it failed at, with a token in its query. The log
		// has what went wrong (home.cameraTrouble).
		r.centered(r.title, msg, 250, colDim)
	}
	// The name on a dark band near the top, readable over any picture; a notification's title in its
	// place, and its words on a band under it. A picture sent with no words has neither: it is the
	// picture alone.
	name := v.Name
	if c := v.Caption; c != nil && c.Title != "" {
		name = clip(r.label, r, c.Title, 240)
	}
	if name != "" && (v.Caption == nil || !v.Caption.Wordless()) {
		w := r.width(r.label, name)
		r.line(float64(center-w/2-10), 62, float64(center+w/2+10), 62, 32, color.RGBA{0, 0, 0, 150})
		r.centered(r.label, name, 69, colText)
	}
	if v.Addon != "" {
		// Whose view it is and how to close it, under the name the whole time it is up: the sound's and
		// Talk's bars may have the foot, where a notification's picture says it.
		closing := "  ·  " + tr("drawer_camera_close")
		by := clip(r.small, r, v.AddonName, 330-r.width(r.small, closing)) + closing
		w := r.width(r.small, by)
		r.line(float64(center-w/2-8), 100, float64(center+w/2+8), 100, 28, color.RGBA{0, 0, 0, 150})
		r.centered(r.small, by, 107, colText)
	}
	if c := v.Caption; c != nil && c.Message != "" {
		const lineH, top = 26, 112
		// Two lines, or one where the bars stacked up from the foot reach the second.
		most := 2
		if cameraBarsTop(s) < top+lineH+12 {
			most = 1
		}
		lines := r.wrap(r.small, c.Message, 290)
		if len(lines) > most {
			lines = append(lines[:most-1], clip(r.small, r, strings.Join(lines[most-1:], " "), 290))
		}
		mid := float64(top + (len(lines)-1)*lineH/2 - 8)
		r.line(float64(center-150), mid, float64(center+150), mid, float64(len(lines)*lineH+12), color.RGBA{0, 0, 0, 160})
		for i, line := range lines {
			r.centered(r.small, line, top+i*lineH, colText)
		}
	}
	// Talk, as a bar like the sound's just above it: a tap sends the microphones to the camera's speaker,
	// and another ends it, and the bar is red while they go. Why a talk failed shows above it for a few
	// seconds.
	r.setCameraTalkAt(image.Rectangle{})
	if s.talkOffered {
		label := talkLabel(s.talk, v.Entity)
		b := cameraSoundBox(r.width(r.label, label) + 24).Sub(image.Pt(0, cameraBarH+talkGap))
		live := s.talk.Entity == v.Entity && s.talk.Phase != talkback.Idle
		r.cameraControl(b, label, live)
		r.setCameraTalkAt(b)
		talkback.Get().Seen(v.Entity) // a talk goes on only while this is on the screen
		if s.talk.Error != "" && s.talk.Entity == v.Entity {
			// Two lines at most, on one dark band that holds both, clear of the bar.
			lineH := r.small.Metrics().Height.Round() + 4
			top := b.Min.Y - 12 - 2*lineH
			mid := float64(top + lineH)
			r.line(56, mid, 424, mid, float64(2*lineH+8), color.RGBA{0, 0, 0, 160})
			r.paragraph(r.small, s.talk.Error, top+lineH-8, colText, 2)
		}
	}
	// The sound's control at the bottom of the face, where a circle is widest and nothing else is
	// drawn. A circle has no corner to put one in, so it is the same bar of words as the name above it:
	// a tap silences what the camera is saying and leaves the view up.
	if s.cameraSound {
		label := tr("drawer_unmute")
		if s.cameraSoundLive {
			label = tr("drawer_mute")
		}
		b := cameraSoundBox(r.width(r.label, label) + 24)
		r.cameraControl(b, label, false)
		r.setCameraSoundAt(b)
	}
	// A notification's picture says how to close it, in the sound's place at the foot when that is
	// free: the Show's page has always said so, and a picture somebody else put up is one a person
	// standing here may not know is theirs to dismiss.
	if v.Caption != nil && !s.cameraSound && !s.talkOffered {
		label := tr("drawer_camera_close")
		b := cameraSoundBox(r.width(r.label, label) + 24)
		r.line(float64(b.Min.X), float64(b.Min.Y+b.Dy()/2), float64(b.Max.X), float64(b.Min.Y+b.Dy()/2), float64(b.Dy()), color.RGBA{0, 0, 0, 150})
		r.centered(r.label, label, b.Min.Y+b.Dy()/2+8, colText)
	}
	r.cameraButtons(s)
}

// cameraButtons draws the view's action buttons as bars like Talk's, stacked up the face from just above
// the bars at its foot (or from the sound's place when there are none), the first lowest, where a thumb
// reaches first. Each is as wide as what it says, within the circle.
func (r *roundRenderer) cameraButtons(s roundScene) {
	if len(s.camButtons) == 0 {
		return
	}
	const barH, barMin, barMax = cameraBarH, 96, 300
	top := cameraSoundBox(0).Max.Y + talkGap // nothing at the foot: the first goes in the sound's place
	if s.cameraSound || s.camera.Caption != nil {
		top = cameraSoundBox(0).Min.Y // the sound's bar, or the "tap to close" in its place
	}
	if !r.drawnTalk.Empty() {
		top = min(top, r.drawnTalk.Min.Y)
	}
	at := make([]image.Rectangle, len(s.camButtons))
	for i, f := range s.camButtons {
		f.label = clip(r.label, r, f.label, barMax-24)
		w := min(max(r.width(r.label, f.label)+24, barMin), barMax)
		bottom := top - talkGap
		b := image.Rect(center-w/2, bottom-barH, center+w/2, bottom)
		r.cameraButton(b, f)
		at[i], top = b, b.Min.Y
	}
	r.drawnButtons = at
}

// cameraBarsTop is how far up the face the bars stacked from its foot reach in a frame of s: the
// sound's bar or the "tap to close" in its place, Talk, and the action buttons, the top of the
// highest. With none it is the foot of the sound's place.
func cameraBarsTop(s roundScene) int {
	bars := len(s.camButtons)
	if s.talkOffered {
		bars++
	}
	// The sound's place is kept under Talk and under a captioned picture's buttons, used or not.
	if s.cameraSound || s.camera.Caption != nil || s.talkOffered {
		bars++
	}
	if bars == 0 {
		return cameraSoundBox(0).Max.Y
	}
	return cameraSoundBox(0).Max.Y - bars*cameraBarH - (bars-1)*talkGap
}

// cameraButtonTapped is which of the action buttons drawn in the frame last drawn a tap at x, y is on,
// or -1. Each is grown by a finger's slop, half the gap between two bars (cameraBarReach), as Talk's
// and the sound's are: the bars open gates, and a tap between two of them is the nearer one's and
// never both's.
func (r *roundRenderer) cameraButtonTapped(x, y int) int {
	r.zmu.Lock()
	defer r.zmu.Unlock()
	for i, b := range r.cameraButtonsAt {
		if !b.Empty() && image.Pt(x, y).In(b.Inset(-cameraBarReach)) {
			return i
		}
	}
	return -1
}

// The bars at the foot of the round camera page, the sound's, Talk and the action buttons, are one
// stack with one rhythm. cameraBarH is how tall each is: 40 px is 5.3 mm on this glass, where 34 was
// 4.5 mm for a button that opens a gate. talkGap is between one bar and the next, and cameraBarReach
// how far around a bar a tap is still its own: half the gap, so the bars' targets meet between them,
// 54 px (7.2 mm) each, and no tap is taken for two. Four buttons over Talk and the sound, the most
// there are, reach up to 126 of the face's 480.
const (
	cameraBarH     = 40
	talkGap        = 14
	cameraBarReach = talkGap / 2
)

// cameraSoundBox is where the round camera page's sound control is drawn, and so where a tap on it has to
// land: a bar across the bottom of the face, inside the rim, and as wide as what it says.
func cameraSoundBox(w int) image.Rectangle {
	const barH, barMin = cameraBarH, 96
	const bottom = side - 44
	if w < barMin {
		w = barMin
	}
	return image.Rect(center-w/2, bottom-barH, center+w/2, bottom)
}

func (r *roundRenderer) setCameraSoundAt(b image.Rectangle) { r.drawnSound = b }

// publishCameraTaps makes the finished frame's camera controls the ones a tap is matched against.
func (r *roundRenderer) publishCameraTaps() {
	r.zmu.Lock()
	r.cameraSoundAt, r.cameraTalkAt, r.cameraButtonsAt = r.drawnSound, r.drawnTalk, r.drawnButtons
	r.zmu.Unlock()
}

func (r *roundRenderer) setCameraTalkAt(b image.Rectangle) { r.drawnTalk = b }

// cameraTalkTapped is cameraSoundTapped for the Talk control.
func (r *roundRenderer) cameraTalkTapped(x, y int) bool {
	r.zmu.Lock()
	defer r.zmu.Unlock()
	return !r.cameraTalkAt.Empty() && image.Pt(x, y).In(r.cameraTalkAt.Inset(-cameraBarReach))
}

// clearCameraSoundTap forgets where the controls were in the frame being drawn: a face that does not
// draw them must not leave them tappable once it is done. Called at the start of every frame.
func (r *roundRenderer) clearCameraSoundTap() {
	r.setCameraSoundAt(image.Rectangle{})
	r.setCameraTalkAt(image.Rectangle{})
	r.drawnButtons = nil
}

// cameraSoundTapped reports whether a tap at x, y is on the sound control drawn in the frame last
// drawn. The box is grown a little, as the alert pill's is: it is small and a finger is not.
func (r *roundRenderer) cameraSoundTapped(x, y int) bool {
	r.zmu.Lock()
	defer r.zmu.Unlock()
	return !r.cameraSoundAt.Empty() && image.Pt(x, y).In(r.cameraSoundAt.Inset(-cameraBarReach))
}

// coverCircle draws img scaled to cover the panel, cropped from the middle, inside the rim.
func (r *roundRenderer) coverCircle(img *image.RGBA, mirror bool) {
	sw, sh := img.Bounds().Dx(), img.Bounds().Dy()
	if sw == 0 || sh == 0 {
		return
	}
	scale := math.Max(float64(side)/float64(sw), float64(side)/float64(sh))
	offX := (float64(sw) - float64(side)/scale) / 2
	offY := (float64(sh) - float64(side)/scale) / 2
	inv := 1 / scale
	rr := float64(rimIn) * float64(rimIn)
	stride := img.Stride
	for y := 0; y < side; y++ {
		dy := float64(y) + 0.5 - center
		sy := int(offY + (float64(y)+0.5)*inv)
		if sy >= sh {
			sy = sh - 1
		}
		row := img.Pix[sy*stride:]
		for x := 0; x < side; x++ {
			dx := float64(x) + 0.5 - center
			if dx*dx+dy*dy > rr {
				continue
			}
			sx := int(offX + (float64(x)+0.5)*inv)
			if mirror {
				sx = sw - 1 - sx
			}
			if sx < 0 {
				sx = 0
			} else if sx >= sw {
				sx = sw - 1
			}
			j := (y*side + x) * 4
			k := sx * 4
			r.dst.Pix[j], r.dst.Pix[j+1], r.dst.Pix[j+2], r.dst.Pix[j+3] = row[k], row[k+1], row[k+2], 255
		}
	}
}

// cameraDot is the camera-in-use mark at the top of the rim.
func (r *roundRenderer) cameraDot() {
	r.discAt(center, float64(center-(rimIn+rimOut)/2), 9, colIconGround)
	r.discAt(center, float64(center-(rimIn+rimOut)/2), 6, colCameraOn)
}

// colRoomHeard is the mark that says the room is being listened to in a browser (feature/babymon):
// amber, as a Dot's ring is.
var colRoomHeard = color.RGBA{0xE0, 0x8A, 0x10, 255}

// listeningDot is that mark, at the top of the rim beside the camera's.
func (r *roundRenderer) listeningDot(s roundScene) {
	if !s.listening {
		return
	}
	x, y := float64(center+26), float64(center-(rimIn+rimOut)/2)
	r.discAt(x, y, 9, colIconGround)
	r.discAt(x, y, 6, roomHeard(colRoomHeard))
}

// watchedDark is the frame of a dark face while the camera is streamed or the room is listened to:
// black, and the marks.
func (r *roundRenderer) watchedDark() {
	fillCanvas(r.dst, color.Black)
	if camstream.Watching() {
		r.cameraDot()
	}
	r.listeningDot(roundScene{listening: babymon.Shown()})
}

// cameraIndex is where entity is on the camera list, or 0.
func cameraIndex(entity string) int {
	for i, c := range home.Get().Cameras() {
		if c.Entity == entity {
			return i
		}
	}
	return 0
}

// pickCamera is a tap on the camera list.
func pickCamera(sel int) {
	cams := home.Get().Cameras()
	if sel < 0 || sel >= len(cams) {
		return
	}
	home.Get().ShowCamera(cams[sel].Entity, cameraScreenTime())
}

// discImage draws img inside a circle of radius rad at (cx, cy), scaled to cover it.
func (r *roundRenderer) discImage(img *image.RGBA, cx, cy, rad float64) {
	sw, sh := img.Bounds().Dx(), img.Bounds().Dy()
	if sw == 0 || sh == 0 {
		return
	}
	d := 2 * rad
	scale := math.Max(d/float64(sw), d/float64(sh))
	inv := 1 / scale
	offX := (float64(sw) - d*inv) / 2
	offY := (float64(sh) - d*inv) / 2
	for y := int(cy - rad); y < int(cy+rad); y++ {
		if y < 0 || y >= side {
			continue
		}
		dy := float64(y) + 0.5 - cy
		sy := min(max(int(offY+(float64(y)+0.5-(cy-rad))*inv), 0), sh-1)
		for x := int(cx - rad); x < int(cx+rad); x++ {
			if x < 0 || x >= side {
				continue
			}
			dx := float64(x) + 0.5 - cx
			if dx*dx+dy*dy > rad*rad {
				continue
			}
			sx := min(max(int(offX+(float64(x)+0.5-(cx-rad))*inv), 0), sw-1)
			k := sy*img.Stride + sx*4
			j := (y*side + x) * 4
			// Over the ground (premultiplied): a logo's transparent corners keep the face's color.
			a := uint32(img.Pix[k+3])
			for c := 0; c < 3; c++ {
				r.dst.Pix[j+c] = uint8(min(uint32(img.Pix[k+c])+uint32(r.dst.Pix[j+c])*(255-a)/255, 255))
			}
		}
	}
}

// hasCameraLook is false on the Spot: its round camera view has no strips, and its picture its own fit.
const hasCameraLook = false
