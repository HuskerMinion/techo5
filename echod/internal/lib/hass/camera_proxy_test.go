package hass

import "testing"

// A snapshot is asked for with a height too, or Home Assistant does not scale it (#1011).
func TestCameraProxyAsksForAHeight(t *testing.T) {
	for _, c := range []struct {
		entity string
		width  int
		want   string
	}{
		{"camera.front_door", 640, "/api/camera_proxy/camera.front_door?width=640&height=160"},
		{"camera.deck", 2, "/api/camera_proxy/camera.deck?width=2&height=1"},
	} {
		if got := CameraProxy(c.entity, c.width); got != c.want {
			t.Errorf("CameraProxy(%q, %d) = %q, want %q", c.entity, c.width, got, c.want)
		}
	}
}
