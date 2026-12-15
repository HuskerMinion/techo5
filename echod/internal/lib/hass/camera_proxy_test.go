package hass

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
)

// A camera's snapshot is asked for by width alone until its shape is known, then with the height that
// matches it: an ffmpeg, stream or Frigate camera gives exactly the width and height asked, so a height
// that is not the camera's own squashes the picture (#1011 asked for a fixed quarter of the width).
func TestFetchCameraKeepsTheCamerasShape(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.URL.RawQuery)
		mu.Unlock()
		// An ffmpeg-style camera: exactly the size asked when given both, else its own 1600x1200.
		wd, ht := 1600, 1200
		if qw, qh := r.URL.Query().Get("width"), r.URL.Query().Get("height"); qw != "" && qh != "" {
			wd, _ = strconv.Atoi(qw)
			ht, _ = strconv.Atoi(qh)
		}
		var b bytes.Buffer
		_ = jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, wd, ht)), nil)
		_, _ = w.Write(b.Bytes())
	}))
	defer srv.Close()
	cameraShapes.Delete("camera.porch")
	t.Cleanup(func() { cameraShapes.Delete("camera.porch") })
	c := &Client{acc: access{URL: srv.URL, Token: "secret"}, http: srv.Client()}

	shape := func(b []byte) image.Point {
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		return image.Pt(cfg.Width, cfg.Height)
	}
	b, err := c.FetchCamera(context.Background(), "camera.porch", 400)
	if err != nil {
		t.Fatal(err)
	}
	// First: by width alone (full 1600x1200), the shape learned, then asked again at 400x300.
	if got := shape(b); got != image.Pt(400, 300) {
		t.Errorf("first snapshot %v, want 400x300 (4:3 kept)", got)
	}
	if b, err = c.FetchCamera(context.Background(), "camera.porch", 640); err != nil {
		t.Fatal(err)
	}
	if got := shape(b); got != image.Pt(640, 480) {
		t.Errorf("second snapshot %v, want 640x480", got)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"width=400", "width=400&height=300", "width=640&height=480"}
	if len(asked) != len(want) {
		t.Fatalf("asked %v, want %v", asked, want)
	}
	for i := range want {
		if asked[i] != want[i] {
			t.Errorf("request %d asked %q, want %q", i, asked[i], want[i])
		}
	}
}

// Before a camera's shape is known the path asks by width alone; after, with the matching height.
func TestCameraProxyPath(t *testing.T) {
	cameraShapes.Delete("camera.front_door")
	t.Cleanup(func() { cameraShapes.Delete("camera.front_door") })
	if got, want := CameraProxy("camera.front_door", 640), "/api/camera_proxy/camera.front_door?width=640"; got != want {
		t.Errorf("unknown shape: %q, want %q", got, want)
	}
	cameraShapes.Store("camera.front_door", 9.0/16)
	if got, want := CameraProxy("camera.front_door", 640), "/api/camera_proxy/camera.front_door?width=640&height=360"; got != want {
		t.Errorf("16:9: %q, want %q", got, want)
	}
}
