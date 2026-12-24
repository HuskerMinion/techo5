//go:build !dot

package display

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

// previewLonger writes the frame to LONGER_PREVIEW, to be looked at.
func previewLonger(t *testing.T, img image.Image) {
	t.Helper()
	dir := os.Getenv("LONGER_PREVIEW")
	if dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(dir, t.Name()+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}
