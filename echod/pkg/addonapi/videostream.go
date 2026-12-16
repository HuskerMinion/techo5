package addonapi

import (
	"context"
	"encoding/json"
	"time"
)

// Hardware video stream offload ("videostream1"): lets an add-on holding a DRM panel lease stream
// encoded video bytes (Stage 1: H.264 in fragmented MP4) over a Unix stream socket
// (VideoStreamSocketName, beside its API socket, mode 0600, peer-checked) to echod's hardware
// pipeline (demux -> vdec -> gpu). While showing, echod suspends the add-on's compositor via the
// panel lease's seat socket (seat.sock) and draws full-screen hardware video. Tap, hide, stop,
// end of stream, error, or preemption ends the stream (state "stopped"), restores the add-on's
// compositor when the lease is still active, closes video.sock, and removes the socket file; to
// show video again the add-on opens a new stream and sends a fresh ftyp+moov.

// LevelVideoStream1 is the catalog requires level for hardware video stream offload (video.stream).
const LevelVideoStream1 = "videostream1"

// CapVideoStream lets an add-on holding a DRM panel lease stream encoded video through the device's
// hardware video decoder. It requires CapPanel.
const CapVideoStream = "video.stream"

// VideoStreamSocketName is the Unix stream socket in an add-on's folder that accepts raw video
// container bytes while a video.stream session is open.
const VideoStreamSocketName = "video.sock"

// Ops, with the video.stream capability.
const (
	OpVideoStreamOpen    = "video.stream.open"
	OpVideoStreamControl = "video.stream.control"
	OpVideoStreamClose   = "video.stream.close"
)

// EventVideoStreamState tells an add-on when its video stream state changes (VideoStreamState).
const EventVideoStreamState = "video.stream.state"

// EventVideoStreamCommand asks an add-on that opened its stream with Controls to do something to its
// player (VideoStreamCommand): the device's own controls are up over the hardware picture, and a tap
// on them plays, pauses or moves the video, or hands the screen back to the add-on ("browse").
const EventVideoStreamCommand = "video.stream.command"

// VideoStreamBrowseHandover is how long after "browse" the device waits for the add-on to stop its
// stream before stopping it itself.
const VideoStreamBrowseHandover = 4 * time.Second

// Commands in a video.stream.command event.
const (
	VideoStreamCommandPlay  = "play"
	VideoStreamCommandPause = "pause"
	VideoStreamCommandSeek  = "seek"
	// VideoStreamCommandBrowse asks for the add-on's own screen back (Stop on the device's
	// controls). It comes after "pause", once the player stands still. The add-on gets its own
	// picture ready while the hardware picture is still up, then stops the stream itself
	// (video.stream.control "stop"), so nothing black shows between the two. One that does not
	// is stopped after VideoStreamBrowseHandover with reason "tap".
	VideoStreamCommandBrowse = "browse"
	// VideoStreamCommandHome is "browse" to the add-on's home screen (Home on the device's
	// controls): the same pause first and the same hand-over.
	VideoStreamCommandHome = "home"
)

// Supported codecs, containers, control actions, states, and reasons for video.stream.
const (
	VideoStreamCodecH264     = "h264"
	VideoStreamContainerFMP4 = "fmp4"

	VideoStreamActionShow = "show"
	VideoStreamActionHide = "hide"
	VideoStreamActionStop = "stop"
	// VideoStreamActionClock reports the add-on's player clock (ClockMS, Paused, Rate): the shown
	// pictures follow it, so they keep time with the sound the add-on plays.
	VideoStreamActionClock = "clock"

	VideoStreamStateReady   = "ready"
	VideoStreamStatePlaying = "playing"
	VideoStreamStateStopped = "stopped"

	VideoStreamReasonAddon     = "addon"
	VideoStreamReasonTap       = "tap"
	VideoStreamReasonEnded     = "ended"
	VideoStreamReasonError     = "error"
	VideoStreamReasonPreempted = "preempted"
)

// Dimension and frame-rate bounds accepted by video.stream.open (matching hardware decoder limits).
const (
	VideoStreamMinWidth  = 64
	VideoStreamMinHeight = 64
	VideoStreamMaxWidth  = 1920
	VideoStreamMaxHeight = 1088
	VideoStreamMaxFPS    = 60.0
)

// VideoStreamOpen is video.stream.open's arguments.
type VideoStreamOpen struct {
	Codec     string  `json:"codec"`
	Container string  `json:"container"`
	Width     int     `json:"width"`
	Height    int     `json:"height"`
	FPS       float64 `json:"fps,omitempty"`
	Title     string  `json:"title,omitempty"`
	// Controls says the add-on carries out video.stream.command events: a tap on the hardware picture
	// then brings up the device's own controls over it instead of stopping the stream. A device
	// without them ignores the field, and a tap stops the stream as before.
	Controls bool `json:"controls,omitempty"`
}

