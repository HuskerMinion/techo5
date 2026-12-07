package addonapi

import (
	"context"
	"encoding/json"

	"github.com/HuskerMinion/techo5/echod/internal/lib/skinpack"
)

// Skins from add-ons (skin1): an add-on with the screen.skin capability gives the device a skin pack,
// a whole look for the screen in the format the built-in skins are written in (internal/lib/skinpack:
// colors, a font of the device's, cards, a picture behind the screen). It puts the pack's pictures one
// at a time (skin.file), then the pack's JSON (skin.pack), which the device checks whole: every
// picture's header before any of it is decoded, and every word color readable at 4.5:1 or better on
// every ground it can sit on. A pack that fails anything is refused whole, with every reason given.
// The pack is kept in RAM only and goes with the add-on's last connection; the owner's choice of it on
// the Screen skin select is kept, and the screen wears no skin until the add-on is back. Nothing of
// the add-on's runs while the screen is drawn.

// LevelSkin1 is a skin for the whole screen (screen.skin): a skin pack the add-on gives once, which
// the Screen skin select offers beside the built-in skins (skin.go).
const LevelSkin1 = "skin1"

// CapScreenSkin ("skin1") lets the add-on give the device a skin for its screen: colors, cards and a
// picture behind them, chosen on the Screen skin select. It sees nothing on the screen.
const CapScreenSkin = "screen.skin"

// Skins, with the screen.skin capability.
const (
	OpSkinFile  = "skin.file"
	OpSkinPack  = "skin.pack"
	OpSkinClear = "skin.clear"
)

// MaxSkinBudget is the most an add-on's skin pictures may take in RAM, all together, each counted by
// SkinFileCost: four bytes a pixel, eight for a 16-bit PNG.
const MaxSkinBudget = 16 << 20

// SkinFile is a skin.file: one picture of the add-on's skin pack, a PNG or a JPEG of at most MaxImage
// bytes, named as the pack names it ("paper.png": lowercase letters, digits, - and _, then .png, .jpg
// or .jpeg), kept until skin.clear, another put of the name, or the add-on's last connection closing.
// A pack must name every file put: to drop one, clear and put the rest again.
type SkinFile struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
}

// SkinPack is a skin.pack: the pack's JSON, as a built-in skin's is written (see the skinpack
// package's note on the format). Its id is the pack's own; on the Screen skin select it is listed by
// its name and the add-on's, "Paper (Field kit)".
type SkinPack struct {
	Pack json.RawMessage `json:"pack"`
}

// SkinResult answers a skin.pack the device took: what it set aside, such as a font it does not have
// (drawn in the default font instead).
type SkinResult struct {
	Warnings []string `json:"warnings,omitempty"`
}

// SkinFileDimensions checks a skin file's name and its image header as the device does, reading no
// pixels, and says its size.
func SkinFileDimensions(name string, b []byte) (int, int, error) {
	if len(b) > MaxImage {
		return 0, 0, tooLarge("a skin file is at most %d bytes; %q is %d", MaxImage, name, len(b))
	}
	w, h, err := skinpack.CheckFile(name, b)
	if err != nil {
		return 0, 0, bad("%v", err)
	}
	return w, h, nil
}

// SkinFileCost checks a skin file as SkinFileDimensions does and says what it counts toward
// MaxSkinBudget: four bytes a pixel, eight for a 16-bit PNG, which decodes to eight.
func SkinFileCost(name string, b []byte) (int, error) {
	if _, _, err := SkinFileDimensions(name, b); err != nil {
		return 0, err
	}
	cost, err := skinpack.CheckFileCost(name, b)
	if err != nil {
		return 0, bad("%v", err)
	}
	return cost, nil
}

// ValidSkinPack checks a pack and its files, by name, as the device checks them when the pack comes,
// but for its font, which only the device knows: it answers what the device would set aside, or an
// error naming every reason it would refuse the pack. An add-on's tests can hold its pack to it.
func ValidSkinPack(pack []byte, files map[string][]byte) ([]string, error) {
	if len(files) > skinpack.MaxFiles {
		return nil, tooLarge("a skin pack has at most %d files", skinpack.MaxFiles)
	}
	used := 0
	for name, b := range files {
		cost, err := SkinFileCost(name, b)
		if err != nil {
			return nil, err
		}
		used += cost
	}
	if used > MaxSkinBudget {
		return nil, tooLarge("a skin pack's pictures take %d bytes decoded; at most %d", used, MaxSkinBudget)
	}
	_, warnings, err := skinpack.Parse(pack, files, skinpack.Options{})
	if err != nil {
		return warnings, bad("the skin pack is refused: %v", err)
	}
	return warnings, nil
}

// PutSkinFile gives the device one picture of the add-on's skin pack, by the name the pack gives it;
// it is checked here first as the device checks it. It answers how much of MaxSkinBudget the add-on's
// skin pictures take now.
func (c *Client) PutSkinFile(ctx context.Context, name string, b []byte) (ImageBudget, error) {
	var out ImageBudget
	if _, _, err := SkinFileDimensions(name, b); err != nil {
		return out, err
	}
	err := c.Call(ctx, OpSkinFile, SkinFile{Name: name, Data: b}, &out)
	return out, err
}

// SetSkinPack gives the device the add-on's skin pack, its JSON, naming the files it has put
// (PutSkinFile). The device checks it whole and answers what it set aside; a pack it refuses comes
// back as an error naming every reason.
func (c *Client) SetSkinPack(ctx context.Context, pack []byte) ([]string, error) {
	if !json.Valid(pack) {
		return nil, bad("a skin pack is JSON")
	}
	var out SkinResult
	err := c.Call(ctx, OpSkinPack, SkinPack{Pack: pack}, &out)
	return out.Warnings, err
}

// ClearSkin lets the add-on's skin pack and every file it put go: the screen wears no skin until the
// next SetSkinPack.
func (c *Client) ClearSkin(ctx context.Context) error {
	return c.Call(ctx, OpSkinClear, None{}, nil)
}
