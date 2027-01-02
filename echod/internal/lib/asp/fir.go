package asp

import "github.com/HuskerMinion/techo5/echod/internal/lib/fft"

// fir convolves with the tuning filter by overlap-save: each block is transformed together with the
// samples before it, so the block that comes out is the exact convolution of the block that went in.
// Nothing is buffered ahead, and the filter is minimum phase — its largest tap is its first — so this
// costs the playback path no latency.
type fir struct {
	f *fft.FFT

	// hs holds every bucket's filter, already transformed; h is the one in use. The overlap-save
	// tail is input history rather than filtered output, so changing which filter is used mid-stream
	// is clean and costs nothing.
	hs   [][]complex64
	h    []complex64
	work []complex64

	tail  []float32
	block int

	// A change of filter fades in, where the set asks for it (Set.FadeFrames): the vendor's chain
	// blends the old filter into the new one over that many of its frames of fadeFrame samples, a step
	// of 1/fadeFrames per frame, rather than switching at once. from is the filter faded from (the
	// blend that was playing when the change came, so a change during a fade carries on from where
	// that one had got to), done the samples played since the change, and fading whether a fade is
	// running. settled is false until the first filter is chosen, which is taken at once, as the
	// vendor's chain loads its first filter without a fade.
	fadeFrames, fadeFrame int
	from, other           []complex64
	done                  int
	fading, settled       bool

	// part, for any block of two samples or more, convolves in partitions instead (partitioned.go): the
	// same output, at a fraction of the work. The fields above then hold only the fade's state.
	part *partitioned
}

// newFIR sizes the transform for filters of len(taps[0]) against blocks of block samples, and
// transforms each of them once. The transform has to hold one block plus the filter's overlap,
// rounded up to a power of two.
func newFIR(filters [][]float32, block int) *fir {
	if block >= 2 {
		return &fir{block: block, part: newPartitioned(filters, block)}
	}
	return newPlainFIR(filters, block)
}

// newPlainFIR is the overlap-save of one transform per block, for a block of one sample, and to check the
// partitioned one against.
func newPlainFIR(filters [][]float32, block int) *fir {
	n := 1
	for n < block+len(filters[0])-1 {
		n <<= 1
	}

	f := &fir{
		f:     fft.New(n),
		work:  make([]complex64, n),
		tail:  make([]float32, n-block),
		block: block,
	}
	for _, taps := range filters {
		h := make([]complex64, n)
		for i, t := range taps {
			h[i] = complex(t, 0)
		}
		f.f.Forward(h)
		f.hs = append(f.hs, h)
	}
	f.h = f.hs[len(f.hs)-1] // the loudest bucket until something says otherwise
	return f
}

// fade turns on the vendor's cross-fade between filters: frames steps of frame samples each.
func (f *fir) fade(frames, frame int) {
	if frames <= 0 || frame <= 0 {
		return
	}
	if f.part != nil {
		if len(f.part.hs) < 2 {
			return
		}
		f.fadeFrames, f.fadeFrame = frames, frame
		f.part.fadeOn()
		return
	}
	if len(f.hs) < 2 {
		return
	}
	f.fadeFrames, f.fadeFrame = frames, frame
	f.from = make([]complex64, len(f.work))
	f.other = make([]complex64, len(f.work))
}

// weight is the share of the new filter in a sample played done samples after a change: 0 for the
// whole of the first frame, k/frames in frame k, and the new filter alone from frame frames on.
func (f *fir) weight(done int) float32 {
	k := done / f.fadeFrame
	if k >= f.fadeFrames {
		return 1
	}
	return float32(k) / float32(f.fadeFrames)
}

// use picks which bucket's filter the next blocks are convolved with. Where the set fades, every
// call starts a fade, even to the filter already playing: the vendor's chain sets its filter again on
// every change of volume, and a fade restarted from where it had got to is what it then plays. So it
// is called on a change of volume, not on every block (Chain.Volume).
func (f *fir) use(i int) {
	if f.part != nil {
		if i < 0 || i >= len(f.part.hs) {
			return
		}
		if f.fadeFrames == 0 || !f.settled {
			f.part.take(i)
			f.settled, f.fading = true, false
			return
		}
		f.part.fadeFrom(f.fading, f.weight(f.done))
		f.part.take(i)
		f.done, f.fading = 0, true
		return
	}
	if i < 0 || i >= len(f.hs) {
		return
	}
	if f.fadeFrames == 0 || !f.settled {
		f.h, f.settled, f.fading = f.hs[i], true, false
		return
	}
	// Fade from what is playing now: the old filter, or the blend a running fade has reached.
	if f.fading {
		w := complex(f.weight(f.done), 0)
		for k := range f.from {
			f.from[k] = (1-w)*f.from[k] + w*f.h[k]
		}
	} else {
		copy(f.from, f.h)
	}
	f.h, f.done, f.fading = f.hs[i], 0, true
}

func (f *fir) reset() {
	if f.part != nil {
		f.part.reset()
	}
	clear(f.tail)
	if f.fading {
		f.fading, f.done = false, 0
	}
}

// process filters one block in place.
func (f *fir) process(x []float32) {
	if len(x) != f.block {
		panic("asp: block is not the size the filter was built for")
	}
	if f.part != nil {
		y, from := f.part.process(x, f.fading)
		if !f.fading {
			copy(x, y)
			return
		}
		for i := range x {
			w := f.weight(f.done + i)
			x[i] = w*y[i] + (1-w)*from[i]
		}
		f.done += len(x)
		if f.done >= f.fadeFrames*f.fadeFrame {
			f.fading = false
		}
		return
	}

	for i, v := range f.tail {
		f.work[i] = complex(v, 0)
	}
	for i, v := range x {
		f.work[len(f.tail)+i] = complex(v, 0)
	}

	// Carry the input forward for the next block to sit behind, while x still holds it.
	keep := len(f.tail)
	if keep <= f.block {
		copy(f.tail, x[f.block-keep:])
	} else {
		copy(f.tail, f.tail[f.block:])
		copy(f.tail[keep-f.block:], x)
	}

	f.f.Forward(f.work)
	if f.fading {
		// The block through the filter faded from, too: filtering is linear, so blending the two
		// outputs sample by sample is blending the filters, frame by frame, as the vendor does.
		for i := range f.work {
			f.other[i] = f.work[i] * f.from[i]
		}
		f.f.Inverse(f.other)
	}
	for i := range f.work {
		f.work[i] *= f.h[i]
	}
	f.f.Inverse(f.work)

	// The first len(tail) outputs are the wrapped ones overlap-save discards; the rest are the block.
	if !f.fading {
		for i := range x {
			x[i] = real(f.work[keep+i])
		}
		return
	}
	for i := range x {
		w := f.weight(f.done + i)
		x[i] = w*real(f.work[keep+i]) + (1-w)*real(f.other[keep+i])
	}
	f.done += len(x)
	if f.done >= f.fadeFrames*f.fadeFrame {
		f.fading = false
	}
}
