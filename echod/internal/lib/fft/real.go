package fft

import "math"

// Real transforms real signals of one fixed, even, power-of-two length n, as n/2+1 bins: the half of
// the spectrum a real signal does not mirror. It runs a complex transform of half the length over the
// signal's even and odd samples taken as one complex signal, and unfolds the two afterwards, which is
// half the work of transforming the signal as complex.
//
// The arithmetic is spelled out in float32 rather than written with complex64 operators: Go multiplies
// complex64 values in float64 for their rounding, and on 32-bit ARM, where the speaker's tuning runs,
// the conversions to and from double cost more than the multiplications themselves.
type Real struct {
	n, m int
	rev  []int32
	// tw holds each stage's twiddles one after another, e^-2πij/size for j < size/2, so a stage reads
	// them in order instead of striding through one table.
	tw []complex64
	// unfold is e^-2πik/n for k <= m: what separates the even and odd samples' spectra.
	unfold []complex64
	z      []complex64
}

// NewReal builds the transform for real signals of length n, a power of two of at least 4.
func NewReal(n int) *Real {
	if n < 4 || n&(n-1) != 0 {
		panic("fft: real size is not a power of two of at least 4")
	}
	m := n / 2
	r := &Real{n: n, m: m, rev: make([]int32, m), z: make([]complex64, m), unfold: make([]complex64, m+1)}
	bits := 0
	for 1<<bits < m {
		bits++
	}
	for i := range r.rev {
		v := 0
		for b := 0; b < bits; b++ {
			v |= (i >> b & 1) << (bits - 1 - b)
		}
		r.rev[i] = int32(v)
	}
	for size := 2; size <= m; size <<= 1 {
		for j := 0; j < size/2; j++ {
			a := -2 * math.Pi * float64(j) / float64(size)
			r.tw = append(r.tw, complex(float32(math.Cos(a)), float32(math.Sin(a))))
		}
	}
	for k := range r.unfold {
		a := -2 * math.Pi * float64(k) / float64(n)
		r.unfold[k] = complex(float32(math.Cos(a)), float32(math.Sin(a)))
	}
	return r
}

// Len is the length of the real signals this transform takes.
func (r *Real) Len() int { return r.n }

// Bins is how many bins a spectrum holds: n/2+1, from 0 Hz to half the sample rate.
func (r *Real) Bins() int { return r.m + 1 }

// Forward transforms the n samples of x into the n/2+1 bins of out.
func (r *Real) Forward(x []float32, out []complex64) {
	m := r.m
	x = x[:2*m]
	out = out[:m+1]
	z := r.z[:m]
	for i, k := range r.rev {
		z[i] = complex(x[2*k], x[2*k+1])
	}
	r.butterflies(z)

	// Unfold: E = (Z[k] + conj Z[m-k]) / 2 is the even samples' spectrum, O = (Z[k] - conj Z[m-k]) / 2j
	// the odd ones', and the signal's is E + e^-2πik/n O. Each pair (k, m-k) shares E and O.
	z0r, z0i := real(z[0]), imag(z[0])
	out[0] = complex(z0r+z0i, 0)
	out[m] = complex(z0r-z0i, 0)
	u := r.unfold[:m+1]
	hm := m / 2
	for k := 1; k < hm; k++ {
		mk := m - k
		ar, ai := real(z[k]), imag(z[k])
		br, bi := real(z[mk]), -imag(z[mk])
		er, ei := 0.5*(ar+br), 0.5*(ai+bi)
		// (a - b) / 2j = (ai - bi)/2 - j (ar - br)/2
		or, oi := 0.5*(ai-bi), -0.5*(ar-br)
		wr, wi := real(u[k]), imag(u[k])
		tr, ti := wr*or-wi*oi, wr*oi+wi*or
		out[k] = complex(er+tr, ei+ti)
		out[mk] = complex(er-tr, ti-ei)
	}
	if hm > 0 {
		out[hm] = complex(real(z[hm]), -imag(z[hm]))
	}
}

