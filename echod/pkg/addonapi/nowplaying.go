package addonapi

import "context"

// Now playing for an audio.play add-on (the nowplaying capability): what it plays, said by the add-on, and
// the transport buttons pressed on the device, asked of it.

// The transport commands, as TransportEvent.Command names them.
const (
	TransportPlay     = "play"
	TransportPause    = "pause"
	TransportStop     = "stop"
	TransportNext     = "next"
	TransportPrevious = "previous"
)

// Limits on a NowPlaying: each name in characters, and the times in seconds. ArtData is at most MaxImage.
const (
	MaxNowPlayingText = 256
	MaxNowPlayingArt  = 2048
	MaxNowPlayingTime = 1e7
)

// NowPlayingSetsPerSecond and NowPlayingSetBurst bound how fast an add-on may call nowplaying.set: each
// one is shown on the screen and told to Home Assistant, and may fetch a cover.
const (
	NowPlayingSetsPerSecond = 4
	NowPlayingSetBurst      = 10
)

// NowPlaying is nowplaying.set. Each one is the whole of the track, replacing the last; the zero value
// ("{}") says there is none. The device keeps the last one and shows it while the add-on's audio is the one
// heard, or is paused: one set before the audio shows once the audio is heard, other music takes it off
// until the add-on has the speaker back, and it goes when the audio has stopped for 3 seconds while it
// still says Playing. A paused track stays until other music starts.
type NowPlaying struct {
	// Source is the name shown for the sender; the add-on's own name when empty.
	Source  string `json:"source,omitempty"`
	Title   string `json:"title,omitempty"`
	Artist  string `json:"artist,omitempty"`
	Album   string `json:"album,omitempty"`
	Playing bool   `json:"playing,omitempty"`
	// Position and Duration, in seconds, give the progress bar: send them on a new track, pause, resume
	// and seek, not every second.
	Position float64 `json:"position,omitempty"`
	Duration float64 `json:"duration,omitempty"`
	// Art is an https URL of the cover (no login in it), or ArtData the picture itself (JPEG, PNG or WebP); not both.
	Art     string `json:"art,omitempty"`
	ArtData []byte `json:"art_data,omitempty"`
}

// Empty is whether the set says there is no track.
func (n NowPlaying) Empty() bool {
	return n.Source == "" && n.Title == "" && n.Artist == "" && n.Album == "" && !n.Playing &&
		n.Position == 0 && n.Duration == 0 && n.Art == "" && len(n.ArtData) == 0
}

// TransportEvent is the transport event: a button pressed on the device for the add-on's track. It is
// answered with transport.reply within 4 seconds. For a pause or a stop the device has silenced the add-on's
// audio already, and keeps it silent until the add-on starts anew: it has sent nothing for 3 seconds, or
// Playing goes from false to true, an OK to the pause or stop counting as false.
type TransportEvent struct {
	Call    uint64 `json:"call"`
	Command string `json:"command"`
}

// TransportReply is transport.reply: OK when the source did it, false for unsupported. A pause that is
// OK leaves the track up, paused; unsupported, or no answer, ends the track. A stop ends it either way. A
// play that is OK lets the audio be heard again. For a next or a previous the answer changes nothing.
type TransportReply struct {
	Call uint64 `json:"call"`
	OK   bool   `json:"ok"`
}

// SetNowPlaying says what the add-on plays.
func (c *Client) SetNowPlaying(ctx context.Context, n NowPlaying) error {
	return c.Call(ctx, OpNowPlayingSet, n, nil)
}

// ReplyTransport answers a transport event.
func (c *Client) ReplyTransport(ctx context.Context, call uint64, ok bool) error {
	return c.Call(ctx, OpTransportReply, TransportReply{Call: call, OK: ok}, nil)
}
