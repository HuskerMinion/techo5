package led

// adaptive is the brightness that the light in the room asks for. While it is on, it scales every frame
// written to the ring, and quiet hours do not dim the ring a second time.
type adaptive struct {
	on    bool
	level float64

	// exempt is set while the ring shows content with a brightness of its own (Content.OwnBrightness).
	exempt bool

	// drawn is the frame as it was asked for, before scaling, so a new level can be applied to a still frame.
	drawn []byte
}

// apply scales a frame to the level, and keeps every lit segment lit.
func (a adaptive) apply(frame []byte) []byte {
	if !a.on || a.exempt || a.level >= 1 {
		return frame
	}
	scaled := make([]byte, len(frame))
	for at := 0; at+2 < len(frame); at += 3 {
		color := Color{R: frame[at], G: frame[at+1], B: frame[at+2]}
		if color == (Color{}) {
			continue
		}
		dimmed := dimLit(color, a.level)
		scaled[at], scaled[at+1], scaled[at+2] = dimmed.R, dimmed.G, dimmed.B
	}
	return scaled
}

// SetAdaptive turns adaptive brightness on at a level from 0 to 1, or off, and redraws what the ring shows.
func (r *Ring) SetAdaptive(on bool, level float64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.adaptive.on, r.adaptive.level = on, level
	if r.adaptive.drawn == nil {
		return nil
	}
	return r.write(r.adaptive.apply(r.adaptive.drawn))
}

func (r *Ring) isAdaptive() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.adaptive.on
}

// setExempt is for the next frame: a new level does not redraw the one before it.
func (r *Ring) setExempt(exempt bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.adaptive.exempt != exempt {
		r.adaptive.exempt, r.adaptive.drawn = exempt, nil
	}
}

// SetAdaptive is the ring's.
func (d *Driver) SetAdaptive(on bool, level float64) error { return d.ring.SetAdaptive(on, level) }

// Adaptive reports whether adaptive brightness is on. A color is then given at full brightness.
func (d *Driver) Adaptive() bool { return d.ring.isAdaptive() }
