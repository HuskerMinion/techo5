package media

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/audio"
	"github.com/HuskerMinion/techo5/echod/internal/lib/useragent"
)

// voiceTimeout bounds a reply fetched while it is still being written. Home Assistant sends it as
// the text to speech engine makes it, so the body takes as long as the agent takes to answer, not
// as long as a download.
const voiceTimeout = 2 * time.Minute

// voiceChunk is how much is read at a time: 32 ms of 16 kHz mono, the size Home Assistant streams
// a reply over the API in.
const voiceChunk = 1024

// speechStall is how long a streamed announcement may go without a byte, once its body has begun,
// before it is given up on (#559). An engine that speaks sentence by sentence pauses between them,
// but not for this long; one that has gone quiet for good would otherwise hold the speaker until
// voiceTimeout. A variable so the tests need not wait for it.
var speechStall = 20 * time.Second

// Speech is believed to be at minSpeechRate to maxSpeechRate, in at most maxWAVChannels channels:
// buffers and converters are sized from a body's own header, and speech is made at 8 to 48 kHz. The
// bounds leave room either side and refuse a header that says no rate, or a rate or a count of
// channels no body is, which sized as it came asked for gigabytes or terabytes.
const (
	minSpeechRate  = 4000
	maxSpeechRate  = 192000
	maxWAVChannels = 8
)

// checkWAV refuses a WAVE header's channels and rate outside what speech comes in.
func checkWAV(channels, rate int) error {
	if channels < 1 || channels > maxWAVChannels {
		return fmt.Errorf("unsupported WAVE: %d channels", channels)
	}
	if rate < minSpeechRate || rate > maxSpeechRate {
		return fmt.Errorf("unsupported WAVE: %d Hz", rate)
	}
	return nil
}

// errStalled is a body that stopped arriving part way.
var errStalled = errors.New("the audio stopped arriving")

// FetchVoice fetches speech Home Assistant is still generating and hands it on as it arrives, as
// 16-bit mono samples in little-endian bytes at the rate each is given with (SpeechRate): the pipeline's
// 16 kHz, the form a reply streamed over the API takes, for speech made at it, and the speaker's own
// rate for anything else, which keeps the band an announcement was made with (#858). The rate is the
// same for the whole body. A WAVE body plays as it comes. Anything else (MP3) is read whole and decoded
// as Fetch would, then handed on at once.
func FetchVoice(ctx context.Context, url string, each func(pcm []byte, rate int)) error {
	return fetchVoice(ctx, url, 0, each)
}

// fetchVoice is FetchVoice, given up on once the body has gone stall without a byte; zero is never.
// A reply fetched early is not given one: it starts before the agent has written anything, and a
// slow agent is not a broken stream.
func fetchVoice(ctx context.Context, url string, stall time.Duration, each func([]byte, int)) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: voiceTimeout, Transport: useragent.Transport(nil)} // named as Fetch's are (#730)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", Shown(url), resp.Status)
	}

	var in io.Reader = resp.Body
	if stall > 0 {
		w := &stallReader{r: resp.Body, stall: stall, cancel: cancel}
		defer w.stop()
		in = w
	}

	body := bufio.NewReaderSize(io.LimitReader(in, mostAudio+1), 4096)
	head, err := body.Peek(12)
	if err != nil || string(head[0:4]) != "RIFF" || string(head[8:12]) != "WAVE" {
		whole, err := io.ReadAll(body)
		if err != nil {
			return stalled(ctx, err, url)
		}
		if len(whole) > mostAudio {
			return fmt.Errorf("%s: more than %d bytes of audio for one announcement", Shown(url), mostAudio)
		}
		samples, rate, err := decode(whole, resp.Header.Get("Content-Type"), url)
		if err != nil {
			return err
		}
		each(pcmBytes(samples), rate)
		return nil
	}
	if err := streamWAV(body, each); err != nil {
		return stalled(ctx, err, url)
	}
	return nil
}

// stalled is err as the stall it was, when the read failed because the body stopped arriving.
func stalled(ctx context.Context, err error, url string) error {
	if errors.Is(context.Cause(ctx), errStalled) {
		return fmt.Errorf("%w (from %s)", errStalled, Shown(url))
	}
	return fmt.Errorf("%w (from %s)", err, Shown(url))
}

// stallReader cancels the fetch once its body has gone stall without a byte. The clock starts once
// audio has begun (stallAfter bytes in), not with the first byte: a server can send the WAV header at
// once and the first sentence only when the engine has made it, and that wait is the engine starting,
// which voiceTimeout bounds.
type stallReader struct {
	r      io.Reader
	stall  time.Duration
	cancel context.CancelCauseFunc
	timer  *time.Timer
	read   int
}

// stallAfter is how far into the body the stall clock starts: past any WAV header, into the audio.
const stallAfter = 1024

func (s *stallReader) Read(b []byte) (int, error) {
	n, err := s.r.Read(b)
	s.read += n
	if n > 0 && s.read > stallAfter {
		if s.timer == nil {
			s.timer = time.AfterFunc(s.stall, func() { s.cancel(errStalled) })
		} else {
			s.timer.Reset(s.stall)
		}
	}
	return n, err
}

func (s *stallReader) stop() {
	if s.timer != nil {
		s.timer.Stop()
	}
}

