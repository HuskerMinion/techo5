// Package skinpack defines the TECHO5 skin pack format, its parser, and its validator.
//
// A skin pack is a JSON manifest paired with optional image files (PNG or JPEG). No code runs for a
// skin; every pack is validated before use so a skin cannot make the screen unreadable or exhaust
// device memory.
//
// Manifest format (version 1):
//
//	{
//	  "skin": 1,
//	  "id": "fieldnotes",
//	  "name": "Field notes",
//	  "colors": {
//	    "ground": "#f6f1e3",
//	    "accent": "#1e56b5",
//	    "text": "#1d2430",
//	    "dim": "#5a6270",
//	    "rules": "#d9d1c4",
//	    "card": "#fffaf0",
//	    "on": "#f2c94c"
//	  },
//	  "font": "inter",
//	  "filter": "",
//	  "clock": { "backdrop": "none" },
//	  "card": {
//	    "radius": 14,
//	    "outline": 1.5,
//	    "fill": "texture",
//	    "gradient": "#ece4d2",
//	    "texture": "paper.png",
//	    "shadow": 0,
//	    "glow": 0,
//	    "blur": 0
//	  },
//	  "on": { "style": "fill" },
//	  "background": { "kind": "color", "image": "" }
//	}
//
// Required fields are skin (must be 1), id (1 to 24 lowercase ASCII letters and digits), name (1 to
// 24 printable characters after trimming, with no control characters), and colors with ground,
// accent, text, dim, and rules. Every color is an exact "#rrggbb" hex string. Optional fields default
// to the screen's normal drawing: card color is derived from ground the same way palette.Preset.Card
// does, and on color defaults to accent. Unknown fields anywhere in the JSON are refused.
//
// Optional styling fields:
//   - font: any font name shipped on the device; an unknown font is cleared to "" with a warning.
//   - filter: "" or a named panel filter from Filters ("eink").
//   - clock.backdrop: "", "none", or a named backdrop from Backdrops.
//   - card: radius (0 to 40, in pixels at the Show 5's 960px width; 0 is square, left out keeps each
//     card's own corner), outline (0 to 4), shadow, glow, and blur (each 0 to 1), and fill ("",
//     "solid", "gradient" requiring card.gradient, or "texture" requiring card.texture). blur is
//     frosted glass and glow a soft light of the accent around the card, for the cards that sit on
//     the backdrop (the home clock's panels, the drawn dashboard's tiles): the card shows what is
//     behind it blurred, under its fill made see-through by as much. They are drawn on every screen.
//   - on.style: "", "fill", "glow", "brightness", or "outline".
//   - background.kind: "", "color", "image" (requiring background.image), or "slideshow".
//
// Files: a pack may carry at most 8 image files and at most 4 MiB total across the JSON and all
// files. File names must match ^[a-z0-9_-]{1,32}\.(png|jpg|jpeg)$. Every file named by the manifest
// must be present, and extra unnamed files are refused. Image headers are checked before decoding:
// the image format must match its file extension, width and height must each be 1 to 2560 pixels,
// and total pixels must not exceed 2,304,000 (1920 by 1200).
//
// Readability: text, dim, and accent must each reach at least 4.5:1 WCAG contrast against ground,
// against the card color (explicit or derived), against card.gradient when card.fill is "gradient",
// and against every cell mean in a 16 by 16 grid of any card texture or background image. A pack
// that fails any rule is refused whole.
package skinpack
