package addonapi

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // ValidLook decodes JPEG backgrounds for readability checks
	_ "image/png"  // and PNG backgrounds
	"math"
	"path"
	"slices"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/lib/palette"
	"github.com/HuskerMinion/techo5/echod/internal/lib/skinpack"
)

// Picture layouts for home faces and full-screen pages (look1): an add-on with screen.face or
// screen.full may send a canvas block as the root of its page scene. A canvas puts a background
// image (put with image.put, drawn cover) behind placed slots whose boxes are fractions 0..1 of
// the screen, optionally in one of the device's shipped fonts, with an optional #rrggbb color on
// text slots.
//
// The device enforces every guardrail on the whole canvas at scene.set (and on every scene.patch):
//   - only as the root of a face (screen.face) or a full-screen page (screen.full), never on a
//     card or an ordinary name-bar page, and never nested inside another block;
//   - only existing simple blocks inside slots (CanvasBlocks);
//   - no slot draws outside [0, 1] or overlaps the device's own status pill or a face's small time;
//   - on the Spot, box fractions are of the circle's square and every slot stays inside the circle;
//   - at draw time, every text slot is measured at 4.5:1 WCAG contrast against the decoded
//     background pixels under its box at the screen's size, falling back to the theme's text color
//     on a soft dark backing when it fails;
//   - at draw time, any tappable slot smaller than the device's button height is grown around its
//     center to at least that height in both directions.
//
// ValidLook checks a look pack (look.json plus its PNG or JPEG files, up to MaxLookBudget decoded)
// offline for an author's tests or a look editor, including the 4.5:1 readability check on every
// text slot with an explicit color.

// LevelLook1 is picture layouts (canvas root blocks) for faces (screen.face) and full-screen pages
// (screen.full). A catalog version whose addon.json sets "looks": true requires this level so
// older firmware skips it rather than refusing its canvas scenes at runtime.
const LevelLook1 = "look1"

// LevelLook2 is a canvas image slot that takes a tap (Slot.Press): a tap on it sends touch with the slot's
// id, so an add-on can draw its own control (an LED panel's "NEXT") and have it pressed. A version that
// sets press on a slot requires look2 beside look1: firmware from before it refuses the key.
const LevelLook2 = "look2"

// MaxLookBudget is the most a look pack's PNG and JPEG files may take decoded in RAM all together:
// 8 MB, matching MaxImageBudget.
const MaxLookBudget = MaxImageBudget

// LookFonts are the font names a canvas block may ask for, matching the fonts the device ships for
// skin packs (display.SkinFontKnown): empty for the screen's own font, or one of the built-in and
// skin-only families. Listed here rather than importing internal/lib/fonts so builds without a
// screen (the Dot) and add-ons importing pkg/addonapi do not pull in embedded TTF fonts.
var LookFonts = []string{
	"",
	"inter",
	"museomoderno",
	"exo",
	"overpass",
	"saira",
	"comicneue",
	"opensans",
	"googlesansflex",
	"gomono",
	"antonio",
	"c64",
}

// ValidLookFont reports whether name is a font a canvas block may ask for.
func ValidLookFont(name string) bool {
	return slices.Contains(LookFonts, name)
}

// CanvasBlocks are the block types a canvas slot may hold: the existing leaf and list blocks, never
// containers (column, row, card), layout chrome (divider, spacer), toggles, or a nested canvas.
var CanvasBlocks = []string{
	BlockText,
	BlockButton,
	BlockChip,
	BlockImage,
	BlockProgress,
	BlockDots,
	BlockStepper,
	BlockList,
}

// Slot is one placed block on a canvas (look1): its unique id (for scene.patch and error reports),
// its box [x, y, w, h] as fractions 0..1 of the screen, the block drawn inside it, and an optional
// #rrggbb text color (allowed only on text slots).
type Slot struct {
	ID    string     `json:"id"`
	Box   [4]float64 `json:"box"`
	Block Block      `json:"block"`
	Color string     `json:"color,omitempty"`
	// Press makes an image slot take a tap (look2): the tap sends touch with the slot's id, as a
	// button's does with its own. Only an image slot may set it. The picture is drawn at the slot's
	// box; what takes the finger is grown to the device's button size around it, as any tappable slot.
	Press bool `json:"press,omitempty"`
}

