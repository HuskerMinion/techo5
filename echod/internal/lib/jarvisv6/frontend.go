package jarvisv6

import (
	"errors"
	"fmt"
	"math"

	"github.com/HuskerMinion/techo5/echod/internal/lib/mwwfront"
)

const (
	historySamples = 32000
	historyBlock   = 1280
	featureRows    = 68
	featureWidth   = 40
)

var errNonFinite = errors.New("jarvisv6: non-finite wake evidence")

type pcmHistory struct {
	ring    []int16
	samples int64
}

func newPCMHistory() *pcmHistory {
	return &pcmHistory{ring: make([]int16, historySamples+historyBlock)}
}
func (h *pcmHistory) reset() { clear(h.ring); h.samples = 0 }
func (h *pcmHistory) append(block []int16) {
	offset := int(h.samples % int64(len(h.ring)))
	first := min(len(block), len(h.ring)-offset)
	copy(h.ring[offset:offset+first], block[:first])
	copy(h.ring, block[first:])
	h.samples += int64(len(block))
}
func (h *pcmHistory) read(end int64) ([]int16, error) {
	if end <= 0 || end > h.samples || h.samples-end > historyBlock {
		return nil, fmt.Errorf("jarvisv6: invalid wake sample clock")
	}
	out := make([]int16, historySamples)
	count := int(min(int64(historySamples), end))
	start := int((end - int64(count)) % int64(len(h.ring)))
	first := min(count, len(h.ring)-start)
	copy(out[historySamples-count:], h.ring[start:start+first])
	copy(out[historySamples-count+first:], h.ring[:count-first])
	return out, nil
}

type featureFront struct {
	frontend *mwwfront.Frontend
	buffer   []int16
	rows     []float32
	filled   int
	count    int64
}

func newFeatureFront() *featureFront {
	return &featureFront{frontend: mwwfront.New(20), rows: make([]float32, featureRows*featureWidth)}
}
func (f *featureFront) reset() {
	f.frontend.Reset()
	f.buffer = nil
	clear(f.rows)
	f.filled = 0
	f.count = 0
}
func (f *featureFront) input(age int) []float32 {
	start := (8 - age) * featureWidth
	return f.rows[start : start+60*featureWidth]
}

func (f *featureFront) process(block []int16) []int64 {
	f.buffer = append(f.buffer, block...)
	var ends []int64
	for len(f.buffer) >= f.frontend.WindowSamples() {
		raw := f.frontend.ProcessFrame(f.buffer[:f.frontend.WindowSamples()])
		copy(f.rows, f.rows[featureWidth:])
		for i, value := range raw {
			f.rows[(featureRows-1)*featureWidth+i] = float32(value) * .0390625
		}
		if f.filled < 60 {
			f.filled++
		}
		f.count++
		ends = append(ends, 480+320*(f.count-1))
		f.buffer = f.buffer[f.frontend.StepSamples():]
	}
	return ends
}

// checkFrontend compares the Go port with the V6 Android native frontend's own taps.
func checkFrontend() error {
	front := newFeatureFront()
	pcm := make([]int16, 1280)
	for i := range pcm {
		pcm[i] = int16((i*113)%4001 - 2000)
	}
	if got := len(front.process(pcm)); got != 3 {
		return fmt.Errorf("jarvisv6: frontend returned %d rows", got)
	}
	taps := []int{0, 16, 39, 40, 56, 79, 80, 96, 119}
	expected := []float32{24.02344, 25.31250, 23.04688, 22.81250, 23.71094, 21.25, 21.99219, 22.73438, 20.11719}
	for i, tap := range taps {
		value := front.rows[(featureRows-3)*featureWidth+tap]
		if math.Abs(float64(value-expected[i])) > .12 {
			return fmt.Errorf("jarvisv6: frontend tap %d got %f, want %f", tap, value, expected[i])
		}
	}
	return nil
}
