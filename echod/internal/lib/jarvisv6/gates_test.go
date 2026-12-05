package jarvisv6

import (
	"math/rand"
	"testing"
)

type fakeEvidence struct {
	count               int
	embedding, dialogue float32
}

func (e *fakeEvidence) score() (float32, float32, error) {
	e.count++
	return e.embedding, e.dialogue, nil
}

func observeConversation(g *conversationGate, e *fakeEvidence, verified bool) Hit {
	hit, err := g.observe(.01, .01, verified, func(int) (float32, error) { panic("idle temporal") }, e)
	if err != nil {
		panic(err)
	}
	return hit
}

func TestConversationDelayedRequirements(t *testing.T) {
	for _, weak := range []bool{false, true} {
		for _, negative := range []bool{false, true} {
			for _, laterEmbedding := range []bool{false, true} {
				for _, laterDialogue := range []bool{false, true} {
					g := newConversationGate()
					e := &fakeEvidence{embedding: 1, dialogue: 1}
					if weak {
						e.embedding = -3
					}
					if negative {
						e.dialogue = -1
					}
					initial := observeConversation(g, e, true)
					if (initial == HitPrimary) != (!weak && !negative) {
						t.Fatal("initial")
					}
					for i := 0; i < 3; i++ {
						if observeConversation(g, e, false) != HitNone {
							t.Fatal("early recheck")
						}
					}
					if laterEmbedding {
						e.embedding = 1
					} else {
						e.embedding = -4
					}
					if laterDialogue {
						e.dialogue = 1
					} else {
						e.dialogue = -1
					}
					passed := (weak || negative) && (!weak || laterEmbedding) && (!negative || laterDialogue)
					if (observeConversation(g, e, false) == HitRecheck) != passed {
						t.Fatal("recheck")
					}
					want := 1
					if weak || negative {
						want = 2
					}
					if e.count != want {
						t.Fatalf("evaluations %d want %d", e.count, want)
					}
				}
			}
		}
	}
}

func TestPhoneticReplay(t *testing.T) {
	rng := rand.New(rand.NewSource(50731))
	const n = 12000
	ph := make([]float32, n)
	logit := make([]float32, n)
	means := make([]float64, n)
	primary := make([]float64, n)
	candidates := make([]bool, n)
	expected := make([]bool, n)
	next := 0
	for i := 0; i < n; i++ {
		ph[i] = rng.Float32()*.45 + .55
		logit[i] = rng.Float32()
		primary[i] = .82
		if i%120 < 25 || i%120 == 65 {
			primary[i] = .98
		}
		if i >= 4 {
			for k := i - 4; k <= i; k++ {
				means[i] += float64(ph[k])
			}
			means[i] /= 5
			if primary[i] >= .95 && i >= next {
				candidates[i] = true
				next = i + 100
			}
		}
	}
	for i := 0; i < n; i++ {
		if candidates[i] {
			end := i
			for end < i+20 && end+1 < n && primary[end+1] >= .95 {
				end++
			}
			eligible, accepted := false, false
			for k := max(4, i-4); k <= end; k++ {
				if means[k] >= phoneticThreshold {
					eligible = true
					if logit[k] >= temporalThreshold {
						expected[max(k, i)] = true
						accepted = true
						break
					}
				}
			}
			if eligible && !accepted {
				for k := end + 1; k < n && k <= end+8; k++ {
					if primary[k] < .70 || means[k] < .60 {
						break
					}
					if logit[k] >= temporalThreshold {
						expected[k] = true
						break
					}
				}
			}
		}
	}
	gate := &phoneticGate{}
	for i := 0; i < n; i++ {
		tick := i
		actual, err := gate.observe(ph[i], primary[i], primary[i] >= .95, candidates[i], func(age int) (float32, error) { return logit[tick-age], nil })
		if err != nil {
			t.Fatal(err)
		}
		if actual != expected[i] {
			t.Fatalf("tick %d got %v want %v", i, actual, expected[i])
		}
	}
}

func TestConversationRescueReplay(t *testing.T) {
	const n = 4000
	a := make([]float64, n)
	ph := make([]float64, n)
	tm := make([]float64, n)
	rng := rand.New(rand.NewSource(422330))
	for i := 0; i < n; i++ {
		a[i] = float64(rng.Intn(13)) / 12
		ph[i] = float64(rng.Intn(15)) / 14
		tm[i] = rng.Float64()
	}
	expected := make([]bool, n)
	lastPeak, lastHit := -12, -100
	for p := 4; p+4 < n; p++ {
		local := true
		for i := p - 4; i <= p+4; i++ {
			if (i < p && a[i] >= a[p]) || (i >= p && a[i] > a[p]) {
				local = false
			}
		}
		if !local || a[p] < .65 || p-lastPeak < 12 {
			continue
		}
		lastPeak = p
		maxPh, maxTm := 0., 0.
		for i := p - 4; i <= p+4; i++ {
			maxPh = max(maxPh, ph[i])
			maxTm = max(maxTm, tm[i])
		}
		if p+4-lastHit >= 100 && a[p] >= .85 && maxPh >= .84 && maxTm >= .40 {
			expected[p+4] = true
			lastHit = p + 4
		}
	}
	g := newConversationGate()
	proof := &fakeEvidence{embedding: 3, dialogue: 1}
	accepted := 0
	for j := 0; j < n; j++ {
		k := j
		hit, err := g.observe(a[j], ph[j], false, func(age int) (float32, error) { return float32(tm[k-age]), nil }, proof)
		if err != nil {
			t.Fatal(err)
		}
		actual := hit == HitRescue
		if actual != expected[j] {
			t.Fatalf("tick %d got %v want %v", j, actual, expected[j])
		}
		if actual {
			accepted++
		}
	}
	if accepted == 0 {
		t.Fatal("no rescue replay accepted")
	}
}