// Canvas constructs a root canvas block with background image name (from image.put, "" for none),
// font (one of LookFonts, "" for the screen's own), and its slots.
func Canvas(imageName, font string, slots ...Slot) Block {
	return Block{Type: BlockCanvas, Image: imageName, Font: font, Slots: slots}
}

// CanvasSlot constructs one slot for a canvas block. An optional #rrggbb color may be passed for a
// text slot.
func CanvasSlot(id string, x, y, w, h float64, b Block, color ...string) Slot {
	s := Slot{ID: id, Box: [4]float64{x, y, w, h}, Block: b}
	if len(color) > 0 {
		s.Color = color[0]
	}
	return s
}

// Default palette colors for ValidLook when LookOptions leaves TextColor, DimColor and Ground all
// zero: the device's default dark theme (walnut ground, cream text, dim text).
const (
	defaultLookGround uint32 = 0x1c1511
	defaultLookText   uint32 = 0xe8dcc8
	defaultLookDim    uint32 = 0x8a7d6c
)

// LookOptions tells ValidCanvas and ValidLook which screen and surface a canvas is checked against.
// The zero value checks a Show 5 (960x480) face without the small time overlay, using the device's
// default dark theme colors for text slots that omit color.
type LookOptions struct {
	// Width and Height are the target screen's pixel dimensions. When either is zero, they default
	// to 960x480 (Show 5), or 480x480 when Round is true (Spot).
	Width, Height int
	// Round selects the Echo Spot's circular screen: box fractions are of the circle's square and
	// every corner of every slot must lie inside the circle.
	Round bool
	// Face is true when the canvas is drawn as a home face (screen.face), reserving the device's
	// top-center status pill on rectangular screens. When both Face and Full are false, Face is
	// assumed.
	Face bool
	// Full is true when the canvas is drawn as a full-screen page (screen.full), reserving the
	// top-right status pill and close button on rectangular screens or the foot close button on
	// the Spot.
	Full bool
	// ShowTime is true when a home face sets "face": {"time": true} in addon.json, reserving the
	// small time overlay's area (top left on a Show, top center on the Spot).
	ShowTime bool
	// Ground is the 0xRRGGBB backdrop color used by ValidLook when compositing semi-transparent
	// background pixels and when a canvas has no background image. TextColor and DimColor are kept
	// for compatibility; text slots that omit color use the device's own readability fallback. When
	// all three are zero, the default dark palette (cream, dim, walnut) is used.
	TextColor uint32
	DimColor  uint32
	Ground    uint32
}

// normalized returns opts with defaults filled in for zero dimensions, surface and palette.
func (o LookOptions) normalized() LookOptions {
	if o.Width <= 0 || o.Height <= 0 {
		if o.Round {
			o.Width, o.Height = 480, 480
		} else {
			o.Width, o.Height = 960, 480
		}
	}
	if !o.Face && !o.Full {
		o.Face = true
	}
	if o.TextColor == 0 && o.DimColor == 0 && o.Ground == 0 {
		o.TextColor = defaultLookText
		o.DimColor = defaultLookDim
		o.Ground = defaultLookGround
	} else if o.DimColor == 0 && o.TextColor != 0 {
		o.DimColor = o.TextColor
	}
	return o
}

