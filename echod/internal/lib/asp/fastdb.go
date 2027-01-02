package asp

import "math"

// The level of every sample in dB, and the gain from dB, cost more than the rest of the compressor on
// 32-bit ARM, where math.Log10 and math.Pow are generic code. These two do the same sums from small
// tables, to about 1e-14, which is lost in the rounding to a float32 sample.

const (
	logBits = 6
	expBits = 5
)

var (
	logInv [1 << logBits]float64 // 1/c, for the middle c of each step of the mantissa
	logOf  [1 << logBits]float64 // 20*log10(c)
	expOf  [1 << expBits]float64 // 2^(i/32)
)

func init() {
	for i := range logInv {
		c := 1 + (float64(i)+0.5)/(1<<logBits)
		logInv[i], logOf[i] = 1/c, 20*math.Log10(c)
	}
	for i := range expOf {
		expOf[i] = math.Exp2(float64(i) / (1 << expBits))
	}
}

// levelDB is 20*log10(v), for a positive v that is a normal number.
func levelDB(v float64) float64 {
	const (
		perOctave = 20 * math.Ln2 / math.Ln10
		perE      = 20 / math.Ln10
	)
	bits := math.Float64bits(v)
	hi := uint32(bits >> 32)
	if e := hi >> 20; e == 0 || e >= 0x7ff {
		return 20 * math.Log10(v)
	}
	i := hi >> (20 - logBits) & (1<<logBits - 1)
	m := math.Float64frombits(bits&(1<<52-1) | 1023<<52)
	r := m*logInv[i] - 1 // within 1/128
	ln := r * (1 + r*(-1.0/2+r*(1.0/3+r*(-1.0/4+r*(1.0/5+r*(-1.0/6+r*(1.0/7)))))))
	return float64(int32(hi>>20)-1023)*perOctave + logOf[i] + ln*perE
}

// gainOf is 10^(db/20).
func gainOf(db float64) float64 {
	const steps = (1 << expBits) * math.Ln10 / math.Ln2 / 20
	if !(db > -1000 && db < 1000) {
		return math.Pow(10, db/20)
	}
	y := db * steps
	k := int32(y) // to zero, so the rest is within a step on either side
	z := (y - float64(k)) * (math.Ln2 / (1 << expBits))
	p := 1 + z*(1+z*(1.0/2+z*(1.0/6+z*(1.0/24+z*(1.0/120+z*(1.0/720))))))
	scale := math.Float64frombits(uint64(uint32(k>>expBits+1023)) << 52)
	return expOf[k&(1<<expBits-1)] * p * scale
}
