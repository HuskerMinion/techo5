//go:build spot

package display

import (
	"image"
	"log/slog"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/video"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// The video face on the Spot (render_video_spot.go), the Show's video page (video.go) fitted to the
// round panel: the picture inside the circle, a tap for the controls along the foot of it, a swipe down
// or Stop to end it. What covers it is what takes the Spot's face: a call, a ring, the PIN pad, a
// browser's or a DLNA video's question, the pairing, a camera, the settings and the dial's menu, an
// announcement or a reminder, a voice turn. It pauses under them and goes on afterward.

// videoCoveredSpot is whether something in the scene goes over the video.
func videoCoveredSpot(s roundScene) bool {
	// A cue's rim, and its captions while they stay: the video stays paused until they are gone.
	turn := s.phase == "listening" || s.phase == "thinking" || s.phase == "replying" || cueLit(s.cue) ||
		(s.cue != "" && (cueWords(s.cue, s.heard, s.reply) != "" || s.failed != ""))
	return s.call.Phase != phone.Idle || s.ringing.any() || s.pin.open || s.setupAsking || s.portal != nil || s.showVideoAsk || s.btPairing ||
		s.showCamera || s.sheetOpen || s.menuOpen || s.announceRecording || s.showReminder || s.showAnnouncement || addonHoldingNow() || turn
}

// videoSceneSpot fills in the video's part of the scene, and tells the player whether it is covered.
func (d *Display) videoSceneSpot(s *roundScene, now time.Time) {
	st := video.Get().State()
	s.video = st
	if id, from, title, ok := video.Get().Asking(); ok && !addonHoldingNow() {
		s.showVideoAsk, s.videoAsk = true, videoAsk{id: id, from: from, title: title}
	}
	drawnAsk := uint64(0)
	if s.showVideoAsk && s.call.Phase == phone.Idle && !s.ringing.any() && !s.pin.open && !s.setupAsking {
		drawnAsk = s.videoAsk.id
	}
	d.vask.drawn(drawnAsk, now)
	// The setup page's asking the same way (pageAsk): what is drawn over it leaves it unanswerable.
	drawnPage := uint64(0)
	if s.setupAsking && s.call.Phase == phone.Idle && !s.ringing.any() && !s.pin.open {
		drawnPage = pageKey(s.takes, s.join)
	}
	d.pask.drawn(drawnPage, now)
	// How a place chosen on the bar would be sent, worked out before d.mu: it asks the player and the
	// DLNA renderer, which have locks of their own.
	route := videoSeekRoute(st)
	fit := videoFittableNow(st)
	panelOwned := d.panelOwned()
	panelSuspended := d.panelVideoSuspended()
	// A video waiting after a seek is only ever the suspended panel's: with the panel back (the lease
	// ended, the add-on's screen given back) its wait is over.
	if st.Waiting && !panelSuspended {
		go video.StopID(st.ID)
		st = video.State{Phase: video.Idle}
		s.video = st
	}
	d.mu.Lock()
	failedRecently := st.Failed != 0 && st.Failed == d.videoTried && now.Sub(st.ErrAt) < videoFailShown
	up := st.Active() && st.Phase != video.Asking
	panelStream := up && st.Stream && panelSuspended
	covered := !panelStream && videoCoveredSpot(*s)
	if panelOwned {
		s.showVideo = panelStream
	} else {
		s.showVideo = (up || failedRecently) && !covered
	}
	if up && !st.Stream {
		d.videoTried = st.ID
	}
	s.videoControls = !panelStream && (now.Before(d.videoUntil) || st.Phase == video.Paused || st.Phase == video.Loading || !st.Frames || s.showVolume)
	if panelStream && st.Controls {
		// An add-on's hardware video whose add-on carries out the controls: after a tap or while paused.
		s.videoControls = now.Before(d.videoUntil) || videoControlsStay(st) || s.showVolume
	}
	// The bar to seek on, for a video somebody can move through, showing the place a finger is choosing.
	s.videoSeek = d.seekShowLocked(route, st.Pos, now)
	s.videoFit = up && !panelStream && fit // an add-on's video keeps how it takes the screen
	s.videoLive = s.showVideo && up && st.Frames
	s.videoHeld, s.videoKeep = d.streamHeldLocked(st.ID, panelStream && s.showVideo, s.videoLive, now)
	if held, view := d.streamWaitLocked(st, panelStream && s.showVideo, now); held || view {
		s.videoHeld, s.videoKeep = held, false
		if view {
			// The last picture with the controls over it, saying it is loading (videoPage over a clear
			// canvas, put up with the kept frame: still).
			s.videoWaiting, s.videoLive, s.videoControls = true, true, true
		}
	}
	d.videoOnScreen = s.showVideo
	d.mu.Unlock()
	video.Get().Covered(up && covered)
}

// videoNextSpot is how long the frame loop may wait before it looks again while the video is up.
func (d *Display) videoNextSpot(now time.Time) time.Duration {
	d.mu.Lock()
	until := d.videoUntil
	d.mu.Unlock()
	wait := videoRecheck
	if left := until.Sub(now); left > 0 && left < wait {
		wait = left + 10*time.Millisecond
	}
	return wait
}

func (d *Display) videoUpSpot() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.videoOnScreen
}

// videoGestureSpot is a finger on the video face.
func (d *Display) videoGestureSpot(g touch.Gesture) {
	defer d.wake()
	if !video.Get().State().Active() {
		d.mu.Lock()
		d.videoTried = 0 // the face saying a video could not be played: any touch puts it away
		d.mu.Unlock()
		return
	}
	show := func() {
		d.mu.Lock()
		d.videoUntil = time.Now().Add(videoControls)
		d.mu.Unlock()
	}
	// The bar to seek on, while the controls are up (videoBarUp): a finger on it is its, and keeps them
	// up. With the controls away, a tap on where the bar was brings them back, as anywhere else.
	if d.videoBarUp(video.Get().State()) && d.seekGesture(g) {
		show()
		return
	}
	switch g.Kind {
	case touch.SwipeDown:
		if video.Get().State().Stream {
			return // an add-on's video: the swipe from the top edge (panelContact) leaves it
		}
		slog.Info("screen: video stopped by a swipe")
		go video.Get().Stop()
	case touch.SwipeUp:
		show()
	case touch.SwipeLeft, touch.SwipeRight:
		// A DLNA video whose controller listens: the next or the one before, as a swipe on the music
		// face is (stepStation). Nothing otherwise: a video has no stations to step through.
		if st := video.Get().State(); videoSkippable(st) {
			t := media.TransportNext
			if g.Kind == touch.SwipeRight {
				t = media.TransportPrevious
			}
			go videoSkip(t)
		}
	case touch.Tap:
		d.mu.Lock()
		shown := time.Now().Before(d.videoUntil)
		d.mu.Unlock()
		st := video.Get().State()
		if !(shown || videoControlsStay(st)) {
			show()
			return
		}
		switch d.r.videoTappedSpot(image.Pt(g.X, g.Y)) {
		case videoTapPlay:
			go video.Get().Toggle()
			show()
		case videoTapStop:
			slog.Info("screen: video stopped")
			go video.Get().Stop()
		case videoTapQuieter:
			go media.Get().Adjust(-1)
			show()
		case videoTapLouder:
			go media.Get().Adjust(+1)
			show()
		case videoTapFit:
			go videoRefit(st.ID)
			show()
		case videoTapHome:
			slog.Info("screen: an add-on's video sent home")
			go video.Get().Home()
		default:
			d.mu.Lock()
			d.videoUntil = time.Time{}
			d.mu.Unlock()
		}
	}
}