// canvas validates a BlockCanvas during sceneCheck. It is called only when b.Type == BlockCanvas.
func (c *sceneCheck) canvas(b *Block, depth int) error {
	if depth != 1 {
		return badScene("a canvas may only be the root of a scene")
	}
	if b.Image != "" {
		if !ValidName(b.Image) {
			return badScene("canvas image %q is not a name (lowercase letters, digits and underscores, starting with a letter)", b.Image)
		}
		if c.images++; c.images > MaxImages {
			return tooLarge("a %s holds at most %d images", c.target(), MaxImages)
		}
	}
	if !ValidLookFont(b.Font) {
		return badScene("canvas font %q is not a shipped font", b.Font)
	}
	for i := range b.Slots {
		if err := c.slot(&b.Slots[i], depth); err != nil {
			return err
		}
	}
	return nil
}

// slot validates one canvas slot structurally (id, box bounds, allowed block type, text color, and
// the slot's block itself).
func (c *sceneCheck) slot(s *Slot, depth int) error {
	if s.ID == "" {
		return badScene("a canvas slot needs an id")
	}
	if !ValidName(s.ID) {
		return badScene("slot id %q is not a name (lowercase letters, digits and underscores, starting with a letter)", s.ID)
	}
	if c.ids[s.ID] {
		return badScene("slot id %q is given twice in one scene", s.ID)
	}
	c.ids[s.ID] = true
	if err := validSlotBox(s.ID, s.Box); err != nil {
		return err
	}
	if !slices.Contains(CanvasBlocks, s.Block.Type) {
		return badScene("slot %q holds %s, which a canvas slot may not hold (allowed: %s)",
			s.ID, cmp.Or(s.Block.Type, "a block with no type"), strings.Join(CanvasBlocks, ", "))
	}
	if s.Color != "" {
		if s.Block.Type != BlockText {
			return badScene("slot %q sets color, which only a text slot may set", s.ID)
		}
		if _, ok := skinpack.ParseHexColor(s.Color); !ok {
			return badScene("slot %q color %q is not a #rrggbb hex color", s.ID, s.Color)
		}
	}
	if s.Press {
		if s.Block.Type != BlockImage {
			return badScene("slot %q sets press, which only an image slot may set", s.ID)
		}
		if c.pressed++; c.pressed > MaxPressedImages {
			return badScene("a scene may have at most %d image slots that take a tap", MaxPressedImages)
		}
	}
	// A slot and its direct block may share the same id (for example, slot id "play" holding
	// button id "play"); sceneCheck.block recognizes that pair without reporting a duplicate id.
	c.slotID = s.ID
	err := c.block(&s.Block, depth+1, BlockCanvas)
	c.slotID = ""
	return err
}

// validSlotBox checks that box = [x, y, w, h] has finite fractions with positive size and lies
// completely inside [0, 1] in both axes.
func validSlotBox(id string, box [4]float64) error {
	for _, v := range box {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return badScene("slot %q box must contain finite numbers", id)
		}
	}
	x, y, w, h := box[0], box[1], box[2], box[3]
	const eps = 1e-9
	switch {
	case w <= 0 || h <= 0:
		return badScene("slot %q box width and height must be greater than 0", id)
	case x < -eps || y < -eps || x+w > 1+eps || y+h > 1+eps:
		return badScene("slot %q box [%.3f, %.3f, %.3f, %.3f] extends outside the screen [0, 1]", id, x, y, w, h)
	}
	return nil
}

// inSpotCircle reports whether all four corners of box lie inside the circle inscribed in the
// [0, 1] x [0, 1] square (center (0.5, 0.5), radius 0.5).
func inSpotCircle(box [4]float64) bool {
	x, y, w, h := box[0], box[1], box[2], box[3]
	corners := [4][2]float64{
		{x, y},
		{x + w, y},
		{x, y + h},
		{x + w, y + h},
	}
	const maxR2 = 0.25 + 1e-9
	for _, pt := range corners {
		dx, dy := pt[0]-0.5, pt[1]-0.5
		if dx*dx+dy*dy > maxR2 {
			return false
		}
	}
	return true
}

// reservedZone is a screen area owned by the device that no canvas slot may overlap.
type reservedZone struct {
	name string
	box  [4]float64
}

