package addonapi

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
)

// Room audio ("mic1", docs/mic1-plan.md): an add-on with the mic.listen capability receives the same
// 16 kHz mono audio stream TECHO5 sends to wake word detection (after built-in echo cancellation and
// leveling, or the External ASP's output when that is active), as 20 ms frames of 320 signed 16-bit
// little-endian samples.
//
// Audio flows only between mic.start and mic.stop over a Unix stream socket of the add-on's own
// (MicSocketName, beside its API socket, readable only by its user). While the device's microphones
// are muted (the button, Home Assistant's switch, the hardware switch, or SoftwareCut), no frames
// are sent at all — not even zeroed frames — and mic.state says muted. TECHO5 stores nothing of the
// stream: each listening add-on gets a bounded ring of MicRingFrames frames, and frames are dropped
// when full so a slow add-on never stalls the audio pipeline or wake word detection.

// LevelMic1 is the catalog requires level for room audio (mic.listen).
const LevelMic1 = "mic1"

// CapMicListen lets an add-on receive the room's 16 kHz mono audio stream while the device is not
// muted. Its consent line is drawn in bold.
const CapMicListen = "mic.listen"

// Ops, with mic.listen.
const (
	OpMicStart  = "mic.start"
	OpMicStop   = "mic.stop"
	OpMicStatus = "mic.status"
)

// EventMicState tells an add-on when its room audio stream starts or stops flowing (MicState).
const EventMicState = "mic.state"

// MicSocketName is the Unix stream socket in an add-on's folder that delivers room audio frames,
// created while the add-on is granted mic.listen and closed at once on revoke, remove or stop.
const MicSocketName = "mic.sock"

// Audio stream format and framing limits for mic1.
const (
	// MicSampleRate is the stream's sample rate in Hz (16 kHz mono, the wake-word stream).
	MicSampleRate = 16000
	// MicChannels is the channel count (mono).
	MicChannels = 1
	// MicFrameSamples is the number of int16 samples per 20 ms frame (320 samples).
	MicFrameSamples = MicSampleRate / 50
	// MicFrameBytes is the PCM byte length of one 20 ms frame (640 bytes, S16_LE).
	MicFrameBytes = MicFrameSamples * 2
	// MicRingFrames is the depth of each listening add-on's in-memory frame ring (16 frames, ~10 KB).
	MicRingFrames = 16
	// MicHeaderSize is the byte size of the fixed big-endian header preceding each frame on mic.sock:
	//
	//	seq     uint64  bytes 0..7   monotonically increasing frame counter (gaps show dropped frames)
	//	flags   uint16  bytes 8..9   bitmask of MicFlag*
	//	samples uint16  bytes 10..11 number of 16-bit little-endian mono samples following (MicFrameSamples)
	MicHeaderSize = 12
	// MicPacketSize is one complete encoded frame on mic.sock (header + 20 ms of S16_LE mono PCM).
	MicPacketSize = MicHeaderSize + MicFrameBytes
)

// Frame header flags on mic.sock.
const (
	// MicFlagSpeakerPlaying is set while the device's speaker is playing audio (media, speech, chimes,
	// rings or calls), so an add-on can ignore the device's own sound without a reference channel.
	MicFlagSpeakerPlaying uint16 = 1 << 0
	// MicFlagVoiceTurn is set while a voice turn is active on the device.
	MicFlagVoiceTurn uint16 = 1 << 1
)

// Reasons reported by mic.status and mic.state.
const (
	MicReasonStarted  = "started"
	MicReasonStopped  = "stopped"
	MicReasonMuted    = "muted"
	MicReasonReleased = "released"
)

// MicState is what mic.start, mic.stop and mic.status answer, and what a mic.state event carries.
type MicState struct {
	Flowing bool   `json:"flowing"`
	Reason  string `json:"reason"`
}

// MicFrame is one 20 ms frame of 16 kHz mono room audio read from mic.sock.
type MicFrame struct {
	// Seq increases by 1 for every 20 ms frame produced while the stream flows; a jump greater than
	// 1 means frames were dropped because the add-on did not read fast enough.
	Seq uint64
	// Flags is a bitmask of MicFlagSpeakerPlaying and MicFlagVoiceTurn.
	Flags uint16
	// Samples holds MicFrameSamples (320) signed 16-bit mono PCM samples at 16 kHz.
	Samples []int16
}

// SpeakerPlaying reports whether the device's speaker was playing during this frame.
func (f MicFrame) SpeakerPlaying() bool { return f.Flags&MicFlagSpeakerPlaying != 0 }

// VoiceTurn reports whether a voice turn was active during this frame.
func (f MicFrame) VoiceTurn() bool { return f.Flags&MicFlagVoiceTurn != 0 }

// MicStateOf returns an event's MicState when it is a mic.state event.
func MicStateOf(e Event) (MicState, bool) {
	if e.Event != EventMicState {
		return MicState{}, false
	}
	var st MicState
	if err := json.Unmarshal(e.Data, &st); err != nil {
		return MicState{}, false
	}
	return st, true
}

