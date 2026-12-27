//go:build panel && !dot

package display

func init() { splashSmall = func() bool { return false } }
