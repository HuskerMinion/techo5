package detect

import (
	"fmt"

	"github.com/zserge/microwakeword"

	"github.com/HuskerMinion/techo5/echod/internal/lib/mwwfront"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// Detector is one microWakeWord model on the feature front end the daemon would run it on, for the
// tools that score a wake word outside the engine (echod tools wake). Unlike the engine it fires on a
// cutoff fixed when it is made. Not safe for concurrent use.
type Detector struct {
	det   *microwakeword.Detector
	front *microFront // nil: the detector's own front end, zserge's
}

// NewDetector loads a model for a tool, on the front end the daemon would run it on (exactFor), firing
// at cutoff. The cutoff is the caller's because a model carries none: the daemon's is the owner's, kept
// per wake word slot (wake.load leaves probability_cutoff out), and a detector made with none fires on
// every frame. A model the daemon would refuse (wake.CheckMicro) is refused here too, so a tool says why
// instead of running it and scoring nothing (#768), and a model of another engine is refused by name:
// the daemon runs openWakeWord, but its front end is not this one and a tool's figures (the sliding
// window, the feature front end, the time per 20 ms frame) are microWakeWord's.
func NewDetector(m wake.Model, cutoff float64) (*Detector, error) {
	if m.Kind != "" && m.Kind != wake.KindMicroWakeWord {
		return nil, fmt.Errorf("%s (%q) is %s model, and this tool scores microWakeWord models only",
			m.ID, m.Phrase, EngineName(m.Kind))
	}
	if m.Path != "" {
		if err := wake.CheckMicro(m.Path); err != nil {
			return nil, err
		}
	}
	cfg := m.Config
	cfg.ProbabilityCutoff = cutoff
	det, err := microwakeword.NewDetector(cfg)
	if err != nil {
		return nil, err
	}
	d := &Detector{det: det}
	if exactFor(m, ExactFrontEnd) {
		d.front = newMicroBackend(true).front(frontKey{mwwfront.StepMs(m.Config.FeaturesStepMs), true})
	}
	return d, nil
}

// EngineName is how a tool names the engine that runs a kind of model, with its article: "a
// microWakeWord", "an openWakeWord", "an add-on's".
func EngineName(k wake.Kind) string {
	switch k {
	case wake.KindOpenWakeWord:
		return "an openWakeWord"
	case wake.KindAddon:
		return "an add-on's"
	case wake.KindVendor:
		return "Amazon's"
	}
	return "a microWakeWord"
}

// ProcessAudio feeds samples and reports whether the score reached the cutoff on any of them.
func (d *Detector) ProcessAudio(samples []int16) bool {
	if d.front == nil {
		return d.det.ProcessAudio(samples)
	}
	f, hit := d.front, false
	f.buf = append(f.buf, samples...)
	for len(f.buf) >= f.window {
		if d.det.ProcessFeatures([][]int8{features(f.fe.ProcessFrame(f.buf[:f.window]))}) {
			hit = true
		}
		f.buf = f.buf[f.step:]
	}
	return hit
}

// Err is why the last inference failed, nil when it ran.
func (d *Detector) Err() error { return d.det.Err() }

// SlidingAverage is the model's score: see microwakeword.Detector.
func (d *Detector) SlidingAverage() float64 { return d.det.SlidingAverage() }

// FrontEnd names the feature front end ExactFrontEnd picks, for a tool's output.
func FrontEnd(m wake.Model) string {
	if exactFor(m, ExactFrontEnd) {
		return "exact (mwwfront)"
	}
	return "approximate (zserge audiofrontend)"
}
