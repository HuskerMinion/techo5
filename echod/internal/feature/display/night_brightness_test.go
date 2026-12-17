//go:build !dot

package display

import (
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// Level 3 is the default and must equal today's night clock colors bit for bit.
func TestNightBrightnessLevel3MatchesToday(t *testing.T) {
	want := clockInk{
		lit:       color.RGBA{150, 14, 0, 255},
		ghost:     color.RGBA{26, 3, 0, 255},
		cardTop:   color.RGBA{36, 36, 35, 255},
		cardLower: color.RGBA{27, 27, 26, 255},
		hinge:     color.RGBA{52, 52, 50, 255},
		figure:    color.RGBA{158, 152, 140, 255},
		split:     color.RGBA{0, 0, 0, 255},
	}
	if nightInk != want {
		t.Fatalf("nightInk = %+v, want %+v", nightInk, want)
	}
	if got := nightClockInk(3); got != want {
		t.Fatalf("nightClockInk(3) = %+v, want %+v", got, want)
	}
	if nightInks[2] != want {
		t.Fatalf("nightInks[2] = %+v, want %+v", nightInks[2], want)
	}
}

// Each level 1..5 precomputes scaled RGB colors across Red, Red LED (including ghost segments), and
// Flip (cards, hinge, figures, split), clamping each channel to 255 and keeping alpha unchanged.
func TestNightBrightnessLevelsAndClamping(t *testing.T) {
	cases := []struct {
		level int
		want  clockInk
	}{
		{
			level: 1,
			want: clockInk{
				lit:       color.RGBA{90, 8, 0, 255},
				ghost:     color.RGBA{16, 2, 0, 255},
				cardTop:   color.RGBA{22, 22, 21, 255},
				cardLower: color.RGBA{16, 16, 16, 255},
				hinge:     color.RGBA{31, 31, 30, 255},
				figure:    color.RGBA{95, 91, 84, 255},
				split:     color.RGBA{0, 0, 0, 255},
			},
		},
		{
			level: 2,
			want: clockInk{
				lit:       color.RGBA{120, 11, 0, 255},
				ghost:     color.RGBA{21, 2, 0, 255},
				cardTop:   color.RGBA{29, 29, 28, 255},
				cardLower: color.RGBA{22, 22, 21, 255},
				hinge:     color.RGBA{42, 42, 40, 255},
				figure:    color.RGBA{126, 122, 112, 255},
				split:     color.RGBA{0, 0, 0, 255},
			},
		},
		{
			level: 3,
			want:  nightInk,
		},
		{
			level: 4,
			want: clockInk{
				lit:       color.RGBA{203, 19, 0, 255},
				ghost:     color.RGBA{35, 4, 0, 255},
				cardTop:   color.RGBA{49, 49, 47, 255},
				cardLower: color.RGBA{36, 36, 35, 255},
				hinge:     color.RGBA{70, 70, 68, 255},
				figure:    color.RGBA{213, 205, 189, 255},
				split:     color.RGBA{0, 0, 0, 255},
			},
		},
		{
			level: 5,
			want: clockInk{
				lit:       color.RGBA{255, 24, 0, 255},
				ghost:     color.RGBA{44, 5, 0, 255},
				cardTop:   color.RGBA{61, 61, 60, 255},
				cardLower: color.RGBA{46, 46, 44, 255},
				hinge:     color.RGBA{88, 88, 85, 255},
				figure:    color.RGBA{255, 255, 238, 255},
				split:     color.RGBA{0, 0, 0, 255},
			},
		},
	}

	for _, tc := range cases {
		got := nightClockInk(tc.level)
		if got != tc.want {
			t.Errorf("level %d:\n got  %+v\n want %+v", tc.level, got, tc.want)
		}
	}

	// Level 5 puts lit red at 255 and clamps flipInk's R and G channels at 255.
	lvl5 := nightClockInk(5)
	if lvl5.lit.R != 255 {
		t.Errorf("level 5 lit.R = %d, want 255", lvl5.lit.R)
	}
	if lvl5.figure.R != 255 || lvl5.figure.G != 255 || lvl5.figure.B != 238 {
		t.Errorf("level 5 figure = %+v, want {255 255 238 255}", lvl5.figure)
	}

	// Direct clamping checks on scaleNightChannel and scaleNightColor.
	if got := scaleNightChannel(200, 2.0); got != 255 {
		t.Errorf("scaleNightChannel(200, 2.0) = %d, want 255", got)
	}
	if got := scaleNightChannel(200, -1.0); got != 0 {
		t.Errorf("scaleNightChannel(200, -1.0) = %d, want 0", got)
	}
	if got := scaleNightChannel(200, 0); got != 0 {
		t.Errorf("scaleNightChannel(200, 0) = %d, want 0", got)
	}
	if got := scaleNightColor(color.RGBA{200, 100, 50, 180}, 2.0); got != (color.RGBA{255, 200, 100, 180}) {
		t.Errorf("scaleNightColor clamp = %+v, want {255 200 100 180}", got)
	}
}

// Missing or unknown stored brightness values read as default level 3.
func TestNightBrightnessUnknownOrMissingReadsAsThree(t *testing.T) {
	t.Cleanup(config.UseWithRestore(filepath.Join(t.TempDir(), "state.json")))

	if got := config.Get().Screen.NightClockBrightness; got != 0 {
		t.Fatalf("fresh NightClockBrightness = %d, want 0", got)
	}
	if got := nightBrightnessSet(); got != 3 {
		t.Errorf("missing value: nightBrightnessSet() = %d, want 3", got)
	}
	if got := nightBrightnessIndex(); got != 2 {
		t.Errorf("missing value: nightBrightnessIndex() = %d, want 2", got)
	}
	if got := nightBrightnessLabel(); got != "3" {
		t.Errorf("missing value: nightBrightnessLabel() = %q, want %q", got, "3")
	}

	for _, bad := range []int{-10, -1, 0, 6, 99} {
		if got := nightBrightnessLevel(bad); got != 3 {
			t.Errorf("nightBrightnessLevel(%d) = %d, want 3", bad, got)
		}
		if got := nightClockInk(bad); got != nightInk {
			t.Errorf("nightClockInk(%d) = %+v, want nightInk %+v", bad, got, nightInk)
		}
		if err := config.Set().Screen().NightClockBrightness(bad); err != nil {
			t.Fatal(err)
		}
		if got := nightBrightnessSet(); got != 3 {
			t.Errorf("stored %d: nightBrightnessSet() = %d, want 3", bad, got)
		}
		if got := nightBrightnessLabel(); got != "3" {
			t.Errorf("stored %d: nightBrightnessLabel() = %q, want %q", bad, got, "3")
		}
	}
}

// Night clock brightness round-trips through config persistence, the Home Assistant select entity,
// Display.Entities, and Display.Restore.
func TestNightBrightnessConfigAndHASelectRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	restoreCfg := config.UseWithRestore(path)
	t.Cleanup(restoreCfg)

	d := &Display{poke: make(chan struct{}, 1)}
	d.nightBrightness = nightBrightnessSelect(d)

	if d.nightBrightness.ObjectID != "screen_night_clock_digits" {
		t.Errorf("ObjectID = %q, want %q", d.nightBrightness.ObjectID, "screen_night_clock_digits")
	}
	if d.nightBrightness.Name != "Night clock digits" {
		t.Errorf("Name = %q, want %q", d.nightBrightness.Name, "Night clock digits")
	}
	if d.nightBrightness.Category != esphome.CategoryConfig {
		t.Errorf("Category = %v, want CategoryConfig", d.nightBrightness.Category)
	}
	if !slices.Equal(d.nightBrightness.Options, []string{"1", "2", "3", "4", "5"}) {
		t.Errorf("Options = %v, want [1 2 3 4 5]", d.nightBrightness.Options)
	}

	for level := 1; level <= 5; level++ {
		wantStr := strconv.Itoa(level)
		d.nightBrightness.OnCommand(wantStr)
		if got := config.Get().Screen.NightClockBrightness; got != level {
			t.Fatalf("level %d: config NightClockBrightness = %d", level, got)
		}
		if got := nightBrightnessSet(); got != level {
			t.Fatalf("level %d: nightBrightnessSet() = %d", level, got)
		}
		if got := d.nightBrightness.Get(); got != wantStr {
			t.Fatalf("level %d: select Get() = %q, want %q", level, got, wantStr)
		}
		reloaded, err := config.Load(path)
		if err != nil {
			t.Fatalf("level %d: config.Load failed: %v", level, err)
		}
		if got := reloaded.Get().Screen.NightClockBrightness; got != level {
			t.Fatalf("level %d: reloaded NightClockBrightness = %d", level, got)
		}
	}

	// Stored JSON uses the night_clock_digits key and not night_clock_brightness.
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading saved config: %v", err)
	}
	if !strings.Contains(string(raw), `"night_clock_digits"`) {
		t.Errorf("saved config JSON missing night_clock_digits: %s", raw)
	}
	if strings.Contains(string(raw), `"night_clock_brightness"`) {
		t.Errorf("saved config JSON unexpectedly contained night_clock_brightness: %s", raw)
	}

	// Unknown select values and out-of-range calls leave the current setting untouched.
	d.nightBrightness.OnCommand("0")
	d.nightBrightness.OnCommand("6")
	d.nightBrightness.OnCommand("bright")
	d.setNightBrightness(0)
	d.setNightBrightness(6)
	if got := config.Get().Screen.NightClockBrightness; got != 5 {
		t.Errorf("after invalid commands: config = %d, want 5", got)
	}
	if got := d.nightBrightness.Get(); got != "5" {
		t.Errorf("after invalid commands: select = %q, want %q", got, "5")
	}

	// Verify the singleton Display exposes nightBrightness right beside nightStyle and restores it.
	disp := Get()
	// Restore marks the fonts restored, which has the shared Display ask Home Assistant to relist on
	// every later change of the fonts folder: put back as it was, or a font test after this one counts
	// this Display's relists as well as its own.
	fontsWere := disp.fontsReady.Load()
	t.Cleanup(func() {
		restoreCfg()
		disp.Restore(config.Get())
		disp.fontsReady.Store(fontsWere)
	})
	ents := disp.Entities()
	styleIdx, brightIdx := -1, -1
	for i, e := range ents {
		if sel, ok := e.(*esphome.Select); ok {
			switch sel.ObjectID {
			case "screen_night_clock_style":
				styleIdx = i
			case "screen_night_clock_digits":
				brightIdx = i
			}
		}
	}
	if styleIdx < 0 || brightIdx != styleIdx+1 {
		t.Fatalf("Entities() indices: style=%d brightness=%d, want brightness right after style", styleIdx, brightIdx)
	}

	c := config.Defaults()
	c.Screen.NightClockBrightness = 4
	disp.Restore(c)
	if got := disp.nightBrightness.Get(); got != "4" {
		t.Errorf("Restore(4): entity = %q, want %q", got, "4")
	}
	c.Screen.NightClockBrightness = 0
	disp.Restore(c)
	if got := disp.nightBrightness.Get(); got != "3" {
		t.Errorf("Restore(0): entity = %q, want %q", got, "3")
	}
	c.Screen.NightClockBrightness = 99
	disp.Restore(c)
	if got := disp.nightBrightness.Get(); got != "3" {
		t.Errorf("Restore(99): entity = %q, want %q", got, "3")
	}
}