// EncodeMicFrame encodes one 20 ms frame into dst (which must be at least MicPacketSize bytes, or
// nil to allocate) and returns the populated slice. The header is big-endian and the PCM samples are
// signed 16-bit little-endian.
func EncodeMicFrame(dst []byte, seq uint64, flags uint16, samples []int16) ([]byte, error) {
	if len(samples) != MicFrameSamples {
		return nil, fmt.Errorf("addonapi: mic frame has %d samples, want %d", len(samples), MicFrameSamples)
	}
	if cap(dst) < MicPacketSize {
		dst = make([]byte, MicPacketSize)
	} else {
		dst = dst[:MicPacketSize]
	}
	binary.BigEndian.PutUint64(dst[0:8], seq)
	binary.BigEndian.PutUint16(dst[8:10], flags)
	binary.BigEndian.PutUint16(dst[10:12], uint16(len(samples)))
	for i, s := range samples {
		binary.LittleEndian.PutUint16(dst[MicHeaderSize+2*i:], uint16(s))
	}
	return dst, nil
}

// WriteMicFrame encodes and writes one 20 ms frame to w.
func WriteMicFrame(w io.Writer, seq uint64, flags uint16, samples []int16) error {
	var buf [MicPacketSize]byte
	b, err := EncodeMicFrame(buf[:], seq, flags, samples)
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}

// ReadMicFrame reads one complete MicFrame from r.
func ReadMicFrame(r io.Reader) (MicFrame, error) {
	return NewMicReader(r).ReadFrame()
}

// MicReader reads framed 20 ms room audio packets from a mic.sock connection (or any io.Reader).
// It reuses an internal byte buffer across reads so an add-on's audio loop avoids per-frame packet
// allocations. It is not safe for concurrent reads from multiple goroutines.
type MicReader struct {
	r   io.Reader
	c   io.Closer
	buf [MicPacketSize]byte
}

// NewMicReader wraps an io.Reader (such as a net.Conn or bytes.Reader) as a MicReader.
func NewMicReader(r io.Reader) *MicReader {
	c, _ := r.(io.Closer)
	return &MicReader{r: r, c: c}
}

// DialMic connects to the add-on's room audio socket at path, or MicSocketName beside TECHO5_ADDON_API
// when path is empty.
func DialMic(ctx context.Context, path string) (*MicReader, error) {
	if path == "" {
		if api := os.Getenv(EnvSocket); api != "" {
			path = filepath.Join(filepath.Dir(api), MicSocketName)
		}
	}
	if path == "" {
		return nil, fmt.Errorf("addonapi: %s is not set and no mic socket path was given", EnvSocket)
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	return &MicReader{r: conn, c: conn}, nil
}

// Close closes the underlying connection, if any.
func (mr *MicReader) Close() error {
	if mr.c == nil {
		return nil
	}
	return mr.c.Close()
}

// ReadFrame reads the next 20 ms frame, returning a freshly allocated Samples slice of length
// MicFrameSamples.
func (mr *MicReader) ReadFrame() (MicFrame, error) {
	return mr.ReadFrameInto(make([]int16, MicFrameSamples))
}

// ReadFrameInto reads the next 20 ms frame into dst (resized or allocated if cap(dst) <
// MicFrameSamples) and returns the decoded MicFrame sharing dst's backing array.
func (mr *MicReader) ReadFrameInto(dst []int16) (MicFrame, error) {
	if mr == nil || mr.r == nil {
		return MicFrame{}, errors.New("addonapi: nil mic reader")
	}
	if _, err := io.ReadFull(mr.r, mr.buf[:MicHeaderSize]); err != nil {
		return MicFrame{}, err
	}
	seq := binary.BigEndian.Uint64(mr.buf[0:8])
	flags := binary.BigEndian.Uint16(mr.buf[8:10])
	n := int(binary.BigEndian.Uint16(mr.buf[10:12]))
	if n != MicFrameSamples {
		return MicFrame{}, fmt.Errorf("addonapi: mic frame header claims %d samples, want %d", n, MicFrameSamples)
	}
	if _, err := io.ReadFull(mr.r, mr.buf[MicHeaderSize:MicPacketSize]); err != nil {
		return MicFrame{}, err
	}
	if cap(dst) < n {
		dst = make([]int16, n)
	} else {
		dst = dst[:n]
	}
	for i := range n {
		dst[i] = int16(binary.LittleEndian.Uint16(mr.buf[MicHeaderSize+2*i:]))
	}
	return MicFrame{Seq: seq, Flags: flags, Samples: dst}, nil
}

// MicStart asks the daemon to start sending 16 kHz mono room audio frames over mic.sock (mic.listen,
// mic1). If the device's microphones are currently muted, Flowing is false and Reason is MicReasonMuted;
// audio begins flowing automatically once unmuted, announced by a mic.state event.
func (c *Client) MicStart(ctx context.Context) (MicState, error) {
	var st MicState
	err := c.Call(ctx, OpMicStart, None{}, &st)
	return st, err
}

// MicStop stops room audio frames from flowing to this add-on (mic.listen, mic1).
func (c *Client) MicStop(ctx context.Context) (MicState, error) {
	var st MicState
	err := c.Call(ctx, OpMicStop, None{}, &st)
	return st, err
}

// MicStatus reports whether room audio is currently flowing to this add-on and why not if it is not
// (mic.listen, mic1).
func (c *Client) MicStatus(ctx context.Context) (MicState, error) {
	var st MicState
	err := c.Call(ctx, OpMicStatus, None{}, &st)
	return st, err
}
