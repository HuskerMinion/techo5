//go:build !unix

package main

import "errors"

type rawFDReader struct {
	fd int
}

func (r rawFDReader) Read(p []byte) (int, error) {
	return 0, errors.New("raw fd reads are only supported on Unix")
}