// On the device settings sheet, Night clock digits sits right beside Night clock style, only when
// the night clock is enabled, stays distinct from the night backlight row (Night clock brightness),
// stays open without the PIN, and updates both config and HA.
func TestNightBrightnessSettingsSheetRow(t *testing.T) {
	t.Cleanup(config.UseWithRestore(filepath.Join(t.TempDir(), "state.json")))

	if err := config.Set().Screen().Night("22-7"); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Screen().AtNight(false, false); err != nil {
		t.Fatal(err)
	}

	findRows := func() (styleIdx, brightIdx int, brightRow, glowRow settingRow) {
		styleIdx, brightIdx = -1, -1
		rows, _ := categoryRows(sheetView{st: settings{cat: catDisplay, night: "22-7"}})
		for i, r := range rows {
			switch r.id {
			case "nightstyle":
				styleIdx = i
			case "nightbright":
				brightIdx = i
				brightRow = r
			case "nightglow":
				glowRow = r
			}
		}
		return
	}

	// Offered only where night style is offered.
	if sIdx, bIdx, _, _ := findRows(); sIdx >= 0 || bIdx >= 0 {
		t.Fatalf("night clock off: styleIdx=%d brightIdx=%d, want neither", sIdx, bIdx)
	}

	if err := config.Set().Screen().AtNight(true, true); err != nil {
		t.Fatal(err)
	}
	sIdx, bIdx, row, glowRow := findRows()
	if sIdx < 0 || bIdx != sIdx+1 {
		t.Fatalf("night clock on: styleIdx=%d brightIdx=%d, want nightbright right after nightstyle", sIdx, bIdx)
	}
	if row.kind != ctlChoice || row.label != tr("night_clock_digits") || row.sub != tr("night_clock_digits_sub") || row.value != "3" {
		t.Errorf("nightbright row = %+v, want choice label=%q sub=%q value=%q", row, tr("night_clock_digits"), tr("night_clock_digits_sub"), "3")
	}
	if glowRow.id != "nightglow" || glowRow.label != tr("night_clock_brightness") {
		t.Errorf("nightglow row = %+v, want existing Night clock brightness label %q", glowRow, tr("night_clock_brightness"))
	}
	if row.label == glowRow.label {
		t.Errorf("nightbright and nightglow share label %q", row.label)
	}
	if !everyday("nightbright") {
		t.Error("nightbright should be an everyday setting alongside nightstyle")
	}

	p, ok := pickerForRaw("nightbright", sheetView{})
	if !ok || p.title != tr("night_clock_digits") || !slices.Equal(p.opts, []string{"1", "2", "3", "4", "5"}) || p.cur != 2 {
		t.Fatalf("pickerForRaw(nightbright) = (%+v, %v), want title %q opts 1..5 cur 2", p, ok, tr("night_clock_digits"))
	}

	d := &Display{poke: make(chan struct{}, 1)}
	d.nightBrightness = nightBrightnessSelect(d)
	d.choose("nightbright", 4) // 0-based index 4 -> level 5
	if got := config.Get().Screen.NightClockBrightness; got != 5 {
		t.Errorf("after choose(4): config = %d, want 5", got)
	}
	if got := d.nightBrightness.Get(); got != "5" {
		t.Errorf("after choose(4): entity = %q, want %q", got, "5")
	}
	if _, _, row, _ = findRows(); row.value != "5" {
		t.Errorf("after choose(4): sheet row value = %q, want %q", row.value, "5")
	}
}
