package detect

import (
	"log/slog"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/mwwfront"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// ownStopLead is the silence a clip is scored after: a model streams, and its first scores, from an
// empty window and a front end that has not heard the room yet, are not the clip's.
const ownStopLead = 500 * time.Millisecond

// ownStop is the most pcm, the device's own voice at 16 kHz (speaker.Said), scores on the stop word the
// engine listens for now, zero where that cannot be told: nothing was said, or the word is not a
// microWakeWord model. An openWakeWord one of the owner's takes a second engine and far longer to
// score, and the reply it holds up is what has to be turned down soon.
//
// It is scored on a model of its own, loaded for this and dropped after. The one listening is in the
// middle of the room's audio, and a clip fed to it would be heard there.
func ownStop(e *Engine, pcm []int16) float64 {
	m, on := e.Loaded(StopSlot)
	if !on || m.Kind != wake.KindMicroWakeWord || len(pcm) == 0 {
		return 0
	}
	began := time.Now()
	peak, err := scoreClip(m, pcm)
	if err != nil {
		slog.Warn("scoring the reply on the stop word failed", "id", m.ID, "err", err)
		return 0
	}
	slog.Debug("reply scored on the stop word", "peak", hundredths(peak), "took_ms", time.Since(began).Milliseconds())
	return peak
}

// scoreClip is the most a clip at 16 kHz scores on a microWakeWord model.
func scoreClip(m wake.Model, pcm []int16) (float64, error) {
	b := newMicroBackend(ExactFrontEnd)
	defer b.close()
	if err := b.load(m); err != nil {
		return 0, err
	}
	b.feed(make([]int16, int(ownStopLead*mwwfront.SampleRate/time.Second)))

	const frame = mwwfront.SampleRate / 50
	var peak float64
	for len(pcm) > 0 {
		n := min(frame, len(pcm))
		scores, _ := b.feed(pcm[:n])
		peak = max(peak, scores[m.ID])
		pcm = pcm[n:]
	}
	return peak, nil
}
