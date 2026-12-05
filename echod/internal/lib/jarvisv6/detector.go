package jarvisv6

import (
	"fmt"
	"math"
	"os"
	"path/filepath"

	"github.com/HuskerMinion/techo5/echod/internal/lib/tflite"
)

const primaryThreshold = .70

type network struct {
	in      *tflite.Interpreter
	shape   []int
	outputs int
}

func loadNetwork(dir, name string, shape []int, outputs int) (*network, error) {
	raw, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	model, err := tflite.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	interpreter, err := tflite.New(model)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	interpreter.ResizeInput(0, shape)
	if interpreter.Input(0).Type != tflite.Float32 || interpreter.Output(0).Type != tflite.Float32 {
		return nil, fmt.Errorf("%s: V6 requires float32 tensors", name)
	}
	// Dynamic models expose only their initial output allocation here; run
	// validates the real shape after every Invoke.
	return &network{in: interpreter, shape: shape, outputs: outputs}, nil
}

func (n *network) run(input []float32) ([]float32, error) {
	if len(input) != len(n.in.Input(0).F32) {
		return nil, fmt.Errorf("V6 input length %d, want %d", len(input), len(n.in.Input(0).F32))
	}
	n.in.ResizeInput(0, n.shape)
	copy(n.in.Input(0).F32, input)
	if err := n.in.Invoke(); err != nil {
		return nil, err
	}
	output := n.in.Output(0).F32
	if len(output) != n.outputs {
		return nil, fmt.Errorf("V6 output length %d, want %d", len(output), n.outputs)
	}
	return append([]float32(nil), output...), nil
}

type conversationVerifier struct {
	mel, embedding, head *network
	history              *pcmHistory
	end                  int64
}

func (v *conversationVerifier) score() (float32, float32, error) {
	window, err := v.history.read(v.end)
	if err != nil {
		return 0, 0, err
	}
	return inferConversation(v.mel, v.embedding, v.head, window)
}

func inferConversation(mel, embedding, head *network, window []int16) (float32, float32, error) {
	if len(window) != historySamples {
		return 0, 0, fmt.Errorf("V6 conversation window is %d samples", len(window))
	}
	sum := 0.0
	for i := 16000; i < 32000; i++ {
		sum += float64(window[i]) * float64(window[i])
	}
	gain := float32(max(.25, min(6., 1300./max(1., math.Sqrt(sum/16000.)))))
	input := make([]float32, 32480)
	for i, sample := range window {
		input[480+i] = float32(sample) * gain
	}
	spectrum, err := mel.run(input)
	if err != nil {
		return 0, 0, err
	}
	if len(spectrum) != 200*32 {
		return 0, 0, fmt.Errorf("V6 mel output is %d values", len(spectrum))
	}
	for i := range spectrum {
		spectrum[i] = spectrum[i]/10 + 2
	}
	windows := make([]float32, 6*76*32)
	at := 0
	for end := 200; end >= 160; end -= 8 {
		start := (end - 76) * 32
		at += copy(windows[at:], spectrum[start:start+76*32])
	}
	features, err := embedding.run(windows)
	if err != nil {
		return 0, 0, err
	}
	if len(features) != 6*96 {
		return 0, 0, fmt.Errorf("V6 embedding output is %d values", len(features))
	}
	scores, err := head.run(features)
	if err != nil {
		return 0, 0, err
	}
	return scores[0], scores[1], nil
}

// Detector is one Italian V6 streaming wake-word pipeline. Process is not
// concurrent-safe; TECHO5's wake backend supplies ordered microphone frames.
type Detector struct {
	primary, phonetic, temporal  *network
	mel, embedding, conversation *network
	front                        *featureFront
	history                      *pcmHistory
	proof                        *conversationVerifier
	phoneticGate                 phoneticGate
	conversationGate             *conversationGate
	recent                       [5]float32
	scores                       int
	lastCandidate                int64
}

