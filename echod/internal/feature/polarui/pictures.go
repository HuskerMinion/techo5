package polarui

import (
	"context"
	"image"
	"os"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/doorbell"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/video"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// Pictures reach the screen program as files of RGBA pixels in memory (tmpfs), one a source, each
// replaced whole.
const (
	cameraFile = "/run/techo5/polar-camera.rgba"
	videoFile  = "/run/techo5/polar-video.rgba"
	photoFile  = "/run/techo5/polar-photo.rgba"
	radarFile  = "/run/techo5/polar-radar.rgba"
	artFile    = "/run/techo5/polar-art.rgba"

	videoBarFor = 4 * time.Second
	radarStep   = 700 * time.Millisecond
)

type frames struct {
	mu      sync.Mutex
	written map[string]*image.RGBA // what each file holds
	seq     map[string]uint64
	video   uint64 // the video frames written
	barTill time.Time
}

func writeFile(name string, pixels []byte) error {
	if err := os.WriteFile(name+".new", pixels, 0o600); err != nil {
		return err
	}
	return os.Rename(name+".new", name)
}

// picture puts img in a view, writing its file when it is a new one.
func (u *UI) picture(s *screenOf, file string, img *image.RGBA) {
	if img == nil || img.Rect.Empty() {
		return
	}
	f := &u.frames
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.written == nil {
		f.written, f.seq = map[string]*image.RGBA{}, map[string]uint64{}
	}
	w, h := img.Rect.Dx(), img.Rect.Dy()
	if f.written[file] != img {
		pixels := make([]byte, 0, w*h*4)
		for y := img.Rect.Min.Y; y < img.Rect.Max.Y; y++ {
			start := img.PixOffset(img.Rect.Min.X, y)
			pixels = append(pixels, img.Pix[start:start+w*4]...)
		}
		if err := writeFile(file, pixels); err != nil {
			warn("writing a picture failed", err)
			return
		}
		f.written[file] = img
		f.seq[file]++
	}
	s.Image, s.Width, s.Height, s.Seq = file, w, h, f.seq[file]
}

// playFrames writes a playing video's pictures as they fall due.
func (u *UI) playFrames(ctx context.Context) {
	var last *video.Frame
	for ctx.Err() == nil {
		fr, wait, ok := video.Get().Next()
		if !ok {
			video.Get().Done(last)
			last, wait = nil, tick
		}
		if fr != nil {
			if err := writeFile(videoFile, fr.Pix); err != nil {
				warn("writing a video frame failed", err)
			}
			u.frames.mu.Lock()
			u.frames.video++
			u.frames.mu.Unlock()
			video.Get().Done(last)
			last = fr
			u.wake()
			continue
		}
		select {
		case <-ctx.Done():
		case <-time.After(max(wait, 5*time.Millisecond)):
		}
	}
}

func (u *UI) videoScreen(now time.Time) *screenOf {
	if id, from, title, ok := video.Get().Asking(); ok {
		s := newScreen("card", word("Play this video?", "Riprodurre questo video?"))
		s.Text, s.Note, s.Modal = title, from, true
		s.button("allow", word("Play", "Riproduci"), "primary", func() { safe.Go("video allowed", func() { video.Get().Answer(id, true) }) })
		s.button("deny", word("Cancel", "Annulla"), "", func() { safe.Go("video refused", func() { video.Get().Answer(id, false) }) })
		return s
	}
	st := video.Get().State()
	video.Get().Covered(false)
	if !st.Active() {
		return nil
	}
	s := newScreen("image", "")
	u.frames.mu.Lock()
	seq, bar := u.frames.video, now.Before(u.frames.barTill)
	u.frames.mu.Unlock()
	if st.Frames && seq > 0 {
		s.Image, s.Width, s.Height, s.Seq = videoFile, videoWidth, videoHeight, seq
	}
	s.actions["tap"] = func(string) {
		u.frames.mu.Lock()
		u.frames.barTill = time.Now().Add(videoBarFor)
		u.frames.mu.Unlock()
	}
	if bar || !st.Frames || st.Phase == video.Paused {
		s.Title = st.Title
		s.button("toggle", word("Play / pause", "Avvia / pausa"), "primary", func() { safe.Go("video toggle", video.Get().Toggle) })
		s.button("stop", "Stop", "danger", func() { safe.Go("video stop", video.Stop) })
	}
	return s
}

func (u *UI) cameraScreen(now time.Time) *screenOf {
	cam, up := home.Get().Camera()
	if !up {
		return nil
	}
	s := newScreen("image", cam.Name)
	s.Text = cam.Error
	if doorbell.Get().AtDoor(now) {
		s.Note = word("Someone is at the door", "Qualcuno è alla porta")
	}
	if len(cam.Grid) > 0 {
		// A grid is shown one camera at a time, a button for each.
		s.Kind = "list"
		for _, cell := range cam.Grid {
			s.row(cell.Name, cell.Error, false, func() { home.Get().ShowCamera(cell.Entity, openedFor) })
		}
	}
	u.picture(s, cameraFile, cam.Frame)
	s.button("sound", word("Sound", "Audio"), "", home.Get().ToggleCameraSound)
	s.button("close", word("Close", "Chiudi"), "primary", home.Get().HideCamera)
	return s
}

func (u *UI) radarPicture() *screenOf {
	r := home.Get().Radar()
	s := newScreen("image", word("Rain map", "Mappa pioggia"))
	s.Text, s.Note = r.Problem, r.Credit
	if len(r.Frames) == 0 {
		if s.Text == "" {
			s.Text = word("Loading", "Caricamento")
		}
		return s
	}
	frame := r.Frames[int(time.Now().UnixMilli()/radarStep.Milliseconds())%len(r.Frames)]
	s.Title += "  " + timeOfDay(frame.At)
	u.picture(s, radarFile, frame.Image)
	return s
}

// photoScreen is the photos shown while the screen has nothing else to do.
func (u *UI) photoScreen(now time.Time) *screenOf {
	h := home.Get()
	u.mu.Lock()
	busy := u.settings.open || u.voice.Phase != "idle" || now.Sub(u.touched) < h.SlideshowIdleTimeout()
	u.mu.Unlock()
	if busy {
		return nil
	}
	img := h.SlideshowScreensaverPhoto()
	if img == nil {
		return nil
	}
	s := newScreen("image", "")
	s.Note, _ = clockText(now)
	u.picture(s, photoFile, img)
	s.actions["tap"] = func(string) { h.StepSlideshow(1) }
	return s
}
