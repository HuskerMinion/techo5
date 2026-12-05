// Package jarvisv6 implements the Italian V6 Jarvis wake-word pipeline.
package jarvisv6

import (
	"math"
	"slices"
)

const (
	phoneticThreshold = 0.8581489350995123
	temporalThreshold = 0.4716175452972742
	conversationFloor = -3.3074242749500207
)

type temporalFunc func(age int) (float32, error)

type phoneticGate struct {
	scores                          [5]float32
	means                           [5]float64
	filled, originalLeft, graceLeft int
	hadEligible                     bool
}

func (g *phoneticGate) reset()              { *g = phoneticGate{} }
func (g *phoneticGate) latestMean() float64 { return g.means[4] }

func (g *phoneticGate) observe(score float32, primaryMean float64, above, candidate bool, temporal temporalFunc) (bool, error) {
	copy(g.scores[:], g.scores[1:])
	g.scores[4] = score
	if g.filled < 5 {
		g.filled++
	}
	if g.filled < 5 {
		return false, nil
	}
	sum := float32(0)
	for _, value := range g.scores {
		sum += value
	}
	copy(g.means[:], g.means[1:])
	g.means[4] = float64(sum / 5)
	if candidate {
		g.originalLeft, g.graceLeft, g.hadEligible = 21, 0, false
	}
	if g.originalLeft > 0 && above {
		g.originalLeft--
		start := 0
		if candidate {
			start = 4
		}
		for age := start; age >= 0; age-- {
			if g.means[4-age] >= phoneticThreshold {
				g.hadEligible = true
				value, err := temporal(age)
				if err != nil {
					return false, err
				}
				if value >= temporalThreshold {
					g.originalLeft, g.graceLeft = 0, 0
					return true, nil
				}
			}
		}
		if g.originalLeft == 0 && g.hadEligible {
			g.graceLeft = 8
		}
		return false, nil
	}
	if g.originalLeft > 0 {
		g.originalLeft = 0
		if g.hadEligible {
			g.graceLeft = 8
		}
	}
	if g.graceLeft == 0 {
		return false, nil
	}
	g.graceLeft--
	if !(primaryMean >= .70 && g.means[4] >= .60) {
		g.graceLeft = 0
		return false, nil
	}
	value, err := temporal(0)
	if err != nil {
		return false, err
	}
	if value < temporalThreshold {
		return false, nil
	}
	g.graceLeft = 0
	return true, nil
}

// Hit is the V6 path that accepted the wake.
type Hit int

const (
	HitNone Hit = iota
	HitPrimary
	HitRecheck
	HitRescue
)

type evidence interface {
	score() (embedding, dialogue float32, err error)
}

type conversationGate struct {
	primary, phonetic                [9]float64
	size                             int
	tick, lastPeak, lastHit, retryAt int64
	needsEmbedding, needsDialogue    bool
}

func newConversationGate() *conversationGate {
	g := &conversationGate{}
	g.reset()
	return g
}
func (g *conversationGate) reset() {
	g.size = 0
	g.tick, g.lastPeak, g.lastHit, g.retryAt = -1, -12, -100, -1
	g.needsEmbedding, g.needsDialogue = false, false
	g.primary = [9]float64{}
	g.phonetic = [9]float64{}
}

func (g *conversationGate) rescue(primaryMean, phoneticMean float64, temporal temporalFunc) (bool, error) {
	copy(g.primary[:], g.primary[1:])
	copy(g.phonetic[:], g.phonetic[1:])
	g.primary[8], g.phonetic[8] = primaryMean, phoneticMean
	if g.size < 9 {
		g.size++
	}
	if g.size < 9 || g.primary[4] < .65 || g.tick-4-g.lastPeak < 12 {
		return false, nil
	}
	for i := 0; i < 9; i++ {
		if (i < 4 && g.primary[i] >= g.primary[4]) || (i >= 4 && g.primary[i] > g.primary[4]) {
			return false, nil
		}
	}
	g.lastPeak = g.tick - 4
	if g.primary[4] < .85 || g.tick-g.lastHit < 100 {
		return false, nil
	}
	if !slices.ContainsFunc(g.phonetic[:], func(value float64) bool { return value >= .84 }) {
		return false, nil
	}
	for age := 0; age < 9; age++ {
		value, err := temporal(age)
		if err != nil {
			return false, err
		}
		if value >= .40 {
			return true, nil
		}
	}
	return false, nil
}

func (g *conversationGate) observe(primaryMean, phoneticMean float64, verified bool, temporal temporalFunc, proof evidence) (Hit, error) {
	g.tick++
	recovery, err := g.rescue(primaryMean, phoneticMean, temporal)
	if err != nil {
		return HitNone, err
	}
	if g.tick-g.lastHit < 100 || (!verified && !recovery && g.retryAt != g.tick) {
		return HitNone, nil
	}
	embedding, dialogue, err := proof.score()
	if err != nil {
		return HitNone, err
	}
	if math.IsNaN(float64(embedding)) || math.IsInf(float64(embedding), 0) || math.IsNaN(float64(dialogue)) || math.IsInf(float64(dialogue), 0) {
		return HitNone, errNonFinite
	}
	hit := HitNone
	if g.retryAt == g.tick {
		g.retryAt = -1
		if (!g.needsEmbedding || embedding >= conversationFloor) && (!g.needsDialogue || dialogue >= 0) {
			hit = HitRecheck
		}
	}
	if verified && embedding >= conversationFloor {
		g.needsEmbedding = float64(embedding) < conversationFloor+math.Log(2)
		g.needsDialogue = dialogue < 0
		if !g.needsEmbedding && !g.needsDialogue {
			hit = HitPrimary
		} else {
			g.retryAt = g.tick + 4
		}
	}
	if hit == HitNone && recovery && embedding >= 2.40 {
		hit = HitRescue
	}
	if hit != HitNone {
		g.retryAt = -1
		g.lastHit = g.tick
	}
	return hit, nil
}
