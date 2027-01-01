//go:build !arm || noasm

package interpreter

// dot is the sum of x[i]*w[i]; w is at least as long as x.
func dot(x, w []int32) int32 {
	if len(x) == 0 {
		return 0
	}
	_ = w[len(x)-1]
	w = w[:len(x)]
	var a0, a1, a2, a3 int32
	i := 0
	for ; i+4 <= len(x); i += 4 {
		a0 += x[i] * w[i]
		a1 += x[i+1] * w[i+1]
		a2 += x[i+2] * w[i+2]
		a3 += x[i+3] * w[i+3]
	}
	for ; i < len(x); i++ {
		a0 += x[i] * w[i]
	}
	return a0 + a1 + a2 + a3
}
