package skinpack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/HuskerMinion/techo5/echod/internal/lib/palette"
)

const (
	// Version is the only skin pack format version supported by this package.
	Version = 1

	// MinContrast is the minimum WCAG contrast ratio required between foreground colors
	// (text, dim, accent) and every surface behind them.
	MinContrast = 4.5

	// MaxBytes is the most a pack may be, its JSON and its files together.
	MaxBytes = 4 << 20
	// MaxFiles is how many files a pack may have.
	MaxFiles = 8

	defaultMaxBytes = MaxBytes
	defaultMaxFiles = MaxFiles
	maxIDLen        = 24
	maxNameLen      = 24
	maxCardRadius   = 40
	maxCardOutline  = 4
)

// Filters lists the named panel filters a skin pack may request.
var Filters = []string{"eink"}

// Backdrops lists the named home clock backdrops a skin pack may request.
var Backdrops = []string{
	"lcars", "c64", "basic", "synthwave", "hal", "prairie", "earthrise", "controlroom", "jarvis",
}

var (
	cardFills       = []string{"solid", "gradient", "texture"}
	onStyles        = []string{"fill", "glow", "brightness", "outline"}
	backgroundKinds = []string{"color", "image", "slideshow"}
)

// Options configures Parse. MaxBytes and MaxFiles may lower the built-in limits (4 MiB and 8 files)
// but never raise them; zero or negative values use the defaults. KnownFont, when non-nil, reports
// whether a font name is available on the device.
type Options struct {
	MaxBytes  int
	MaxFiles  int
	KnownFont func(string) bool
}

// Pack is a validated skin pack ready for the display to use.
type Pack struct {
	ID         string
	Name       string
	Colors     Colors
	Font       string
	Filter     string
	Clock      Clock
	Card       Card
	On         On
	Background Background
	Files      map[string][]byte
}

// Colors holds a pack's palette as 0xRRGGBB values. After Parse succeeds, Card and On are always
// populated (Card derived from Ground via palette.Preset.Card when omitted; On copied from Accent
// when omitted). CardSet and OnSet report whether the manifest gave colors.card and colors.on.
type Colors struct {
	Ground, Accent, Text, Dim, Rules, Card, On uint32
	CardSet, OnSet                             bool
}

// Preset converts the five core theme roles into a palette.Preset under name.
func (c Colors) Preset(name string) palette.Preset {
	return palette.Preset{
		Name:   name,
		Ground: c.Ground,
		Accent: c.Accent,
		Text:   c.Text,
		Dim:    c.Dim,
		Rules:  c.Rules,
	}
}

// Clock configures art drawn behind the home clock.
type Clock struct {
	Backdrop string
}

// Card configures how cards and tiles are shaped and filled. A field left out is the screen's own
// look; only the corner needs telling apart from 0, since a square corner is a look of its own.
type Card struct {
	Radius    float64
	RadiusSet bool // false: the pack left radius out, and each card keeps its own corner
	Outline   float64
	Fill      string
	Gradient  uint32
	Texture   string
	Shadow    float64
	Glow      float64
	Blur      float64
}

// On configures how active controls (such as lit lights) indicate their state.
type On struct {
	Style string
}

// Background configures what is drawn behind the clock and dashboard.
type Background struct {
	Kind  string
	Image string
}

// rawPack mirrors the JSON manifest so unknown fields are refused at every level.
type rawPack struct {
	Skin       *int          `json:"skin"`
	ID         string        `json:"id"`
	Name       string        `json:"name"`
	Colors     rawColors     `json:"colors"`
	Font       string        `json:"font"`
	Filter     string        `json:"filter"`
	Clock      rawClock      `json:"clock"`
	Card       rawCard       `json:"card"`
	On         rawOn         `json:"on"`
	Background rawBackground `json:"background"`
}

type rawColors struct {
	Ground string `json:"ground"`
	Accent string `json:"accent"`
	Text   string `json:"text"`
	Dim    string `json:"dim"`
	Rules  string `json:"rules"`
	Card   string `json:"card"`
	On     string `json:"on"`
}

type rawClock struct {
	Backdrop string `json:"backdrop"`
}

