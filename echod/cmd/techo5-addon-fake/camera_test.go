package main

import (
	"bytes"
	"image/jpeg"
	"io"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// The fake's viewer refuses as a device does: no view nobody asked for, no still without one.
func TestFakeCamera(t *testing.T) {
	d := &fake{out: io.Discard, srv: serve.New(t.TempDir(), nil, nil)}
	c := fakeCamera{d: d}
	id := c.CameraList("x")[0].ID
	if err := c.CameraOpen("x", id, 0, time.Time{}); addonapi.CodeOf(err) != addonapi.CodeBusy {
		t.Errorf("with nobody asking: %v", err)
	}
	if _, err := c.CameraStill("x"); addonapi.CodeOf(err) != addonapi.CodeUnavailable {
		t.Errorf("a still with no view: %v", err)
	}
	if err := c.CameraOpen("x", id, 0, time.Now()); err != nil {
		t.Fatal(err)
	}
	s, err := c.CameraStill("x")
	if err != nil || s.Camera != id {
		t.Fatalf("a still: %+v, %v", s.Camera, err)
	}
	if cfg, err := jpeg.DecodeConfig(bytes.NewReader(s.JPEG)); err != nil || cfg.Width != s.Width {
		t.Errorf("reads as %+v: %v", cfg, err)
	}
	if !d.cameraEnd(addonapi.CameraWhyClosed) || d.cameraEnd(addonapi.CameraWhyClosed) {
		t.Error("closing it")
	}
}
