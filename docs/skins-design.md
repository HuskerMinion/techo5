# Skins as packs — design

A skin is a whole look for the screen: colors, font, the cards' shape, what is behind them and how
something that is on shows it. Skins used to be Go code, so only the firmware could add one. Now:

- A skin is **data**: a small JSON description plus a few images, a *skin pack*.
- **One skin dresses the whole device**: the home clock, the drawn dashboard, settings, timers and
  the turn screen's accents, not only dashboard cards.
- Packs come three ways: **built in** (the ten skins, rewritten as packs, plus Field notes), **from an
  add-on** (API level `skin1`), and **from the Home Assistant theme** (as the drawn dashboard does).
- **Readable by rule**: every pack is checked before it is taken, so a skin can never make the clock
  unreadable across a room.
- **No code runs for a skin**, so a community pack is cheap to review and safe to install.

## Choices

- Fonts: only the fonts the firmware already ships (`lib/fonts`). No font files in packs.
- No tap sounds.
- No new settings: the Screen skin select lists every skin, built-in and add-on alike. Day and night
  looks are a Home Assistant automation on that select.

## Where the code is

- `echod/internal/lib/skinpack`: the format, its parser and the readability check.
- `echod/internal/feature/display/skinpacks/`: the built-in packs.
- `echod/internal/feature/display/skin.go`, `skin_looks.go`, `skin_packs.go`, `skin_cards*.go`:
  the skin list, how a pack is applied, and how cards are drawn from a pack.
- `skin_backdrops.go`, `skin_lcars.go`, `skin_c64.go`, `skin_jarvis.go`: named backdrops drawn behind the
  home clock.
- `echod/pkg/addonapi/skin.go`, `pkg/addonapi/serve/skin.go`, `internal/feature/display/addon_skin.go`:
  skins from add-ons.
- `tools/golden/skins.sh`: hashes every preview in every skin.

## The pack format

```json
{
  "skin": 1,
  "id": "fieldnotes",
  "name": "Field notes",
  "colors": { "ground": "#f6f1e3", "accent": "#2f6fd6", "text": "#1d2430", "dim": "#5a6270", "rules": "#d9d1c4", "card": "#fffaf0", "on": "#f2c94c" },
  "font": "inter",
  "filter": "",
  "clock": { "backdrop": "none" },
  "card": { "radius": 14, "outline": 1.5, "fill": "solid", "gradient": "#ece4d2", "texture": "paper.png", "shadow": 0, "glow": 0, "blur": 0 },
  "on": { "style": "fill" },
  "background": { "kind": "color", "image": "" }
}
```

- **One palette per pack**, in the five roles the screen has (ground, accent, text, dim, rules), plus
  `card` (default: a step off the ground) and `on` (default: the accent).
- `id` is what the config keeps (`[a-z0-9]{1,24}`); `name` is what the select lists.
- Anything left out draws as the plain screen does, so a simple pack only needs colors and a font.
- `card.fill`: `solid`, `gradient` (two stops), or `texture` (a tiled image in the pack).
- `on.style`: `fill`, `glow`, `brightness` (a light's tile filled to its brightness), `outline`.
- `background.kind`: `color`, `image` (from the pack), `slideshow` (the photo slideshow).
- `filter`: `eink` (named filters, in code). `clock.backdrop`: `lcars`, `c64`, `basic`, `synthwave`,
  `hal`, `prairie`, `earthrise`, `controlroom`, `jarvis` (named backdrops, in code).
- `font`: a name `lib/fonts` knows; anything else falls back to the default and the check says so.
- Images: PNG or JPEG, at most 8, a pack at most 4 MB, each at most 2560 pixels a side and 2,304,000 pixels (1920 by 1200),
  checked by header before any decode; all of a pack's images together at most 16 MB decoded (four bytes a pixel, eight for a 16-bit
  PNG).
- Effects: `card.blur` (frosted glass) and `card.glow`.

## The readability check

One function, used by the built-ins' tests, the add-on server, `ValidSkinPack` for add-on authors and
`mkcatalog`. Every text color (text, dim, accent) is checked against its ground, its card, a
gradient's whole run and every cell of a texture or background image, at **4.5:1 or more** (WCAG
AA; the readable skins keep their 7:1 test). Required fields must be present, sizes and image counts
in bounds, and unknown fields are refused with a plain reason. A pack that fails is refused whole,
and the screen stays on the skin it had.

Commodore 64's words (3.1:1, the real machine's colors) are a paler lilac at 7.0:1, and Synthwave's
pink accent went from 4.3:1 to 4.5:1 on a card, so the built-ins pass the same rule.

A frosted card is a mix of the card's own color and the backdrop, which may be a picture the check
never saw (the house's photos, the weather art). Each card's fill is laid over its frost no thinner
than keeps the pack's words at 4.5:1 on the mix; at worst the card is its own solid fill, which the
check passed. A frosted card shows its frost and no texture, which could take the words
under 4.5:1 again.

## The rewrite changed nothing

`tools/golden/skins.sh` hashes every preview (Show and Spot catalogs, all sizes) in every skin. The
lists before and after the built-ins became packs are identical: 32,866 screens in 11 skins.

## Skins from add-ons

- API level `skin1` (`LevelSkin1`) and the `screen.skin` capability, with its consent line.
- Ops `skin.file`, `skin.pack`, `skin.clear`; Go client methods `PutSkinFile`, `SetSkinPack`,
  `ClearSkin`, and `ValidSkinPack` for an add-on's own tests.
- The device checks the pack in full and keeps it **in RAM only** (no flash writes). The Screen skin
  select lists it under the add-on's name and keeps the choice across restarts; while the add-on is
  stopped, that choice wears no skin.
- The catalog's `Features` lists `skin1`; the Dots refuse it (no screen).
- `techo5-addon-fake` takes packs as a Show does, with `-png` previews, so authors can test without
  a device.
- Author documentation: `docs/addon-api.md`.

## Effects

Frosted glass (`card.blur`) and glow (`card.glow`) are drawn on the CPU for every screen, so a
device without a working GPU draws them too. The backdrop is blurred whole once as it is drawn and
kept while it stays the same, and each frosted card copies its part. A backdrop that moves a little
(drifting clouds) is blurred again at most every 10 seconds; a new picture or a new pack, at once.
Only the cards on the backdrop are frosted (the home clock's panels, the drawn dashboard's tiles);
drawers and sheets keep their plain fill.

A card with a look of its own (shadow, gradient, texture, outline) that is drawn alike twice running, at
the same place over the same pixels, is kept and copied back after that (`card_keep.go`): byte for
byte what drawing it gives, at most 12 MB of them, and only the pack in force's. Frosted and glowing
cards, and cards that move every frame, are drawn each time. On a drawn dashboard in Field notes this
takes a frame from about 33 ms to under 4 ms on a PC, so a sliding finger is followed on a Show 5.

Cost, measured over 2 minutes of the daemon on a weather home with its moving sky: on a Show 8 2nd
gen, 28.0% of one core frosted against 26.3% plain; on a Show 5 1st gen (the slowest screen),
46.1% against 45.5%.

## Storage

A skin choice is a config write only when it changes; packs from add-ons live in RAM.

## Out of scope

Per-person cards by camera, tap sounds, font files in packs, skins on the Dots (no screen).