// VideoStreamOpened is video.stream.open's answer: the stream id and the Unix socket path to write
// container bytes to.
type VideoStreamOpened struct {
	ID     string `json:"id"`
	Socket string `json:"socket"`
}

// VideoStreamControl is video.stream.control's arguments. ClockMS, Paused and Rate go with the
// "clock" action: ClockMS is the stream time (on the fMP4's own timeline, in milliseconds) the
// add-on's player presents now, Paused whether it stands still, Rate its speed (1 when zero).
// DurationMS, also with "clock", is how long the video runs on the same timeline (absent or 0 when
// it does not say, as for a live stream); with it the device's controls offer a bar to seek on.
type VideoStreamControl struct {
	ID         string   `json:"id"`
	Action     string   `json:"action"`
	ClockMS    *float64 `json:"clock_ms,omitempty"`
	DurationMS *float64 `json:"duration_ms,omitempty"`
	Paused     bool     `json:"paused,omitempty"`
	Rate       float64  `json:"rate,omitempty"`
}

// Bounds on a "clock" report.
const (
	VideoStreamMaxClockMS = 1e10 // about 115 days of stream time
	VideoStreamMaxRate    = 4.0
	VideoStreamMinRate    = 0.1 // a clock's rate is 0 (meaning 1) or from this to VideoStreamMaxRate
)

// VideoStreamClose is video.stream.close's arguments.
type VideoStreamClose struct {
	ID string `json:"id"`
}

// VideoStreamState is a video.stream.state event's data.
type VideoStreamState struct {
	ID     string `json:"id"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

// VideoStreamCommand is a video.stream.command event's data. PositionMS goes with "seek": the stream
// time to move to, on the same timeline as a clock report's ClockMS.
type VideoStreamCommand struct {
	ID         string   `json:"id"`
	Action     string   `json:"action"`
	PositionMS *float64 `json:"position_ms,omitempty"`
}

// VideoStreamCommandOf returns an event's VideoStreamCommand when it is a video.stream.command event.
func VideoStreamCommandOf(e Event) (VideoStreamCommand, bool) {
	if e.Event != EventVideoStreamCommand {
		return VideoStreamCommand{}, false
	}
	var c VideoStreamCommand
	if err := json.Unmarshal(e.Data, &c); err != nil {
		return VideoStreamCommand{}, false
	}
	return c, true
}

// VideoStreamStateOf returns an event's VideoStreamState when it is a video.stream.state event.
func VideoStreamStateOf(e Event) (VideoStreamState, bool) {
	if e.Event != EventVideoStreamState {
		return VideoStreamState{}, false
	}
	var st VideoStreamState
	if err := json.Unmarshal(e.Data, &st); err != nil {
		return VideoStreamState{}, false
	}
	return st, true
}

// VideoStreamOpen opens a hardware video stream session and returns its id and socket path.
func (c *Client) VideoStreamOpen(ctx context.Context, req VideoStreamOpen) (VideoStreamOpened, error) {
	var out VideoStreamOpened
	err := c.Call(ctx, OpVideoStreamOpen, req, &out)
	return out, err
}

// VideoStreamControl sends a control action ("show", "hide", "stop") for an open video stream.
func (c *Client) VideoStreamControl(ctx context.Context, id, action string) error {
	return c.Call(ctx, OpVideoStreamControl, VideoStreamControl{ID: id, Action: action}, nil)
}

// VideoStreamClock reports the add-on's player clock for an open video stream (the "clock" action).
func (c *Client) VideoStreamClock(ctx context.Context, id string, clockMS float64, paused bool, rate float64) error {
	return c.Call(ctx, OpVideoStreamControl, VideoStreamControl{ID: id, Action: VideoStreamActionClock, ClockMS: &clockMS, Paused: paused, Rate: rate}, nil)
}

// VideoStreamClockDuration is VideoStreamClock with how long the video runs (durationMS, 0 when it
// does not say).
func (c *Client) VideoStreamClockDuration(ctx context.Context, id string, clockMS, durationMS float64, paused bool, rate float64) error {
	req := VideoStreamControl{ID: id, Action: VideoStreamActionClock, ClockMS: &clockMS, Paused: paused, Rate: rate}
	if durationMS > 0 {
		req.DurationMS = &durationMS
	}
	return c.Call(ctx, OpVideoStreamControl, req, nil)
}

// VideoStreamClose closes an open video stream and removes its socket.
func (c *Client) VideoStreamClose(ctx context.Context, id string) error {
	return c.Call(ctx, OpVideoStreamClose, VideoStreamClose{ID: id}, nil)
}
