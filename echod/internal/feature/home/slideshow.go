package home

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"log/slog"
	"math"
	"math/rand/v2"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/internal/lib/picscale"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/lib/xfade"
)

// The idle photo slideshow. Background mode shows photos from a Home Assistant media source
// behind the ordinary idle page — the clock, date and weather stay exactly as they are, in front.
// Screensaver mode takes the whole screen after an idle wait, with its own, simpler clock/date
// overlay (off, small, or normal size) — no weather, no timers; those belong to the ordinary idle
// page, not the photo-frame look. Photos come from Home Assistant's media library, which does not say
// which backend (Immich, a network share, anything else it can browse) a source came from; from the
// device's own photos (photos.go); or straight from an Immich server with no Home Assistant at all
// (immich.go). See docs/slideshow-plan.md; Show and Spot only (see screen.go).

// slideshowEvery is how long one photo stays up before the next is fetched when nothing is set, and
// slideshowEveryMin/Max bound what may be.
const (
	slideshowEvery    = time.Minute
	slideshowEveryMin = 5 * time.Second
	slideshowEveryMax = time.Hour
)

// slideshowInterval is how long a photo stays up, as configured.
func slideshowInterval(h config.Slideshow) time.Duration {
	if h.EverySeconds <= 0 {
		return slideshowEvery
	}
	return min(max(time.Duration(h.EverySeconds)*time.Second, slideshowEveryMin), slideshowEveryMax)
}

// slideshowFade is how long a new photo takes to cross-fade in over the last one; SlideshowFrame is
// how often the display should redraw while it does (lib/xfade, which a dashboard's pictures share).
// crossfade is cheap enough for it on every model.
// slideshowSwipeFade is the fade after a swipe: somebody is waiting for that photo.
const (
	slideshowFade      = xfade.Time
	slideshowSwipeFade = 400 * time.Millisecond
	SlideshowFrame     = xfade.Frame

	// The words over a photo come in wordsSteps steps, one each wordsStep, once the photo is up.
	wordsStep  = 100 * time.Millisecond
	wordsSteps = 10
)

// slideshowMaxFolders and slideshowMaxPhotos bound how much of a library one walk keeps in memory
// and time. 10,000 folders covers a multi-thousand-folder NAS library (tens of thousands of photos
// organized by year and event) within the 5-minute walk timeout over one websocket connection,
// while still bounding a runaway or cyclic tree. When a walk finds more than slideshowMaxPhotos
// photos, reservoir sampling keeps a uniform sample of slideshowMaxPhotos across the whole walk
// instead of stopping after the first folders.
const (
	slideshowMaxFolders = 10000
	slideshowMaxPhotos  = 20000
)

// slideshowPhotoCap is slideshowMaxPhotos; a test lowers it to exercise reservoir sampling.
var slideshowPhotoCap = slideshowMaxPhotos

// slideshowTextMax is the longest text value Home Assistant's text entity accepts (its 255-character
// state limit).
const slideshowTextMax = 255

// SlideshowScan is what the last completed slideshow gather found: photos seen across the whole
// walk, folders listed, subfolders left out (excluded or NAS system folders), and when it finished.
// At is zero before any gather has finished.
type SlideshowScan struct {
	Photos  int
	Folders int
	LeftOut int
	At      time.Time
	// Failed is how many sources could not be read this time (a Home Assistant source before Home
	// Assistant is connected, say): the list from the rest is kept, but only until partialRetry.
	Failed int
}

// partialRetry is how soon the sources are read again after one of them failed, rather than browseEvery.
const partialRetry = 2 * time.Minute

// partialWait is how long a partial gather is kept after n partial ones in a row before it: partialRetry,
// doubling each time, never more than browseEvery.
func partialWait(n int) time.Duration {
	w := partialRetry
	for ; n > 0 && w < browseEvery; n-- {
		w *= 2
	}
	return min(w, browseEvery)
}

// slideshowRetries is how many children are tried, in one advance, before giving up for this
// round: a library will have the odd broken or unreachable file, and that shouldn't stall the
// whole slideshow.
const slideshowRetries = 5

// browseEvery is how long a browsed child list is trusted before Home Assistant is asked again.
const browseEvery = time.Hour

// slideshowGiveUp is how many looks in a row may come back with nothing before the screen says so
// rather than the device going on trying quietly, and slideshowWaitAfter is how long it then leaves
// between looks: a folder that was renamed or unshared is not going to be there thirty seconds
// later, and a large library is expensive to walk.
const (
	slideshowGiveUp    = 3
	slideshowWaitAfter = 15 * time.Minute
)

// The lines the screen shows while the slideshow has no photo. Short: they sit in the footer.
const (
	slideshowUnreadable = "photos: folder unreadable"
	slideshowEmpty      = "photos: folder is empty"
	slideshowNoneShown  = "photos: none this screen can show"
)

// slideshowUndecodableMost is the most photos kept as not decodable here.
const slideshowUndecodableMost = 4096

// slideshowIdleDefault is how long Screensaver mode waits for when IdleMinutes is unset.
const slideshowIdleDefault = 5 * time.Minute

// The mode select's options, as shown; slideshowModeFor and slideshowLabelFor translate to and
// from config.Slideshow's stored value.
const (
	slideshowOff              = "Off"
	slideshowBackgroundLabel  = "Background"
	slideshowScreensaverLabel = "Screensaver"
)

// The clock position select's options (#573).
const (
	slideshowAtTopLabel    = "Top"
	slideshowAtCenterLabel = "Center"
	slideshowAtBottomLabel = "Bottom"
)

// The overlay select's options.
const (
	slideshowOverlayOffLabel    = "Off"
	slideshowOverlaySmallLabel  = "Small"
	slideshowOverlayMediumLabel = "Medium"
	slideshowOverlayNormalLabel = "Normal"
)

// slideshowArtEvery is how many photos play before weather art takes a turn in Between mode.
const slideshowArtEvery = 5

// The weather art select's options; slideshowArtModeFor and slideshowArtLabelFor translate to and
// from config.Slideshow.ArtMode.
const (
	slideshowArtOffLabel     = "Off"
	slideshowArtInsteadLabel = "Instead of photos"
	slideshowArtBetweenLabel = "Between photos"
)

type slideshowState struct {
	children []hass.Media     // the sources' playable children, last browsed
	entries  []slideshowEntry // children with their parent folders and parsed taken dates
	// photoFolders maps each gathered photo id to its parent folder id, for "Hide this folder".
	photoFolders map[string]string
	// undecodable is the photos fetched that are no picture this screen decodes (an iPhone's HEIC
	// itself, where the source does not serve it as a JPEG): skipped from then on, not fetched again.
	undecodable map[string]bool
	browsed     time.Time
	idx         int
	// partials counts the gathers in a row that came back partial (a source failed or broke off),
	// for partialGen's sources, so each retry waits twice as long as the last, up to browseEvery: a
	// library too big to walk in time is not walked again every few minutes all day.
	partials   int
	partialGen uint64

	image        *image.RGBA
	prev         *image.RGBA // what was showing before image, faded out while at is within fade
	at           time.Time   // when image took over, for both slideshowEvery and the fade
	stepping     bool        // a swipe is turning the photo (step), under slideshowStep
	swiped       bool        // image was put up by a swipe: fade is the short one
	shown        []string    // image's ids: one, two for a pair, or up to 6 for a collage
	tileRects    []image.Rectangle
	collageYears []int // non-empty when the image up is an "On this day" collage

	// ahead is photos to show before the list moves on: ones looked at for a pair's second half and
	// found wide, shown in their own turn rather than skipped.
	ahead []string
	// captions are when and where the photos up were taken, for the screen to write over them.
	captions []PhotoCaption

	// In-memory "On this day" memories schedule (never written to flash).
	memoriesDay         string
	memoriesMorningDone bool
	memoriesLastRun     time.Time
	memoriesQueue       []memorySlide

	// trouble is why there is no photo, for the screen to show; empty while all is well. fails
	// counts the looks that came back with nothing in a row, and waitUntil holds the next look off
	// once there have been slideshowGiveUp of them.
	trouble   string
	fails     int
	waitUntil time.Time

	// rush is how far a re-read of the source (rereadSlideshow) has cut the photo's time short:
	// rushAsked from the re-read until the look it made due shows a photo, rushShown while that photo is
	// up, and rushNone once a photo takes over at its own time.
	rush int

	// hist is the last photos put up, oldest first, for a swipe back to reach (#502); pos is the one up
	// now in it. holdUntil keeps a photo a swipe turned to up for a while, past its own time.
	hist      []shownPhoto
	pos       int
	holdUntil time.Time

	// readyPrev and readyNext are the looks a swipe back and a swipe on turn to, fetched and scaled
	// already (slideshow_ready.go). upKey and upWhole are the photo up's hist ids and whether it was
	// fitted whole, for it to become one of the two; turns counts the looks put up.
	readyPrev, readyNext *readyLook
	upKey                []string
	upWhole              bool
	turns                int

	// artShowing is true while Between-photos mode is showing weather art for one photo's interval;
	// artPhotos counts photos shown since the last weather art turn.
	artShowing bool
	artPhotos  int
}

// shownPhoto is one look of the slideshow: a photo, a pair or a collage, and its captions.
type shownPhoto struct {
	ids          []string
	caps         []PhotoCaption
	collageYears []int
}

// slideshowHistory is how many photos are kept, the one up included, so a swipe goes 20 back; and
// slideshowSwipeHoldMax the longest a swipe holds the photo it turned to (swipeHold).
const (
	slideshowHistory      = 21
	slideshowSwipeHoldMax = 5 * time.Minute
)

// swipeHold is how long a photo a swipe turned to is held before the slideshow carries on: twice the
// time per photo, slideshowSwipeHoldMax at most. A photo whose own time is longer keeps that.
func swipeHold(h config.Slideshow) time.Duration {
	return min(2*slideshowInterval(h), slideshowSwipeHoldMax)
}

// slideshowStep keeps a swipe's step and the slideshow's own advance from fetching at the same time:
// two photos fetched at once would land in either order.
var slideshowStep sync.Mutex

// The states of slideshowState.rush.
const (
	rushNone = iota
	rushAsked
	rushShown
)

// PhotoCaption is when and where a photo on the screen was taken (Slideshow.Caption), for the screen to
// write over it: a photo alone, or one half of a pair. Either of When and Place may be missing.
// YearsAgo is set on single "On this day" memory photos (>= 1) and is shown even when captions are off.
type PhotoCaption struct {
	When     time.Time
	Place    string
	YearsAgo int
	// Right is the right-hand photo of a pair; Pair is whether there is a pair at all.
	Right, Pair bool
}

func (f *Feature) buildSlideshowSelect() {
	f.slideshowSel = &esphome.Select{
		Base: esphome.Base{
			ObjectID: "slideshow_mode",
			Name:     "Slideshow",
			Icon:     "mdi:image-multiple",
			Category: esphome.CategoryConfig,
		},
		Options:   []string{slideshowOff, slideshowBackgroundLabel, slideshowScreensaverLabel},
		OnCommand: func(v string) { f.ChooseSlideshowMode(slideshowModeFor(v)) },
	}
	f.slideshowOverlaySel = &esphome.Select{
		Base: esphome.Base{
			ObjectID: "slideshow_screensaver_overlay",
			Name:     "Screensaver clock",
			Icon:     "mdi:clock-outline",
			Category: esphome.CategoryConfig,
		},
		Options:   []string{slideshowOverlayOffLabel, slideshowOverlaySmallLabel, slideshowOverlayMediumLabel, slideshowOverlayNormalLabel},
		OnCommand: func(v string) { f.ChooseSlideshowOverlay(slideshowOverlayFor(v)) },
	}
	f.slideshowAtSel = &esphome.Select{
		Base: esphome.Base{
			ObjectID: "slideshow_screensaver_position",
			Name:     "Screensaver clock position",
			Icon:     "mdi:format-vertical-align-center",
			Category: esphome.CategoryConfig,
		},
		Options:   []string{slideshowAtTopLabel, slideshowAtCenterLabel, slideshowAtBottomLabel},
		OnCommand: func(v string) { f.ChooseSlideshowClockAt(slideshowAtFor(v)) },
	}
	f.slideshowIdleNum = &esphome.Number{
		Base: esphome.Base{
			ObjectID: "slideshow_screensaver_idle",
			Name:     "Screensaver idle wait",
			Icon:     "mdi:timer-sand",
			Category: esphome.CategoryConfig,
		},
		Min: 1, Max: 60, Step: 1, Unit: "min",
		Mode: esphome.NumberBox,
	}
	f.slideshowFolderTxt = &esphome.TextSensor{
		Base: esphome.Base{
			ObjectID: "slideshow_folder",
			Name:     "Slideshow folder",
			Icon:     "mdi:folder-image",
			Category: esphome.CategoryDiagnostic,
		},
	}
	f.slideshowSourceTxt = &esphome.Text{
		Base: esphome.Base{
			ObjectID: "slideshow_source",
			Name:     "Slideshow source",
			Icon:     "mdi:folder-image",
			Category: esphome.CategoryConfig,
		},
		MaxLength: slideshowTextMax,
		OnCommand: func(v string) { f.SetSlideshowSource(strings.TrimSpace(v)) },
	}
	f.slideshowSourcesTxt = &esphome.Text{
		Base: esphome.Base{
			ObjectID: "slideshow_sources",
			Name:     "Slideshow extra sources",
			Icon:     "mdi:folder-multiple-image",
			Category: esphome.CategoryConfig,
		},
		MaxLength: slideshowTextMax,
		OnCommand: func(v string) { f.handleSlideshowSourcesCommand(v) },
	}
	f.slideshowExcludeTxt = &esphome.Text{
		Base: esphome.Base{
			ObjectID: "slideshow_exclude",
			Name:     "Slideshow exclude",
			Icon:     "mdi:folder-remove-outline",
			Category: esphome.CategoryConfig,
		},
		MaxLength: slideshowTextMax,
		OnCommand: func(v string) { f.handleSlideshowExcludeCommand(v) },
	}
	f.slideshowScanTxt = &esphome.TextSensor{
		Base: esphome.Base{
			ObjectID: "slideshow_scan",
			Name:     "Slideshow scan",
			Icon:     "mdi:image-search-outline",
			Category: esphome.CategoryDiagnostic,
		},
	}
	f.slideshowShuffleSw = &esphome.Switch{
		Base: esphome.Base{
			ObjectID: "slideshow_shuffle",
			Name:     "Slideshow shuffle",
			Icon:     "mdi:shuffle-variant",
			Category: esphome.CategoryConfig,
		},
		OnCommand: func(on bool) { f.SetSlideshowShuffle(on) },
	}
	// New ObjectID rather than reusing the retired slideshow_weather_art switch so Home Assistant
	// creates a clean select entity and settings sharing does not mix switch and select values across
	// daemon versions.
	f.slideshowArtSel = &esphome.Select{
		Base: esphome.Base{
			ObjectID: "slideshow_weather_art_mode",
			Name:     "Weather art",
			Icon:     "mdi:image-filter-hdr",
			Category: esphome.CategoryConfig,
		},
		Options:   []string{slideshowArtOffLabel, slideshowArtInsteadLabel, slideshowArtBetweenLabel},
		OnCommand: func(v string) { f.ChooseSlideshowArt(slideshowArtModeFor(v)) },
	}
	f.slideshowWholeSw = &esphome.Switch{
		Base: esphome.Base{
			ObjectID: "slideshow_whole_photo",
			Name:     "Slideshow whole photo",
			Icon:     "mdi:fit-to-screen-outline",
			Category: esphome.CategoryConfig,
		},
		OnCommand: func(on bool) { f.SetSlideshowWholePhoto(on) },
	}
	f.slideshowSubfoldersSw = &esphome.Switch{
		Base: esphome.Base{
			ObjectID: "slideshow_subfolders",
			Name:     "Slideshow includes subfolders",
			Icon:     "mdi:folder-multiple-image",
			Category: esphome.CategoryConfig,
		},
		OnCommand: func(on bool) { f.SetSlideshowSubfolders(on) },
	}
	f.slideshowPairsSw = &esphome.Switch{
		Base: esphome.Base{
			ObjectID: "slideshow_pairs",
			Name:     "Slideshow photo pairs",
			Icon:     "mdi:view-split-vertical",
			Category: esphome.CategoryConfig,
		},
		OnCommand: func(on bool) { f.SetSlideshowPairs(on) },
	}
	f.slideshowCaptionSw = &esphome.Switch{
		Base: esphome.Base{
			ObjectID: "slideshow_caption",
			Name:     "Slideshow date and place",
			Icon:     "mdi:map-marker-outline",
			Category: esphome.CategoryConfig,
		},
		OnCommand: func(on bool) { f.SetSlideshowCaption(on) },
	}
	f.slideshowWeatherSw = &esphome.Switch{
		Base: esphome.Base{
			ObjectID: "slideshow_screensaver_weather",
			Name:     "Screensaver weather",
			Icon:     "mdi:weather-partly-cloudy",
			Category: esphome.CategoryConfig,
		},
		OnCommand: func(on bool) { f.SetSlideshowWeather(on) },
	}
	f.slideshowCountdownSw = &esphome.Switch{
		Base: esphome.Base{
			ObjectID: "slideshow_countdown",
			Name:     "Photo countdown",
			Icon:     "mdi:timer-sand",
			Category: esphome.CategoryConfig,
		},
		OnCommand: func(on bool) { f.SetSlideshowCountdown(on) },
	}
	f.slideshowMemoriesSw = &esphome.Switch{
		Base: esphome.Base{
			ObjectID: "slideshow_memories",
			Name:     "Slideshow on this day",
			Icon:     "mdi:calendar-star",
			Category: esphome.CategoryConfig,
		},
		OnCommand: func(on bool) { f.SetSlideshowMemories(on) },
	}
	f.immichFavoritesSw = &esphome.Switch{
		Base: esphome.Base{
			ObjectID: "immich_favorites",
			Name:     "Immich favorites only",
			Icon:     "mdi:heart-outline",
			Category: esphome.CategoryConfig,
		},
		OnCommand: func(on bool) { f.SetImmichFavorites(on) },
	}
	f.immichPersonTxt = &esphome.Text{
		Base: esphome.Base{
			ObjectID: "immich_person",
			Name:     "Immich person",
			Icon:     "mdi:account-outline",
			Category: esphome.CategoryConfig,
		},
		MaxLength: immichNameMax,
		OnCommand: func(v string) { f.SetImmichPerson(v) },
	}
	day := func(id, name string, set func(string) error) *esphome.Text {
		t := &esphome.Text{
			Base:      esphome.Base{ObjectID: id, Name: name, Icon: "mdi:calendar-range", Category: esphome.CategoryConfig},
			MaxLength: uint32(len(config.PhotoDay)),
			Pattern:   `^(\d{4}-\d{2}-\d{2})?$`,
		}
		t.OnCommand = func(v string) {
			if err := set(v); err != nil {
				slog.Warn("home: an Immich day not kept", "err", err)
			}
		}
		return t
	}
	f.immichFromTxt = day("immich_from", "Immich first day", func(v string) error { return f.SetImmichDays(v, config.Get().Home.Slideshow.ImmichTo) })
	f.immichToTxt = day("immich_to", "Immich last day", func(v string) error { return f.SetImmichDays(config.Get().Home.Slideshow.ImmichFrom, v) })
	f.slideshowEveryNum = &esphome.Number{
		Base: esphome.Base{
			ObjectID: "slideshow_interval",
			Name:     "Slideshow time per photo",
			Icon:     "mdi:timer-outline",
			Category: esphome.CategoryConfig,
		},
		Min: float64(slideshowEveryMin / time.Second), Max: float64(slideshowEveryMax / time.Second), Step: 5, Unit: "s",
		Mode: esphome.NumberBox,
	}
	f.slideshowEveryNum.OnCommand = func(v float32) { f.SetSlideshowEvery(time.Duration(v) * time.Second) }
	f.slideshowIdleNum.OnCommand = func(v float32) {
		f.slideshowIdleNum.Set(v)
		s := config.Get().Home.Slideshow
		s.IdleMinutes = int(v)
		if err := config.Set().Home().Slideshow(s); err != nil {
			slog.Warn("home: saving the slideshow idle wait failed", "err", err)
		}
	}
}

