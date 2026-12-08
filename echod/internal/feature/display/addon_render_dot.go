//go:build dot

package display

import (
	"errors"
	"image"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// AddonScreens is empty on a Dot, which has no screen.
var AddonScreens = map[string]image.Point{}

// RenderAddonScene draws nothing on a Dot's build: a Dot has no screen, and its build has no layout code
// for one. Build the fake daemon without the dot tag to draw a scene.
func RenderAddonScene(string, string, string, addonapi.Block, func(*addonapi.Block) ([]byte, string, bool),
	func(string) (time.Duration, time.Duration, bool)) (*image.RGBA, error) {
	return nil, errors.New("display: a Dot's build draws no screen")
}

// RenderAddonScenePage draws nothing on a Dot's build, as RenderAddonScene does.
func RenderAddonScenePage(string, string, string, bool, bool, addonapi.Block, func(*addonapi.Block) ([]byte, string, bool),
	func(string) (time.Duration, time.Duration, bool)) (*image.RGBA, error) {
	return nil, errors.New("display: a Dot's build draws no screen")
}

// RenderAddonSceneHeld draws nothing on a Dot's build, as RenderAddonScene does.
func RenderAddonSceneHeld(string, string, string, bool, addonapi.Block, func(*addonapi.Block) ([]byte, string, bool),
	func(string) (time.Duration, time.Duration, bool)) (*image.RGBA, error) {
	return nil, errors.New("display: a Dot's build draws no screen")
}

// RenderAddonSceneAs draws nothing on a Dot's build, as RenderAddonScene does.
func RenderAddonSceneAs(string, string, string, string, bool, bool, addonapi.Block, func(*addonapi.Block) ([]byte, string, bool),
	func(string) (time.Duration, time.Duration, bool)) (*image.RGBA, error) {
	return nil, errors.New("display: a Dot's build draws no screen")
}

// RenderAddonFace draws nothing on a Dot's build, as RenderAddonScene does: a Dot has no home screen.
func RenderAddonFace(string, string, bool, time.Time, addonapi.Block, func(*addonapi.Block) ([]byte, string, bool),
	func(string) (time.Duration, time.Duration, bool)) (*image.RGBA, error) {
	return nil, errors.New("display: a Dot's build draws no screen")
}

// SkinFontKnown reports false on a Dot's build, which has no screen.
func SkinFontKnown(string) bool { return false }
