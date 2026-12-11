# Plan: portrait on TECHO5 Panel

**Status (2026-12-11):** approved by the owner, with the decisions below; stages 0 and 1 are being
built on `feat-panel-portrait` (echod) and `feat-portrait` (the app). Asked for in #972 (its third question; the first
two, the dashboard's pace and a second dashcast container, are separate and not covered here).

Owner decision, 2026-12-11: portrait is offered in stages.

1. Dashcast dashboards fill a portrait screen.
2. The clock and Now Playing get portrait layouts.
3. Everything else is drawn in its landscape layout, centered, with bands above and below, until
   there is demand for more.

One thing follows from the code and changes the build order, not the decision: **stage 3's bands
have to ship with stage 1.** A tablet that turns to portrait for its dashboard also shows the
clock, a voice turn, a ring and the settings in portrait, and today those would sit in the top part
of a tall canvas (`techo5-panel/docs/screen-protocol.md`). So the bands are the foundation (called
stage 0 below), and stages 1 and 2 each lift pages out of them. Stage 3 is then not work of its own:
it is what every page not yet lifted gets.

## Owner decisions (2026-12-11)

The answers to the open questions at the end, in their order. Where the text below still gives a
choice, these are what is built.

1. **What decides.** The way the tablet stands: upright the other way for 3 seconds, remembered.
   Installs there are today stay in landscape until the tablet is turned. No setting.
2. **Night clock.** It goes with the clock, in stage 2.
3. **Clock styles.** Stage 2 does Classic and the simple box styles first; the others stay in the
   band until somebody asks.
4. **Drawn and Tessera dashboards** stay in the band.
5. **The bands** are the skin's background color, not black. (A frame that is dark on purpose keeps
   black bands: the splash, the red night clock, the dot on a dark screen. A light theme's
   background around those would light the room.)
6. **Warm tab across a turn:** later, not in stage 1.
7. **Release order.** A first release with only the dashboard tall (stages 0 and 1) is fine.
8. **Text size in the band** on 7-inch tablets is accepted.

## Built: stages 0 and 1 (2026-12-11, not released)

On `feat-panel-portrait` here and `feat-portrait` in `techo5-panel`. Where the build differs from the
text below, this is what was built and why.

- **Where it lives.** `hardware/screen/portrait_panel.go` (the band, the tall page, a canvas made
  again after a turn), `hardware/touch/bezel_panel.go` (touches moved into the page's frame, the
  bands as a bezel), `feature/display/portrait_panel.go` (which of the two a frame is drawn on, the
  sizing after a turn, the bands' color) and `lib/panelscreen` (the dropped connection wakes the
  display; `panelfake` plays the app in tests). The seams in shared code are one commit, marked
  `PANEL PORTRAIT SEAM`: `Start`, the start of `frame`, before `draw`, two in `dashScene`, and the
  calendar's `look`. `feature/display/portrait.go` is their twin for the Shows.
- **The band is made in the screen device**, not in the display: `Canvas` and `Size` are the band
  on a portrait canvas, so every page, the splash and first run included, is drawn there with no
  call of its own, and `Present` sets the band between its bands.
- **Two renderers, not one with two targets.** The tall page has a renderer of its own, made when
  it is first drawn. What a renderer keeps between frames (the page under the drawer, the places to
  tap, pictures a style made) is then never used at the other size. Faces and sizes are the same in
  both, since the scale goes by width.
- **A frame that changes target is made again.** The scene is fitted to the renderer's size as it
  is made (photos, the music page), so when the target changes the frame is dropped before it is
  drawn and the next one starts at the new size. One frame, a few milliseconds.
- **The keyboard over a tapped field is the band's**, not the tall page's. It is a page drawn in
  the picture's place and laid out from the top for a wide screen: tall, it would fill the top
  third and leave the rest empty, not sit at the foot as the text below assumed. On the band it is
  the landscape keyboard page. The dashboard stays the page under it and the stream is still asked
  for at the whole canvas's size, so dashcast loads nothing.
- **Over the tall dashboard:** the handle, the volume bar, the header's pill, the drawer, and the
  connecting, lost and stale texts, each with a golden. A card, a call's bar, an announcement's
  strip, the update's dialog, the apps list and a turn shown as a cue put the dashboard by: the
  clock is under them, on the band, and the dashboard returns when they go.