// reservedZones returns the device-owned rectangles (as fractions of opts.Width x opts.Height) that
// no canvas slot may overlap on the target screen and surface.
//
// The pixel dimensions match display's header pill (render.go:headerAt), full-page close button and
// pill (addon_screen.go:addonPillAt, addon_display.go:addonFullRooms), and face small time overlay
// (addon_face.go:drawFaceTime), scaled from the Show 5's 960 px width the same way paint.s scales.
func reservedZones(opts LookOptions) []reservedZone {
	o := opts.normalized()
	w, h := float64(o.Width), float64(o.Height)
	var zones []reservedZone
	if o.Round {
		if o.ShowTime {
			// drawFaceTime on Spot: centered at top of circle, y = 30, ~136x34 px on 480x480.
			zones = append(zones, reservedZone{
				name: "the face's small time",
				box:  [4]float64{166.0 / 480.0, 28.0 / 480.0, 148.0 / 480.0, 38.0 / 480.0},
			})
		}
		if o.Full {
			// addonFullRooms on Spot: round × close button at foot of circle, Rect(214, 418, 266, 470).
			zones = append(zones, reservedZone{
				name: "the page's close button",
				box:  [4]float64{214.0 / 480.0, 418.0 / 480.0, 52.0 / 480.0, 52.0 / 480.0},
			})
		}
		return zones
	}
	scale := func(n int) float64 {
		return float64((n*o.Width + 480) / 960)
	}
	if o.Face {
		// headerAt on a Show face: top-center status pill ("Microphone off", lost link), within
		// headerH = 36 px from the top edge, up to 440 px wide centered.
		halfW := scale(220)
		zones = append(zones, reservedZone{
			name: "the device's status pill",
			box:  [4]float64{(w/2 - halfW) / w, 0, (2 * halfW) / w, scale(36) / h},
		})
	}
	if o.Full {
		// addonPillAt + addonFullRooms on a Show screen.full page: top-right × close button plus
		// the status pill drawn immediately to its left.
		rw := scale(460)
		zones = append(zones, reservedZone{
			name: "the device's status pill and close button",
			box:  [4]float64{(w - rw) / w, 0, rw / w, scale(60) / h},
		})
	}
	if o.ShowTime {
		// drawFaceTime on a Show face: top-left at (cardInBase=14, 14), up to ~184x48 px.
		in := scale(14)
		zones = append(zones, reservedZone{
			name: "the face's small time",
			box:  [4]float64{in / w, in / h, scale(184) / w, scale(48) / h},
		})
	}
	return zones
}

// boxesOverlap reports whether two [x, y, w, h] boxes have positive overlapping area. Boxes that
// merely touch at an edge do not overlap.
func boxesOverlap(a, b [4]float64) bool {
	const eps = 1e-9
	return a[0] < b[0]+b[2]-eps && b[0] < a[0]+a[2]-eps &&
		a[1] < b[1]+b[3]-eps && b[1] < a[1]+a[3]-eps
}

// ValidCanvas validates a canvas root block whole against the target screen and surface in opts:
// every structural scene rule (ValidScene), plus Spot circle containment when opts.Round is true
// and non-overlap with the device's own pill, close button (for screen.full), and face small time
// (when opts.ShowTime is true). Returns an *Error (too_large or bad_request) on refusal.
func ValidCanvas(root Block, opts LookOptions, timer func(string) bool) error {
	if root.Type != BlockCanvas {
		return badScene("expected a canvas block, not %q", root.Type)
	}
	if err := ValidScene(OnPage, root, timer); err != nil {
		return err
	}
	o := opts.normalized()
	zones := reservedZones(o)
	for i := range root.Slots {
		s := &root.Slots[i]
		if o.Round && !inSpotCircle(s.Box) {
			return badScene("slot %q extends outside the Spot's circle", s.ID)
		}
		for _, z := range zones {
			if boxesOverlap(s.Box, z.box) {
				return badScene("slot %q overlaps %s", s.ID, z.name)
			}
		}
	}
	return nil
}