type rawCard struct {
	Radius   *float64 `json:"radius"`
	Outline  float64  `json:"outline"`
	Fill     string   `json:"fill"`
	Gradient string   `json:"gradient"`
	Texture  string   `json:"texture"`
	Shadow   float64  `json:"shadow"`
	Glow     float64  `json:"glow"`
	Blur     float64  `json:"blur"`
}

type rawOn struct {
	Style string `json:"style"`
}

type rawBackground struct {
	Kind  string `json:"kind"`
	Image string `json:"image"`
}

// Parse decodes and validates a skin pack manifest and its accompanying files. If any rule fails,
// Parse returns (nil, warnings, err) and refuses the pack whole. Unknown fonts are not errors: when
// opt.KnownFont reports a font missing, Pack.Font is cleared to "" and a warning is returned.
func Parse(manifest []byte, files map[string][]byte, opt Options) (*Pack, []string, error) {
	maxBytes := defaultMaxBytes
	if opt.MaxBytes > 0 && opt.MaxBytes < maxBytes {
		maxBytes = opt.MaxBytes
	}
	maxFiles := defaultMaxFiles
	if opt.MaxFiles > 0 && opt.MaxFiles < maxFiles {
		maxFiles = opt.MaxFiles
	}
	if err := checkPackLimits(manifest, files, maxBytes, maxFiles); err != nil {
		return nil, nil, err
	}

	raw, err := decodeManifest(manifest)
	if err != nil {
		return nil, nil, err
	}

	var (
		pack     Pack
		warnings []string
		errs     []error
	)

	if raw.Skin == nil {
		errs = append(errs, fmt.Errorf("skin is required (must be %d)", Version))
	} else if *raw.Skin != Version {
		errs = append(errs, fmt.Errorf("skin version %d is not supported; expected %d", *raw.Skin, Version))
	}

	if raw.ID == "" {
		errs = append(errs, errors.New("id is required"))
	} else if !validID(raw.ID) {
		errs = append(errs, fmt.Errorf("id %q must be 1 to %d lowercase ASCII letters or digits", raw.ID, maxIDLen))
	} else {
		pack.ID = raw.ID
	}

	name, nameErr := validateName(raw.Name)
	if nameErr != nil {
		errs = append(errs, nameErr)
	} else {
		pack.Name = name
	}

	colors, colorsOK, colorErrs := validateColors(raw.Colors)
	pack.Colors = colors
	errs = append(errs, colorErrs...)

	pack.Font = raw.Font
	if pack.Font != "" && opt.KnownFont != nil && !opt.KnownFont(pack.Font) {
		warnings = append(warnings, fmt.Sprintf("font %q is not on this device; the default font is used", pack.Font))
		pack.Font = ""
	}

	if raw.Filter != "" && !slices.Contains(Filters, raw.Filter) {
		errs = append(errs, fmt.Errorf("filter %q is not supported; expected one of %s", raw.Filter, strings.Join(Filters, ", ")))
	} else {
		pack.Filter = raw.Filter
	}

	if raw.Clock.Backdrop != "" && raw.Clock.Backdrop != "none" && !slices.Contains(Backdrops, raw.Clock.Backdrop) {
		errs = append(errs, fmt.Errorf("clock.backdrop %q is not supported; expected none or one of %s",
			raw.Clock.Backdrop, strings.Join(Backdrops, ", ")))
	} else {
		pack.Clock.Backdrop = raw.Clock.Backdrop
	}

	card, gradientOK, cardErrs := validateCard(raw.Card)
	pack.Card = card
	errs = append(errs, cardErrs...)

	if raw.On.Style != "" && !slices.Contains(onStyles, raw.On.Style) {
		errs = append(errs, fmt.Errorf("on.style %q is not supported; expected one of %s",
			raw.On.Style, strings.Join(onStyles, ", ")))
	} else {
		pack.On.Style = raw.On.Style
	}

	bg, bgErrs := validateBackground(raw.Background)
	pack.Background = bg
	errs = append(errs, bgErrs...)

	validImages, fileErrs := validateFiles(&pack, files)
	errs = append(errs, fileErrs...)

	if colorsOK {
		errs = append(errs, checkSolidContrast(pack.Colors, pack.Card, gradientOK)...)
		errs = append(errs, checkImageContrast(&pack, validImages)...)
	}

	if len(errs) > 0 {
		return nil, warnings, errors.Join(errs...)
	}

	if len(validImages) > 0 {
		pack.Files = make(map[string][]byte, len(validImages))
		for k, v := range validImages {
			pack.Files[k] = bytes.Clone(v)
		}
	}
	return &pack, warnings, nil
}