- **`home` is told the band's size**, not the whole canvas: a camera frame is drawn as it comes, and
  one made for 800x1280 does not fit an 800x500 page. Stage 2's tall clock wants its photo made for
  the whole canvas and changes this in one place (`surfaceSize`).
- **The bands' color** is the skin's background, and what a one-color skin's filter makes of it;
  black around the splash, the red night clock and the dot on a dark screen.
- **A screenshot** is the page as drawn: the band alone, or the tall dashboard.
- **Goldens.** 47 `panel/` screens (`TestPanelPortraitPreviews`): six pages on their band at
  800x1280 and 768x1280 and on the same tablets lying on their side, the bands in a light theme,
  around the night clock and under E-ink, and the tall dashboard with each thing over it.
- **Docs.** `docs/panel.md` has a Portrait section for users, and `docs/devices.md` says it in the
  Panel's row and in the feature table.
- **Still to do before a release:** a tablet in the hand (the list under Tests) and the reviews.

## What is there today

- **The app** (`techo5-panel`, Java). `AndroidManifest.xml:46` holds the activity in
  `sensorLandscape`, and line 47 already takes `orientation|screenSize` changes itself, so a turn
  does not make the activity again. `ScreenLink.canvasSize` (`ScreenLink.java:199`) takes the
  display's larger side as the width and scales it down to 1280. `MainActivity.PanelView` draws the
  canvas stretched to the whole view and maps touches back with the same two factors.
- **The link** (`echod/internal/lib/panelscreen`). The app says the canvas's size once, in its
  hello (`T5P1`, width, height, dpi, flags 0). echod takes any size with each side 240 to 1920, and
  does not read the flags.
- **echod's screen** (`hardware/screen/screen_panel.go`, tag `panel`). `Open` makes the canvas at
  the hello's size, once. A new connection gets the whole canvas again, but at the old size: a
  hello with another size is not handled today.
- **The display** (`feature/display`, `display.go` `Start`). The size is read once: the renderer
  (`newRenderer`, scale = canvas width / 960), `d.wide`, `home.SetPanelSize`,
  `tessera.SetPanelSize`, `addonhost.SetScreenSize`, `panelWide`, the splash and the video screen
  are all set from it there.
- **Touch** (`hardware/touch/source_panel.go`, `device_panel.go`). `scaleTo(w, h)` at start;
  `toFrame` passes canvas pixels through as they come.
- **The streamed dashboard** (`feature/dashboard/stream.go`). `Stream(w, h)` is asked for at the
  renderer's size (`display/dashboard.go:198`) and already connects anew when the size differs. The
  hello to dashcast carries `w` and `h`; dashcast (`dashcast/serve.go`) takes any size up to 4096 a
  side, sets Chrome's viewport to it (`browser.go:215`, scale factor 1) and the screencast's
  `maxWidth`/`maxHeight` to it (`serve.go:322`). Its warm tabs are keyed by name, size, path, kiosk
  and page (`serve.go:239`).
- **The app and echod ship as one.** echod is `lib/<abi>/libechod.so` inside the APK and is run
  from there (`PanelService.java:562`), so an app is never paired with an older echod.

## What decides the orientation

Recommended: **the way the tablet stands decides, and there is no setting.** The app chooses
between `sensorLandscape` and `sensorPortrait` itself:

- It watches the tablet's tilt (`OrientationEventListener`, only while the activity is in front).
  When the tablet has stood upright the other way for 3 seconds, the app turns
  (`setRequestedOrientation`) and remembers the choice.
- A tablet lying flat gives no reading, so it stays as it was. A tablet picked up and put down
  within the 3 seconds does not turn.
- The remembered choice is where the app starts, and what the service uses for the hello while no
  activity is up. A new install, and every install there is today, starts in landscape.

Why not the simpler ways:

- **The manifest alone (`fullSensor`)** turns at once on every pick-up, and after a restart a tablet
  lying flat comes up in its natural orientation, which is portrait on many tablets (the Fire HD 8
  is one). Landscape installs in a flat frame would turn on their own.
- **Following Android's auto-rotate (`fullUser`)** would turn every tablet whose rotation is locked
  to portrait, which is a common state for a wall tablet that the app has held in landscape all
  along. Existing installs would turn at the update.