func slideshowModeFor(v string) string {
	switch v {
	case slideshowBackgroundLabel:
		return config.SlideshowBackground
	case slideshowScreensaverLabel:
		return config.SlideshowScreensaver
	}
	return ""
}

func slideshowLabelFor(mode string) string {
	switch mode {
	case config.SlideshowBackground:
		return slideshowBackgroundLabel
	case config.SlideshowScreensaver:
		return slideshowScreensaverLabel
	}
	return slideshowOff
}

func slideshowOverlayFor(v string) string {
	switch v {
	case slideshowOverlayOffLabel:
		return config.SlideshowOverlayOff
	case slideshowOverlaySmallLabel:
		return config.SlideshowOverlaySmall
	case slideshowOverlayMediumLabel:
		return config.SlideshowOverlayMedium
	}
	return ""
}

func slideshowOverlayLabelFor(overlay string) string {
	switch overlay {
	case config.SlideshowOverlayOff:
		return slideshowOverlayOffLabel
	case config.SlideshowOverlaySmall:
		return slideshowOverlaySmallLabel
	case config.SlideshowOverlayMedium:
		return slideshowOverlayMediumLabel
	}
	return slideshowOverlayNormalLabel
}

func slideshowAtFor(v string) string {
	switch v {
	case slideshowAtCenterLabel:
		return config.SlideshowAtCenter
	case slideshowAtBottomLabel:
		return config.SlideshowAtBottom
	}
	return ""
}

func slideshowAtLabelFor(at string) string {
	switch at {
	case config.SlideshowAtCenter:
		return slideshowAtCenterLabel
	case config.SlideshowAtBottom:
		return slideshowAtBottomLabel
	}
	return slideshowAtTopLabel
}

func slideshowArtModeFor(v string) string {
	switch v {
	case slideshowArtInsteadLabel:
		return config.SlideshowArtInstead
	case slideshowArtBetweenLabel:
		return config.SlideshowArtBetween
	}
	return ""
}

func slideshowArtLabelFor(mode string) string {
	switch mode {
	case config.SlideshowArtInstead:
		return slideshowArtInsteadLabel
	case config.SlideshowArtBetween:
		return slideshowArtBetweenLabel
	}
	return slideshowArtOffLabel
}

// ChooseSlideshowMode sets the display mode.
func (f *Feature) ChooseSlideshowMode(mode string) {
	s := config.Get().Home.Slideshow
	if s.Mode == mode {
		return
	}
	s.Mode = mode
	if err := config.Set().Home().Slideshow(s); err != nil {
		slog.Warn("home: saving the slideshow mode failed", "err", err)
		return
	}
	if mode == config.SlideshowScreensaver {
		f.readySoon(+1)
	} else {
		f.mu.Lock()
		f.dropReady(true) // swipes are the screensaver's
		f.mu.Unlock()
	}
	slog.Info("home: slideshow mode", "mode", slideshowLabelFor(mode))
	f.slideshowSel.Set(slideshowLabelFor(mode))
	f.Changed.Emit(struct{}{})
}

// ChooseSlideshowOverlay sets the screensaver's clock/date overlay size.
func (f *Feature) ChooseSlideshowOverlay(overlay string) {
	s := config.Get().Home.Slideshow
	if s.Overlay == overlay {
		return
	}
	s.Overlay = overlay
	if err := config.Set().Home().Slideshow(s); err != nil {
		slog.Warn("home: saving the slideshow overlay failed", "err", err)
		return
	}
	slog.Info("home: slideshow overlay", "overlay", slideshowOverlayLabelFor(overlay))
	f.slideshowOverlaySel.Set(slideshowOverlayLabelFor(overlay))
	f.Changed.Emit(struct{}{})
}

// ChooseSlideshowClockAt sets where on the screen the screensaver's clock sits (#573): config.SlideshowAtCenter,
// config.SlideshowAtBottom, or empty for the top. Only how the screensaver is drawn changes.
func (f *Feature) ChooseSlideshowClockAt(at string) {
	s := config.Get().Home.Slideshow
	if s.OverlayAt == at {
		f.slideshowAtSel.Set(slideshowAtLabelFor(at))
		return
	}
	s.OverlayAt = at
	if err := config.Set().Home().Slideshow(s); err != nil {
		slog.Warn("home: saving the screensaver clock position failed", "err", err)
		return
	}
	slog.Info("home: screensaver clock position", "at", slideshowAtLabelFor(at))
	f.slideshowAtSel.Set(slideshowAtLabelFor(at))
	f.Changed.Emit(struct{}{})
}

// HoldSlideshow keeps the photo on screen for at least d more, as the hide sheet does while it is
// open, so the photo it would hide is still the one behind it. It only ever lengthens a hold.
func (f *Feature) HoldSlideshow(d time.Duration) {
	f.mu.Lock()
	if until := time.Now().Add(d); until.After(f.slideshow.holdUntil) {
		f.slideshow.holdUntil = until
	}
	f.mu.Unlock()
}

// SlideshowClockAt is where the screensaver's clock sits: config.SlideshowAtCenter, config.SlideshowAtBottom, or
// empty for the top.
func (f *Feature) SlideshowClockAt() string { return config.Get().Home.Slideshow.OverlayAt }

// SetSlideshowSource sets which media source to show photos from, from the home_slideshow action or
// the screen's folder list. The source already showing is read again (rereadSlideshow) rather than
// left as it is, which is what a folder whose photos have changed wants (#180).
func (f *Feature) SetSlideshowSource(source string) {
	if source != "" && source == config.Get().Home.Slideshow.Source {
		f.rereadSlideshow()
		if f.slideshowSourceTxt != nil {
			f.slideshowSourceTxt.Set(haTextLimit(source))
		}
		slog.Info("home: slideshow source read again", "source", source)
		return
	}
	if id, ok := strings.CutPrefix(source, ImmichAlbumPrefix); ok {
		// The album's name is kept with its id, to name it without asking the server. Not known yet (the
		// list not fetched since a restart, or the album set from Home Assistant), the name of the album
		// before is not kept for this one: it is asked for, and the album is "Immich album" meanwhile.
		name, known := immichNames.name(id)
		i := config.Get().Home.Immich
		i.Album, i.AlbumID = name, id
		if err := config.Set().Home().Immich(i); err != nil {
			slog.Warn("home: saving the Immich album's name failed", "err", err)
		}
		if !known && i.Set() {
			safe.Go("immich album name", func() { f.nameImmichAlbum(id) })
		}
	}
	f.changeSlideshow(func(s *config.Slideshow) {
		s.Source = source
		s.Sources = CleanSlideshowSources(source, s.Sources)
	})
	if f.slideshowSourceTxt != nil {
		f.slideshowSourceTxt.Set(haTextLimit(config.Get().Home.Slideshow.Source))
	}
	if f.slideshowSourcesTxt != nil {
		f.slideshowSourcesTxt.Set(haTextTruncate(FormatSlideshowSources(config.Get().Home.Slideshow.Sources)))
	}
	slog.Info("home: slideshow source", "source", source)
}

// SlideshowSources returns the extra photo sources configured alongside the primary Source.
func (f *Feature) SlideshowSources() []string {
	return slices.Clone(config.Get().Home.Slideshow.Sources)
}

// SetSlideshowSources replaces the extra photo sources and rescans when the list changes.
func (f *Feature) SetSlideshowSources(list []string) {
	f.changeSlideshow(func(s *config.Slideshow) {
		s.Sources = CleanSlideshowSources(s.Source, list)
	})
	if f.slideshowSourcesTxt != nil {
		f.slideshowSourcesTxt.Set(haTextTruncate(FormatSlideshowSources(config.Get().Home.Slideshow.Sources)))
	}
	slog.Info("home: slideshow extra sources", "count", len(config.Get().Home.Slideshow.Sources))
}

// AddSlideshowSource adds an extra photo source (or sets the primary source if none is chosen yet).
func (f *Feature) AddSlideshowSource(source string) {
	source = strings.TrimSpace(source)
	if source == "" {
		return
	}
	cur := config.Get().Home.Slideshow
	if cur.Source == "" {
		f.SetSlideshowSource(source)
		return
	}
	if source == cur.Source || slices.Contains(cur.Sources, source) {
		return
	}
	next := append(slices.Clone(cur.Sources), source)
	f.SetSlideshowSources(next)
}

// RemoveSlideshowSource removes an extra photo source from Sources.
func (f *Feature) RemoveSlideshowSource(source string) {
	source = strings.TrimSpace(source)
	if source == "" {
		return
	}
	cur := config.Get().Home.Slideshow.Sources
	next := make([]string, 0, len(cur))
	for _, s := range cur {
		if s != source {
			next = append(next, s)
		}
	}
	if len(next) == len(cur) {
		return
	}
	f.SetSlideshowSources(next)
}

// ParseSlideshowSources splits comma- or newline-separated source ids and trims whitespace.
func ParseSlideshowSources(text string) []string {
	return CleanSlideshowSources("", strings.FieldsFunc(text, func(r rune) bool {
		return r == '\n' || r == '\r' || r == ','
	}))
}

