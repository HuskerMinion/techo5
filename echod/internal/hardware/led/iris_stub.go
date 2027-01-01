//go:build !iris

package led

func findIrisRing() (*Ring, bool) { return nil, false }

func irisSetFrame([]byte) error { return nil }