- **A Panel setting (Landscape / Portrait)** is certain, but it is a new setting in three places
  (screen, setup page, Home Assistant), and the scope rule is none unless needed. It is the
  fallback if the tilt rule proves unreliable on some tablet, and the only way for a tablet with no
  accelerometer, which under this plan stays in landscape (open question 1).

echod is told nothing about orientation: a canvas taller than it is wide is portrait.

## The protocol

No new record, no new magic, flags stay 0.

- **Canvas rule** (replaces "in landscape" in `screen-protocol.md`): take the display's real size,
  scale it so the longer side is at most 1280, and send it the way the app has chosen to stand:
  longer side as the width in landscape, as the height in portrait. A Fire HD 8 is 1280x800 or
  800x1280; a Galaxy Tab S6 Lite 1280x768 or 768x1280. Both are inside 240 to 1920.
- **On a turn** the app closes the screen connection. echod connects again by itself, as it does
  after an app restart, and the new hello carries the new size. Until the first whole frame of the
  new connection the app draws black and sends no touches (today it would stretch the old picture
  into the new shape).
- **echod** (`screen_panel.go`): a connection whose size differs from the canvas makes a new canvas
  and forgets `prev`. The display's frame loop sees the new size and runs the sizing block of
  `Start` again as `resize` (renderer, faces, splash, the sizes told to `home`, `tessera` and the
  add-ons). The touchscreen starts again on the new connection and takes the new size. The reader
  that sees the old connection end pokes the frame loop, so the turn takes well under a second
  rather than waiting for the clock's next tick.
- **Back-compat.** None is needed between app and echod, since they ship in one APK. An older
  dashcast needs nothing either: the size has always been the device's to say.
- A resize record on the open connection was considered and left out: it saves one reconnect on an
  event that happens a few times in a tablet's life, and adds a record that every later reader has
  to know.

## Stage 0: the bands (the fallback every page starts with)

On a portrait canvas w by h, pages are laid out on a **band**: w wide and w*w/h tall (the tablet's
own landscape shape), centered, with the skin's background color above and below (owner decision
5). On an 800x1280 canvas the band is 800x500 with 390 rows of that color at each end.

- The scale goes by width, and the band is as wide as the canvas, so the renderer's faces and sizes
  are the same for the band and for a full portrait page: one renderer, two targets.
- The renderer draws band pages into a picture of the band's size; a `panel`-only step copies it
  into the canvas each frame (1.6 MB at 800x500), and `Present` sends what changed as today.
- **Touch.** The display tells the touchscreen where the frame it last drew starts (band top, or 0
  for a full page); `toFrame` in `device_panel.go` subtracts it. The bands behave as an Echo's
  bezel: a finger that goes down in a band is reported only once it moves onto the band's page, as
  a touch down at the edge, so the swipes from the top and bottom edges still work; a tap that
  stays in a band does nothing but wake a dark screen. The origin is taken when the first finger
  goes down and kept until the last is up, so a page that changes under a finger does not move the
  touch.
- **Sizes told to others.** `tessera` and the add-ons are told the band's size (their pages are
  band pages). `home` is told the full canvas, so photos are made tall and stage 2's clock has
  them sharp; a band page takes a photo through `screenSized`, which scales it down to cover.
- **Wide or not.** `d.wide`, `panelWide` and `show8Clock` go by size (`w > 1000 || h > 1000`,
  `wideScreen`). They are taken from the tablet's landscape size in both orientations, so the
  calendar's switches and their defaults do not change when the tablet turns.
- The bands are the skin's background color, with nothing drawn in them (owner decision 5).

## Stage 1: dashcast dashboards in portrait

The streamed dashboard is the one page drawn on the whole portrait canvas.

- **echod.** `display/dashboard.go` asks `Stream` for the full canvas instead of the band, and
  `dashboardPage` draws the stream at the canvas's origin. `stream.go` needs no change: its frame,
  `decodeWithin` limits and half-size pictures all go by the `w` and `h` it was asked for.
  Touches go to `f.Touch` in canvas pixels with origin 0.
- **What is drawn over it** has to stand on a tall page, since switching to the band under an
  overlay would ask dashcast for another size and load another tab. Each is checked and gets a
  golden: the handle that leaves the dashboard, the keyboard over a tapped field
  (`dashKeyboardScene`, laid out by width, so it keeps its size and sits at the foot), the volume
  bar, the pill, the drawer over it (`underDrawer`; the drawer is a side sheet and only gains
  height), the "lost" and problem texts.
