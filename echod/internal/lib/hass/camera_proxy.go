package hass

import (
	"bytes"
	"context"
	"image"
	_ "image/gif" // the snapshot's size is read from its header, whatever the camera sends
	_ "image/jpeg"
	_ "image/png"
	"math"
	"net/url"
	"strconv"
	"sync"
)

// Home Assistant's camera proxy scales a snapshot only when it is given both a width and a height
// (#1011); with a width alone a high-resolution camera's full picture comes back (an 8 MP snapshot is
// about 33 MB decoded). But the height has to match the camera's own shape: only a camera whose
// snapshot is a JPEG Home Assistant scales itself (scale_jpeg_camera_image) keeps its shape, while an
// ffmpeg or ONVIF camera gets "-s WxH", a stream-only camera a resize to exactly WxH and a Frigate
// camera a picture that height, so a made-up height squashes or shrinks the picture. So each camera's
// shape is learned once, from a snapshot asked for by width alone (its header is read, not the
// picture), and every request after that asks for a width and the height that goes with it.
var cameraShapes sync.Map // entity -> float64, height / width

// cameraWide16x9 is the shape asked for when a camera's own is not known and cannot be learned (its
// full snapshot is too large to fetch): most cameras are 16:9.
const cameraWide16x9 = 9.0 / 16

// CameraProxy is the path that asks Home Assistant for a camera's snapshot about width pixels wide:
// with the height that matches the camera's shape once that is known, by width alone before.
func CameraProxy(entity string, width int) string {
	if r, ok := cameraShapes.Load(entity); ok {
		return cameraProxySized(entity, width, r.(float64))
	}
	return "/api/camera_proxy/" + url.PathEscape(entity) + "?width=" + strconv.Itoa(width)
}

func cameraProxySized(entity string, width int, shape float64) string {
	h := max(int(math.Round(float64(width)*shape)), 1)
	return "/api/camera_proxy/" + url.PathEscape(entity) + "?width=" + strconv.Itoa(width) + "&height=" + strconv.Itoa(h)
}

// FetchCamera gets a camera's snapshot about width pixels wide, in the camera's own shape. The first
// time a camera is asked for, its snapshot comes by width alone and its shape is kept; a snapshot
// much wider than asked is then asked for again at that width and the matching height, so it is not
// decoded at full size.
func (c *Client) FetchCamera(ctx context.Context, entity string, width int) ([]byte, error) {
	if r, ok := cameraShapes.Load(entity); ok {
		return c.FetchURLContext(ctx, cameraProxySized(entity, width, r.(float64)))
	}
	b, err := c.FetchURLContext(ctx, CameraProxy(entity, width))
	if err != nil {
		// Too large to fetch whole (or another error, which this repeats once): a 16:9 guess at the
		// size asked keeps a large camera within reach; its shape stays unknown.
		if b2, err2 := c.FetchURLContext(ctx, cameraProxySized(entity, width, cameraWide16x9)); err2 == nil {
			return b2, nil
		}
		return nil, err
	}
	cfg, _, derr := image.DecodeConfig(bytes.NewReader(b))
	if derr != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return b, nil
	}
	shape := float64(cfg.Height) / float64(cfg.Width)
	cameraShapes.Store(entity, shape)
	if cfg.Width <= 2*width {
		return b, nil
	}
	if b2, err := c.FetchURLContext(ctx, cameraProxySized(entity, width, shape)); err == nil {
		return b2, nil
	}
	return b, nil
}
