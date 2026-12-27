//go:build !dot && !spot && !panel

package screen

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// The Lenovo Smart Display 8's panel is the ThinkSmart View's Himax one, driven the same way
// (thinksmart.go: DRM's fbdev, unblanked on open). The ThinkSmart turns its picture on the display
// plane (video=...,rotate=180 on its command line); the Smart Display's command line does not, so the
// daemon draws it turned over: the device stands landscape with its speaker grille on the left, as
// seen from the front, where the quarter turn alone puts the picture upside down.
func init() {
	if layout.Amber() {
		turnedOver = true
	}
}
