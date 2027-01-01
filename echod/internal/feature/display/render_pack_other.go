//go:build dot || spot

package display

import (
	"errors"
	"image"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/lib/skinpack"
)

// TurnPackFrames is an add-on's look and its frames' bytes, as the host keeps them.
type TurnPackFrames = addonhost.TurnFrames

// RenderTurnPack draws nothing on a Dot's or a Spot's build: build the fake daemon with no tags to draw
// a turn look as a Show draws it.
func RenderTurnPack(string, TurnPackFrames) (map[string]*image.RGBA, error) {
	return nil, errors.New("display: a turn look is drawn by a Show's build (no tags)")
}

// RenderSkinPack draws nothing on a Dot's or a Spot's build: build the fake daemon with no tags to
// draw a skin as a Show draws it.
func RenderSkinPack(string, *skinpack.Pack) (map[string]*image.RGBA, error) {
	return nil, errors.New("display: a skin is drawn by a Show's build (no tags)")
}
