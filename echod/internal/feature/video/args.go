package video

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Screen is what the picture is made for: the canvas the daemon draws on (960×480 on the Show 5,
// 1280×800 on the Show 8), whether the panel is turned a quarter turn from it, and the panel's pixel
// layout in ffmpeg's words (hardware/screen).
type Screen struct {
	W, H    int
	Rotated bool
	PixFmt  string
}

// Fit is where the picture goes on the canvas: W×H at X, Y, the rest black. All even, which the
// decoder's 4:2:0 pictures need.
type Fit struct{ W, H, X, Y int }

// Display is the picture's shape as it is meant to be seen: its pixels' own shape applied, and a
// quarter turn swapping its sides.
func (i Info) Display() (w, h float64) {
	w, h = float64(i.Width), float64(i.Height)
	if i.SARNum > 0 && i.SARDen > 0 {
		w = w * float64(i.SARNum) / float64(i.SARDen)
	}
	if r := ((i.Rotation % 360) + 360) % 360; r == 90 || r == 270 {
		w, h = h, w
	}
	return w, h
}

// FitIn is the largest the picture goes on the screen with its shape kept, in the middle, the rest
// left black: bars above and below a wide film, at the sides of a tall one. On the Spot's round panel
// too: fitted inside the circle a 16:9 picture is barely 418 wide and looked small in the previews, so
// it fills the square and the bezel takes its corners.
func FitIn(i Info, s Screen) Fit {
	dw, dh := i.Display()
	if dw <= 0 || dh <= 0 || s.W <= 0 || s.H <= 0 {
		return Fit{W: even(s.W), H: even(s.H)}
	}
	scale := math.Min(float64(s.W)/dw, float64(s.H)/dh)
	w := min(even(int(math.Round(dw*scale))), even(s.W))
	h := min(even(int(math.Round(dh*scale))), even(s.H))
	w, h = max(w, 2), max(h, 2)
	return Fit{W: w, H: h, X: even((s.W - w) / 2), Y: even((s.H - h) / 2)}
}

func even(v int) int { return v &^ 1 }

// Aspect is how the picture takes the screen. It is chosen with a button on the video page's controls
// for the video playing, and is not a setting: every video starts as AspectFit, and the button only
// helps the one in front of somebody (a film encoded with its bars in, or with the wrong shape), so it
// goes with that video (#733).
type Aspect int

const (
	// AspectFit is the whole picture, as large as the screen takes it, with bars (FitIn).
	AspectFit Aspect = iota
	// AspectFill is the screen filled with the picture's shape kept, what overhangs cut off about its
	// middle.
	AspectFill
	// AspectStretch is the whole picture made the screen's shape.
	AspectStretch
	aspects // how many there are
)

// Next is the way after a, round again to AspectFit after AspectStretch.
func (a Aspect) Next() Aspect {
	if a < 0 || a+1 >= aspects {
		return AspectFit
	}
	return a + 1
}

func (a Aspect) String() string {
	switch a {
	case AspectFill:
		return "fill"
	case AspectStretch:
		return "stretch"
	}
	return "fit"
}

// Cut is how much of the picture is kept, as shares of its width and height about its middle: 1 and 1
// for all of it.
type Cut struct{ W, H float64 }

// cutMin is the most of a side kept that is still taken as all of it: a picture within half a percent
// of the screen's shape is not worth a crop, which would only move it by a pixel.
const cutMin = 0.995

// PlaceIn is where the picture goes on the screen taken the way a says, and how much of it is kept
// first. AspectFit is FitIn, all of it kept. AspectFill keeps the share of the longer side that has the
// screen's shape and fills the screen with it; AspectStretch fills the screen with all of it.
//
// The share is cut before the picture is scaled, not after as the camera view's coverFilter does: the
// scaler then makes only the pixels shown, not a picture larger than the screen to throw part of away,
// and the share is worked out from the picture's shape as it is meant to be seen (Display), so an
// anamorphic DVD is cut in the right place, where scaling its stored pixels to cover the screen would
// not be.
func PlaceIn(i Info, s Screen, a Aspect) (Fit, Cut) {
	all := Cut{1, 1}
	if a != AspectFill && a != AspectStretch {
		return FitIn(i, s), all
	}
	whole := Fit{W: max(even(s.W), 2), H: max(even(s.H), 2)}
	dw, dh := i.Display()
	if a == AspectStretch || dw <= 0 || dh <= 0 || s.W <= 0 || s.H <= 0 {
		return whole, all
	}
	pic, scr := dw/dh, float64(s.W)/float64(s.H)
	c := all
	if pic > scr {
		c.W = scr / pic // wider than the screen: its sides go
	} else {
		c.H = pic / scr // taller: its top and foot go
	}
	if c.W >= cutMin {
		c.W = 1
	}
	if c.H >= cutMin {
		c.H = 1
	}
	return whole, c
}

// Rate is a frame rate as a fraction, which is how a frame's time is worked out without drift:
// frame n is at n×Den/Num seconds.
type Rate struct{ Num, Den int }

func (r Rate) String() string { return strconv.Itoa(r.Num) + "/" + strconv.Itoa(r.Den) }

// FrameRate is the rate the picture is shown at: its own, or half of it past 30 frames a second (a
// 50 or 60 frame stream costs the Show twice the scaling for nothing it can show), and 30 when the
// stream says nothing. The broadcast rates (29.97 and the rest) are kept exact.
func FrameRate(fps float64) Rate {
	if fps <= 1 || fps > 240 || math.IsNaN(fps) {
		return Rate{30, 1}
	}
	for fps > 30.5 {
		fps /= 2
	}
	for _, r := range []Rate{{24000, 1001}, {30000, 1001}, {60000, 1001}} {
		if math.Abs(fps-float64(r.Num)/float64(r.Den)) < 0.01 {
			return r
		}
	}
	if math.Abs(fps-math.Round(fps)) < 0.01 {
		return Rate{int(math.Round(fps)), 1}
	}
	return Rate{int(math.Round(fps * 1000)), 1000}
}

// threads is how many cores the decoder may use for a picture this tall: two hold 480p and 540p at
// 30 frames a second with the daemon running, 720p wants three, 1080p everything (docs/cast-plan.md,
// step 0, and the device test of step 1).
func threads(height int) int {
	switch {
	case height <= 540:
		return 2
	case height <= 720:
		return 3
	}
	return 4
}

// maxPixels bounds a picture the decoder will take: 1920×1088, the largest 1080p frame. A stream that
// claims more (4K, or a header made up to make it allocate) is refused before a frame is decoded. It
// bounds what ffmpeg makes too, and the panel's frames (at most the Show 8's 1280×800) are well under.
const maxPixels = "2088960"

// protocols is all the decoder may open: the network, never a file (it has none built in either).
const protocols = "http,https,tcp,tls,hls,crypto"

// Decoding is how the decoder is run: what to fetch and from where, and how.
type Decoding struct {
	URL    string
	Info   Info
	Screen Screen

	// CAFile is where the certificate authorities are, empty for OpenSSL's own default; Insecure
	// stops certificates being checked (the device's own Insecure TLS setting).
	CAFile   string
	Insecure bool

	// Proxy is the daemon's guard proxy, for a kernel that cannot fence the decoder (guard.go); empty
	// when it can.
	Proxy string

	// Start is where in the video to begin (a seek), zero for its start.
	Start time.Duration

	// Aspect is how the picture takes the screen (PlaceIn).
	Aspect Aspect
}

// netArgs are the input options every run of the decoder has: the network only, and patience for it.
// The certificate options go only with an https address: ffmpeg refuses an option nothing it opened
// took, and an http address opens no TLS. (A playlist fetched over http whose parts are https is
// fetched as ffmpeg does by default, unchecked.)
func netArgs(url, caFile string, insecure bool, proxy string) []string {
	allowed := protocols
	if proxy != "" {
		allowed += ",httpproxy" // https through the proxy is a CONNECT, which ffmpeg calls a protocol
	}
	a := []string{
		"-protocol_whitelist", allowed,
		// A connection that stops sending for this long ends the video, rather than leaving it frozen.
		"-rw_timeout", "15000000",
		// A connection that drops partway is made again; one refused at the start is not tried again
		// and again (ffmpeg's reconnect_on_network_error), so a wrong address says so at once.
		"-reconnect", "1", "-reconnect_streamed", "1", "-reconnect_delay_max", "4",
	}
	if proxy != "" {
		a = append(a, "-http_proxy", proxy)
	}
	switch {
	case !strings.HasPrefix(url, "https://"):
	case insecure:
		a = append(a, "-tls_verify", "0")
	default:
		a = append(a, "-tls_verify", "1")
		if caFile != "" {
			a = append(a, "-ca_file", caFile)
		}
	}
	return a
}

// ProbeArgs asks ffmpeg what is at the address and nothing more: with no output it reads the start of
// the stream, prints what it found and stops.
func ProbeArgs(url, caFile string, insecure bool, proxy string) []string {
	a := []string{"-hide_banner", "-nostdin", "-max_pixels", maxPixels}
	a = append(a, netArgs(url, caFile, insecure, proxy)...)
	return append(a, "-i", url)
}

// Filter is the picture's way from the decoder to the panel, taken the way a says (PlaceIn): an even
// frame rate first, so frame n is at n frames' time and late frames can be told; what is not kept cut
// off; scaled to its place in the cheap 4:2:0 form, the bars added, turned for the panel, and only then
// made the panel's pixels, which is where the cost is (docs/cast-plan.md, step 0).
func Filter(i Info, s Screen, a Aspect) string {
	fit, cut := PlaceIn(i, s, a)
	r := FrameRate(i.FPS)
	// No start_time=0 here: ffmpeg builds the filters again when the picture changes size mid-stream
	// (an adaptive stream stepping up), and a new fps filter told to start at zero padded the whole
	// stream so far again, hundreds of frames that all came late, and the picture stopped (a 720p to
	// 1080p stream, 2026-12-14). The padding at the start is DecodeArgs' -fps_mode cfr, which outlives
	// a rebuild; the frames are the same, byte for byte, on streams that keep their size.
	f := "fps=fps=" + r.String()
	if cut.W < 1 || cut.H < 1 {
		// Worked out by ffmpeg from the picture as it arrives (already turned upright, as ffmpeg turns
		// a phone's video before the filters), kept even for the 4:2:0 form, and centered, which is
		// crop's own default.
		f += fmt.Sprintf(",crop=%s:%s", cropSide("iw", cut.W), cropSide("ih", cut.H))
	}
	f += fmt.Sprintf(",scale=%d:%d:flags=fast_bilinear,format=yuv420p", fit.W, fit.H)
	if fit.W != s.W || fit.H != s.H {
		f += fmt.Sprintf(",pad=%d:%d:%d:%d:black", even(s.W), even(s.H), fit.X, fit.Y)
	}
	if s.Rotated {
		f += ",transpose=1" // clockwise: canvas (x, y) lands at panel (panel width-1-y, x)
	}
	pix := s.PixFmt
	if pix == "" {
		pix = "bgra"
	}
	return f + ",scale,format=" + pix
}

// Sound is what the sound is made into: what the speaker plays, padded from the stream's own start
// so its first sample is at the picture's time zero, then brought up to about where music is.
//
// Films and home videos are mixed far quieter than music: Big Buck Bunny is -27 LUFS over its length
// and -38 over its opening minute, where music is about -14, so at the same volume step a video was
// all but silent (measured on a Show 5 2nd gen, the samples going to the speaker: the video path
// adds no loss of its own; the same noise as a video and as a Home Assistant track came out 0.2 dB
// apart). A compressor brings it up with no look-ahead, which matters here: the sound is the clock,
// and a filter that holds seconds of it back (dynaudnorm does, by its window) leaves the picture
// waiting for sound that has not come out yet. Above -38 dBFS RMS it compresses 5:1 with a soft knee,
// then 12x (+21.6 dB) of makeup, so a quiet film comes up most and music hardly at all (measured:
// -37.9 LUFS comes out at -20.4, -27 at -17, -17.7 at -14.9); a limiter keeps the peaks under 0.89
// (-1 dBFS), so nothing clips. Attack 20 ms and release 800 ms keep a scene from pumping.
const (
	soundRate     = 48000
	soundChannels = 2
	soundFilter   = "aresample=48000:async=1:first_pts=0,acompressor=threshold=0.0125:ratio=5:attack=20:release=800:knee=4:makeup=12:detection=rms,alimiter=limit=0.89:attack=5:release=100:level=disabled"
)

// DecodeArgs runs the decoder: the picture as raw frames on file descriptor 3, the sound as 16-bit
// stereo on its standard output.
func DecodeArgs(d Decoding) []string {
	a := []string{"-hide_banner", "-nostdin", "-loglevel", "error", "-max_pixels", maxPixels}
	a = append(a, netArgs(d.URL, d.CAFile, d.Insecure, d.Proxy)...)
	_, h := d.Info.Display()
	t := threads(int(h))
	// Past 720p every core, and best effort even so: the decoder's own shortcuts (skipping the
	// deblocking) make ffmpeg 8 refuse to open the picture's output when given on its command line.
	a = append(a, "-threads", strconv.Itoa(t))
	if d.Start > 0 {
		// Before -i, so it is the input that is moved through: ffmpeg asks the server for the part
		// there (a Range request into an MP4, the right parts of an HLS playlist) rather than decoding
		// its way to it. It still decodes from the key frame before the time and drops what comes
		// before it, so the picture starts where it was asked to; its times then count from zero
		// again, as a video's from its start do, and the clock and the sound's padding go on as
		// they would.
		a = append(a, "-ss", strconv.FormatFloat(d.Start.Seconds(), 'f', 3, 64))
	}
	a = append(a, "-i", d.URL)
	a = append(a, "-map", "0:v:"+strconv.Itoa(d.Info.VideoIndex), "-an", "-sn", "-dn",
		"-vf", Filter(d.Info, d.Screen, d.Aspect), "-fps_mode", "cfr", "-r", FrameRate(d.Info.FPS).String(),
		"-f", "rawvideo", "-pix_fmt", pixOr(d.Screen.PixFmt), "pipe:3")
	if d.Info.AudioIndex >= 0 {
		a = append(a, "-map", "0:a:"+strconv.Itoa(d.Info.AudioIndex), "-vn", "-sn", "-dn",
			"-af", soundFilter, "-ac", strconv.Itoa(soundChannels), "-ar", strconv.Itoa(soundRate),
			"-f", "s16le", "pipe:1")
	}
	return a
}

// DemuxArgs is DecodeArgs for the hardware decoder: the picture is not decoded but copied, as Annex-B
// packets in a Matroska stream on file descriptor 3 (mkv.go reads it), and the sound is made exactly as
// DecodeArgs makes it. The bitstream filters turn what the file holds (length-prefixed packets from an MP4,
// Annex-B from MPEG-TS and HLS) into Annex-B, and extract_extradata puts the parameter sets in the
// track's CodecPrivate, found in the stream itself for the Annex-B sources, which have none otherwise.
// The image's ffmpeg needs h264_mp4toannexb and hevc_mp4toannexb besides extract_extradata
// (tools/linux/build-ffmpeg-arm64.sh); one without them fails at once, which plays the video on the cores.
func DemuxArgs(d Decoding) []string {
	a := []string{"-hide_banner", "-nostdin", "-loglevel", "error", "-max_pixels", maxPixels}
	a = append(a, netArgs(d.URL, d.CAFile, d.Insecure, d.Proxy)...)
	sound := soundFilter
	if d.Start > 0 {
		// Copied, the picture would start at the key frame before Start with its time shifted to zero
		// there, up to a whole group of pictures behind the sound, which is cut at Start exactly. With
		// the times kept (-copyts, from the input's own start) the packets carry the video's own times,
		// the player takes Start from them, and what is before Start is dropped as late as it is on the
		// cores; the sound's own times then start at Start, which it is told so as not to pad them.
		a = append(a, "-ss", strconv.FormatFloat(d.Start.Seconds(), 'f', 3, 64), "-copyts", "-start_at_zero")
		sound = seekSound(d.Start)
	}
	a = append(a, "-i", d.URL)
	a = append(a, "-map", "0:v:"+strconv.Itoa(d.Info.VideoIndex), "-an", "-sn", "-dn")
	if d.Info.AudioIndex >= 0 {
		a = append(a, "-thread_queue_size", strconv.Itoa(pictureQueue(d.Info)))
	}
	a = append(a, "-c:v", "copy", "-bsf:v", annexBFilter(d.Info.VideoCodec), "-f", "matroska", "pipe:3")
	if d.Info.AudioIndex >= 0 {
		a = append(a, "-map", "0:a:"+strconv.Itoa(d.Info.AudioIndex), "-vn", "-sn", "-dn",
			"-af", sound, "-ac", strconv.Itoa(soundChannels), "-ar", strconv.Itoa(soundRate))
		if d.Info.Duration <= 0 {
			a = append(a, "-thread_queue_size", strconv.Itoa(liveSoundQueue))
		}
		a = append(a, "-f", "s16le", "pipe:1")
	}
	return a
}

// A stream's sound can lie some seconds behind its picture in the file, as in a film converted while it
// plays. One ffmpeg hands over both, and the player takes the picture only as far as the sound has come: with
// the picture's pipe full, ffmpeg stopped reading, never came to the sound, and the two waited for each other
// (#1480). So ffmpeg keeps the picture it has read ahead in a queue: pictureAhead of it, or as much of that as
// pictureQueueBytes holds. The queue is as large as the sound is far behind, and next to nothing otherwise.
const (
	pictureAhead      = 10 * time.Second
	pictureQueueBytes = 24 << 20

	// pictureRateUnknown is the bit rate taken for a stream that names none, as one converted while it plays:
	// about the most a film at 1080p has.
	pictureRateUnknown = 20_000_000

	// pictureQueueLeast is ffmpeg's own length, and the fewest pictures asked for.
	pictureQueueLeast = 8

	// pictureQueueMost is the most asked for, 10 s at 60 a second, whatever rates the stream claims.
	pictureQueueMost = 600
)

// liveSoundQueue is the length of the sound's own queue for a live stream, in ffmpeg's frames: about 12 s
// of AAC's 1024 samples, 2.5 MB. A live playlist starts some parts behind its end, and ffmpeg fetches those at
// once, but with the sound's pipe full it stopped reading there, a second or so ahead of what is
// heard, and every stall of the network or the server longer than that was a break. With the sound
// queued beside the picture, what the playlist already has is fetched ahead, and a stall shorter than that is
// not heard. A stream with a length keeps ffmpeg's own queue: a film would hold pictureQueueBytes of picture
// all the way through.
const liveSoundQueue = 600

// pictureQueue is the length of that queue in pictures, which is how ffmpeg counts it.
func pictureQueue(i Info) int {
	fps := i.FPS
	if fps <= 0 || fps > 240 {
		fps = 60 // named none: enough for either, and the bytes are still held to
	}
	rate := i.BitRate
	if rate <= 0 {
		rate = pictureRateUnknown
	}
	ahead := min(pictureAhead.Seconds(), pictureQueueBytes*8/float64(rate))
	return min(max(int(math.Ceil(ahead*fps)), pictureQueueLeast), pictureQueueMost)
}

// StreamDemuxArgs is DemuxArgs for an add-on's pipe-fed hardware video stream (videostream1):
// ffmpeg reads fragmented MP4 from stdin (pipe:0) with only the pipe protocol allowed (no network,
// no files) and copies Annex-B packets into Matroska on fd 3 for MKVReader -> techo5-vdec. Audio
// stays in the add-on's audio.sock, so the demuxer drops audio tracks.
func StreamDemuxArgs(codec string) []string {
	return []string{
		"-hide_banner", "-loglevel", "error",
		"-max_pixels", maxPixels,
		"-protocol_whitelist", "pipe",
		"-f", "mp4",
		"-i", "pipe:0",
		"-map", "0:v:0", "-an", "-sn", "-dn",
		"-c:v", "copy",
		// The stream's own times kept (not moved to start at 0), so frames match the add-on's player
		// clock (video.stream "clock": Chromium's currentTime).
		"-copyts",
		"-bsf:v", annexBFilter(codec),
		"-f", "matroska",
		"pipe:3",
	}
}

// seekSound is soundFilter for a stream whose times are kept past a seek to start: aresample's first_pts
// counts in its input's sample rate, so the sound is brought to 48 kHz first (which keeps its times) and
// first_pts is then in 48 kHz samples whatever the source's rate.
func seekSound(start time.Duration) string {
	first := strconv.FormatInt(int64(start.Seconds()*soundRate+0.5), 10)
	return "aresample=" + strconv.Itoa(soundRate) + "," + strings.Replace(soundFilter, "first_pts=0", "first_pts="+first, 1)
}

// annexBFilter is the bitstream filter chain that makes codec's packets Annex-B with the parameter sets
// found.
func annexBFilter(codec string) string {
	if codec == "hevc" {
		return "hevc_mp4toannexb,extract_extradata"
	}
	return "h264_mp4toannexb,extract_extradata"
}

// cropSide is crop's expression for keeping share of side (iw or ih): the side itself for all of it.
func cropSide(side string, share float64) string {
	if share >= 1 {
		return side
	}
	return fmt.Sprintf("trunc(%s*%.6f/2)*2", side, share)
}

func pixOr(p string) string {
	if p == "" {
		return "bgra"
	}
	return p
}

// FrameBytes is one frame's size on the pipe, for a screen whose panel is panelW×panelH.
func FrameBytes(panelW, panelH int) int { return panelW * panelH * 4 }
