package mic

import (
	"sync"
	"time"
)

// History is how much recent audio a turn sends before its live frames. Detection can only fire
// once the wake word has been spoken, and speech runs straight on into the request, so without this
// the first syllables of "turn on the kitchen light" are gone before anything is streaming.
//
// It is a compromise in both directions: too little and the first word of the request is missing,
// too much and the tail of the wake word is transcribed as part of the request, which can stop it
// matching an intent.
const History = 250 * time.Millisecond

// Confirming is how much a wake the device was not sure of sends ahead of it when Home Assistant is asked
// to confirm it: the whole word and what led up to it, which is what a wake word engine needs to hear to
// score the word at all.
const Confirming = 2 * time.Second

// ConfirmHistory is how far before the device's own candidate score a turn confirmed by Home Assistant
// reaches (#832): a wake word heard faintly enough to stay under the device's threshold can peak on Home
// Assistant's engine late in the two seconds openWatch sent it, after the first words of the request
// ("turn off...") were already spoken, and 250 ms before the local ask left those words in the wake word
// stage instead of speech-to-text. Kept inside Confirming, and clamped to when the device last made a
// sound or lent the microphones out.
const ConfirmHistory = 1750 * time.Millisecond

// CandidateFor is the longest an utterance stays a wake word candidate before detect asks about it
// anyway (detect's CandidateFor, which is this). Here so voice, which detect imports, can read it too.
const CandidateFor = 600 * time.Millisecond

// Held is how far back a turn can reach after a wake word held back while another device asked Home
// Assistant about one it was not sure of (feature/nearest, #685, #832), or while Home Assistant took its
// time to confirm one this device was not sure of (#795): the pre-ask audio, the word, the wait, and the
// request said straight after the word.
//
// The longest such wait is the candidate settling (CandidateFor, 0.6 s), Home Assistant's
// engine starting and hearing it (voice's confirmStartFor and confirmFor, 2 s and 3 s) and the devices
// deciding which answers (voice's decideMost, 2.5 s), and the turn then reaches ConfirmHistory before the
// candidate: 9.85 s. At four seconds a confirm that came late lost the lead-in and then the first words
// of the request. The ring is 16 kHz mono int16, 32 KB a second, and there is one (the one Source), so
// ten seconds costs 320 KB, 192 KB more than four did, which a Dot's 512 MB does not notice.
const Held = 10 * time.Second

// The ring holds the longest of these, whatever is being sent of it.
const historySamples = int(Held/time.Second) * Rate

// history is a ring of the most recently captured mono samples.
type history struct {
	mu     sync.Mutex
	buf    [historySamples]int16
	at     int
	filled bool
	// total is the monotonic count of mono samples written to the ring since startup.
	total uint64
}

func (h *history) add(frame []int16) uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()

	pos := h.total
	for _, s := range frame {
		h.buf[h.at] = s
		h.at++
		if h.at == len(h.buf) {
			h.at, h.filled = 0, true
		}
	}
	h.total += uint64(len(frame))
	return pos
}

func (h *history) totalSamples() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.total
}

func (h *history) buffered() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.filled {
		return len(h.buf)
	}
	return h.at
}

// fromSample returns the samples currently held in the ring starting at max(fromSample, oldest)
// through the latest written sample. It returns the copied samples along with the actual start and
// end monotonic sample positions.
func (h *history) fromSample(fromSample uint64) ([]int16, uint64, uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()

	end := h.total
	have := uint64(len(h.buf))
	if !h.filled {
		have = uint64(h.at)
	}
	oldest := end - have
	if fromSample >= end {
		return nil, end, end
	}
	start := max(fromSample, oldest)
	want := int(end - start)
	out := make([]int16, 0, want)
	idx := h.at - want
	if idx < 0 {
		idx += len(h.buf)
	}
	for i := range want {
		out = append(out, h.buf[(idx+i)%len(h.buf)])
	}
	return out, start, end
}

// recent returns up to d of the most recent audio, oldest first.
func (h *history) recent(d time.Duration) []int16 {
	want := int(d/time.Millisecond) * Rate / 1000

	h.mu.Lock()
	defer h.mu.Unlock()

	have := len(h.buf)
	if !h.filled {
		have = h.at
	}
	want = min(want, have)

	out := make([]int16, 0, want)
	// Walk back from the write position, wrapping, then hand it over oldest first.
	start := h.at - want
	if start < 0 {
		start += len(h.buf)
	}
	for i := range want {
		out = append(out, h.buf[(start+i)%len(h.buf)])
	}
	return out
}

// StampedFrame is one captured mono frame paired with the monotonic sample position of its first
// sample in the history ring and the wall-clock time it was published. Add-on wake word detection
// maps mic.sock sequence numbers onto these positions so a reported wake slices the exact PCM boundary.
type StampedFrame struct {
	Samples   []int16
	SamplePos uint64
	At        time.Time
}

func (s *Source) remember(frame []int16) uint64 { return s.history.add(frame) }

// TotalSamples returns the monotonic count of mono samples published into the history ring so far.
func (s *Source) TotalSamples() uint64 { return s.history.totalSamples() }

// Buffered returns how many mono samples are currently held in the history ring.
func (s *Source) Buffered() int { return s.history.buffered() }

// Recent returns up to d of the audio captured before now, oldest first. A turn sends this ahead of
// its live frames so the speech that ran on from the wake word is not lost.
func (s *Source) Recent(d time.Duration) []int16 { return s.history.recent(d) }

// ListenHistory subscribes and copies up to d of recent audio at the same capture
// boundary. The first live frame follows the history without a gap or overlap.
// Live delivery has the same bounded queue and drop policy as Listen.
func (s *Source) ListenHistory(name string, d time.Duration) (<-chan []int16, []int16, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	frames, unlisten := s.listenLocked(name)
	var pre []int16
	if d > 0 {
		pre = s.Recent(d)
	}
	return frames, pre, unlisten
}

// ListenFromSample subscribes and copies the history held in the ring from fromSample up to the
// current capture boundary, atomically with the live subscription so the first live frame follows
// endSample without a gap or overlap. If fromSample has already been evicted, startSample is clamped
// to the oldest sample still held; if fromSample is at or past the boundary, pre is nil and
// startSample equals endSample.
func (s *Source) ListenFromSample(name string, fromSample uint64) (<-chan []int16, []int16, uint64, uint64, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	frames, unlisten := s.listenLocked(name)
	pre, start, end := s.history.fromSample(fromSample)
	return frames, pre, start, end, unlisten
}