- **A voice turn, a ring, a card** over the dashboard are other pages: they are drawn in the band,
  and the dashboard comes back tall when they end. The stream is not asked for while they are up,
  as today.
- **dashcast.** Works as it is: a portrait hello opens a portrait viewport, and Home Assistant lays
  the dashboard out for that width (fewer columns), which is what #972 asks for. The same number of
  pixels as landscape, so the same decoding cost on the tablet.
- **Warm tabs.** The key holds the size, so the first frame after a turn is a cold load (tens of
  seconds for a heavy dashboard on a Raspberry Pi), and the landscape tab stays parked for its five
  minutes in one of the four places. Optional follow-up in dashcast: a hello with the same name,
  path, kiosk and page but the sides swapped takes the parked tab and sets its viewport anew
  instead of loading. It needs a dashcast release, and a turn is rare, so it is not in stage 1
  unless the owner wants it (open question 6).
- **Drawn and Tessera dashboards** are echod's own layouts, not dashcast: band, with the rest
  (open question 4).
- **The Dashboard clock style and "Dashboard when idle"** follow from the above: a streamed
  dashboard is tall wherever it is the page shown.

## Stage 2: the clock and Now Playing

New portrait layouts, in `panel`-tagged files, drawing with the shared pieces and not changing them.

**The clock** (`render.go` `bigClock`:1333, `timeAndDateAt`:1228, `cornerClock`:1650;
`render_styles.go` `styledClock`:66; `press_show.go` `pressClock`):

