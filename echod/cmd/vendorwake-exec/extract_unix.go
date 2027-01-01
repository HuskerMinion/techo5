//go:build unix

package main

import (
	"errors"
	"io"
	"syscall"
)

type rawFDReader struct {
	fd int
}

func (r rawFDReader) Read(p []byte) (int, error) {
	for {
		n, err := syscall.Read(r.fd, p)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if n == 0 && len(p) > 0 {
			return 0, io.EOF
		}
		return n, nil
	}
}
