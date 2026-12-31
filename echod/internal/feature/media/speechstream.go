package media

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/audio"
)

// AnnounceBuffer is how much of an announcement is collected before any of it plays (#559). A text to
// speech engine that streams sentence by sentence is slower than speech for the first words, and this
// is enough to ride over that without making a fast engine wait noticeably longer than it used to.
const AnnounceBuffer = 750 * time.Millisecond

// SpeechResume is how much to hold after a dip, rather than the whole buffer again: rebuilding it
// every time turns a shortfall of a few milliseconds into a third of a second of silence.
const SpeechResume = 80 * time.Millisecond

// SpeechLead is the most near-silence taken off the start of a piece of speech: engines put a tenth of a
// second or more before the first word. speechLeadIn of it is kept, so a soft first sound is not cut into,
// and speechQuiet is the level, of 32768, under which it counts as silence.
const (
	SpeechLead   = 200 * time.Millisecond
	speechLeadIn = 20 * time.Millisecond
	speechQuiet  = 100
)

// VoiceOut is where streamed speech goes: the speaker's player, or a test's stand-in. PlayVoiceAt
// takes mono speech at speaker.VoiceRate or speaker.Rate (speaker.Player.PlayVoiceAt).
type VoiceOut interface {
	PlayVoiceAt(mono []int16, rate int)
	Queued() int
}

// SpeechStream is speech arriving in pieces, played as it goes through a cushion: Buffer of it is held
// before anything plays, and after the queue runs dry SpeechResume is held before playing again. It is
// what a streamed reply and a streamed announcement both play through. One is used for one piece of
// speech, from one goroutine; the zero value plays with no cushion, no gain and nothing else.
type SpeechStream struct {
	// Buffer is how much to collect before playing any of it.
	Buffer time.Duration

	// Gain brings the speech toward the speech loudness target, by its loudness so far. The first
	// flush waits for a buffer's worth, so it already has something to measure, and later flushes
	// move the gain only as the speech's level changes.
	Gain bool

	// Louder runs Louder speech's compressor, kept across flushes, when that switch is on.
	Louder bool

	// Say, when set, is handed each flush as well, with the gain but not the compressor: a call
	// that is up hears the speech as the room does. It is always at speaker.VoiceRate, the rate a
	// call runs at: speech at the speaker's rate is brought down to it on the way (toCall).
	Say func([]int16)

	// Started is told once, just before the first audio is queued.
	Started func()

	// held is audio waiting for the cushion to fill, and flowing says the cushion is built and audio
	// is going straight through.
	held    []int16
	flowing bool

	louder Louder

	// sounded is that the speech has made a sound, or has begun to play: its start is dealt with.
	sounded bool

	// rate is what the speech arrives at, speaker.VoiceRate until told otherwise (TakeAt), and toCall
	// what brings it to the call's rate for Say when that is another.
	rate   int
	toCall *audio.Decimator

	// energy and samples are the loudness so far, for the gain.
	energy  float64
	samples int

	// seconds is how long the speech that has arrived plays for, and trimmed how much trimLead took.
	seconds float64
	trimmed time.Duration

	bytes     int
	peak      int
	playingAt time.Time
}

// Take is a piece of the speech: 16-bit mono samples at speaker.VoiceRate in little-endian bytes. It
// reports whether anything was queued, which is not until the cushion has filled.
func (s *SpeechStream) Take(data []byte, p VoiceOut) bool {
	return s.TakeAt(data, speaker.VoiceRate, p)
}

// TakeAt is Take for samples at rate, speaker.VoiceRate or speaker.Rate (SpeechRate): one piece of
// speech arrives at one rate, and a piece at another plays what was held at the old one first.
func (s *SpeechStream) TakeAt(data []byte, rate int, p VoiceOut) bool {
	if s.rate != 0 && rate != s.rate {
		// What was held at the old rate plays now, and counts as the start: the speech is under way, so
		// what follows waits only for the short resume cushion, not a whole new start.
		s.flush(p)
		if s.playingAt.IsZero() {
			s.playingAt = time.Now()
		}
		s.flowing = true
		s.toCall = nil // its filter held the old rate's samples
	}
	s.rate = rate
	samples := make([]int16, len(data)/2)
	for i := range samples {
		samples[i] = int16(uint16(data[i*2]) | uint16(data[i*2+1])<<8)
		s.peak = max(s.peak, int(samples[i]), -int(samples[i]))
	}
	s.bytes += len(data)
	s.seconds += float64(len(samples)) / float64(rate)
	s.energy += SumSquares(samples)
	s.samples += len(samples)

	s.held = append(s.held, samples...)
	s.trimLead()
	if p.Queued() == 0 {
		s.flowing = false
	}

	want := s.Buffer
	if !s.playingAt.IsZero() {
		want = SpeechResume
	}
	if !s.flowing && len(s.held) < samplesAt(want, s.rate) {
		return false
	}

	if s.playingAt.IsZero() {
		s.playingAt = time.Now()
	}
	s.flowing = true
	s.flush(p)
	return true
}