// CleanSlideshowSources trims each source id, drops empties, drops entries matching primary, and
// deduplicates while keeping order.
func CleanSlideshowSources(primary string, list []string) []string {
	primary = strings.TrimSpace(primary)
	var out []string
	seen := make(map[string]bool, len(list))
	if primary != "" {
		seen[primary] = true
	}
	for _, raw := range list {
		s := strings.TrimSpace(raw)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// FormatSlideshowSources formats extra source ids as a comma-separated line for Home Assistant.
func FormatSlideshowSources(list []string) string {
	return strings.Join(list, ", ")
}

// allSlideshowSources returns every configured slideshow source in order, primary first.
func allSlideshowSources(h config.Slideshow) []string {
	var out []string
	if s := strings.TrimSpace(h.Source); s != "" {
		out = append(out, s)
	}
	out = append(out, CleanSlideshowSources(h.Source, h.Sources)...)
	return out
}

func hasAnySlideshowSource(h config.Slideshow) bool {
	return len(allSlideshowSources(h)) > 0
}

func canReadAnySlideshowSource(h config.Slideshow) bool {
	sources := allSlideshowSources(h)
	if len(sources) == 0 {
		return false
	}
	if hass.Get().Ready() {
		return true
	}
	for _, s := range sources {
		if s == LocalPhotos || IsImmich(s) {
			return true
		}
	}
	return false
}

func sourcesEqual(a, b config.Slideshow) bool {
	return a.Source == b.Source && slices.Equal(a.Sources, b.Sources)
}

// handleSlideshowExcludeCommand updates excludes from Home Assistant's text entity, ignoring a value
// that merely echoes the truncated string shown when the stored list exceeds 255 characters.
func (f *Feature) handleSlideshowExcludeCommand(v string) {
	full := FormatSlideshowExcludes(config.Get().Home.Slideshow.Exclude)
	if haTextEchoed(v, full) {
		if f.slideshowExcludeTxt != nil {
			f.slideshowExcludeTxt.Set(haTextTruncate(full))
		}
		return
	}
	f.SetSlideshowExclude(ParseSlideshowExcludes(v))
}

// handleSlideshowSourcesCommand updates extra sources from Home Assistant's text entity, ignoring a
// value that merely echoes the truncated string shown when the stored list exceeds 255 characters.
func (f *Feature) handleSlideshowSourcesCommand(v string) {
	full := FormatSlideshowSources(config.Get().Home.Slideshow.Sources)
	if haTextEchoed(v, full) {
		if f.slideshowSourcesTxt != nil {
			f.slideshowSourcesTxt.Set(haTextTruncate(full))
		}
		return
	}
	f.SetSlideshowSources(ParseSlideshowSources(v))
}

// SlideshowExclude is the folder paths left out of the slideshow walk, relative to each source.
func (f *Feature) SlideshowExclude() []string {
	return config.Get().Home.Slideshow.Exclude
}

// SetSlideshowExclude saves the folder paths left out of the slideshow walk and rescans right away
// when the list changes.
func (f *Feature) SetSlideshowExclude(list []string) {
	clean := CleanSlideshowExcludes(list)
	f.changeSlideshow(func(s *config.Slideshow) { s.Exclude = clean })
	if f.slideshowExcludeTxt != nil {
		f.slideshowExcludeTxt.Set(haTextTruncate(FormatSlideshowExcludes(config.Get().Home.Slideshow.Exclude)))
	}
	slog.Info("home: slideshow exclude", "count", len(clean))
}

// ParseSlideshowExcludes splits user text on newlines or commas, trims whitespace and outer
// slashes, drops empty entries and removes case-insensitive duplicates.
func ParseSlideshowExcludes(text string) []string {
	return CleanSlideshowExcludes(strings.FieldsFunc(text, func(r rune) bool {
		return r == '\n' || r == '\r' || r == ','
	}))
}

// ParseSlideshowExcludeLines splits text one path per line, for the setup page's box, so a folder
// name with a comma in it stays whole.
func ParseSlideshowExcludeLines(text string) []string {
	return CleanSlideshowExcludes(strings.FieldsFunc(text, func(r rune) bool {
		return r == '\n' || r == '\r'
	}))
}

// CleanSlideshowExcludes trims each exclude path, drops leading and trailing slashes, drops empty
// entries and removes case-insensitive duplicates while keeping the first spelling.
func CleanSlideshowExcludes(list []string) []string {
	var out []string
	seen := make(map[string]bool, len(list))
	for _, raw := range list {
		p := cleanExcludePath(raw)
		if p == "" {
			continue
		}
		key := strings.ToLower(p)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, p)
	}
	return out
}

// FormatSlideshowExcludes formats the exclude list as a single comma-separated line for Home
// Assistant's text entity.
func FormatSlideshowExcludes(list []string) string {
	return strings.Join(list, ", ")
}

func cleanExcludePath(raw string) string {
	s := strings.Trim(strings.TrimSpace(raw), "/")
	if s == "" {
		return ""
	}
	parts := strings.Split(s, "/")
	kept := parts[:0]
	for _, seg := range parts {
		if seg != "" {
			kept = append(kept, seg)
		}
	}
	return strings.Join(kept, "/")
}

// MatchSlideshowExclude is whether a folder at rel (relative to the slideshow source, separated by
// '/') is left out by patterns. '*' matches any sequence of characters within one path segment,
// without regard to letter case, and an excluded folder excludes everything under it.
func MatchSlideshowExclude(rel string, patterns []string) bool {
	rel = cleanExcludePath(rel)
	if rel == "" || len(patterns) == 0 {
		return false
	}
	segs := strings.Split(rel, "/")
	for _, raw := range patterns {
		pat := cleanExcludePath(raw)
		if pat == "" {
			continue
		}
		psegs := strings.Split(pat, "/")
		if len(segs) < len(psegs) {
			continue
		}
		matched := true
		for i, ps := range psegs {
			if !matchSegment(ps, segs[i]) {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

// matchSegment matches one path segment against pat, where '*' matches any run of characters within
// the segment and letter case is ignored.
func matchSegment(pat, s string) bool {
	p, t := strings.ToLower(pat), strings.ToLower(s)
	pi, ti := 0, 0
	star, match := -1, 0
	for ti < len(t) {
		if pi < len(p) && p[pi] == t[ti] {
			pi++
			ti++
		} else if pi < len(p) && p[pi] == '*' {
			star = pi
			match = ti
			pi++
		} else if star >= 0 {
			pi = star + 1
			match++
			ti = match
		} else {
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}

// haTextEllipsis marks a value shortened to fit Home Assistant's 255-character text entity limit.
const haTextEllipsis = "…"

// haTextLimit caps s at slideshowTextMax bytes on a UTF-8 rune boundary.
func haTextLimit(s string) string {
	if len(s) <= slideshowTextMax {
		return s
	}
	n := slideshowTextMax
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// haTextTruncate caps s at slideshowTextMax bytes on a UTF-8 rune boundary, ending with "…" when
// shortened so Home Assistant shows that a longer list is kept on the setup page.
func haTextTruncate(s string) string {
	if len(s) <= slideshowTextMax {
		return s
	}
	n := slideshowTextMax - len(haTextEllipsis)
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + haTextEllipsis
}

// haTextEchoed reports whether incoming is the shortened form shown for a stored list longer than
// slideshowTextMax, so Home Assistant echoing it back does not cut down the full list.
func haTextEchoed(incoming, full string) bool {
	return len(full) > slideshowTextMax && incoming == haTextTruncate(full)
}

// SlideshowHidden returns the hidden photo ids and folder ids.
func (f *Feature) SlideshowHidden() []string {
	return slices.Clone(config.Get().Home.Slideshow.Hidden)
}

// HideSlideshowPhoto hides a single photo id, saves it to config, drops it from the in-memory
// rotation and moves the screen on to the next photo at once.
func (f *Feature) HideSlideshowPhoto(id string) {
	f.hideSlideshowItem(id, true)
}

// HideSlideshowFolder hides a folder id (and everything under it), saves it to config, drops all
// matching photos from the in-memory rotation and moves the screen on at once.
func (f *Feature) HideSlideshowFolder(folderID string) {
	f.hideSlideshowItem(folderID, true)
}

func (f *Feature) hideSlideshowItem(id string, advanceNow bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	cur := config.Get().Home.Slideshow
	if slices.Contains(cur.Hidden, id) {
		return
	}
	next := cur
	next.Exclude = slices.Clone(cur.Exclude)
	next.Sources = slices.Clone(cur.Sources)
	next.Hidden = append(slices.Clone(cur.Hidden), id)
	if err := config.Set().Home().Slideshow(next); err != nil {
		slog.Warn("home: saving hidden slideshow item failed", "err", err)
		return
	}
	hidden := next.Hidden
	f.mu.Lock()
	f.hideGen++
	var keptEntries []slideshowEntry
	var keptChildren []hass.Media
	folders := make(map[string]string, len(f.slideshow.entries))
	for _, e := range f.slideshow.entries {
		if matchesHidden(e.Media.ID, e.Folder, hidden) {
			continue
		}
		keptEntries = append(keptEntries, e)
		keptChildren = append(keptChildren, e.Media)
		if e.Folder != "" {
			folders[e.Media.ID] = e.Folder
		}
	}
	if len(f.slideshow.entries) == 0 && len(f.slideshow.children) > 0 {
		for _, c := range f.slideshow.children {
			if matchesHidden(c.ID, f.slideshow.photoFolders[c.ID], hidden) {
				continue
			}
			keptChildren = append(keptChildren, c)
			if fd := f.slideshow.photoFolders[c.ID]; fd != "" {
				folders[c.ID] = fd
			}
		}
	}
	// The photos just dropped are no longer in folders, so what is queued or in the history is
	// matched against the folders known before (an album among the extra sources, say, has no folder
	// parentMediaFolder could work out).
	before := f.slideshow.photoFolders
	folderOf := func(id string) string {
		if fd := before[id]; fd != "" {
			return fd
		}
		return f.photoFolderLocked(id)
	}
	f.slideshow.entries = keptEntries
	f.slideshow.children = keptChildren
	f.slideshow.photoFolders = folders
	if f.slideshow.idx >= len(keptChildren) {
		f.slideshow.idx = 0
	}
	f.dropReady(true)
	var keptAhead []string
	for _, aid := range f.slideshow.ahead {
		if !matchesHidden(aid, folderOf(aid), hidden) {
			keptAhead = append(keptAhead, aid)
		}
	}
	f.slideshow.ahead = keptAhead
	var keptHist []shownPhoto
	newPos := -1
	for i, p := range f.slideshow.hist {
		drop := false
		for _, pid := range p.ids {
			if matchesHidden(pid, folderOf(pid), hidden) {
				drop = true
				break
			}
		}
		if drop {
			continue
		}
		if i <= f.slideshow.pos {
			newPos = len(keptHist)
		}
		keptHist = append(keptHist, p)
	}
	if newPos < 0 && len(keptHist) > 0 {
		newPos = len(keptHist) - 1
	}
	if newPos < 0 {
		newPos = 0
	}
	f.slideshow.hist, f.slideshow.pos = keptHist, newPos
	// Strip hidden items from any queued memories too.
	var keptQueue []memorySlide
	for _, ms := range f.slideshow.memoriesQueue {
		var ke []slideshowEntry
		for _, e := range ms.Entries {
			if !matchesHidden(e.Media.ID, e.Folder, hidden) {
				ke = append(ke, e)
			}
		}
		if ms.Collage {
			if len(ke) >= 2 {
				ms.Entries = ke
				ms.Years = distinctYearsDesc(ke)
				keptQueue = append(keptQueue, ms)
			}
		} else if len(ke) == 1 {
			ms.Entries = ke
			keptQueue = append(keptQueue, ms)
		}
	}
	f.slideshow.memoriesQueue = keptQueue
	f.slideshow.holdUntil = time.Time{}
	if len(keptChildren) == 0 && len(keptQueue) == 0 {
		f.slideshow.image, f.slideshow.prev = nil, nil
		f.slideshow.shown, f.slideshow.tileRects, f.slideshow.captions, f.slideshow.collageYears = nil, nil, nil, nil
	} else {
		f.slideshow.at = time.Now().Add(-slideshowEveryMax) // due at once
	}
	f.mu.Unlock()
	slog.Info("home: slideshow item hidden", "id", id)
	f.Changed.Emit(struct{}{})
	if advanceNow && (len(keptChildren) > 0 || len(keptQueue) > 0) {
		safe.Go("slideshow advance after hide", func() {
			slideshowStep.Lock()
			defer slideshowStep.Unlock()
			f.advance(true)
			f.wakeSlideshow()
			f.readySoon(+1)
		})
	}
}

// UnhideSlideshowItem removes one id from the hidden list and refreshes the slideshow list on the
// next look so it can be shown again.
func (f *Feature) UnhideSlideshowItem(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	cur := config.Get().Home.Slideshow
	nextHidden := make([]string, 0, len(cur.Hidden))
	for _, h := range cur.Hidden {
		if h != id {
			nextHidden = append(nextHidden, h)
		}
	}
	if len(nextHidden) == len(cur.Hidden) {
		return
	}
	next := cur
	next.Exclude = slices.Clone(cur.Exclude)
	next.Sources = slices.Clone(cur.Sources)
	next.Hidden = nextHidden
	if err := config.Set().Home().Slideshow(next); err != nil {
		slog.Warn("home: unhiding slideshow item failed", "err", err)
		return
	}
	f.mu.Lock()
	f.slideshowGen++
	f.dropReady(false)
	f.slideshow.browsed = time.Time{}
	f.slideshow.trouble, f.slideshow.fails, f.slideshow.waitUntil = "", 0, time.Time{}
	f.mu.Unlock()
	slog.Info("home: slideshow item unhidden", "id", id)
	f.Changed.Emit(struct{}{})
}

// UnhideAllSlideshow clears every hidden photo and folder and refreshes the slideshow list.
func (f *Feature) UnhideAllSlideshow() {
	cur := config.Get().Home.Slideshow
	if len(cur.Hidden) == 0 {
		return
	}
	next := cur
	next.Exclude = slices.Clone(cur.Exclude)
	next.Sources = slices.Clone(cur.Sources)
	next.Hidden = nil
	if err := config.Set().Home().Slideshow(next); err != nil {
		slog.Warn("home: unhiding all slideshow items failed", "err", err)
		return
	}
	f.mu.Lock()
	f.slideshowGen++
	f.dropReady(false)
	f.slideshow.browsed = time.Time{}
	f.slideshow.trouble, f.slideshow.fails, f.slideshow.waitUntil = "", 0, time.Time{}
	f.mu.Unlock()
	slog.Info("home: all slideshow items unhidden")
	f.Changed.Emit(struct{}{})
}

// CurrentSlideshowTarget returns the photo id and parent folder id currently shown at screen point
// (x, y) on a w×h panel (so a long press on a pair or collage targets the photo under the finger).
func (f *Feature) CurrentSlideshowTarget(x, y, w, h int) (photoID, folderID string, ok bool) {
	sh := config.Get().Home.Slideshow
	if (sh.Mode != config.SlideshowBackground && sh.Mode != config.SlideshowScreensaver) || f.SlideshowArtActive() {
		return "", "", false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.slideshow.image == nil || len(f.slideshow.shown) == 0 {
		return "", "", false
	}
	photoID = f.slideshow.shown[0]
	if len(f.slideshow.shown) > 1 && len(f.slideshow.tileRects) == len(f.slideshow.shown) && w > 0 && h > 0 {
		ib := f.slideshow.image.Bounds()
		pt := image.Pt(x*ib.Dx()/w, y*ib.Dy()/h)
		for i, rc := range f.slideshow.tileRects {
			if pt.In(rc) {
				photoID = f.slideshow.shown[i]
				break
			}
		}
	}
	folderID = f.photoFolderLocked(photoID)
	// A photo straight inside a source (all of Immich, an album, the device's photos, a source
	// folder) has no folder of its own to hide: hiding the source would empty the slideshow.
	for _, src := range allSlideshowSources(sh) {
		if normMediaID(src) == normMediaID(folderID) {
			folderID = ""
			break
		}
	}
	return photoID, folderID, true
}

func (f *Feature) photoFolderLocked(photoID string) string {
	if folder := f.slideshow.photoFolders[photoID]; folder != "" {
		return folder
	}
	return parentMediaFolder(photoID)
}

// normMediaID strips trailing "/" and "/." so folder ids compare cleanly whether or not Home
// Assistant's media_dirs appended "/.".
func normMediaID(id string) string {
	s := strings.TrimRight(strings.TrimSpace(id), "/")
	for strings.HasSuffix(s, "/.") {
		s = strings.TrimRight(strings.TrimSuffix(s, "/."), "/")
	}
	return s
}

// parentMediaFolder derives a parent folder id from a photo id when the gather map does not hold it.
func parentMediaFolder(id string) string {
	if strings.HasPrefix(id, localPhotoPrefix) {
		return LocalPhotos
	}
	if strings.HasPrefix(id, immichAssetPrefix) {
		// An Immich asset id has no folder path of its own; only an album source gives it one.
		if s := config.Get().Home.Slideshow.Source; strings.HasPrefix(s, ImmichAlbumPrefix) {
			return s
		}
		return ""
	}
	norm := normMediaID(id)
	const prefix = "media-source://"
	if !strings.HasPrefix(norm, prefix) {
		return ""
	}
	rest := norm[len(prefix):]
	i := strings.LastIndexByte(rest, '/')
	if i <= 0 {
		return ""
	}
	return prefix + rest[:i]
}

// isHiddenID reports whether id itself is hidden or sits inside a hidden folder.
func isHiddenID(id string, hidden []string) bool {
	return matchesHidden(id, "", hidden)
}

// matchesHidden reports whether a photo or folder (with optional known parent folderID) is hidden
// directly or lives under a hidden folder.
func matchesHidden(id, folderID string, hidden []string) bool {
	if len(hidden) == 0 {
		return false
	}
	normID := normMediaID(id)
	normFolder := normMediaID(folderID)
	for _, h := range hidden {
		if h == "" {
			continue
		}
		if id == h || (folderID != "" && folderID == h) {
			return true
		}
		nh := normMediaID(h)
		if nh == "" {
			continue
		}
		if normID != "" && (normID == nh || strings.HasPrefix(normID, nh+"/")) {
			return true
		}
		if normFolder != "" && (normFolder == nh || strings.HasPrefix(normFolder, nh+"/")) {
			return true
		}
	}
	return false
}

// HiddenItemDisplay returns a human-readable item name and the folder it lives in, for listing
// hidden photos and folders on the setup page.
func HiddenItemDisplay(id string) (name, folder string) {
	if id == LocalPhotos {
		return "On this device", ""
	}
	if rest, ok := strings.CutPrefix(id, localPhotoPrefix); ok {
		return rest, "On this device"
	}
	if IsImmich(id) {
		return ImmichSourceName(id), "Immich"
	}
	if rest, ok := strings.CutPrefix(id, immichAssetPrefix); ok {
		if len(rest) > 8 {
			rest = rest[:8]
		}
		return rest, "Immich"
	}
	segs := mediaPathSegments(id)
	if len(segs) == 0 {
		return id, ""
	}
	if len(segs) == 1 {
		return segs[0], ""
	}
	return segs[len(segs)-1], strings.Join(segs[:len(segs)-1], "/")
}

// SetSlideshowMemories turns "On this day" memories and collages on or off.
func (f *Feature) SetSlideshowMemories(on bool) {
	if f.slideshowMemoriesSw != nil {
		f.slideshowMemoriesSw.Set(on)
	}
	s := config.Get().Home.Slideshow
	if s.Memories == on {
		return
	}
	s.Memories = on
	if err := config.Set().Home().Slideshow(s); err != nil {
		slog.Warn("home: saving the slideshow memories setting failed", "err", err)
		return
	}
	f.mu.Lock()
	if !on {
		f.slideshow.memoriesQueue = nil
		f.slideshow.collageYears = nil
		if l := f.slideshow.readyNext; l != nil && l.mem != nil {
			f.slideshow.readyNext = nil
		}
	} else {
		// Allow memories to kick in on the next look without waiting another hour.
		f.slideshow.memoriesMorningDone = false
		f.slideshow.memoriesLastRun = time.Time{}
	}
	f.mu.Unlock()
	f.Changed.Emit(struct{}{})
}

// SlideshowMemories is whether "On this day" memories and collages are turned on.
func (f *Feature) SlideshowMemories() bool { return config.Get().Home.Slideshow.Memories }

// SlideshowCollageTitle returns the localized title strip for the current collage slide (e.g.
// "On this day · 2018 · 2015"), or empty when a regular photo is showing or a slide is fading in.
func (f *Feature) SlideshowCollageTitle(lang string) string {
	h := config.Get().Home.Slideshow
	if (h.Mode != config.SlideshowBackground && h.Mode != config.SlideshowScreensaver) || f.SlideshowArtActive() {
		return ""
	}
	f.mu.Lock()
	years, fading := slices.Clone(f.slideshow.collageYears), f.slideshowFading()
	f.mu.Unlock()
	if len(years) == 0 || fading {
		return ""
	}
	return CollageTitle(lang, years)
}

// rereadSlideshow gathers the source's photos again on the slideshow's next look, and makes that look
// due now, for a folder something outside has just filled with new photos (#180). Until then the device
// trusts the list it has for browseEvery, so new photos took up to an hour to show, and setting the same
// source again changed nothing: the way round was to clear the source and set it again, which put the
// screen's photo out in between. It is forgetSlideshowList (photos.go, for a photo sent to the device)
// with the next look brought forward rather than left to the photo's time.
//
// Every kind of source the slideshow shows from goes the same way, since gathering is what reads each
// one: a Home Assistant media source folder (and its subfolders), Immich, and the device's own photos.
// The photo up stays up while the new list is gathered and its first photo fetched, and the new one
// takes over from it as any next photo does, so the screen is never dark between them. A gathering
// already under way is of the list before: the generation moves on, so what it finds is not kept.
//
// The photo's time is cut short once for a run of re-reads: a script that copies photos in one at a time
// and asks after each would otherwise change the photo every half minute. A re-read asked while the
// look it made due is still to come, or while the photo that look put up is up, still reads the list
// again, for that photo's next look, and leaves its time as it is. A slideshow in order keeps its place
// in the list read again (keepGathered), and the photos ahead still in it.
func (f *Feature) rereadSlideshow() {
	f.mu.Lock()
	f.slideshowGen++
	f.slideshow.browsed = time.Time{}
	f.dropReady(false) // of the list before: a photo in it may be gone
	// A fresh start, as a new source gets: a folder that was empty or unreadable may not be any more.
	f.slideshow.trouble, f.slideshow.fails, f.slideshow.waitUntil = "", 0, time.Time{}
	if f.slideshow.image != nil && f.slideshow.rush == rushNone {
		f.slideshow.at = time.Now().Add(-slideshowEveryMax) // due now
		f.slideshow.rush = rushAsked
	}
	f.mu.Unlock()
	f.Changed.Emit(struct{}{})
}

// nameImmichAlbum asks Immich for its albums, to name the album id chosen without its name known.
func (f *Feature) nameImmichAlbum(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	srv := config.Get().Home.Immich
	if _, err := ImmichAlbums(ctx, srv); err != nil {
		return
	}
	name, ok := immichNames.name(id)
	i := config.Get().Home.Immich
	source, _, _ := f.SlideshowSettings()
	if !ok || source != ImmichAlbumPrefix+id || i.Server != srv.Server {
		return // since chosen otherwise, or another server
	}
	i.Album, i.AlbumID = name, id
	if err := config.Set().Home().Immich(i); err != nil {
		slog.Warn("home: saving the Immich album's name failed", "err", err)
	}
	f.Changed.Emit(struct{}{})
}

// nameAgainAfter is how much longer each try at naming an album at start waits than the last; a test
// shortens it. naming is those tries under way, for a test to wait on.
var (
	nameAgainAfter = time.Minute
	naming         sync.WaitGroup
)

// nameImmichAlbumSoon is nameImmichAlbum at start, tried a few times while the network comes up, and no
// more once it is named.
func (f *Feature) nameImmichAlbumSoon(id string) {
	named := func() bool {
		i := config.Get().Home.Immich
		return i.AlbumID == id && i.Album != ""
	}
	for try := 0; try < 5; try++ {
		time.Sleep(time.Duration(try) * nameAgainAfter)
		if named() {
			return
		}
		if source, _, _ := f.SlideshowSettings(); source != ImmichAlbumPrefix+id {
			return // since chosen otherwise
		}
		f.nameImmichAlbum(id)
		if named() {
			return
		}
	}
}

// keepGathered keeps photos gathered for the slideshow, unless its source has changed since the
// gathering began (gen): a gathering takes as long as five minutes.
//
// A slideshow in order (inOrder) carries on from the photo up when that photo is in the list gathered:
// the next is the one after it there, and the photos ahead (a pair's wide ones) that are still in it
// stay ahead. Read again for a folder that has had photos added (#180), or after browseEvery, it went
// back to the first photo every time. A photo up that is not in the new list, or a shuffled slideshow,
// starts the list from its beginning.
func (f *Feature) keepGathered(gen uint64, sources []string, entries []slideshowEntry, inOrder bool) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	// The sources as well as the generation: the sources are read before the generation is, and a
	// change in between would have the old sources' photos kept under the new generation.
	if f.slideshowGen != gen || !slices.Equal(allSlideshowSources(config.Get().Home.Slideshow), sources) {
		return false
	}
	// A photo or folder hidden while this gather ran is dropped here: the walk read the older list.
	if hidden := config.Get().Home.Slideshow.Hidden; len(hidden) > 0 {
		entries = slices.DeleteFunc(slices.Clone(entries), func(e slideshowEntry) bool {
			return matchesHidden(e.Media.ID, e.Folder, hidden)
		})
	}
	photos := make([]hass.Media, len(entries))
	folders := make(map[string]string, len(entries))
	for i, e := range entries {
		photos[i] = e.Media
		if e.Folder != "" {
			folders[e.Media.ID] = e.Folder
		}
	}
	idx, ahead := 0, []string(nil)
	if n := len(f.slideshow.shown); inOrder && n > 0 {
		in := func(id string) int { return slices.IndexFunc(photos, func(m hass.Media) bool { return m.ID == id }) }
		if i := in(f.slideshow.shown[n-1]); i >= 0 {
			idx = i + 1
			for _, id := range f.slideshow.ahead {
				if in(id) >= 0 {
					ahead = append(ahead, id)
				}
			}
		}
	}
	f.slideshow.children, f.slideshow.entries, f.slideshow.photoFolders = photos, entries, folders
	f.slideshow.browsed, f.slideshow.idx, f.slideshow.ahead = time.Now(), idx, ahead
	if l := f.slideshow.readyNext; l != nil && l.fresh {
		f.slideshow.readyNext = nil // chosen from the list before: this one has it in its own turn
	}
	f.slideshow.trouble, f.slideshow.fails, f.slideshow.waitUntil = "", 0, time.Time{}
	return true
}

// ResetImmich is the Immich server changed: photos listed from the one before are not this one's, so
// the list is gathered again, and an album of the one before is not this one's either, so the slideshow
// shows the whole library instead.
func (f *Feature) ResetImmich() {
	f.mu.Lock()
	f.slideshowGen++
	f.slideshow.children, f.slideshow.browsed, f.slideshow.idx, f.slideshow.ahead = nil, time.Time{}, 0, nil
	f.slideshow.trouble, f.slideshow.fails, f.slideshow.waitUntil = "", 0, time.Time{}
	f.slideshow.hist, f.slideshow.pos = nil, 0 // the server before's photos: not this one's to go back to
	f.slideshow.memoriesQueue = nil            // nor its memories
	f.dropReady(false)
	f.mu.Unlock()
	if source, _, _ := f.SlideshowSettings(); strings.HasPrefix(source, ImmichAlbumPrefix) {
		f.SetSlideshowSource(ImmichAll)
	}
	f.Changed.Emit(struct{}{})
}

// SetSlideshowShuffle shows the photos shuffled, or in the source's own order.
func (f *Feature) SetSlideshowShuffle(on bool) {
	f.changeSlideshow(func(s *config.Slideshow) { s.InOrder = !on })
	f.slideshowShuffleSw.Set(on)
}

// ChooseSlideshowArt sets how weather art is shown: empty for off, config.SlideshowArtInstead in
// place of photos, or config.SlideshowArtBetween every fifth photo. Turning it on with the
// slideshow off turns the slideshow on as the background, since weather art that is never shown is
// no answer.
func (f *Feature) ChooseSlideshowArt(mode string) {
	switch mode {
	case "", config.SlideshowArtInstead, config.SlideshowArtBetween:
	default:
		mode = ""
	}
	f.changeSlideshow(func(s *config.Slideshow) {
		s.ArtMode = mode
		s.Art = mode == config.SlideshowArtInstead
		if mode != "" && s.Mode != config.SlideshowBackground && s.Mode != config.SlideshowScreensaver {
			s.Mode = config.SlideshowBackground
		}
	})
	if mode != config.SlideshowArtBetween {
		// An art turn under way ends with Between: left on, a later swipe back would only clear it.
		f.mu.Lock()
		f.slideshow.artShowing = false
		f.mu.Unlock()
	}
	if f.slideshowArtSel != nil {
		f.slideshowArtSel.Set(slideshowArtLabelFor(mode))
	}
	if f.slideshowSel != nil {
		f.slideshowSel.Set(slideshowLabelFor(config.Get().Home.Slideshow.Mode)) // it may have come on with it
	}
}

// SlideshowArtMode returns the configured weather art mode: empty for off,
// config.SlideshowArtInstead, or config.SlideshowArtBetween.
func (f *Feature) SlideshowArtMode() string {
	return config.Get().Home.Slideshow.WeatherArtMode()
}

// SlideshowArtInstead reports whether weather art replaces photos altogether (no photos fetched).
func (f *Feature) SlideshowArtInstead() bool {
	return f.SlideshowArtMode() == config.SlideshowArtInstead
}

// HasWeather reports whether weather is currently available from Home Assistant or the device's
// own place forecast. Between-photos weather art skips art turns when there is none.
func (f *Feature) HasWeather(now time.Time) bool {
	if config.Get().Home.WeatherEntity() == "" {
		return false
	}
	return f.SkyNow(f.Weather(), f.Forecast(), now) != ""
}

// SlideshowArtActive reports whether weather art is what the screen should draw right now: always
// in Instead mode, and during weather art's turn in Between mode while weather is available.
func (f *Feature) SlideshowArtActive() bool {
	switch f.SlideshowArtMode() {
	case config.SlideshowArtInstead:
		return true
	case config.SlideshowArtBetween:
		f.mu.Lock()
		showing := f.slideshow.artShowing
		f.mu.Unlock()
		return showing && f.HasWeather(time.Now())
	}
	return false
}

// SetSlideshowSubfolders includes the photos in the source's subfolders, or only its own.
func (f *Feature) SetSlideshowSubfolders(on bool) {
	f.changeSlideshow(func(s *config.Slideshow) { s.TopOnly = !on })
	f.slideshowSubfoldersSw.Set(on)
}

// SetSlideshowWholePhoto shows each photo whole, with blurred sides, or cropped to fill the screen.
// The photo up now is drawn again the new way at once; which photos are shown, and their order, stay.
func (f *Feature) SetSlideshowWholePhoto(on bool) {
	s := config.Get().Home.Slideshow
	f.slideshowWholeSw.Set(on)
	if s.WholePhoto == on {
		return
	}
	s.WholePhoto = on
	if err := config.Set().Home().Slideshow(s); err != nil {
		slog.Warn("home: saving the slideshow whole photo setting failed", "err", err)
		return
	}
	f.mu.Lock()
	ids := f.slideshow.shown
	isCollage := len(f.slideshow.collageYears) > 0
	f.dropReady(true) // fitted the old way
	f.mu.Unlock()
	if len(ids) == 0 || isCollage || f.SlideshowMode() == "" || f.SlideshowArtActive() {
		f.readySoon(+1)
		return // nothing up to draw again; the next photo is fetched the new way
	}
	go f.refetchShown(ids, on)
}

// refetchShown fetches and fits the photos up again, whole or not, and puts them up in place of what
// is there unless the slideshow has moved on or the setting changed back meanwhile.
func (f *Feature) refetchShown(ids []string, whole bool) {
	img, err := fetchShown(ids, whole)
	if err != nil {
		slog.Warn("home: slideshow photo", "id", ids[0], "err", err)
		return
	}
	f.mu.Lock()
	if !slices.Equal(f.slideshow.shown, ids) || config.Get().Home.Slideshow.WholePhoto != whole ||
		img.Rect.Size() != image.Pt(slideshowSize()) {
		f.mu.Unlock()
		return // moved on, changed back, or the screen's size changed, while this one was fetched
	}
	f.slideshow.prev, f.slideshow.image = f.slideshow.image, img
	f.slideshow.swiped = false
	f.slideshow.at = time.Now() // the time per photo starts again too: it is a new look at it
	f.slideshow.upWhole = whole
	f.mu.Unlock()
	f.Changed.Emit(struct{}{})
	f.readySoon(+1) // what was ready was fitted the old way
}

// SlideshowWholePhoto is whether photos are shown whole rather than cropped to fill the screen.
func (f *Feature) SlideshowWholePhoto() bool { return config.Get().Home.Slideshow.WholePhoto }

// PairsHere is whether this screen can show two photos side by side: not the Spot's round one.
func PairsHere() bool { return !roundPanel }

// SetSlideshowPairs shows two tall photos side by side, or each alone. The next photo is put up the
// new way.
func (f *Feature) SetSlideshowPairs(on bool) {
	f.changeSlideshow(func(s *config.Slideshow) { s.Pairs = on && PairsHere() })
	f.slideshowPairsSw.Set(config.Get().Home.Slideshow.Pairs)
}

// SlideshowPairs is whether tall photos are shown two at a time.
func (f *Feature) SlideshowPairs() bool { return config.Get().Home.Slideshow.Pairs && PairsHere() }

// SetSlideshowCaption writes when and where each Immich photo was taken over it, or not.
func (f *Feature) SetSlideshowCaption(on bool) {
	f.changeSlideshow(func(s *config.Slideshow) { s.Caption = on })
	f.slideshowCaptionSw.Set(on)
}

// SlideshowCaption is whether photos say when and where they were taken.
func (f *Feature) SlideshowCaption() bool { return config.Get().Home.Slideshow.Caption }

// SetSlideshowWeather shows the weather with the screensaver's clock, or not (#502). Only how the
// screensaver is drawn changes, so the photos are not gathered again for it.
func (f *Feature) SetSlideshowWeather(on bool) {
	f.slideshowWeatherSw.Set(on)
	s := config.Get().Home.Slideshow
	if s.Weather == on {
		return
	}
	s.Weather = on
	if err := config.Set().Home().Slideshow(s); err != nil {
		slog.Warn("home: saving the screensaver weather failed", "err", err)
		return
	}
	f.Changed.Emit(struct{}{})
}

// SlideshowWeather is whether the screensaver's clock has the weather with it.
func (f *Feature) SlideshowWeather() bool { return config.Get().Home.Slideshow.Weather }

// SetSlideshowCountdown draws each photo's time going over the screensaver, or not (#656). As with the
// weather, only how the screensaver is drawn changes.
func (f *Feature) SetSlideshowCountdown(on bool) {
	f.slideshowCountdownSw.Set(on)
	s := config.Get().Home.Slideshow
	if s.Countdown == on {
		return
	}
	s.Countdown = on
	if err := config.Set().Home().Slideshow(s); err != nil {
		slog.Warn("home: saving the photo countdown failed", "err", err)
		return
	}
	f.Changed.Emit(struct{}{})
}

// SlideshowCountdown is whether the screensaver draws each photo's time going.
func (f *Feature) SlideshowCountdown() bool { return config.Get().Home.Slideshow.Countdown }

// SlideshowProgress is how much of the screensaver photo's time has gone at now, 0 as it comes up to 1
// as the next one is due, for the countdown to draw; false when there is none to draw: the countdown
// off, the slideshow not in Screensaver mode, the weather art up, or no photo yet. A new photo starts it
// again from 0, one a swipe turned to too, whose time is the swipe's hold.
func (f *Feature) SlideshowProgress(now time.Time) (float64, bool) {
	done, _, ok := f.SlideshowTimeGone(now)
	return done, ok
}

// SlideshowTimeGone is SlideshowProgress with the photo's whole time as well, from when it came up to
// when the next is due, so the screen can tell how often the countdown has moved far enough to be
// drawn again.
func (f *Feature) SlideshowTimeGone(now time.Time) (done float64, whole time.Duration, ok bool) {
	h := config.Get().Home.Slideshow
	if !h.Countdown || h.Mode != config.SlideshowScreensaver || h.WeatherArtMode() == config.SlideshowArtInstead {
		return 0, 0, false
	}
	f.mu.Lock()
	up, at, hold := f.slideshow.image != nil || f.slideshow.artShowing, f.slideshow.at, f.slideshow.holdUntil
	f.mu.Unlock()
	if !up {
		return 0, 0, false
	}
	end := photoEnd(at, slideshowInterval(h), hold)
	return photoDone(now, at, end), end.Sub(at), true
}

// photoEnd is when the slideshow moves on from a photo put up at at: once it has had its time every,
// and a swipe's hold is over.
func photoEnd(at time.Time, every time.Duration, hold time.Time) time.Time {
	due := at.Add(every)
	if hold.After(due) {
		due = hold
	}
	return due
}

// photoDone is how much of the time from from to to has gone at now, 0 to 1. A photo already due (a
// re-read brought the next one forward) is all gone.
func photoDone(now, from, to time.Time) float64 {
	if !to.After(from) {
		return 1
	}
	return min(max(float64(now.Sub(from))/float64(to.Sub(from)), 0), 1)
}

// SetImmichFavorites shows only Immich's favorites, or every photo the source has.
func (f *Feature) SetImmichFavorites(on bool) {
	f.changeSlideshow(func(s *config.Slideshow) { s.ImmichFavorites = on })
	f.immichFavoritesSw.Set(on)
}

// ImmichFavorites is whether only Immich's favorites are shown.
func (f *Feature) ImmichFavorites() bool { return config.Get().Home.Slideshow.ImmichFavorites }

// immichNameMax bounds a person's name as the filter takes it.
const immichNameMax = 100

// SetImmichPerson shows only the photos of the person Immich knows by that name, or everybody's for
// an empty one.
func (f *Feature) SetImmichPerson(name string) {
	name = strings.TrimSpace(name)
	if len(name) > immichNameMax {
		name = name[:immichNameMax]
	}
	f.changeSlideshow(func(s *config.Slideshow) { s.ImmichPerson = name })
	f.immichPersonTxt.Set(name)
}

// SetImmichDays shows only the photos taken from the day from through the day to (config.PhotoDay);
// either empty leaves that end open. A day that is not one, or a last day before the first, is
// refused, and what was set stays.
func (f *Feature) SetImmichDays(from, to string) error {
	from, to = strings.TrimSpace(from), strings.TrimSpace(to)
	cur := config.Get().Home.Slideshow
	refuse := func(why string) error {
		f.immichFromTxt.Set(cur.ImmichFrom)
		f.immichToTxt.Set(cur.ImmichTo)
		return errors.New(why)
	}
	var a, b time.Time
	var err error
	if from != "" {
		if a, err = time.Parse(config.PhotoDay, from); err != nil {
			return refuse("the first day is not a date like 2024-06-30")
		}
	}
	if to != "" {
		if b, err = time.Parse(config.PhotoDay, to); err != nil {
			return refuse("the last day is not a date like 2024-06-30")
		}
	}
	if from != "" && to != "" && b.Before(a) {
		return refuse("the last day is before the first")
	}
	f.changeSlideshow(func(s *config.Slideshow) { s.ImmichFrom, s.ImmichTo = from, to })
	f.immichFromTxt.Set(from)
	f.immichToTxt.Set(to)
	return nil
}

// ImmichFilters is what narrows an Immich source: favorites only, the first and last day, a person.
func (f *Feature) ImmichFilters() (favorites bool, from, to, person string) {
	s := config.Get().Home.Slideshow
	return s.ImmichFavorites, s.ImmichFrom, s.ImmichTo, s.ImmichPerson
}

// changeSlideshow saves a change to what the slideshow shows and has the photos gathered again.
func (f *Feature) changeSlideshow(change func(*config.Slideshow)) {
	cur := config.Get().Home.Slideshow
	next := cur
	next.Exclude = slices.Clone(cur.Exclude)
	next.Sources = slices.Clone(cur.Sources)
	next.Hidden = slices.Clone(cur.Hidden)
	change(&next)
	if next.Equal(cur) {
		return
	}
	if err := config.Set().Home().Slideshow(next); err != nil {
		slog.Warn("home: saving the slideshow failed", "err", err)
		return
	}
	sourceChanged := !sourcesEqual(next, cur)
	f.mu.Lock()
	f.slideshowGen++
	if !hasAnySlideshowSource(next) {
		f.slideshow = slideshowState{} // nothing to show: the last photo goes too
		f.slideshowScan = SlideshowScan{}
	} else {
		img, ids, caps, tiles, cy := f.slideshow.image, f.slideshow.shown, f.slideshow.captions, f.slideshow.tileRects, f.slideshow.collageYears
		f.slideshow = slideshowState{
			image: img, prev: img, shown: ids, captions: caps, tileRects: tiles, collageYears: cy,
			at: time.Now().Add(-slideshowEveryMax), // due now
		}
		if sourceChanged {
			f.slideshowScan = SlideshowScan{}
		}
	}
	f.mu.Unlock()
	if f.slideshowFolderTxt != nil {
		f.slideshowFolderTxt.Set(slideshowFolderName(next.Source))
	}
	if f.slideshowSourceTxt != nil {
		f.slideshowSourceTxt.Set(haTextLimit(next.Source))
	}
	if f.slideshowSourcesTxt != nil {
		f.slideshowSourcesTxt.Set(haTextTruncate(FormatSlideshowSources(next.Sources)))
	}
	if f.slideshowExcludeTxt != nil {
		f.slideshowExcludeTxt.Set(haTextTruncate(FormatSlideshowExcludes(next.Exclude)))
	}
	if sourceChanged && f.slideshowScanTxt != nil {
		f.slideshowScanTxt.Set(formatSlideshowScan(SlideshowScan{}))
	}
	f.Changed.Emit(struct{}{})
}

// SlideshowSettings is what the slideshow shows from: the source, and whether it shuffles and
// includes subfolders.
func (f *Feature) SlideshowSettings() (source string, shuffle, subfolders bool) {
	s := config.Get().Home.Slideshow
	return s.Source, !s.InOrder, !s.TopOnly
}

// SlideshowEvery is how long a photo stays up, and SetSlideshowEvery changes it; both are in play on
// the screen's Time per photo row as well as Home Assistant's number.
func (f *Feature) SlideshowEvery() time.Duration {
	return slideshowInterval(config.Get().Home.Slideshow)
}

// Only how long a photo stays changes: the one that is up stays, and the photos are not gathered again
// (#1212).
func (f *Feature) SetSlideshowEvery(d time.Duration) {
	d = min(max(d, slideshowEveryMin), slideshowEveryMax)
	f.slideshowEveryNum.Set(float32(d / time.Second))
	s := config.Get().Home.Slideshow
	if s.EverySeconds == int(d/time.Second) {
		return
	}
	s.EverySeconds = int(d / time.Second)
	if err := config.Set().Home().Slideshow(s); err != nil {
		slog.Warn("home: saving the slideshow interval failed", "err", err)
		return
	}
	f.wakeSlideshow() // the photo up may have had its time already
	f.Changed.Emit(struct{}{})
}

// MediaRoot is the top of Home Assistant's media library, where folder pickers start.
const MediaRoot = mediaRoot

// mediaRoot is the top of Home Assistant's media library, where the screen's folder list starts.
const mediaRoot = "media-source://media_source"

// BrowseFolder lists one media source folder, for the screen's folder list. With an Immich server set
// up, the top of the list has an Immich folder of its own, holding its albums; with no Home Assistant
// to ask, it is all the list has.
func (f *Feature) BrowseFolder(ctx context.Context, id string) (hass.Media, error) {
	if IsImmich(id) {
		return browseImmich(ctx, id)
	}
	immich := id == mediaRoot && config.Get().Home.Immich.Set()
	if immich && !hass.Get().Ready() {
		return hass.Media{ID: mediaRoot, Title: "Photos", CanExpand: true,
			Children: []hass.Media{{ID: ImmichAll, Title: "Immich", CanExpand: true}}}, nil
	}
	m, err := hass.Get().Browse(ctx, id)
	if err == nil && id == mediaRoot {
		// Home Assistant's own Immich integration is a media source beside My media, not inside it, so
		// the top of the list offers it as a folder of its own (#523). Without it, or when Home
		// Assistant's list of sources can't be had, the list is as it was.
		if all, err := hass.Get().Browse(ctx, "media-source://"); err == nil {
			m.Children = append(photoSources(all), m.Children...)
		}
	}
	if err == nil && immich {
		m.Children = append([]hass.Media{{ID: ImmichAll, Title: "Immich", CanExpand: true}}, m.Children...)
	}
	return m, err
}

// photoSources are the media sources from Home Assistant's top level that hold photos and are not My
// media itself, which the list already is: its Immich integration's. Cameras, text to speech and
// radio are left out.
func photoSources(top hass.Media) []hass.Media {
	var out []hass.Media
	for _, c := range top.Children {
		if c.CanExpand && (c.ID == "media-source://immich" || strings.HasPrefix(c.ID, "media-source://immich/")) {
			if c.Title == "" || c.Title == "Immich" {
				c.Title = "Immich (Home Assistant)" // beside the device's own Immich folder, if that is set up too
			}
			out = append(out, c)
		}
	}
	return out
}

// slideshowTick is the longest slideshowLoop goes between looks. It looks sooner when the photo up is
// due sooner (nextLook).
const slideshowTick = 30 * time.Second

// slideshowLoop advances the slideshow with look (advanceSlideshow), each time the photo up is due.
// Run from Feature.Run.
func (f *Feature) slideshowLoop(ctx context.Context, look func()) {
	wake := make(chan struct{}, 1)
	f.mu.Lock()
	f.slideshowWake = wake
	f.mu.Unlock()
	for {
		look()
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-time.After(f.nextLook(time.Now())):
		}
	}
}

// nextLook is how long slideshowLoop waits from now: until the photo up is due, slideshowTick at most.
// It is slideshowTick with no photo up, and with one already due, which is up still because the next
// could not be fetched: a source that is down is not asked over and over.
func (f *Feature) nextLook(now time.Time) time.Duration {
	h := config.Get().Home.Slideshow
	f.mu.Lock()
	up, at, hold := f.slideshow.image != nil || f.slideshow.artShowing, f.slideshow.at, f.slideshow.holdUntil
	f.mu.Unlock()
	left := photoEnd(at, slideshowInterval(h), hold).Sub(now)
	if !up || left <= 0 {
		return slideshowTick
	}
	return min(left, slideshowTick)
}

// wakeSlideshow has slideshowLoop look now rather than when it meant to.
func (f *Feature) wakeSlideshow() {
	f.mu.Lock()
	wake := f.slideshowWake
	f.mu.Unlock()
	select {
	case wake <- struct{}{}:
	default: // asked already, or no loop running
	}
}

// advanceSlideshow fetches the next photo when the current one has been up long enough, or there
// isn't one yet. Nothing to do with the slideshow off, without a source, or before Home Assistant
// access is set.
func (f *Feature) advanceSlideshow() {
	slideshowStep.Lock()
	defer slideshowStep.Unlock()
	before := f.slideshowTurns()
	f.advance(false)
	if f.slideshowTurns() != before {
		f.readySoon(+1)
	}
}

// advance is advanceSlideshow with slideshowStep held. Forced (a swipe to the next photo), a new photo
// is fetched whatever the time; otherwise only once the one up has had its time, and a swipe's hold is
// over. A slideshow a swipe has taken back carries on from there through the photos already seen
// before it fetches new ones.
func (f *Feature) advance(force bool) {
	h := config.Get().Home.Slideshow
	artMode := h.WeatherArtMode()
	if (h.Mode != config.SlideshowBackground && h.Mode != config.SlideshowScreensaver) || artMode == config.SlideshowArtInstead ||
		!canReadAnySlideshowSource(h) {
		return
	}
	f.mu.Lock()
	now := time.Now()
	due := force || (f.slideshow.image == nil && !f.slideshow.artShowing) ||
		(now.Sub(f.slideshow.at) >= slideshowInterval(h) && !now.Before(f.slideshow.holdUntil))
	behind := f.slideshow.pos < len(f.slideshow.hist)-1
	artTurn := artMode == config.SlideshowArtBetween && !f.slideshow.artShowing && !behind && f.slideshow.artPhotos >= slideshowArtEvery
	f.mu.Unlock()
	if !due {
		return
	}
	// Behind after a swipe back: the slideshow carries on through what was seen. When the next one can't
	// be fetched again, a new photo comes up instead (showSeen), so a deleted one doesn't hold the
	// slideshow where it is.
	if behind && !force && f.showSeen(+1) {
		return
	}
	// Between photos: after every fifth photo, show weather art for one photo's interval when
	// weather is available, without advancing the photo list.
	if artTurn && f.HasWeather(now) {
		f.mu.Lock()
		f.slideshow.artShowing = true
		f.slideshow.artPhotos = 0
		f.slideshow.prev = nil
		f.slideshow.at = time.Now()
		f.slideshow.holdUntil = time.Time{}
		f.mu.Unlock()
		f.Changed.Emit(struct{}{})
		return
	}
	// With what comes next ready, it goes up at once. Otherwise it is fetched here, once a fetch of it
	// already under way (makeReady) is done, which may have made it ready.
	if f.showReadyNext(h, now) {
		return
	}
	slideshowFetch.Lock()
	defer slideshowFetch.Unlock()
	if f.showReadyNext(h, now) {
		return
	}
	// "On this day" memories: run collages then singles after 05:00 local and about once an hour,
	// without advancing the normal rotation index so normal photos pick up right where they left off.
	if h.Memories && f.advanceMemory(h, now) {
		return
	}
	if f.showReadyNew() {
		return
	}
	l, srcs, last := f.newLook(h, slideshowRetries, f.nextSlideshowChild)
	if l == nil {
		if last == nil {
			return // nothing to show, or the source failed to browse
		}
		slog.Warn("home: slideshow", "err", "no photo fetched after retries")
		if fetchCounts(last) {
			// None of a look's photos could be fetched: the source is down or refusing, which the screen says
			// after a few such looks, as for one that cannot be listed. The list is gathered again then.
			f.mu.Lock()
			f.slideshow.browsed = time.Time{}
			f.mu.Unlock()
			f.slideshowNothing(slideshowUnreadable)
		}
		return
	}
	// Show whole photo turned on or off while the photo was fetched: drawn again the new way, or it
	// would stay up the old way for its whole time.
	for redo := 0; ; redo++ {
		f.mu.Lock()
		if now := config.Get().Home.Slideshow.WholePhoto; now != l.whole && redo < 2 {
			f.mu.Unlock()
			l.fit(srcs, now)
			continue
		}
		f.putUpNew(l)
		f.mu.Unlock()
		f.Changed.Emit(struct{}{})
		return
	}
}

// putUpNew puts up a photo of the list's own turn. Called with f.mu held.
func (f *Feature) putUpNew(l *readyLook) {
	f.putUp(l, 0)
	if f.slideshow.rush == rushAsked {
		f.slideshow.rush = rushShown // the photo a re-read brought forward gets its whole time
	} else {
		f.slideshow.rush = rushNone
	}
}

// newLook fetches and fits the next photo in the list, with its partner when it is one of a pair,
// trying tries of them. Without one, the error is the last photo's, or nil when the list had none to
// give. next picks each photo to try.
func (f *Feature) newLook(h config.Slideshow, tries int, next func(config.Slideshow) (string, bool)) (*readyLook, []image.Image, error) {
	var last error
	for try := 0; try < tries; try++ {
		id, ok := next(h)
		if !ok {
			return nil, nil, nil
		}
		src, err := fetchSlideshowSource(id)
		if err != nil {
			slog.Warn("home: slideshow photo", "id", id, "err", err)
			last = err
			if errors.Is(err, image.ErrFormat) {
				f.mu.Lock()
				if len(f.slideshow.undecodable) >= slideshowUndecodableMost {
					f.slideshow.undecodable = nil // a huge folder of them: forget, rather than grow
				}
				if f.slideshow.undecodable == nil {
					f.slideshow.undecodable = map[string]bool{}
				}
				f.slideshow.undecodable[id] = true
				f.mu.Unlock()
			}
			continue
		}
		ids, srcs := []string{id}, []image.Image{src}
		if h.Pairs && PairsHere() && tall(src) {
			if id2, src2, ok := f.partner(h, next); ok {
				ids, srcs = append(ids, id2), append(srcs, src2)
			}
		}
		l := &readyLook{shownPhoto: shownPhoto{ids: ids, caps: slideshowCaptions(h, ids)}, key: ids, fresh: true}
		l.fit(srcs, h.WholePhoto)
		return l, srcs, nil
	}
	return nil, nil, last
}

// shownTileRects returns the hit rectangles for a normal single photo or side-by-side pair.
func shownTileRects(count int, bounds image.Rectangle) []image.Rectangle {
	if count < 2 {
		return []image.Rectangle{bounds}
	}
	w, h := bounds.Dx(), bounds.Dy()
	half := (w - pairGap) / 2
	return []image.Rectangle{
		image.Rect(0, 0, half, h),
		image.Rect(w-half, 0, w, h),
	}
}

// memoryTriesPerLook is how many memory slides one look tries before giving up until the next.
const memoryTriesPerLook = 3

// advanceMemory pops and shows the next queued memory slide (collage or single), queuing a fresh
// memories run first when due. It returns true when a memory slide was put on screen.
func (f *Feature) advanceMemory(h config.Slideshow, now time.Time) bool {
	if !f.ensureSlideshowGathered(h) {
		return false
	}
	f.mu.Lock()
	if len(f.slideshow.memoriesQueue) == 0 && memoriesDue(now, f.slideshow.memoriesDay, f.slideshow.memoriesMorningDone, f.slideshow.memoriesLastRun) {
		today := now.Format("2006-01-02")
		if today != f.slideshow.memoriesDay {
			f.slideshow.memoriesDay = today
			f.slideshow.memoriesMorningDone = false
		}
		if now.Hour() >= memoryMorningHour {
			f.slideshow.memoriesMorningDone = true
		}
		f.slideshow.memoriesLastRun = now
		if matches := selectMemories(f.slideshow.entries, now); len(matches) > 0 {
			f.slideshow.memoriesQueue = buildMemoryQueue(matches, roundPanel)
		}
	}
	f.mu.Unlock()

	// A few slides a look at most: with the photo server down each one waits for its own failure,
	// and slideshowStep is held all the while. What is left waits for the next look.
	for tries := 0; tries < memoryTriesPerLook; tries++ {
		f.mu.Lock()
		if len(f.slideshow.memoriesQueue) == 0 {
			f.mu.Unlock()
			return false
		}
		gen := f.slideshowGen
		slide := f.popMemory(now)
		f.mu.Unlock()
		if f.showMemorySlide(h, gen, slide) {
			return true
		}
		// A slide dropped because the slideshow moved on (another source, a reset) or Memories went
		// off while it fetched ends this look: the rest of the queue was made under the old settings,
		// and with Memories off it goes. One dropped for a hidden photo or a failed fetch lets the
		// next slide try.
		f.mu.Lock()
		moved, off := f.slideshowGen != gen, !config.Get().Home.Slideshow.Memories
		if off {
			f.slideshow.memoriesQueue = nil
		}
		f.mu.Unlock()
		if moved || off {
			return false
		}
	}
	return false
}

// popMemory takes the next slide off the memories queue. Called with f.mu held.
func (f *Feature) popMemory(now time.Time) memorySlide {
	slide := f.slideshow.memoriesQueue[0]
	f.slideshow.memoriesQueue = f.slideshow.memoriesQueue[1:]
	if len(f.slideshow.memoriesQueue) == 0 {
		// The next run is timed from the end of this one, so a run longer than the repeat
		// gap still leaves ordinary photos an hour between runs.
		f.slideshow.memoriesLastRun = now
	}
	return slide
}

// memorySlideOK reports whether a memory slide fetched under generation gen may still be committed
// to the screen: the slideshow generation has not moved on, Memories is still on, the screen size
// still matches, and none of the slide's photos were hidden while it fetched. Call with f.mu held.
func (f *Feature) memorySlideOK(gen uint64, ids []string, entries []slideshowEntry, img *image.RGBA) bool {
	cur := config.Get().Home.Slideshow
	if f.slideshowGen != gen || !cur.Memories || img.Rect.Size() != image.Pt(slideshowSize()) {
		return false
	}
	if len(cur.Hidden) == 0 {
		return true
	}
	for _, id := range ids {
		folder := ""
		for _, e := range entries {
			if e.Media.ID == id {
				folder = e.Folder
				break
			}
		}
		if folder == "" {
			folder = f.photoFolderLocked(id)
		}
		if matchesHidden(id, folder, cur.Hidden) {
			return false
		}
	}
	return true
}

func (f *Feature) showMemorySlide(h config.Slideshow, gen uint64, slide memorySlide) bool {
	f.mu.Lock()
	l := f.slideshow.readyNext
	if l == nil || l.mem == nil || !l.mem.same(slide) || !l.fits() {
		l = nil
	}
	f.mu.Unlock()
	if l == nil {
		if l = memoryLook(h, slide); l == nil {
			return false
		}
	}
	f.mu.Lock()
	if !f.memorySlideOK(gen, l.ids, slide.Entries, l.img) {
		f.mu.Unlock()
		return false
	}
	f.putUp(l, 0)
	f.mu.Unlock()
	f.Changed.Emit(struct{}{})
	return true
}

// memoryLook fetches and fits a memory slide: a collage, or a photo alone. Nil when it can't be had.
func memoryLook(h config.Slideshow, slide memorySlide) *readyLook {
	if len(slide.Entries) == 0 {
		return nil
	}
	l := &readyLook{fresh: true, mem: &slide, whole: h.WholePhoto}
	if slide.Collage {
		ids := make([]string, len(slide.Entries))
		for i, e := range slide.Entries {
			ids[i] = e.Media.ID
		}
		sw, sh := slideshowSize()
		var err error
		if l.img, l.ids, l.tiles, err = composeCollage(ids, sw, sh, roundPanel, fetchSlideshowSource); err != nil {
			slog.Warn("home: slideshow collage", "err", err)
			return nil
		}
		l.key, l.collageYears = l.ids, slide.Years
		return l
	}
	id := slide.Entries[0].Media.ID
	src, err := fetchSlideshowSource(id)
	if err != nil {
		slog.Warn("home: slideshow memory photo", "id", id, "err", err)
		return nil
	}
	l.ids = []string{id}
	l.key = l.ids
	l.caps = slideshowCaptions(h, l.ids)
	if slide.YearsAgo > 0 {
		if len(l.caps) > 0 {
			l.caps[0].YearsAgo = slide.YearsAgo
		} else {
			l.caps = []PhotoCaption{{YearsAgo: slide.YearsAgo}}
		}
	}
	l.fit([]image.Image{src}, h.WholePhoto)
	return l
}

// remember adds a look just put up to the history, after the one that was up: what a swipe back had
// passed is let go, as a browser's forward pages are. Called with f.mu held.
func (f *Feature) remember(p shownPhoto) {
	keep := f.slideshow.hist
	if f.slideshow.pos+1 < len(keep) {
		keep = keep[:f.slideshow.pos+1]
	}
	keep = append(keep, p)
	if len(keep) > slideshowHistory {
		keep = slices.Clone(keep[len(keep)-slideshowHistory:])
	}
	f.slideshow.hist, f.slideshow.pos = keep, len(keep)-1
}

// StepSlideshow is a swipe across the screensaver (#502): the next photo (+1) or the one before (-1).
// The photo it turns to stays up for swipeHold before the slideshow carries on by itself.
// One at a time: while a photo is on its way, which a slow source can take long over, more swipes are let
// go of, or they would pile up and turn one photo after another long after the last of them (#1424).
// False when there is nothing to step to: no photos showing, or back past the first one kept.
func (f *Feature) StepSlideshow(dir int) bool {
	h := config.Get().Home.Slideshow
	if h.Mode != config.SlideshowScreensaver || !hasAnySlideshowSource(h) || h.WeatherArtMode() == config.SlideshowArtInstead {
		return false
	}
	if !f.swiping.CompareAndSwap(false, true) {
		return true // taken, by the step under way
	}
	f.mu.Lock()
	ok := (f.slideshow.image != nil || f.slideshow.artShowing) && (dir > 0 || f.slideshow.pos > 0 || (f.slideshow.artShowing && f.slideshow.image != nil))
	if ok {
		f.slideshow.holdUntil = time.Now().Add(swipeHold(h))
	}
	f.mu.Unlock()
	if !ok {
		f.swiping.Store(false)
		return false
	}
	slog.Info("home: slideshow swiped", "step", dir)
	safe.Go("slideshow step", func() {
		defer f.swiping.Store(false)
		f.step(dir)
	})
	return true
}

// step is StepSlideshow's work, done while the swipe's caller gets on: the photo kept ready put up, or
// without one the next fetched new, or one already seen fetched again.
func (f *Feature) step(dir int) {
	slideshowStep.Lock()
	defer slideshowStep.Unlock()
	f.mu.Lock()
	artShowing := f.slideshow.artShowing
	hasImg := f.slideshow.image != nil
	latest := f.slideshow.pos >= len(f.slideshow.hist)-1
	before := f.slideshow.at
	f.slideshow.stepping = true
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.slideshow.stepping = false
		f.mu.Unlock()
	}()
	// Art with no weather is not on screen (SlideshowArtActive): the photo is, so a swipe back goes
	// to the photo before it rather than only clearing the turn.
	if artShowing && !f.HasWeather(time.Now()) {
		artShowing = false
		f.mu.Lock()
		f.slideshow.artShowing = false
		f.mu.Unlock()
	}
	if dir < 0 && artShowing && hasImg {
		f.mu.Lock()
		f.slideshow.artShowing = false
		f.slideshow.prev = nil
		f.slideshow.at = time.Now()
		f.mu.Unlock()
		f.Changed.Emit(struct{}{})
	} else if dir > 0 && (latest || !f.showSeen(dir)) {
		f.advance(true) // the newest, or the next seen one is gone: a new photo
	} else if dir < 0 {
		f.showSeen(dir)
	}
	// The hold runs from when the photo is up, not from the swipe: fetching it can take a while. A swipe
	// that put nothing new up holds nothing: the photo there keeps its own time.
	hold := swipeHold(config.Get().Home.Slideshow)
	f.mu.Lock()
	turned := f.slideshow.at.After(before)
	if turned {
		f.slideshow.holdUntil = time.Now().Add(hold)
	} else {
		f.slideshow.holdUntil = time.Time{}
	}
	f.mu.Unlock()
	if turned {
		f.wakeSlideshow()
		f.readySoon(dir)
	}
}

// showSeen puts up a photo already seen, dir steps from the one up in the history, the one kept ready or
// fetched again, and reports whether it did. Going forward, a caller that gets false fetches a new photo
// instead, which lets go of what was ahead as a browser's forward pages go (remember), so nothing is
// taken out here: a source that is only down for a while must not wear the history away a photo a tick.
// Going back, the swipe is somebody's, one at a time, and a photo that can't be fetched again (deleted
// since) is taken out, or the way back past it would be shut. Called with slideshowStep held.
func (f *Feature) showSeen(dir int) bool {
	if f.showReadySeen(dir) {
		return true
	}
	slideshowFetch.Lock()
	defer slideshowFetch.Unlock()
	if f.showReadySeen(dir) { // it was being fetched
		return true
	}
	f.mu.Lock()
	i, gen, hgen := f.slideshow.pos+dir, f.slideshowGen, f.hideGen
	if i < 0 || i >= len(f.slideshow.hist) {
		f.mu.Unlock()
		return false
	}
	p := f.slideshow.hist[i]
	f.mu.Unlock()
	l, err := seenLook(p, config.Get().Home.Slideshow.WholePhoto)
	if err != nil {
		slog.Warn("home: slideshow photo seen before", "id", p.ids[0], "err", err)
		f.mu.Lock()
		if dir < 0 && f.slideshowGen == gen && f.hideGen == hgen && i < len(f.slideshow.hist) {
			f.slideshow.hist = slices.Delete(slices.Clone(f.slideshow.hist), i, i+1)
			if i < f.slideshow.pos {
				f.slideshow.pos--
			}
		}
		f.mu.Unlock()
		return false
	}
	f.mu.Lock()
	if f.slideshowGen != gen || f.hideGen != hgen || l.img.Rect.Size() != image.Pt(slideshowSize()) {
		f.mu.Unlock()
		return false // the source changed, or the screen's size, while it was fetched
	}
	f.putUp(l, dir)
	f.mu.Unlock()
	f.Changed.Emit(struct{}{})
	return true
}

// seenLook fetches and fits a look from the history again.
func seenLook(p shownPhoto, whole bool) (*readyLook, error) {
	l := &readyLook{shownPhoto: p, key: p.ids, whole: whole}
	var err error
	if len(p.collageYears) > 0 && len(p.ids) >= 2 {
		sw, sh := slideshowSize()
		// A photo that no longer loads drops out of ids, so a long press finds the right tile.
		l.img, l.ids, l.tiles, err = composeCollage(p.ids, sw, sh, roundPanel, fetchSlideshowSource)
	} else if l.img, err = fetchShown(p.ids, whole); err == nil {
		l.tiles = shownTileRects(len(p.ids), l.img.Rect)
	}
	if err != nil {
		return nil, err
	}
	return l, nil
}

// pairLooks is how many photos are looked at for a tall photo's partner before it is shown alone.
const pairLooks = 3

// partner is a second tall photo to show beside one: the next in the list that is. Wide ones looked
// at on the way are kept to show next (ahead), so pairing skips none.
func (f *Feature) partner(h config.Slideshow, next func(config.Slideshow) (string, bool)) (string, image.Image, bool) {
	f.mu.Lock()
	gen, hgen := f.slideshowGen, f.hideGen
	f.mu.Unlock()
	var wide []string
	defer func() {
		if len(wide) > 0 {
			f.mu.Lock()
			// Not after a change of source or a photo hidden meanwhile: they may be of the list before.
			if f.slideshowGen == gen && f.hideGen == hgen {
				f.slideshow.ahead = append(wide, f.slideshow.ahead...)
			}
			f.mu.Unlock()
		}
	}()
	for look := 0; look < pairLooks; look++ {
		id, ok := next(h)
		if !ok {
			return "", nil, false
		}
		src, err := fetchSlideshowSource(id)
		if err != nil {
			slog.Warn("home: slideshow photo", "id", id, "err", err)
			continue // a broken one is let go, as it would be in its own turn
		}
		if tall(src) {
			return id, src, true
		}
		wide = append(wide, id)
	}
	return "", nil, false
}

// tall is whether a photo is taller than it is wide: one of a pair.
func tall(img image.Image) bool {
	b := img.Bounds()
	return b.Dy() > b.Dx()
}

// slideshowCaptions is when and where each photo up was taken, when captions are on and there is a
// screensaver to show them: asked of Immich for its photos, and for any other read from the photo or its
// file's name when it was fetched, the day alone (#502). A photo that cannot be said for has none; the
// other of a pair still does.
func slideshowCaptions(h config.Slideshow, ids []string) []PhotoCaption {
	if !h.Caption || h.Mode != config.SlideshowScreensaver {
		return nil
	}
	var out []PhotoCaption
	for i, id := range ids {
		if !strings.HasPrefix(id, immichAssetPrefix) {
			if when := takenOf(id); !when.IsZero() {
				out = append(out, PhotoCaption{When: when, Right: i == 1, Pair: len(ids) == 2})
			}
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		t, err := immichAbout(ctx, config.Get().Home.Immich, id)
		cancel()
		if err != nil {
			slog.Debug("home: when and where a photo was taken", "err", err)
			continue
		}
		if t.When.IsZero() && t.Place == "" {
			continue
		}
		out = append(out, PhotoCaption{When: t.When, Place: t.Place, Right: i == 1, Pair: len(ids) == 2})
	}
	return out
}

// SlideshowCaptions is when and where the photos up were taken, for Screensaver mode to write over
// them; none in any other mode, and none while a photo fades in: the last one's words go as the fade
// starts, and the new one's come once it is up, fading in (discussion 1351, SlideshowWords). Single memory
// photos still return their YearsAgo line even when regular captions are turned off.
func (f *Feature) SlideshowCaptions() []PhotoCaption {
	h := config.Get().Home.Slideshow
	if h.Mode != config.SlideshowScreensaver || f.SlideshowArtActive() {
		return nil
	}
	f.mu.Lock()
	caps, fading := slices.Clone(f.slideshow.captions), f.slideshowFading()
	f.mu.Unlock()
	if fading {
		return nil
	}
	if h.Caption {
		return caps
	}
	var mem []PhotoCaption
	for _, c := range caps {
		if c.YearsAgo > 0 {
			mem = append(mem, PhotoCaption{YearsAgo: c.YearsAgo, Right: c.Right, Pair: c.Pair})
		}
	}
	return mem
}

// fetchCounts is whether a look whose photos all failed, the last with err, says the source is in
// trouble: not when Immich has merely no preview of them yet, which a library just added is short of
// for hours while it makes them.
func fetchCounts(err error) bool {
	// A picture this screen does not decode came from a source that answered: not the source's trouble.
	return err != nil && !errors.Is(err, errImmichGone) && !errors.Is(err, image.ErrFormat)
}

// ensureSlideshowGathered ensures f.slideshow.children and entries are populated and fresh,
// gathering from all configured sources when stale or empty.
func (f *Feature) ensureSlideshowGathered(h config.Slideshow) bool {
	f.mu.Lock()
	stale := time.Since(f.slideshow.browsed) > browseEvery || len(f.slideshow.children) == 0
	waiting := stale && time.Now().Before(f.slideshow.waitUntil)
	f.mu.Unlock()
	if waiting {
		return false // given up for now; the screen is saying why
	}
	if !stale {
		return true
	}
	sources := allSlideshowSources(h)
	f.mu.Lock()
	gen := f.slideshowGen
	f.mu.Unlock()
	entries, scan, err := gatherSlideshowFull(h)
	if err != nil {
		slog.Warn("home: browsing the slideshow source", "sources", sources, "err", err)
		f.slideshowNothing(slideshowUnreadable)
		return false
	}
	f.recordSlideshowScan(gen, sources, scan)
	if len(entries) == 0 {
		slog.Warn("home: slideshow photos", "sources", sources, "count", 0, "subfolders", !h.TopOnly)
		f.slideshowNothing(slideshowEmpty)
		return false
	}
	if !h.InOrder {
		rand.Shuffle(len(entries), func(i, j int) { entries[i], entries[j] = entries[j], entries[i] })
	}
	if !f.keepGathered(gen, sources, entries, h.InOrder) {
		return false // the sources changed while it was gathered: the next look gathers the new ones
	}
	f.mu.Lock()
	if f.slideshowGen != gen {
		// The sources changed since keepGathered: their own gather sets the timing.
		f.mu.Unlock()
		return true
	}
	if f.slideshow.partialGen != gen {
		f.slideshow.partials, f.slideshow.partialGen = 0, gen
	}
	if scan.Failed > 0 {
		f.slideshow.browsed = time.Now().Add(partialWait(f.slideshow.partials) - browseEvery)
		f.slideshow.partials++
	} else {
		f.slideshow.partials = 0
	}
	f.mu.Unlock()
	slog.Info("home: slideshow photos", "count", len(entries), "sources", len(sources), "subfolders", !h.TopOnly, "shuffled", !h.InOrder)
	return true
}

// nextSlideshowChild is the next photo's id to try, gathering the sources again when the list is
// stale or empty. A shuffled list is shuffled afresh each time round.
func (f *Feature) nextSlideshowChild(h config.Slideshow) (string, bool) {
	if !f.ensureSlideshowGathered(h) {
		return "", false
	}
	f.mu.Lock()
	id, ok := f.pickChild(h)
	none := !ok && len(f.slideshow.children) > 0
	f.mu.Unlock()
	if none {
		// Every one is a picture this screen does not decode: as good as an empty folder, and said so.
		f.slideshowNothing(slideshowNoneShown)
	}
	return id, ok
}

// pickChild is the next photo in the list as it stands, or false when it has none to try. Called with
// f.mu held.
func (f *Feature) pickChild(h config.Slideshow) (string, bool) {
	if len(f.slideshow.ahead) > 0 {
		id := f.slideshow.ahead[0]
		f.slideshow.ahead = f.slideshow.ahead[1:]
		return id, true
	}
	n := len(f.slideshow.children)
	if n == 0 {
		return "", false
	}
	// Each child once at most, past any this screen could not decode before.
	for range n {
		if f.slideshow.idx >= n {
			f.slideshow.idx = 0
			if !h.InOrder {
				c := f.slideshow.children
				rand.Shuffle(n, func(i, j int) { c[i], c[j] = c[j], c[i] })
			}
		}
		id := f.slideshow.children[f.slideshow.idx].ID
		f.slideshow.idx++
		if !f.slideshow.undecodable[id] {
			return id, true
		}
	}
	return "", false
}

// slideshowNothing records a look that came back with nothing. After slideshowGiveUp of them in a
// row the device stops looking for a while and the screen says why, so a folder that was renamed,
// moved or unshared is visible instead of being retried quietly forever.
func (f *Feature) slideshowNothing(why string) {
	f.mu.Lock()
	f.slideshow.fails++
	give := f.slideshow.fails >= slideshowGiveUp
	if give {
		f.slideshow.trouble, f.slideshow.waitUntil = why, time.Now().Add(slideshowWaitAfter)
	}
	f.mu.Unlock()
	if give {
		slog.Warn("home: slideshow", "err", why, "waiting", slideshowWaitAfter)
		f.Changed.Emit(struct{}{})
	}
}

// SlideshowTrouble is the line the screen shows when the slideshow has given up looking: why there
// is no photo. Empty while the slideshow is off, working, or still trying.
func (f *Feature) SlideshowTrouble() string {
	h := config.Get().Home.Slideshow
	if (h.Mode != config.SlideshowBackground && h.Mode != config.SlideshowScreensaver) || h.WeatherArtMode() == config.SlideshowArtInstead {
		return ""
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.slideshow.trouble
}

// recordSlideshowScan keeps the last completed scan's counts and publishes them to Home Assistant,
// unless the slideshow moved on to another generation or source while the walk ran.
func (f *Feature) recordSlideshowScan(gen uint64, sources []string, scan SlideshowScan) {
	f.mu.Lock()
	if f.slideshowGen != gen || !slices.Equal(allSlideshowSources(config.Get().Home.Slideshow), sources) {
		f.mu.Unlock()
		return
	}
	f.slideshowScan = scan
	f.mu.Unlock()
	if f.slideshowScanTxt != nil {
		f.slideshowScanTxt.Set(formatSlideshowScan(scan))
	}
}

// SlideshowScan is what the last completed slideshow gather found. At is zero before any gather.
func (f *Feature) SlideshowScan() SlideshowScan {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.slideshowScan
}

// formatSlideshowScan formats a scan summary for Home Assistant's diagnostic text sensor.
func formatSlideshowScan(s SlideshowScan) string {
	if s.At.IsZero() {
		return "Not scanned yet"
	}
	photos := FormatInt(s.Photos) + " photos"
	if s.Photos == 1 {
		photos = "1 photo"
	}
	folders := FormatInt(s.Folders) + " folders"
	if s.Folders == 1 {
		folders = "1 folder"
	}
	when := s.At.Format("15:04")
	if s.LeftOut > 0 {
		left := FormatInt(s.LeftOut) + " folders left out"
		if s.LeftOut == 1 {
			left = "1 folder left out"
		}
		return fmt.Sprintf("%s in %s, %s, scanned %s", photos, folders, left, when)
	}
	return fmt.Sprintf("%s in %s, scanned %s", photos, folders, when)
}

// FormatInt formats a non-negative integer with ASCII comma thousands separators ("8,412").
func FormatInt(n int) string {
	s := strconv.Itoa(n)
	if len(s) <= 3 || n < 0 {
		return s
	}
	var b strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
	}
	for i := rem; i < len(s); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

// MediaFolderSegment is the display name of a Home Assistant media source id: the last segment,
// skipping trailing "/" or "/." (which Home Assistant's media_dirs puts on a folder's top). Empty
// when the id names the root itself.
func MediaFolderSegment(id string) string {
	rest := strings.TrimRight(strings.TrimPrefix(id, "media-source://"), "/")
	for strings.HasSuffix(rest, "/.") {
		rest = strings.TrimRight(strings.TrimSuffix(rest, "/."), "/")
	}
	name := rest[strings.LastIndex(rest, "/")+1:]
	if u, err := url.PathUnescape(name); err == nil {
		name = u
	}
	if name == "" || name == "." || name == "media_source" {
		return ""
	}
	return name
}

// SlideshowFolderName is the chosen source's short display name.
func SlideshowFolderName(id string) string {
	return slideshowFolderName(id)
}

// slideshowFolderName is the chosen source as Home Assistant should show it: the last folder of the
// media source id, which is what the screen's Photo folder row names too.
func slideshowFolderName(id string) string {
	if id == "" {
		return "None chosen"
	}
	if id == LocalPhotos {
		return "On this device"
	}
	if IsImmich(id) {
		return ImmichSourceName(id)
	}
	if name := MediaFolderSegment(id); name != "" {
		return name
	}
	return "All photos"
}

type sampledPhoto struct {
	order int
	entry slideshowEntry
}

// gatherSlideshow lists the photos a slideshow shows across all configured sources, over one
// connection per Home Assistant source and within slideshowMaxFolders and slideshowMaxPhotos.
func gatherSlideshow(h config.Slideshow) ([]hass.Media, error) {
	photos, _, err := gatherSlideshowScan(h)
	return photos, err
}

// gatherSlideshowScan gathers photos from all configured sources (Source plus Sources) into one
// reservoir and reports combined counts across all sources.
func gatherSlideshowScan(h config.Slideshow) ([]hass.Media, SlideshowScan, error) {
	entries, scan, err := gatherSlideshowFull(h)
	if err != nil {
		return nil, SlideshowScan{}, err
	}
	photos := make([]hass.Media, len(entries))
	for i, e := range entries {
		photos[i] = e.Media
	}
	return photos, scan, nil
}

// gatherSlideshowFull walks every configured source into one shared reservoir, skipping excluded
// paths (relative to each source), NAS system folders, and hidden photos/folders, while recording
// each photo's parent folder and parsed taken date.
func gatherSlideshowFull(h config.Slideshow) ([]slideshowEntry, SlideshowScan, error) {
	sources := allSlideshowSources(h)
	if len(sources) == 0 {
		return nil, SlideshowScan{}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	capPhotos := slideshowPhotoCap
	if capPhotos <= 0 {
		capPhotos = slideshowMaxPhotos
	}
	folders := slideshowMaxFolders
	if h.TopOnly {
		folders = 1
	}

	var kept []sampledPhoto
	// today is the photos of this day in earlier years that a large Immich library was asked for by date. They
	// are kept whatever the sampling keeps.
	var today []slideshowEntry
	seen := 0
	totalFolders := 0
	totalLeftOut := 0
	succeeded, failed := 0, 0
	var firstErr error

	add := func(e slideshowEntry) {
		seen++
		if len(kept) < capPhotos {
			kept = append(kept, sampledPhoto{order: seen, entry: e})
		} else if j := rand.IntN(seen); j < capPhotos {
			kept[j] = sampledPhoto{order: seen, entry: e}
		}
	}

	for _, src := range sources {
		if isHiddenID(src, h.Hidden) {
			totalLeftOut++
			succeeded++
			continue
		}
		switch {
		case src == LocalPhotos:
			succeeded++
			totalFolders++
			for _, c := range localPhotos() {
				if matchesHidden(c.ID, LocalPhotos, h.Hidden) {
					continue
				}
				add(slideshowEntry{
					Media:  c,
					Folder: LocalPhotos,
					Date:   parsePhotoDate(c.Title, c.ID, ""),
				})
			}
		case IsImmich(src):
			srv := config.Get().Home.Immich
			if !srv.Set() {
				if firstErr == nil {
					firstErr = errors.New("immich: not set up")
				}
				continue
			}
			photos, dates, days, err := immichGather(ctx, srv, src, h, capPhotos)
			if err != nil {
				slog.Warn("home: browsing Immich source", "source", src, "err", err)
				if firstErr == nil {
					firstErr = err
				}
				failed++
				continue
			}
			succeeded++
			totalFolders++
			for _, c := range photos {
				if matchesHidden(c.ID, src, h.Hidden) {
					continue
				}
				// Immich's own taken date first: an asset id is a UUID, whose digits can read as a date.
				d, ok := dates[c.ID]
				if !ok || !d.HasDay() {
					d = parsePhotoDate(c.Title, "", "")
				}
				add(slideshowEntry{
					Media:  c,
					Folder: src,
					Date:   d,
				})
			}
			for _, e := range days {
				if !matchesHidden(e.Media.ID, src, h.Hidden) {
					today = append(today, e)
				}
			}
		default:
			before := seen
			var skip func(rel string, ch hass.Media) bool
			if len(h.Exclude) > 0 || len(h.Hidden) > 0 {
				skip = func(rel string, ch hass.Media) bool {
					if len(h.Exclude) > 0 && MatchSlideshowExclude(rel, h.Exclude) {
						return true
					}
					return len(h.Hidden) > 0 && isHiddenID(ch.ID, h.Hidden)
				}
			}
			stats, err := hass.Get().BrowseTreeFiltered(ctx, src, folders, skip, func(m hass.Media) bool {
				for _, c := range m.Children {
					if !SlideshowPhoto(c) {
						continue
					}
					if matchesHidden(c.ID, m.ID, h.Hidden) {
						continue
					}
					add(slideshowEntry{
						Media:  c,
						Folder: m.ID,
						Date:   parsePhotoDate(c.Title, c.ID, m.ID),
					})
				}
				return true
			})
			if err != nil {
				slog.Warn("home: browsing slideshow source", "source", src, "err", err, "folders", stats.Walked)
				if firstErr == nil {
					firstErr = err
				}
				failed++
				if seen == before {
					continue
				}
				// The walk broke off partway (the connection dropped, a slow folder timed out): the
				// photos read so far are shown, and the source counts as failed so it is read again
				// after partialRetry instead of the part being kept as the whole library (#940).
			}
			succeeded++
			totalFolders += stats.Walked
			totalLeftOut += stats.Skipped
		}
	}
	if succeeded == 0 && firstErr != nil {
		return nil, SlideshowScan{}, firstErr
	}
	if h.InOrder && seen > capPhotos {
		// Restore walk order among the sampled photos so InOrder keeps advancing in source order.
		slices.SortFunc(kept, func(a, b sampledPhoto) int { return cmp.Compare(a.order, b.order) })
	}
	// Sources can overlap (a folder and one inside it, two albums sharing photos): a photo is kept
	// once, or a collage could show it twice. Among the kept only, so the check stays as small as
	// the list however large the library is.
	entries := make([]slideshowEntry, 0, len(kept))
	taken := make(map[string]bool, len(kept))
	for _, p := range kept {
		if !taken[p.entry.Media.ID] {
			taken[p.entry.Media.ID] = true
			entries = append(entries, p.entry)
		}
	}
	for _, e := range today {
		if !taken[e.Media.ID] {
			taken[e.Media.ID] = true
			entries = append(entries, e)
		}
	}
	scan := SlideshowScan{
		Photos:  seen,
		Folders: totalFolders,
		LeftOut: totalLeftOut,
		At:      time.Now(),
		Failed:  failed,
	}
	return entries, scan, nil
}

// immichGather lists an Immich source's photos, up to max. A library larger than that is picked from at random
// by Immich, where its server can, and with On this day on, days is the photos of these days in earlier years.
func immichGather(ctx context.Context, srv config.Immich, src string, h config.Slideshow, max int) (photos []hass.Media, dates map[string]photoDate, days []slideshowEntry, err error) {
	// One search for all of it: a person in the filter is looked up once.
	search, err := immichQuery(ctx, srv, src, immichFilterOf(h))
	if err != nil {
		return nil, nil, nil, err
	}
	large, err := immichMoreThan(ctx, srv, search, max)
	if err != nil {
		return nil, nil, nil, err
	}
	if large && h.Memories {
		found, on, err := immichOnThisDay(ctx, srv, search, time.Now())
		if err != nil {
			slog.Warn("home: asking Immich for this day in earlier years", "found", len(found), "err", err)
		}
		for _, c := range found {
			days = append(days, slideshowEntry{Media: c, Folder: src, Date: on[c.ID]})
		}
	}
	if large && src == ImmichAll {
		if photos, dates, err = immichRandom(ctx, srv, search, max); err == nil && len(photos) > 0 {
			return photos, dates, days, nil
		}
		slog.Warn("home: Immich picks no photos at random, so the newest are listed", "err", err)
	}
	photos, dates, err = immichListed(ctx, srv, search, max)
	return photos, dates, days, err
}

// SlideshowPhoto is whether a folder's entry is a photo the slideshow shows. Whether Home Assistant
// calls it playable is not asked: its Immich source marks every photo can_play false, only so that its
// own media browser draws no play button over a picture (#523). Not being a folder, and being a
// picture by its type or name, is what counts.
//
// That source names each picture by the type it was taken in, but serves Immich's own rendering of it:
// a DNG from it comes as a JPEG and is shown like any other (#530). Any picture of it is let through,
// and one that comes as something the device can't decode fails to fetch, so the slideshow goes on to
// the next.
func SlideshowPhoto(m hass.Media) bool {
	if m.CanExpand {
		return false
	}
	if strings.HasPrefix(m.ID, "media-source://immich/") && strings.HasPrefix(strings.ToLower(m.Kind), "image/") {
		return true
	}
	return isPhoto(m)
}

// isPhoto is whether an entry is a picture the device can show, going by the type Home
// Assistant gives it, or failing that its name. JPEG and PNG are the decoders built in, and a GIF or a
// WebP would only be fetched to be skipped. HEIC and HEIF are let through as well: Home Assistant names
// an entry's type from its file name, and a source such as Synology Photos' shared albums serves an
// iPhone's HEIC picture as a JPEG of it (#623). The picture is decoded by what it is, not by that name,
// so one that really is HEIC fails to decode and the slideshow goes on to the next.
func isPhoto(m hass.Media) bool {
	k := strings.ToLower(m.Kind)
	switch k {
	case "image/jpeg", "image/jpg", "image/png", "image/heic", "image/heif":
		return true
	}
	if strings.HasPrefix(k, "image") {
		return false
	}
	if k != "" && k != "application/octet-stream" {
		return false
	}
	switch strings.ToLower(path.Ext(m.ID)) {
	case ".jpg", ".jpeg", ".png", ".heic", ".heif":
		return true
	}
	return false
}

// fetchShown fetches and fits the photos ids again: one alone, or a pair side by side.
func fetchShown(ids []string, whole bool) (*image.RGBA, error) {
	var srcs []image.Image
	for _, id := range ids {
		src, err := fetchSlideshowSource(id)
		if err != nil {
			return nil, err
		}
		srcs = append(srcs, src)
	}
	return fitShown(srcs, whole), nil
}

// pairGap is the dark line between the two photos of a pair, in pixels.
const pairGap = 6

// fitShown fits one photo to the panel, whole with blurred sides, or filling it (fitFilled); or two side
// by side, each cropped to fill its half unless whole is asked for.
func fitShown(srcs []image.Image, whole bool) *image.RGBA {
	sw, sh := slideshowSize()
	if len(srcs) < 2 {
		if whole {
			return fitWhole(srcs[0], sw, sh)
		}
		return fitFilled(srcs[0], sw, sh)
	}
	// A pair is two tall photos, one in each half: the halves are made for them, so they fill them.
	fit := cropToFill
	if whole {
		fit = fitWhole
	}
	out := image.NewRGBA(image.Rect(0, 0, sw, sh))
	draw.Draw(out, out.Rect, image.Black, image.Point{}, draw.Src)
	half := (sw - pairGap) / 2
	draw.Draw(out, image.Rect(0, 0, half, sh), fit(srcs[0], half, sh), image.Point{}, draw.Src)
	draw.Draw(out, image.Rect(sw-half, 0, sw, sh), fit(srcs[1], half, sh), image.Point{}, draw.Src)
	return out
}

// The shapes fitFilled tells apart (#581). A screen within squareLow..squareHigh across over down is
// square-ish (the Spot's); a photo is landscape when it is more than squareHigh times as wide as it is tall, portrait when taller by as much, and
// a nearly square photo is neither.
const (
	squareLow  = 0.87
	squareHigh = 1.15
)

// shapeFills is whether a photo of sw x sh may be cropped to fill a screen of w x h: its orientation is
// the screen's. A landscape screen crops landscape photos and shows portrait and square ones whole; a
// portrait screen the other way round. A square-ish screen (the Spot's) has no orientation, so every
// photo fills it, as before #581: somebody who wants them whole there turns Show whole photo on.
func shapeFills(sw, sh, w, h int) bool {
	if sw <= 0 || sh <= 0 || w <= 0 || h <= 0 {
		return true
	}
	photo, screen := float64(sw)/float64(sh), float64(w)/float64(h)
	switch {
	case screen > squareLow && screen < squareHigh:
		return true
	case screen >= squareHigh:
		return photo > squareHigh
	}
	return photo < 1/squareHigh
}

// fitFilled fits a photo to w x h when Show whole photo is off: cropped to fill it if its orientation is
// the screen's, else whole on its blurred copy, as Show whole photo has it, rather than losing the top
// of a portrait photo's heads on a wide screen (#581).
func fitFilled(src image.Image, w, h int) *image.RGBA {
	b := src.Bounds()
	if shapeFills(b.Dx(), b.Dy(), w, h) {
		return cropToFill(src, w, h)
	}
	return fitWhole(src, w, h)
}

// fetchSlideshowImage resolves, fetches and fits one photo to the panel: cropped to fill it, or whole
// with blurred sides.
func fetchSlideshowImage(id string, whole bool) (*image.RGBA, error) {
	src, err := fetchSlideshowSource(id)
	if err != nil {
		return nil, err
	}
	return fitShown([]image.Image{src}, whole), nil
}

// fetchSlideshowSource resolves, fetches and decodes one photo, upright.
func fetchSlideshowSource(id string) (image.Image, error) {
	var b []byte
	var err error
	switch {
	case strings.HasPrefix(id, localPhotoPrefix):
		b, err = localPhoto(id)
	case strings.HasPrefix(id, immichAssetPrefix):
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		b, err = immichPhoto(ctx, config.Get().Home.Immich, id)
		cancel()
	default:
		var r hass.Resolved
		r, err = hass.Get().ResolveMedia(context.Background(), id)
		if err == nil {
			b, err = hass.Get().FetchURL(r.URL)
		}
	}
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(id, immichAssetPrefix) {
		noteTaken(id, b) // Immich is asked when and where instead (slideshowCaptions)
	}
	// Decoded no smaller than covers the panel once it is turned upright: a photo stored on its side is
	// turned after it is decoded, so its width is the panel's height. A pair's half is smaller still.
	o := exifOrientation(b)
	w, h := slideshowSize()
	if o >= 5 {
		w, h = h, w
	}
	src, err := decodeWithin(b, maxPhotoPixels, "slideshow photo "+id, w, h)
	if err != nil {
		return nil, err
	}
	return upright(src, o), nil
}

// wholeShade is how much of the blurred sides' brightness is kept, out of 256: dark enough that the
// photo itself stands out, light enough that the sides still read as part of it.
const wholeShade = 140

// fitWhole scales src to fit inside w×h, all of it showing, centered. What it leaves uncovered is the
// same photo cropped to fill, blurred and darkened, the way a photo frame shows a tall picture on a
// wide screen; no black bars. A photo already the screen's shape is just that photo. On a round
// screen (the Spot's) the photo fits inside the circle, its corners on it, or they would be cut off.
func fitWhole(src image.Image, w, h int) *image.RGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw == 0 || sh == 0 || w <= 0 || h <= 0 {
		return cropToFill(src, w, h)
	}
	scale := min(float64(w)/float64(sw), float64(h)/float64(sh))
	if roundPanel {
		scale = min(scale, float64(min(w, h))/math.Hypot(float64(sw), float64(sh)))
	}
	tw, th := int(float64(sw)*scale), int(float64(sh)*scale)
	if !roundPanel && tw >= w-2 && th >= h-2 {
		return cropToFill(src, w, h) // within a pixel or two: nothing worth a border
	}
	dst := blurredCover(src, w, h, wholeShade)
	target := image.Rect((w-tw)/2, (h-th)/2, (w-tw)/2+tw, (h-th)/2+th)
	picscale.CatmullRom.Scale(dst, target, src, sb, draw.Over)
	return dst
}

// blurBlock is the size, in pixels, of the squares blurredCover averages a picture down to before it
// is stretched back up: large enough that no detail survives, so the sides read as color and light.
// blurSamples is how many pixels a side each square averages.
const (
	blurBlock   = 24
	blurSamples = 4
)

// blurredCover is src cropped to cover w×h, blurred, and darkened to shade/256, always opaque. It is
// worked out at a small size and only then stretched to w×h, so a photo costs no full-size copy more
// than the one returned.
func blurredCover(src image.Image, w, h, shade int) *image.RGBA {
	sw, sh := (w+blurBlock-1)/blurBlock, (h+blurBlock-1)/blurBlock
	mid := cropToFill(src, sw*blurSamples, sh*blurSamples)
	small := image.NewRGBA(image.Rect(0, 0, sw, sh))
	const n = blurSamples * blurSamples
	for by := 0; by < sh; by++ {
		for bx := 0; bx < sw; bx++ {
			var r, g, bl int
			for y := by * blurSamples; y < (by+1)*blurSamples; y++ {
				i := mid.PixOffset(bx*blurSamples, y)
				for x := 0; x < blurSamples; x++ {
					r, g, bl = r+int(mid.Pix[i]), g+int(mid.Pix[i+1]), bl+int(mid.Pix[i+2])
					i += 4
				}
			}
			o := small.PixOffset(bx, by)
			small.Pix[o] = byte(r / n * shade / 256)
			small.Pix[o+1] = byte(g / n * shade / 256)
			small.Pix[o+2] = byte(bl / n * shade / 256)
			small.Pix[o+3] = 255
		}
	}
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	picscale.BiLinear.Scale(out, out.Rect, small, small.Rect, draw.Src)
	return out
}

// cropToFill scales src to cover w×h exactly, cropping whichever side runs long — the same rule
// the now-playing background already uses for cover art (meta.go's fetchArt). What a PNG leaves
// see-through is black: the result is always opaque, which crossfade counts on.
func cropToFill(src image.Image, w, h int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Rect, image.Black, image.Point{}, draw.Src)
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw == 0 || sh == 0 {
		return dst
	}
	tw, th := w, sh*w/sw
	if th < h {
		tw, th = sw*h/sh, h
	}
	target := image.Rect((w-tw)/2, (h-th)/2, (w-tw)/2+tw, (h-th)/2+th)
	picscale.CatmullRom.Scale(dst, target, src, sb, draw.Over)
	return dst
}

// SlideshowMode is the configured display mode: config.SlideshowBackground,
// config.SlideshowScreensaver, or empty for off.
func (f *Feature) SlideshowMode() string { return config.Get().Home.Slideshow.Mode }

// SlideshowOverlay is the screensaver's clock/date overlay: config.SlideshowOverlayOff,
// config.SlideshowOverlaySmall, or empty for the normal, full-size clock.
func (f *Feature) SlideshowOverlay() string { return config.Get().Home.Slideshow.Overlay }

// SlideshowIdleTimeout is how long Screensaver mode waits for.
func (f *Feature) SlideshowIdleTimeout() time.Duration {
	if m := config.Get().Home.Slideshow.IdleMinutes; m > 0 {
		return time.Duration(m) * time.Minute
	}
	return slideshowIdleDefault
}

// SlideshowBackground is the current photo for Background mode, nil off that mode or while weather
// art is showing.
func (f *Feature) SlideshowBackground() *image.RGBA {
	if config.Get().Home.Slideshow.Mode != config.SlideshowBackground || f.SlideshowArtActive() {
		return nil
	}
	return f.currentSlideshowPhoto()
}

// SlideshowScreensaverPhoto is the current photo for Screensaver mode, nil off that mode or while
// weather art is showing.
func (f *Feature) SlideshowScreensaverPhoto() *image.RGBA {
	if config.Get().Home.Slideshow.Mode != config.SlideshowScreensaver || f.SlideshowArtActive() {
		return nil
	}
	return f.currentSlideshowPhoto()
}

// currentSlideshowPhoto is the photo either mode shows, cross-fading from the last one for
// a moment after a change (slideshowFadeNow); nil when nothing has been fetched yet.
func (f *Feature) currentSlideshowPhoto() *image.RGBA {
	f.mu.Lock()
	img, prev, at, fade := f.slideshow.image, f.slideshow.prev, f.slideshow.at, f.slideshowFadeNow()
	f.mu.Unlock()
	if img == nil {
		return nil
	}
	elapsed := time.Since(at)
	if prev == nil || elapsed >= fade {
		return img
	}
	return crossfade(prev, img, float64(elapsed)/float64(fade))
}

// slideshowFadeNow is how long the photo up takes to fade in. Called with f.mu held.
func (f *Feature) slideshowFadeNow() time.Duration {
	if f.slideshow.swiped {
		return slideshowSwipeFade
	}
	return slideshowFade
}

// SlideshowTransitioning is whether a fade is under way, so the display redraws faster than the
// usual once-a-second idle pace while it plays.
func (f *Feature) SlideshowTransitioning() bool {
	mode := config.Get().Home.Slideshow.Mode
	if (mode != config.SlideshowBackground && mode != config.SlideshowScreensaver) || f.SlideshowArtActive() {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.slideshowFading()
}

// SlideshowWords is how far short of there the words over the photo are, in 256ths: they fade in once the
// photo has (SlideshowCaptions, SlideshowCollageTitle). next is how long until their next step, 0 when they
// are there. A photo that did not fade in has its words at once.
func (f *Feature) SlideshowWords() (short int, next time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.slideshow.prev == nil {
		return 0, 0
	}
	up := max(time.Since(f.slideshow.at)-f.slideshowFadeNow(), 0)
	step := int(up/wordsStep) + 1
	if step >= wordsSteps {
		return 0, 0
	}
	return 256 - 256*step/wordsSteps, time.Duration(step)*wordsStep - up
}

// slideshowFading is whether the photo up is still fading in over the last one. Called with f.mu held.
func (f *Feature) slideshowFading() bool {
	return f.slideshow.prev != nil && time.Since(f.slideshow.at) < f.slideshowFadeNow()
}

// crossfade blends a into b, t running 0 (all a) to 1 (all b). Both are the slideshow's size and fully
// opaque (cropToFill's and fitWhole's draw.Src), so a plain per-byte lerp needs no alpha handling. A
// panel whose screen said its size between the two has them different sizes: that change is a cut.
func crossfade(a, b *image.RGBA, t float64) *image.RGBA {
	if a.Rect != b.Rect {
		return b
	}
	out := fadeBuffers.next(a.Rect)
	xfade.Pix(out.Pix, a.Pix, b.Pix, xfade.Weight(t))
	return out
}

// fadeBuffers are the frames a fade is drawn into, three taking turns, so a fade's 30 frames a
// second do not each allocate 4 MB for the collector; the last two handed out are never written while
// the display (or the GPU helper's upload) may still be reading them.
var fadeBuffers fadeRing

type fadeRing struct {
	mu   sync.Mutex
	bufs [3]*image.RGBA
	i    int
}

func (r *fadeRing) next(rect image.Rectangle) *image.RGBA {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.i = (r.i + 1) % len(r.bufs)
	if b := r.bufs[r.i]; b != nil && b.Rect == rect {
		return b
	}
	r.bufs[r.i] = image.NewRGBA(rect)
	return r.bufs[r.i]
}

// slideshowAction wires the media source, from Home Assistant, the same way the cameras list is
// wired by home_cameras.
func (f *Feature) slideshowAction() *esphome.Action {
	return &esphome.Action{
		Name: "home_slideshow",
		Args: []esphome.Arg{{Name: "source", Type: esphome.ArgString}},
		Run: func(c esphome.Call) (any, error) {
			f.SetSlideshowSource(c.String("source"))
			return nil, nil
		},
	}
}
