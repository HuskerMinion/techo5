//go:build !linux

package input

import "errors"

var mknodChar = func(string, uint32, uint32) error { return errors.New("not supported") }