// lookImageCost checks one image file belonging to a look pack (PNG or JPEG, at most MaxImage
// encoded bytes, valid dimensions within ImageSize) and returns its image.put name (the stem
// without extension) and its decoded byte cost toward MaxLookBudget.
//
// Keys in files may be either look-pack file names ("bg.png", "dial.jpg", "cover.jpeg") or bare
// image.put names ("bg", "dial") when checked directly from memory.
func lookImageCost(fname string, data []byte) (stem string, cost int, err error) {
	if strings.ContainsAny(fname, "/\\") {
		return "", 0, badScene("look file %q must be a plain file name, not a path", fname)
	}
	if len(data) > MaxImage {
		return "", 0, tooLarge("look file %q is at most %d bytes; it is %d", fname, MaxImage, len(data))
	}
	if strings.Contains(fname, ".") {
		w, h, err := skinpack.CheckFile(fname, data)
		if err != nil {
			return "", 0, badScene("%v", err)
		}
		if err := ImageSize(w, h); err != nil {
			return "", 0, err
		}
		ext := path.Ext(fname)
		stem = strings.TrimSuffix(fname, ext)
		if !ValidName(stem) {
			return "", 0, badScene("look file %q name %q is not a valid image name (lowercase letters, digits and underscores, starting with a letter)", fname, stem)
		}
		cost, err = skinpack.CheckFileCost(fname, data)
		if err != nil {
			return "", 0, badScene("%v", err)
		}
		return stem, cost, nil
	}
	if !ValidName(fname) {
		return "", 0, badScene("look file %q is not a valid image name (lowercase letters, digits and underscores, starting with a letter)", fname)
	}
	if !bytes.HasPrefix(data, pngMagic) && !bytes.HasPrefix(data, jpegMagic) {
		return "", 0, badScene("look file %q must be a PNG or JPEG", fname)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg") {
		return "", 0, badScene("look file %q does not read as a PNG or JPEG", fname)
	}
	if err := ImageSize(cfg.Width, cfg.Height); err != nil {
		return "", 0, err
	}
	cost, err = skinpack.CheckFileCost(fname+"."+format, data)
	if err != nil {
		return "", 0, badScene("%v", err)
	}
	return fname, cost, nil
}

