package asp

import "fmt"

// Linked is a tuning applied to several channels that share one set of dynamics, as the vendor's
// MBCL runs them (vendordyn.go): every band's compressor and limiter, and the full-band limiter, keep
// one gain for all the channels. Each channel keeps its own filters (the listener's control, the FIR,
// the parametric EQ) and their history.
//
// Separate Chains, one per channel, are what the speaker builds where a board plays its drivers apart:
// their gains move on their own, so a loud left channel does not take the right down with it. That is
// a design of ours; the vendor's links them. Linked is the vendor's, for a set with its dynamics.
type Linked struct {
	chains []*Chain
	dyn    linkedDynamics
	block  int
}

// linkedDynamics is dynamics over several channels at once: the vendor's MBCL (vendordyn.go) or the
// Echo Dot 5th gen's block limiters (blocklim.go).
type linkedDynamics interface {
	processN(xs [][]float32)
	reset()
	delay(block int) int
}

// Linked builds the processing state for channels streams of the given block size, processed together.
// Only a set with the vendor's dynamics (Set.VendorDynamics) has them to share.
func (t *Tuning) Linked(block, channels int) (*Linked, error) {
	if !t.set.VendorDynamics {
		return nil, fmt.Errorf("asp: the %s tuning has no linked dynamics", t.set.Name)
	}
	l := &Linked{block: block}
	for range channels {
		c, err := t.Chain(block)
		if err != nil {
			return nil, err
		}
		l.chains = append(l.chains, c)
	}
	if t.set.IIR != "" {
		l.dyn = newBlockDyn(t.limits, Rate, channels, block)
		return l, nil
	}
	d, err := newVendorMBCLN(t.mbcl, Rate, block, channels)
	if err != nil {
		return nil, err
	}
	l.dyn = d
	return l, nil
}

// Delay is how many samples late the channels come out (Chain.Delay).
func (l *Linked) Delay() int { return l.dyn.delay(l.block) + l.chains[0].tuning.firPeak() }

// Process applies the tuning to one block of every channel in place, each as long as the block size.
func (l *Linked) Process(xs [][]float32) {
	for i, c := range l.chains {
		c.front(xs[i])
	}
	l.dyn.processN(xs)
	for i, c := range l.chains {
		c.trimOut(xs[i])
	}
}

// Volume tells every channel's filters what fraction of full volume is playing (Chain.Volume), and
// the shared limiters their ceiling where the volume sets one.
func (l *Linked) Volume(of float64) {
	for _, c := range l.chains {
		c.Volume(of)
	}
	if d, ok := l.dyn.(ceilinged); ok && len(l.chains) > 0 {
		d.volume(l.chains[0].bucket)
	}
}

// Throttle tells the shared limiters how hot the unit is (Chain.Throttle).
func (l *Linked) Throttle(state int) {
	if d, ok := l.dyn.(ceilinged); ok {
		d.throttle(state)
	}
}

// SetTone sets the listener's control on every channel (Chain.SetTone).
func (l *Linked) SetTone(t Tone) {
	for _, c := range l.chains {
		c.SetTone(t)
	}
}

// Reset starts every channel's filters and the shared dynamics again (Chain.Reset).
func (l *Linked) Reset() {
	for _, c := range l.chains {
		c.Reset()
	}
	l.dyn.reset()
}
