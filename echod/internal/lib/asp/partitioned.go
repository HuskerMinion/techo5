package asp

import "github.com/HuskerMinion/techo5/echod/internal/lib/fft"

// partitioned convolves by uniformly partitioned overlap-save. The filter is cut into partitions of one
// block each, every partition is transformed once at twice the block's length, and each block of input
// is transformed once and kept: a block's output is the sum, over the partitions, of each one's spectrum
// times the spectrum of the input that many blocks back. One forward and one inverse transform of twice
// the block per block, instead of one of block plus filter rounded up to a power of two, and of real
// signals rather than complex ones.
//
// For the Echo 2nd gen's 2048-tap filters on 1024-sample periods that is two 2048-point real
// transforms and two products of 1025 bins per channel and period, where the plain overlap-save in
// fir.go does two 4096-point complex ones: about a sixth of the work, the same output to float32
// rounding, and still no latency. The input history it keeps is the input, never filtered output, so
// changing the filter mid-stream stays as clean as it is there.
type partitioned struct {
	rf    *fft.Real
	block int

	// hs holds every bucket's filter as its partitions' spectra, hs[bucket][partition]; h is the one
	// in use, an entry of hs. from is the blend a fade starts from, a copy of its own.
	hs   [][][]complex64
	h    [][]complex64
	from [][]complex64

	// in is the last input, oldest first, as much as the transform is long: at least two blocks. spectra
	// holds the input's spectra, newest at head, one per partition.
	in      []float32
	spectra [][]complex64
	head    int

	acc, acc2 []complex64
	out, out2 []float32
}

func newPartitioned(filters [][]float32, block int) *partitioned {
	// Two blocks, rounded up to a power of two. Where that leaves room for the whole filter behind one
	// block, it is not cut at all.
	n := 4
	for n < 2*block {
		n <<= 1
	}
	size := block
	if len(filters[0]) <= n-block+1 {
		size = len(filters[0])
	}
	p := &partitioned{
		rf:    fft.NewReal(n),
		block: block,
		in:    make([]float32, n),
		out:   make([]float32, n),
		out2:  make([]float32, n),
	}
	bins := p.rf.Bins()
	parts := (len(filters[0]) + size - 1) / size
	pad := make([]float32, n)
	for _, taps := range filters {
		var h [][]complex64
		for q := 0; q < parts; q++ {
			clear(pad)
			copy(pad, taps[q*size:min(len(taps), (q+1)*size)])
			s := make([]complex64, bins)
			p.rf.Forward(pad, s)
			h = append(h, s)
		}
		p.hs = append(p.hs, h)
	}
	for range parts {
		p.spectra = append(p.spectra, make([]complex64, bins))
	}
	p.acc = make([]complex64, bins)
	p.h = p.hs[len(p.hs)-1] // the loudest bucket until something says otherwise, as in fir.go
	return p
}

// fadeOn makes room for the blend a fade starts from.
func (p *partitioned) fadeOn() {
	p.from = make([][]complex64, len(p.h))
	for q := range p.from {
		p.from[q] = make([]complex64, len(p.h[q]))
	}
	p.acc2 = make([]complex64, len(p.acc))
}

// take makes bucket i's filter the one in use.
func (p *partitioned) take(i int) { p.h = p.hs[i] }

// fadeFrom sets what a fade starting now fades from: the filter playing, or, during a fade, the blend
// it had reached, w of the way from from to h.
func (p *partitioned) fadeFrom(fading bool, w float32) {
	for q := range p.from {
		f, h := p.from[q], p.h[q]
		h = h[:len(f)]
		if !fading {
			copy(f, h)
			continue
		}
		v := 1 - w
		for k := range f {
			f[k] = complex(v*real(f[k])+w*real(h[k]), v*imag(f[k])+w*imag(h[k]))
		}
	}
}

func (p *partitioned) reset() {
	clear(p.in)
	for _, s := range p.spectra {
		clear(s)
	}
}

// process filters one block through the filter in use and, while fading, through the one faded from
// too. It returns both outputs, which stay valid until the next call; x is left as it was.
func (p *partitioned) process(x []float32, fading bool) (y, from []float32) {
	b := p.block
	copy(p.in, p.in[b:])
	copy(p.in[len(p.in)-b:], x)

	p.head--
	if p.head < 0 {
		p.head = len(p.spectra) - 1
	}
	p.rf.Forward(p.in, p.spectra[p.head])

	y = p.apply(p.h, p.acc, p.out)
	if fading {
		from = p.apply(p.from, p.acc2, p.out2)
	}
	return y, from
}

// apply sums each partition's spectrum times the input's from as many blocks back, transforms the sum
// back and returns the block of it overlap-save keeps.
func (p *partitioned) apply(h [][]complex64, acc []complex64, out []float32) []float32 {
	clear(acc)
	for q := range h {
		s := p.spectra[(p.head+q)%len(p.spectra)]
		hq := h[q]
		s = s[:len(acc)]
		hq = hq[:len(acc)]
		for k := range acc {
			sr, si := real(s[k]), imag(s[k])
			hr, hi := real(hq[k]), imag(hq[k])
			acc[k] = complex(real(acc[k])+sr*hr-si*hi, imag(acc[k])+sr*hi+si*hr)
		}
	}
	p.rf.Inverse(acc, out)
	return out[len(out)-p.block:]
}