// Finish plays whatever is still held, which will never be joined by more.
func (s *SpeechStream) Finish(p VoiceOut) { s.flush(p) }

// trimLead takes the near-silence off the start of what is held, once the first sound has arrived and
// before any of it has played. Speech that is quiet all through is left as it is.
func (s *SpeechStream) trimLead() {
	if s.sounded {
		return
	}
	first := slices.IndexFunc(s.held, func(v int16) bool { return v > speechQuiet || v < -speechQuiet })
	if first < 0 {
		return
	}
	s.sounded = true
	cut := min(first-samplesAt(speechLeadIn, s.rate), samplesAt(SpeechLead, s.rate))
	if cut <= 0 {
		return
	}
	s.energy -= SumSquares(s.held[:cut])
	s.samples -= cut
	s.seconds -= float64(cut) / float64(s.rate)
	s.trimmed = time.Duration(cut) * time.Second / time.Duration(s.rate)
	s.held = s.held[cut:]
}

func (s *SpeechStream) flush(p VoiceOut) {
	out := s.held
	s.held = nil
	if len(out) == 0 {
		return
	}
	s.sounded = true
	if s.Gain {
		if gain := SpeechGain(s.energy, s.samples); gain > 1 {
			out = Scale(out, gain)
		}
	}
	if s.Started != nil {
		s.Started()
		s.Started = nil
	}
	if s.Say != nil {
		s.Say(s.forCall(out))
	}
	if s.Louder {
		s.louder.rate = s.speechRate()
		out = ForSpeaker(out, &s.louder)
	}
	p.PlayVoiceAt(out, s.speechRate())
}

// speechRate is the rate the speech is at, the voice rate before any has arrived.
func (s *SpeechStream) speechRate() int {
	if s.rate == 0 {
		return speaker.VoiceRate
	}
	return s.rate
}

// forCall is speech as a call takes it: at speaker.VoiceRate, low-passed on the way down so the
// band the room hears above 8 kHz does not fold back into the call's.
func (s *SpeechStream) forCall(in []int16) []int16 {
	rate := s.speechRate()
	if rate == speaker.VoiceRate {
		return in
	}
	if rate != speaker.Rate || speaker.Rate%speaker.VoiceRate != 0 {
		return toVoiceRate(in, rate)
	}
	if s.toCall == nil {
		s.toCall = audio.NewDecimator(speaker.VoiceUpsample, callTaps)
	}
	out := make([]int16, 0, len(in)/speaker.VoiceUpsample+1)
	for _, v := range in {
		if y, ok := s.toCall.Push(float32(v)); ok {
			out = append(out, clampSample(y))
		}
	}
	return out
}

// callTaps is the length of the filter that brings speech at the speaker's rate down to a call's: about
// 3.4 kHz of transition band around 8 kHz, which a call's own codec cuts well inside of anyway.
const callTaps = 78

func clampSample(v float32) int16 {
	switch {
	case v > 32767:
		return 32767
	case v < -32768:
		return -32768
	}
	return int16(v)
}

// Bytes is how much speech has arrived, Seconds how long it plays for (without what trimLead took), Trimmed
// how much trimLead took, Peak the loudest sample of it as it arrived, and PlayingAt when it began to play
// (zero until the cushion first filled). Trimmed is settled by the time Started is told.
func (s *SpeechStream) Bytes() int             { return s.bytes }
func (s *SpeechStream) Seconds() float64       { return s.seconds }
func (s *SpeechStream) Trimmed() time.Duration { return s.trimmed }
func (s *SpeechStream) Peak() int              { return s.peak }
func (s *SpeechStream) PlayingAt() time.Time   { return s.playingAt }

// samplesAt is a duration as a count of samples at rate.
func samplesAt(d time.Duration, rate int) int {
	return int(d/time.Millisecond) * rate / 1000
}

// PlaySpeech fetches speech Home Assistant is serving and plays it through s as it arrives, which is
// what an announcement does (#559): an engine that makes speech sentence by sentence is heard from its
// first sentence rather than after its last. A WAVE body plays as it comes; anything else (MP3) is
// read whole and decoded first, as it always was. The tail of silence follows what played.
//
// Waiting for it to be heard is the driver's: this returns once the last of it has been queued. One
// that fails before any audio fails; one that fails part way, or stalls, has played what came and ends
// there. One canceled returns the context's error, so whatever was to follow it is not started.
func PlaySpeech(ctx context.Context, url string, s *SpeechStream, p VoiceOut) error {
	err := fetchVoice(ctx, url, speechStall, func(data []byte, rate int) { s.TakeAt(data, rate, p) })
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.Finish(p)
	if s.bytes > 0 {
		rate := s.speechRate()
		p.PlayVoiceAt(make([]int16, rate*Tail/1000), rate)
	}
	if err != nil && s.bytes > 0 {
		slog.Warn("the announcement ended early", "err", err, "bytes", s.bytes)
		return nil
	}
	if err == nil {
		slog.Info("announcement played", "samples", s.bytes/2, "rate", s.speechRate(), "peak", s.peak)
	}
	return err
}