func New(dir string) (*Detector, error) {
	if err := checkFrontend(); err != nil {
		return nil, err
	}
	primary, err := loadNetwork(dir, "micro_music_v2.tflite", []int{1, 60, 40}, 1)
	if err != nil {
		return nil, err
	}
	phonetic, err := loadNetwork(dir, "phonetic_v3.tflite", []int{1, 60, 40}, 1)
	if err != nil {
		return nil, err
	}
	temporal, err := loadNetwork(dir, "temporal_v1.tflite", []int{1, 60, 40}, 2)
	if err != nil {
		return nil, err
	}
	mel, err := loadNetwork(dir, "melspectrogram.tflite", []int{1, 32480}, 200*32)
	if err != nil {
		return nil, err
	}
	embedding, err := loadNetwork(dir, "embedding_model.tflite", []int{6, 76, 32, 1}, 6*96)
	if err != nil {
		return nil, err
	}
	conversation, err := loadNetwork(dir, "conversation_v6.tflite", []int{1, 6, 96}, 2)
	if err != nil {
		return nil, err
	}
	d := &Detector{primary: primary, phonetic: phonetic, temporal: temporal, mel: mel, embedding: embedding,
		conversation: conversation, front: newFeatureFront(), history: newPCMHistory(), lastCandidate: -100}
	d.conversationGate = newConversationGate()
	d.proof = &conversationVerifier{mel: mel, embedding: embedding, head: conversation, history: d.history}
	if err := d.selfCheck(); err != nil {
		return nil, err
	}
	return d, nil
}

func (d *Detector) selfCheck() error {
	// The primary and phonetic graphs still run on silence during a real warm-up.
	if _, err := d.primary.run(make([]float32, 60*40)); err != nil {
		return fmt.Errorf("primary self-check: %w", err)
	}
	if _, err := d.phonetic.run(make([]float32, 60*40)); err != nil {
		return fmt.Errorf("phonetic self-check: %w", err)
	}
	fixed := make([]float32, 60*40)
	for i := range fixed {
		fixed[i] = float32((i*17)%97) * .25
	}
	output, err := d.temporal.run(fixed)
	if err != nil {
		return fmt.Errorf("temporal self-check: %w", err)
	}
	if math.Abs(float64(output[0]+1.9699099)) > .003 || math.Abs(float64(output[1]-.03781243)) > .001 {
		return fmt.Errorf("temporal self-check: got %v", output)
	}
	window := make([]int16, historySamples)
	for i := range window {
		window[i] = int16((i*113)%4001 - 2000)
	}
	embedding, dialogue, err := inferConversation(d.mel, d.embedding, d.conversation, window)
	if err != nil {
		return fmt.Errorf("conversation self-check: %w", err)
	}
	if math.Abs(float64(embedding)+3.266481) > .02 || math.Abs(float64(dialogue)-7.406584) > .08 {
		return fmt.Errorf("conversation self-check: embedding=%f dialogue=%f", embedding, dialogue)
	}
	return nil
}

func (d *Detector) temporalAt(age int) (float32, error) {
	output, err := d.temporal.run(d.front.input(age))
	if err != nil {
		return 0, err
	}
	return output[0], nil
}

// Process consumes ordered PCM and returns the primary mean, a V6 hit and whether
// the primary window is ready. A hit has a score of one for TECHO5's outer
// threshold/peak handling; all other scores are the actual primary mean.
func (d *Detector) Process(frame []int16) (float64, Hit, bool, error) {
	d.history.append(frame)
	ends := d.front.process(frame)
	ready := false
	latest := float64(0)
	accepted := HitNone
	for _, end := range ends {
		if d.front.filled < 60 {
			continue
		}
		primary, err := d.primary.run(d.front.input(0))
		if err != nil {
			return 0, HitNone, ready, err
		}
		copy(d.recent[:], d.recent[1:])
		d.recent[4] = primary[0]
		if d.scores < 5 {
			d.scores++
		}
		ready = true
		sum := float32(0)
		for _, score := range d.recent {
			sum += score
		}
		mean := float64(sum / 5)
		latest = mean
		if d.scores < 5 {
			continue
		}
		above := mean >= primaryThreshold
		tick := d.front.count - 64
		candidate := above && tick-d.lastCandidate >= 100
		if candidate {
			d.lastCandidate = tick
		}
		phonetic, err := d.phonetic.run(d.front.input(0))
		if err != nil {
			return 0, HitNone, true, err
		}
		verified, err := d.phoneticGate.observe(phonetic[0], mean, above, candidate, d.temporalAt)
		if err != nil {
			return 0, HitNone, true, err
		}
		d.proof.end = end
		hit, err := d.conversationGate.observe(mean, d.phoneticGate.latestMean(), verified, d.temporalAt, d.proof)
		if err != nil {
			return 0, HitNone, true, err
		}
		if hit != HitNone {
			accepted = hit
			latest = 1
		}
	}
	return latest, accepted, ready, nil
}
