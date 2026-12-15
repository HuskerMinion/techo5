package addonhost

import (
	"io"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/video"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// VideoStreamTap tells the server that the user tapped the playing hardware video so echod stops
// drawing, restores DRM master and re-enables the add-on's compositor, and sends video.stream.state.
func (h *Host) VideoStreamTap(id string) {
	h.srv.VideoStreamTap(id)
}

// Package hooks for unit tests.
var (
	videoStreamAvailable = video.StreamAvailable
	videoStreamPlay      = video.PlayStream
	videoStreamStop      = video.StopID
	videoStreamStopSeek  = video.StopForSeek
	videoStreamClock     = video.StreamClock
)

type videoStreamBridge struct {
	disp PanelDisplay
}

var _ serve.VideoStream = (*videoStreamBridge)(nil)

func (b *videoStreamBridge) Available() bool {
	return videoStreamAvailable()
}

func (b *videoStreamBridge) SuspendPanel(addonID string, allow func() bool) error {
	return b.disp.SuspendPanelForVideo(addonID, allow)
}

func (b *videoStreamBridge) ResumePanel(addonID string, allow func() bool) {
	b.disp.ResumePanelFromVideo(addonID, allow)
}

func (b *videoStreamBridge) Start(addonID string, spec addonapi.VideoStreamOpen, r io.ReadCloser, allow func() bool, onEnd func(err error, eof bool), command func(action string, to time.Duration) bool) (uint64, error) {
	var control func(video.StreamCommand) bool
	if command != nil {
		control = func(c video.StreamCommand) bool { return command(c.Action, c.To) }
	}
	return videoStreamPlay(video.StreamRequest{
		Control:   control,
		Codec:     spec.Codec,
		Container: spec.Container,
		Width:     spec.Width,
		Height:    spec.Height,
		FPS:       spec.FPS,
		Title:     spec.Title,
		Input:     r,
		Allow: func() bool {
			return b.disp.PanelVideoSuspendedFor(addonID) && (allow == nil || allow())
		},
		OnEnd: func(_ uint64, err error, itself bool) {
			if onEnd != nil {
				onEnd(err, itself)
			}
		},
	})
}

func (b *videoStreamBridge) Clock(playID uint64, at, dur time.Duration, paused bool, rate float64) {
	if playID != 0 {
		videoStreamClock(playID, at, dur, paused, rate)
	}
}

func (b *videoStreamBridge) Stop(playID uint64) {
	if playID != 0 {
		videoStreamStop(playID)
	}
}

func (b *videoStreamBridge) StopForSeek(playID uint64, to time.Duration, command func(action string, to time.Duration) bool) {
	if playID == 0 {
		return
	}
	var control func(video.StreamCommand) bool
	if command != nil {
		control = func(c video.StreamCommand) bool { return command(c.Action, c.To) }
	}
	videoStreamStopSeek(playID, to, control)
}