// streamWAV reads a WAVE body chunk by chunk to its data, then hands the data on as it arrives, as
// mono at SpeechRate. The data chunk's size is not trusted: a body still being written says 0 or the
// most it could be, so the data runs to the end of the body.
func streamWAV(r io.Reader, each func([]byte, int)) error {
	var riff [12]byte
	if _, err := io.ReadFull(r, riff[:]); err != nil {
		return err
	}

	var channels, rate, bits int
	for {
		var h [8]byte
		if _, err := io.ReadFull(r, h[:]); err != nil {
			return fmt.Errorf("no data chunk: %w", err)
		}
		id, size := string(h[0:4]), int64(binary.LittleEndian.Uint32(h[4:8]))
		if id == "data" {
			break
		}
		if id != "fmt " {
			if _, err := io.CopyN(io.Discard, r, size+size%2); err != nil {
				return err
			}
			continue
		}
		// A fmt chunk is 16 to 40 bytes; a size far past that is a broken header, not a buffer to make.
		if size > 64 {
			return errors.New("fmt chunk too large")
		}
		fmtChunk := make([]byte, size+size%2)
		if _, err := io.ReadFull(r, fmtChunk); err != nil {
			return err
		}
		if size < 16 {
			return errors.New("short fmt chunk")
		}
		format := binary.LittleEndian.Uint16(fmtChunk[0:])
		if format == 0xFFFE && size >= 26 {
			format = binary.LittleEndian.Uint16(fmtChunk[24:])
		}
		channels = int(binary.LittleEndian.Uint16(fmtChunk[2:]))
		rate = int(binary.LittleEndian.Uint32(fmtChunk[4:]))
		bits = int(binary.LittleEndian.Uint16(fmtChunk[14:]))
		if format != 1 || bits != 16 || channels < 1 {
			return fmt.Errorf("unsupported WAVE: format %#x, %d-bit, %d channels", format, bits, channels)
		}
		if err := checkWAV(channels, rate); err != nil {
			return err
		}
	}
	if channels == 0 {
		return errors.New("data before fmt")
	}

	// A body at a rate of its own is converted with one converter for the whole of it, so the pieces
	// join as one signal.
	to := SpeechRate(rate)
	var conv *audio.Converter
	plain := false // a rate the converter has no filter for: brought to the voice rate a piece at a time
	if rate != to {
		conv = audio.NewConverter(rate, to, 1)
		if conv == nil {
			to, plain = speaker.VoiceRate, true
		}
	}
	// The converter's output lags its input by its delay: that much is dropped from the front, and the
	// filter is run out with silence at the end, so the speech keeps its length and its last sounds.
	lag := 0
	if conv != nil {
		lag = conv.Delay()
	}
	var in, out int64 // frames read, and samples handed on, to end on the length the speech has
	trim := func(b []byte) []byte {
		if lag > 0 {
			d := min(lag, len(b)/2)
			b, lag = b[2*d:], lag-d
		}
		out += int64(len(b) / 2)
		return b
	}
	piece := func(pcm []byte) []byte {
		if !plain {
			return trim(speechBytes(pcm, channels, conv))
		}
		mono := bytesMono(speechBytes(pcm, channels, nil), channels)
		return pcmBytes(toRate(mono, rate, to))
	}

	frame := 2 * channels
	// Enough for a piece of the speaker's rate as large as a piece of the voice rate was.
	buf := make([]byte, voiceChunk*channels*max(1, rate/speaker.VoiceRate))
	var held []byte
	for {
		n, err := r.Read(buf)
		held = append(held, buf[:n]...)
		if whole := len(held) / frame * frame; whole > 0 {
			in += int64(whole / frame)
			each(piece(held[:whole]), to)
			held = append(held[:0], held[whole:]...)
		}
		if errors.Is(err, io.EOF) {
			if conv != nil {
				// Run the filter out with silence, so the speech's last milliseconds are not left inside it.
				tail := trim(pcmBytes(conv.Run(make([]int16, conv.Delay()*rate/to+2), nil)))
				if over := out - in*int64(to)/int64(rate); over > 0 {
					tail = tail[:max(0, len(tail)-2*int(over))]
				}
				if len(tail) > 0 {
					each(tail, to)
				}
			}
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// speechBytes is interleaved 16-bit frames as mono, through conv when the body's rate is not one the
// speaker plays speech at (SpeechRate). Home Assistant is asked for mono at the speaker's rate, and a
// reply to a turn comes as mono at the voice rate, so this is nearly always a copy.
func speechBytes(pcm []byte, channels int, conv *audio.Converter) []byte {
	if channels == 1 && conv == nil {
		return append([]byte(nil), pcm...)
	}
	frames := len(pcm) / (2 * channels)
	mono := make([]int16, frames)
	for i := range mono {
		var sum int
		for c := range channels {
			sum += int(int16(binary.LittleEndian.Uint16(pcm[(i*channels+c)*2:])))
		}
		mono[i] = int16(sum / channels)
	}
	if conv != nil {
		mono = conv.Run(mono, nil)
	}
	return pcmBytes(mono)
}

func pcmBytes(samples []int16) []byte {
	out := make([]byte, 2*len(samples))
	for i, v := range samples {
		binary.LittleEndian.PutUint16(out[i*2:], uint16(v))
	}
	return out
}

// bytesMono is mono 16-bit little-endian bytes as samples (channels is only to say they are mono already).
func bytesMono(b []byte, _ int) []int16 {
	out := make([]int16, len(b)/2)
	for i := range out {
		out[i] = int16(binary.LittleEndian.Uint16(b[2*i:]))
	}
	return out
}
