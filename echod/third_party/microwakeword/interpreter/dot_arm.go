//go:build arm && !noasm

package interpreter

//go:noescape
func dotARM(x, w *int32, n int) int32

// dot is the sum of x[i]*w[i]; w is at least as long as x.
func dot(x, w []int32) int32 {
	n := len(x)
	if n == 0 {
		return 0
	}
	_ = w[n-1]
	return dotARM(&x[0], &w[0], n)
}
