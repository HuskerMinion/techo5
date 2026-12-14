package video

import "strings"

// hwProbe is whether the hardware decoder may be had: it steers which variant of a stream is chosen and
// what the cores' speed limit holds back. False where there is none; hw.go says otherwise on the boards
// that have it. A variable for the tests.
var hwProbe = func() bool { return false }

// hwTakes is whether the hardware decoder takes a picture: H.264 up to High or H.265 Main, 8-bit 4:2:0
// progressive, between 64 and 1920x1088, and a rate the hardware keeps up with (1080p30; it decodes 720p
// well past 30). The decoder's own capabilities (HELLO) bound it further at play time (useHW).
func hwTakes(codec, profile, pixFmt string, w, h int, interlaced bool, fps float64) bool {
	if !hwProbe() || interlaced || w < 64 || h < 64 || w > 1920 || h > 1088 {
		return false
	}
	switch pixFmt {
	case "", "yuv420p", "yuvj420p":
	default:
		return false
	}
	if fps > 0 && fps <= fpsMost && float64(w)*float64(h)*fps > p1080*30*1.02 {
		return false
	}
	p := strings.ToLower(profile)
	switch codec {
	case "h264":
		return p == "" || p == "baseline" || p == "constrained baseline" || p == "main" || p == "extended" || p == "high"
	case "hevc":
		return p == "" || p == "main"
	}
	return false
}
