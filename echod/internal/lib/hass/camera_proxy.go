package hass

import (
	"net/url"
	"strconv"
)

// CameraProxy is the path that asks Home Assistant for a camera's snapshot about width pixels wide.
// Home Assistant's camera proxy scales a snapshot only when it is given both a width and a height
// (#1011); with a width alone a high-resolution camera's full picture comes back (an 8 MP snapshot is
// about 33 MB decoded). The height asked for is a quarter of the width, so the width decides the size
// for any picture up to four times as wide as it is high: Home Assistant picks the smallest scale that
// keeps the picture at least as wide and as high as asked.
func CameraProxy(entity string, width int) string {
	h := max(width/4, 1)
	return "/api/camera_proxy/" + url.PathEscape(entity) + "?width=" + strconv.Itoa(width) + "&height=" + strconv.Itoa(h)
}
