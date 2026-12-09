//go:build !linux

package hwdog

// Start does nothing off Linux.
func Start() (stop func(), timeout int, err error) { return func() {}, 0, ErrNone }