// ValidLook checks a look pack's look.json and its PNG/JPEG image files against opts, reporting
// every problem found in one pass (via errors.Join), as ValidSkinPack does for skin packs:
//   - strict JSON parsing of look.json as a root canvas block;
//   - image file headers, PNG/JPEG format, image names, and the 8 MB decoded budget (MaxLookBudget);
//   - shipped font check (ValidLookFont), slot block types, slot ids, box bounds, overlap with the
//     device's status pill and a face's small time, and Spot circle containment;
//   - 4.5:1 WCAG contrast of every text slot with an explicit color measured against the decoded
//     background image under its box at the target screen's size (skinpack.CoverRegionContrast).
func ValidLook(look []byte, files map[string][]byte, opts LookOptions) error {
	var root Block
	if err := Unmarshal(look, &root); err != nil {
		return badScene("look.json: %v", err)
	}
	if root.Type != BlockCanvas {
		return badScene("look.json must be a canvas block, not %q", cmp.Or(root.Type, "empty"))
	}
	o := opts.normalized()
	var errs []error

	// Validate every provided image file and sum decoded RAM cost against MaxLookBudget.
	byName := make(map[string][]byte, len(files))
	used := 0
	fnames := make([]string, 0, len(files))
	for k := range files {
		fnames = append(fnames, k)
	}
	slices.Sort(fnames)
	for _, fname := range fnames {
		data := files[fname]
		stem, cost, err := lookImageCost(fname, data)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if _, dup := byName[stem]; dup {
			errs = append(errs, badScene("look pack contains two files for image name %q", stem))
			continue
		}
		byName[stem] = data
		used += cost
	}
	if used > MaxLookBudget {
		errs = append(errs, tooLarge("look pack images decode to %d bytes, over the %d byte budget", used, MaxLookBudget))
	}

	// Check font, structural scene validity, and per-slot geometry/overlap so every problem is
	// reported together rather than stopping at the first one.
	if !ValidLookFont(root.Font) {
		errs = append(errs, badScene("canvas font %q is not a shipped font", root.Font))
	}
	// Run full structural scene validation (excluding font, already checked above if invalid).
	probe := root
	if !ValidLookFont(probe.Font) {
		probe.Font = ""
	}
	// Also test structure independent of per-slot box bounds by checking every slot individually
	// first, then running ValidScene only if boxes and slot types are valid or collecting scene err.
	zones := reservedZones(o)
	slotBoxOK := make([]bool, len(root.Slots))
	slotErrs := 0
	for i := range root.Slots {
		s := &root.Slots[i]
		name := cmp.Or(s.ID, fmt.Sprintf("#%d", i))
		if err := validSlotBox(name, s.Box); err != nil {
			errs = append(errs, err)
			slotErrs++
			continue
		}
		slotBoxOK[i] = true
		if o.Round && !inSpotCircle(s.Box) {
			errs = append(errs, badScene("slot %q extends outside the Spot's circle", name))
		}
		for _, z := range zones {
			if boxesOverlap(s.Box, z.box) {
				errs = append(errs, badScene("slot %q overlaps %s", name, z.name))
			}
		}
	}
	if slotErrs == 0 {
		if err := ValidScene(OnPage, probe, nil); err != nil {
			errs = append(errs, err)
		}
	}

	// Verify referenced image files exist and decode the background for readability checks.
	var bgImg image.Image
	if root.Image != "" {
		if data, ok := byName[root.Image]; !ok {
			errs = append(errs, badScene("background image %q is missing from the look's files", root.Image))
		} else {
			img, _, err := image.Decode(bytes.NewReader(data))
			if err != nil {
				errs = append(errs, badScene("background image %q could not be decoded: %v", root.Image, err))
			} else if err := ImageSize(img.Bounds().Dx(), img.Bounds().Dy()); err != nil {
				errs = append(errs, err)
			} else {
				bgImg = img
			}
		}
	}
	for i := range root.Slots {
		s := &root.Slots[i]
		for _, imgName := range s.Block.Images() {
			if _, ok := byName[imgName]; !ok {
				errs = append(errs, badScene("slot %q names image %q, which is missing from the look's files", cmp.Or(s.ID, fmt.Sprintf("#%d", i)), imgName))
			}
		}
	}

	// Readability check (4.5:1 WCAG contrast) for every text slot with an explicit color and a
	// valid box. Text slots that omit color use the device's own theme color and readability
	// fallback.
	if bgImg != nil || root.Image == "" {
		for i := range root.Slots {
			s := &root.Slots[i]
			if !slotBoxOK[i] || s.Block.Type != BlockText || s.Color == "" {
				continue
			}
			ink, ok := skinpack.ParseHexColor(s.Color)
			if !ok {
				// Already reported by scene validation when slotErrs == 0; report if skipped.
				if slotErrs > 0 {
					errs = append(errs, badScene("slot %q color %q is not a #rrggbb hex color", cmp.Or(s.ID, fmt.Sprintf("#%d", i)), s.Color))
				}
				continue
			}
			var ratio float64
			var worstBg uint32
			if bgImg != nil {
				ratio, worstBg = skinpack.CoverRegionContrast(bgImg, o.Width, o.Height, s.Box, ink, o.Ground)
			} else {
				ratio, worstBg = palette.Contrast(ink, o.Ground), o.Ground
			}
			if ratio < skinpack.MinContrast {
				errs = append(errs, badScene("slot %q text #%06x on background #%06x reads at %.2f:1; %.1f:1 is needed",
					cmp.Or(s.ID, fmt.Sprintf("#%d", i)), ink&0xffffff, worstBg&0xffffff, ratio, skinpack.MinContrast))
			}
		}
	}

	return errors.Join(errs...)
}