- Classic: time and date stacked in the upper half, weather under them, then the foot's rows one
  under another (next-up card or glance strip, timers, the music strip, an add-on's card), each as
  wide as the screen instead of sharing a row.
- The 15 other styles are drawn into a box (`bigStyle`, `analogStyle`, `wordsStyle`, `sunStyle`,
  `dashboardStyle`, `binaryStyle`, `worldStyle`, `agendaStyle`, `glowStyle`, `nixieStyle`,
  `stackStyle`, `overlapStyle`, and `flipClock`/`ledClock` in `render_night.go`). Given a tall box
  most need only their proportions looked at; World, Agenda and Dashboard (lists and columns) need
  a layout of their own. Styles not done yet stay in the band, style by style (open question 3).
- Clock position (the bottom corners, `cornerBox`) does not apply in portrait, as it does not to
  the styles that keep the whole screen.
- An add-on's face (face1) stays in the band: add-ons lay their scenes out for the size they were
  told.
- The night clock (`redClockPage`, plain, LED and flip) is a separate page in the code. A clock
  that is tall by day and a band at night would look like a fault, so it is counted in stage 2
  (open question 2).
- Over the clock: the drawer, the volume bar and slider, the pill, the alert badge, the call
  button, the photo behind it and the weather art (`artWeather`, `skyOver`). Each is checked tall
  and gets a golden, or the frame falls to the band while it is up; the list is fixed when stage 2
  starts, not left to chance.

**Now Playing** (`render_nowplaying.go` `nowPlaying`, `render_nowplaying_modern.go`
`modernNowPlaying`, `seekbar_show.go`):

- Modern: `modernMusicLayout` puts the cover left and the details right; tall, the cover goes on
  top at the screen's width less the margins and the details under it.
- Classic: label, song lines, lyrics, the transport row and the footer already run down the page;
  tall they get the room between spread, and the corner clock and weather keep the top.
- The buttons' places come from one function each, shared by drawing and hit testing
  (`musicButtons`, `transportButtons`, `favButton`, `doneButton`, `libraryButton`,
  `musicSideButtons`, `volumeButton`), so a tall set of places serves both.

**Skins and styles affected.** 16 clock styles; 2 Now Playing looks; the 11 built-in skins
(`skin.go`) and add-on skin packs, which color and font every page and in some cases draw behind
the clock (`skinBackdrop`, LCARS's frame in `skin_lcars.go`, the C64 and BASIC screens, the card
looks in `skin_cards_show.go`). A skin with a backdrop or a frame of its own is checked tall; one
that does not hold up keeps the clock in the band while it is on.

## Stage 3: everything else

No work per page: every page not lifted in stages 1 and 2 is a band page from stage 0, drawn by the
code that draws it on a Show, at the tablet's own landscape shape. A page is lifted later by the
same route as stage 2 (a tall layout in a `panel` file, goldens), one at a time, when somebody asks.

## The screens, counted from the code

`renderer.draw` (`render.go:741`) chooses among 31 pages, and the frame loop (`display.go`) draws
two more before it, the splash and first run: **33 pages**. A Panel has no video decoder, so **32**
can show on one.

| Stage | Pages | Count |
| --- | --- | --- |
| 1 | Dashboard, streamed mode | 1 (one of its three modes) |
| 2 | Home clock (16 styles); Now Playing (2 looks); night clock (3 styles) if the owner agrees | 2, or 3 |
| 3 (band) | Splash, first run, voice turn, drawer as a page of its own, settings, call, ring, PIN, takes, join, setup ask, video ask, network sign-in, Bluetooth pairing, QR scan, Wi-Fi, camera test, camera view, alert, calendar, add-on page, custom page, Cast, Deck, rain map, weather, sunrise, slideshow, and the drawn and Tessera dashboards | 28 |
| Never on a Panel | Video | 1 |

Drawn over pages, not pages themselves (about 15): the header and pill, call bar, volume bar and
slider, update overlay, streaming dot, captions, reminder, notification and popup cards, the
announcement and recording strips, the apps popup, the photo-hide sheet, the music strip, the
add-on card, the alert badge.

## Effort

| Part | Where | Days |
| --- | --- | --- |
| Tilt rule, canvas rule, reconnect on a turn, black until the first frame | app | 1 to 1.5 |
| Resize in `screen_panel.go` and `display`, the band, touch origin and bezel | echod, `panel` files plus seams | 2 to 3 |
| Stage 1: tall stream, its six overlays, goldens | echod | 2 |
| Stage 1 follow-up: warm tab kept across a turn | dashcast | 1 |
| Stage 2: Classic clock and its foot rows | echod | 2 |
| Stage 2: 15 styles | echod | 3 to 4 |
| Stage 2: night clock | echod | 1 |
| Stage 2: Now Playing, both looks | echod | 2 to 3 |
| Stage 2: skins checked tall, overlays over the clock | echod | 1 to 2 |
| Stage 3 | none beyond stage 0 | 0 |
| A page lifted later | echod | 0.5 to 2 each |

Stage 0 with stage 1 is one Panel release; stage 2 can follow style by style.

## Devices affected, and the proof that the others are not

Panel only. The Shows, the Spot, the Skylight, the ThinkSmart and the Dots draw as they do now.

- **Where the code lives.** Everything portrait is in files tagged `panel`, each with a twin for
  the other builds that does nothing, the way `boost.go`/`boost_panel.go`,
  `mutelight.go`/`mutelight_panel.go` and `rainbow_here.go`/`rainbow_here_panel.go` already split.
  The Spot's pages are `spot` files and the Dots build none of these pages (`!dot`).
- **The seams.** The shared files get a small, counted set of calls into those twins (the frame
  loop asking whether the size changed; `draw` asking whether this frame is a tall page; the
  dashboard asking which size to stream at; the button-place functions of Now Playing). In a build
  without `panel` each is a function that returns a constant, so the branch is compiled out. The
  seams go in as one commit of their own, reviewed on its own.
- **Goldens.** The 451 golden screens there are (335 Show, 116 Spot) must pass with no image
  blessed, at the seam commit and at every portrait commit after it. A portrait commit that moves
  an existing golden is wrong by definition.
- **Binaries.** After the seam commit, a commit that only touches `panel` files leaves the Show,
  Spot and Dot binaries byte for byte the same (`-trimpath -buildvcs=false`, sha256 before and
  after, on herby). That is checked for each portrait commit and noted in it.
- No canvas on an Echo is taller than it is wide (960x480, 1280x800, 1920x1080, the Spot's
  480x480), so even a seam that went by shape would never be taken there; the build tag makes it
  certain rather than likely.
- `docs/devices.md` gets a note in the Panel row once stage 1 ships.

## Tests

- **Goldens for portrait.** `tools/golden/run.sh` gets a third render,
  `PANEL_PREVIEW=... go test -tags panel ./internal/feature/display`, and `screens.txt` gets
  `panel/` lines, at 800x1280 and 768x1280:
  - stage 0: a band page of each kind that matters most (a voice turn, a ring, the settings, the
    call page, the drawer) and the same pages in landscape at 1280x800, to show the band is the
    landscape page at the tablet's shape;
  - stage 1: the streamed dashboard tall with each of its overlays, and the lost and problem texts;
  - stage 2: each clock style tall, by day and at night, with the foot's rows in their
    combinations (card, glance, timers, music strip, add-on card), light and dark, two skins with
    backdrops; Now Playing in both looks, playing and paused, with lyrics, with long titles.
- **Unit tests.** The band's rectangle and the touch origin for a few sizes (800x1280, 768x1280,
  600x1024, 480x800); the bezel rule (a tap in a band, a swipe from a band onto the page, a finger
  held across a page change); a connection with a new size remaking the canvas and the renderer
  (`screen_panel_test.go`); the stream asked for at the canvas's size; hit tests of Now Playing's
  tall buttons against where they are drawn.