// Inverse turns the n/2+1 bins of in back into n samples in x, scaled so that Inverse(Forward(x)) is x.
// in is left as it was.
func (r *Real) Inverse(in []complex64, x []float32) {
	m := r.m
	in = in[:m+1]
	x = x[:2*m]
	z := r.z[:m]
	rev := r.rev[:m]
	u := r.unfold[:m+1]
	// Fold back: E = (X[k] + conj X[m-k]) / 2, O = conj(e^-2πik/n) (X[k] - conj X[m-k]) / 2, and the
	// half-length signal is E + jO. It is built conjugated and bit-reversed, so the forward butterflies
	// then compute the inverse transform.
	{
		ar, ai := real(in[0]), imag(in[0])
		br, bi := real(in[m]), -imag(in[m])
		er, ei := 0.5*(ar+br), 0.5*(ai+bi)
		dr, di := 0.5*(ar-br), 0.5*(ai-bi)
		z[rev[0]] = complex(er-di, -(ei + dr))
	}
	hm := m / 2
	for k := 1; k < hm; k++ {
		mk := m - k
		ar, ai := real(in[k]), imag(in[k])
		br, bi := real(in[mk]), -imag(in[mk])
		er, ei := 0.5*(ar+br), 0.5*(ai+bi)
		dr, di := 0.5*(ar-br), 0.5*(ai-bi)
		wr, wi := real(u[k]), -imag(u[k])
		or, oi := wr*dr-wi*di, wr*di+wi*dr
		// k: E + jO conjugated -> (er - oi, -(ei + or))
		z[rev[k]] = complex(er-oi, -(ei + or))
		// m-k: E' = conj(E), O' = -conj(O) -> conj(E' + jO') = (er + oi, ei - or)
		z[rev[mk]] = complex(er+oi, ei-or)
	}
	if hm > 0 {
		z[rev[hm]] = complex(real(in[hm]), imag(in[hm]))
	}
	r.butterflies(z)
	s := 1 / float32(m)
	for k, v := range z {
		x[2*k] = real(v) * s
		x[2*k+1] = -imag(v) * s
	}
}

// butterflies runs the radix-2 stages over z, already in bit-reversed order.
func (r *Real) butterflies(z []complex64) {
	m := len(z)
	tw := r.tw
	// Stage size=2: twiddle is 1+0j (no multiplications).
	if m >= 2 {
		tw = tw[1:]
		for i := 0; i < m; i += 2 {
			ar, ai := real(z[i]), imag(z[i])
			br, bi := real(z[i+1]), imag(z[i+1])
			z[i] = complex(ar+br, ai+bi)
			z[i+1] = complex(ar-br, ai-bi)
		}
	}
	// Stage size=4: twiddles are 1+0j and 0-1j (no multiplications).
	if m >= 4 {
		tw = tw[2:]
		for i := 0; i < m; i += 4 {
			a0r, a0i := real(z[i]), imag(z[i])
			b0r, b0i := real(z[i+2]), imag(z[i+2])
			z[i] = complex(a0r+b0r, a0i+b0i)
			z[i+2] = complex(a0r-b0r, a0i-b0i)

			a1r, a1i := real(z[i+1]), imag(z[i+1])
			b1r, b1i := real(z[i+3]), imag(z[i+3])
			// (b1r + j*b1i) * (-j) = b1i - j*b1r
			z[i+1] = complex(a1r+b1i, a1i-b1r)
			z[i+3] = complex(a1r-b1i, a1i+b1r)
		}
	}
	for size := 8; size <= m; size <<= 1 {
		half := size / 2
		t := tw[:half]
		tw = tw[half:]
		for start := 0; start < m; start += size {
			lo := z[start : start+half]
			hi := z[start+half : start+size]
			hi = hi[:len(lo)]
			t := t[:len(lo)]
			for j := range lo {
				br, bi := real(hi[j]), imag(hi[j])
				wr, wi := real(t[j]), imag(t[j])
				pr, pi := br*wr-bi*wi, br*wi+bi*wr
				ar, ai := real(lo[j]), imag(lo[j])
				lo[j] = complex(ar+pr, ai+pi)
				hi[j] = complex(ar-pr, ai-pi)
			}
		}
	}
}
