//go:build !dot && !panel

package display

import (
	"bytes"
	"errors"
	"image"
	"testing"
)

// The loading picture moves until the panel is taken, and a refused frame is the last one drawn.
func TestShowLoadingEndsWhenThePanelIsTaken(t *testing.T) {
	var frames [][]byte
	showLoading(func(img *image.RGBA) error {
		frames = append(frames, bytes.Clone(img.Pix))
		if len(frames) == 4 {
			return errors.New("taken")
		}
		return nil
	}, image.Pt(960, 480))
	if len(frames) != 4 {
		t.Fatalf("%d frames, want 4", len(frames))
	}
	if bytes.Equal(frames[0], frames[3]) {
		t.Error("the picture does not move")
	}
}
