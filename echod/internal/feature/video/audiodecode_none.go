//go:build dot || panel

package video

import (
	"context"
	"errors"
	"io"
	"os"
)

// DecodeAudio needs the image's ffmpeg, which this build does not carry.
func DecodeAudio(context.Context, io.Reader, int, int) (*os.File, error) {
	return nil, errors.New("this device has no audio decoder")
}