// checkPackLimits verifies total byte size and file count before parsing JSON or inspecting images.
func checkPackLimits(manifest []byte, files map[string][]byte, maxBytes, maxFiles int) error {
	var errs []error
	if len(files) > maxFiles {
		errs = append(errs, fmt.Errorf("pack has %d files; at most %d allowed", len(files), maxFiles))
	}
	total := int64(len(manifest))
	for _, data := range files {
		total += int64(len(data))
	}
	if total > int64(maxBytes) {
		errs = append(errs, fmt.Errorf("pack is %d bytes; at most %d bytes allowed", total, maxBytes))
	}
	return errors.Join(errs...)
}

// decodeManifest parses JSON strictly, rejecting unknown fields and any trailing data.
func decodeManifest(manifest []byte) (rawPack, error) {
	trimmed := bytes.TrimSpace(manifest)
	if len(trimmed) == 0 {
		return rawPack{}, errors.New("manifest is empty")
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return rawPack{}, errors.New("manifest must be a JSON object")
	}
	var raw rawPack
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return rawPack{}, fmt.Errorf("invalid manifest JSON: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return rawPack{}, errors.New("manifest has trailing data after the JSON object")
	}
	return raw, nil
}

// validID reports whether s matches ^[a-z0-9]{1,24}$.
func validID(s string) bool {
	if len(s) < 1 || len(s) > maxIDLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// validateName checks that name contains no control characters, trims whitespace, and verifies it
// has 1 to 24 printable runes.
func validateName(raw string) (string, error) {
	for _, r := range raw {
		if unicode.IsControl(r) {
			return "", fmt.Errorf("name %q must not contain control characters", raw)
		}
	}
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", errors.New("name is required")
	}
	if n := utf8.RuneCountInString(name); n > maxNameLen {
		return "", fmt.Errorf("name %q is %d characters; at most %d allowed", name, n, maxNameLen)
	}
	for _, r := range name {
		if !unicode.IsPrint(r) {
			return "", fmt.Errorf("name %q must contain only printable characters", name)
		}
	}
	return name, nil
}

// validateColors parses required and optional palette colors and derives omitted Card and On.
// colorsOK is true when the colors needed for contrast checks (ground, accent, text, dim, and card)
// are all valid.
func validateColors(raw rawColors) (c Colors, colorsOK bool, errs []error) {
	colorsOK = true
	req := func(field, s string, dst *uint32, affectsContrast bool) {
		if s == "" {
			errs = append(errs, fmt.Errorf("colors.%s is required", field))
			if affectsContrast {
				colorsOK = false
			}
			return
		}
		v, ok := parseHexColor(s)
		if !ok {
			errs = append(errs, fmt.Errorf("colors.%s must be #rrggbb, got %q", field, s))
			if affectsContrast {
				colorsOK = false
			}
			return
		}
		*dst = v
	}

	req("ground", raw.Ground, &c.Ground, true)
	req("accent", raw.Accent, &c.Accent, true)
	req("text", raw.Text, &c.Text, true)
	req("dim", raw.Dim, &c.Dim, true)
	req("rules", raw.Rules, &c.Rules, false)

	if raw.Card != "" {
		v, ok := parseHexColor(raw.Card)
		if !ok {
			errs = append(errs, fmt.Errorf("colors.card must be #rrggbb, got %q", raw.Card))
			colorsOK = false
		} else {
			c.Card, c.CardSet = v, true
		}
	} else if colorsOK {
		c.Card = c.Preset("").Card()
	}

	if raw.On != "" {
		v, ok := parseHexColor(raw.On)
		if !ok {
			errs = append(errs, fmt.Errorf("colors.on must be #rrggbb, got %q", raw.On))
		} else {
			c.On, c.OnSet = v, true
		}
	} else {
		c.On = c.Accent
	}

	return c, colorsOK, errs
}

