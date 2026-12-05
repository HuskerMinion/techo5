package detect

import (
	"log/slog"
	"path/filepath"

	"github.com/HuskerMinion/techo5/echod/internal/lib/jarvisv6"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// jarvisV6Backend is the Italian multi-model V6 pipeline. It shares TECHO5's
// microphone/frontend path, not the generic OpenWakeWord Jarvis classifier.
type jarvisV6Backend struct {
	detector *jarvisv6.Detector
	id       string
	score    float64
	gone     []string
}

func (b *jarvisV6Backend) load(m wake.Model) error {
	detector, err := jarvisv6.New(filepath.Dir(m.Path))
	if err != nil {
		return err
	}
	b.detector, b.id = detector, m.ID
	return nil
}

func (b *jarvisV6Backend) unload(id string) {
	if id == b.id {
		b.detector = nil
		b.id = ""
		b.score = 0
	}
}

func (b *jarvisV6Backend) feed(frame []int16) (map[string]float64, bool) {
	if b.detector == nil {
		return nil, false
	}
	score, hit, ready, err := b.detector.Process(frame)
	if err != nil {
		id := b.id
		slog.Error("V6 wake word dropped: inference failed", "id", id, "err", err)
		b.unload(id)
		b.gone = append(b.gone, id)
		return nil, false
	}
	if !ready {
		return nil, false
	}
	if hit != jarvisv6.HitNone {
		score = 1
		slog.Info("V6 wake accepted", "id", b.id, "path", hit)
	}
	b.score = score
	return map[string]float64{b.id: score}, true
}

func (b *jarvisV6Backend) failed() []string {
	gone := b.gone
	b.gone = nil
	return gone
}

func (b *jarvisV6Backend) close() { b.detector = nil; b.id = ""; b.score = 0 }