- **App.** The tilt rule as a pure function (readings in, turn or not out), the canvas rule for
  both ways up, in the app's unit tests.
- **dashcast.** A portrait hello opens a portrait viewport (`serve_test.go`); if the warm follow-up
  is built, a swapped-size hello takes the parked tab (`warm_test.go`).
- **On tablets**, with the owner, after the gate: a Fire HD 8 and one other, each turned both ways
  with a dashboard up, a voice turn over it, a ring, music; a tablet lying flat through a restart;
  a Portal, to see what its tilt sensor reports on its stand.
- The usual: all tags and the full run on herby, the gate, the reviews.

## Storage wear

None on an Echo: no code that runs there changes. On a tablet echod writes nothing new; the app
writes the remembered orientation (one small preferences file) only when the tablet is actually
turned. A turn sends one whole canvas (about 4 MB) over the local socket, in memory.

## Risks

- **Small text in the band.** The scale goes by width: 0.83 of a Show 5's sizes on an 800-wide
  canvas, 0.63 on a 600-wide 7-inch tablet. Readable close up, small across a room. It is the
  agreed fallback, and the reason the clock comes next.
- **The page changing shape.** A voice turn or a ring over a tall dashboard or clock is drawn in
  the band, then the tall page returns. It is two clean frames, not a slide, and it will be
  noticed. Lifting the voice turn would be the first thing to consider if people mind.
- **The tilt rule on odd hardware.** A tablet on a shallow stand reads as nearly flat; one with no
  accelerometer reads nothing. Both stay as they were, which is landscape for an install of today.
  The cost is a tablet that will not go to portrait, not one that turns when it should not.
- **Cold dashboard after a turn**, until the warm follow-up is built.
- **Overlays on tall pages** are where layout faults will hide (a card or popup written for a
  short page). The rule that a tall page needs a golden with each thing that can be over it, or
  falls to the band, is what holds this.
- **Add-ons** are told a new screen size when the tablet turns (`tellAddonScreen`). An add-on that
  read the size once at its hello keeps the old one until it starts again; the pages are laid out
  by the device, so it shows as spacing, not as a break. Checked with the sample add-ons.
- **Seams in shared code** are the only way an Echo could be touched. They are few, constant in
  other builds, and held by the goldens and the binary check above.
- **Memory.** A canvas, its `prev` copy and the band picture: under 10 MB together at 800x1280.

## Open questions for the owner

Answered on 2026-12-11: see "Owner decisions" near the top.

1. **What decides.** Agreed that the way the tablet stands decides (upright the other way for 3
   seconds, remembered, landscape until then), with no setting? Or a fixed choice in the settings
   instead, which also serves tablets with no tilt sensor?
2. **Night clock.** Counted with the clock in stage 2, so day and night match?
3. **Clock styles.** All 16 tall in stage 2, or Classic and the simple box styles first and the
   list styles (World, Agenda, Dashboard) in the band until asked for?
4. **Drawn and Tessera dashboards.** Stage 1 says dashcast: do these two stay in the band, as
   planned here?
5. **The bands.** Plain black, or the skin's background color?
6. **Warm tab across a turn.** In stage 1 (needs a dashcast release alongside), or later?
7. **Release order.** Is a first release with only the dashboard tall, and the clock in a band,
   good to go out, or should it wait for the Classic clock from stage 2?
8. **Text size in the band** on 7-inch tablets (0.63 of a Show 5): accepted as the fallback?