// validateCard checks card geometry, fill mode, and fill-specific fields.
func validateCard(raw rawCard) (c Card, gradientOK bool, errs []error) {
	if raw.Radius != nil && !inRange(*raw.Radius, 0, maxCardRadius) {
		errs = append(errs, fmt.Errorf("card.radius must be 0 to %d, got %v", maxCardRadius, *raw.Radius))
	}
	if !inRange(raw.Outline, 0, maxCardOutline) {
		errs = append(errs, fmt.Errorf("card.outline must be 0 to %d, got %v", maxCardOutline, raw.Outline))
	}
	if !inRange(raw.Shadow, 0, 1) {
		errs = append(errs, fmt.Errorf("card.shadow must be 0 to 1, got %v", raw.Shadow))
	}
	if !inRange(raw.Glow, 0, 1) {
		errs = append(errs, fmt.Errorf("card.glow must be 0 to 1, got %v", raw.Glow))
	}
	if !inRange(raw.Blur, 0, 1) {
		errs = append(errs, fmt.Errorf("card.blur must be 0 to 1, got %v", raw.Blur))
	}

	if raw.Fill != "" && !slices.Contains(cardFills, raw.Fill) {
		errs = append(errs, fmt.Errorf("card.fill %q is not supported; expected one of %s",
			raw.Fill, strings.Join(cardFills, ", ")))
	}

	if raw.Gradient != "" {
		v, ok := parseHexColor(raw.Gradient)
		if !ok {
			errs = append(errs, fmt.Errorf("card.gradient must be #rrggbb, got %q", raw.Gradient))
		} else {
			c.Gradient = v
			gradientOK = true
		}
	} else if raw.Fill == "gradient" {
		errs = append(errs, errors.New("card.gradient is required when card.fill is \"gradient\""))
	}

	if raw.Fill == "texture" && raw.Texture == "" {
		errs = append(errs, errors.New("card.texture is required when card.fill is \"texture\""))
	}

	if raw.Radius != nil {
		c.Radius, c.RadiusSet = *raw.Radius, true
	}
	c.Outline = raw.Outline
	c.Fill = raw.Fill
	c.Texture = raw.Texture
	c.Shadow = raw.Shadow
	c.Glow = raw.Glow
	c.Blur = raw.Blur
	return c, gradientOK, errs
}

// validateBackground checks background.kind and its required image field.
func validateBackground(raw rawBackground) (Background, []error) {
	var errs []error
	if raw.Kind != "" && !slices.Contains(backgroundKinds, raw.Kind) {
		errs = append(errs, fmt.Errorf("background.kind %q is not supported; expected one of %s",
			raw.Kind, strings.Join(backgroundKinds, ", ")))
	}
	if raw.Kind == "image" && raw.Image == "" {
		errs = append(errs, errors.New("background.image is required when background.kind is \"image\""))
	}
	return Background(raw), errs
}

// ParseHexColor parses an exact "#rrggbb" hex color string into 0xRRGGBB.
func ParseHexColor(s string) (uint32, bool) { return parseHexColor(s) }

// parseHexColor parses an exact "#rrggbb" hex color string into 0xRRGGBB.
func parseHexColor(s string) (uint32, bool) {
	if len(s) != 7 || s[0] != '#' {
		return 0, false
	}
	var v uint32
	for i := 1; i < 7; i++ {
		c := s[i]
		var d uint32
		switch {
		case c >= '0' && c <= '9':
			d = uint32(c - '0')
		case c >= 'a' && c <= 'f':
			d = uint32(c-'a') + 10
		case c >= 'A' && c <= 'F':
			d = uint32(c-'A') + 10
		default:
			return 0, false
		}
		v = v<<4 | d
	}
	return v, true
}

// inRange reports whether v lies in [lo, hi]; NaN and infinities return false.
func inRange(v, lo, hi float64) bool {
	return v >= lo && v <= hi
}
