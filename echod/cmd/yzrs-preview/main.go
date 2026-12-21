// yzrs-preview draws the native dashboard on a workstation, with no device access.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/yzrs"
)

func main() {
	out := flag.String("out", ".", "output directory")
	fixture := flag.String("snapshot", "", "representative or real Worker response")
	cases := flag.Bool("cases", false, "also render long/empty/offline/unavailable/voice fixture cases")
	connected := flag.Bool("voice-connected", false, "simulate a connected client for preview only")
	hostCases := flag.Bool("host-cases", false, "render fresh, zero, stale and unavailable host fixtures")
	previewNow := flag.String("now", "", "explicit RFC3339 preview clock (for independently updated host data)")
	flag.Parse()
	now := time.Now()
	view := yzrs.View{Status: "NO DATA"}
	if *fixture != "" {
		raw, e := os.ReadFile(*fixture)
		check(e)
		var meta struct {
			Generated time.Time `json:"generated_at"`
		}
		check(json.Unmarshal(raw, &meta))
		now = meta.Generated
		if *previewNow != "" {
			now, e = time.Parse(time.RFC3339Nano, *previewNow)
			check(e)
		}
		s, e := yzrs.Parse(raw, now)
		check(e)
		view = yzrs.View{Snapshot: s, Status: "LIVE"}
	}
	r, e := yzrs.NewRenderer()
	check(e)
	defer r.Close()
	check(os.MkdirAll(*out, 0755))
	render := func(name string, frame yzrs.Frame) {
		img := image.NewRGBA(image.Rect(0, 0, 960, 480))
		r.Draw(img, frame)
		f, e := os.Create(filepath.Join(*out, name+".png"))
		check(e)
		check(png.Encode(f, img))
		check(f.Close())
	}
	// 2026-12-21: two tabs, dark ground, garbage calendar; no timeline on screen.
	base := yzrs.Frame{Now: now, Data: view, Voice: yzrs.PTTView{Connected: *connected, Phase: "IDLE"}, Deck: "UNAVAILABLE",
		Weather: yzrs.Weather{Condition: "sunny", Temp: "13°C", Updated: now}}
	for i, name := range yzrs.Modes {
		frame := base
		frame.Mode = i
		render(name, frame)
	}
	if *hostCases {
		if view.Snapshot == nil {
			check(fmt.Errorf("host cases requires a validated snapshot"))
		}
		for _, c := range []struct {
			name   string
			bytes  int64
			age    time.Duration
			absent bool
		}{
			{"HOST-fresh-fixture", 1524713390, 0, false},
			{"HOST-zero-fixture", 0, 0, false},
			{"HOST-stale-fixture", 1524713390, 16 * time.Minute, false},
			{"HOST-unavailable-fixture", 0, 0, true},
		} {
			s := *view.Snapshot
			stale := false
			s.Host = &yzrs.HostMetrics{Version: 1, Source: "windows-codex-temp", Measured: now.Add(-c.age),
				Temp: yzrs.CodexTemp{Bytes: &c.bytes, Status: "ok"}, Stale: &stale}
			if c.absent {
				s.Host = nil
			}
			frame := base
			frame.Data.Snapshot = &s
			render(c.name, frame)
		}
	}
	if *cases {
		if view.Snapshot == nil {
			check(fmt.Errorf("cases requires a validated snapshot fixture"))
		}
		at := func(name string, local time.Time, mutate func(*yzrs.Frame)) {
			frame := base
			frame.Now = local
			frame.Weather = yzrs.Weather{Condition: "clear-night", Temp: "13°C", Updated: local}
			if mutate != nil {
				mutate(&frame)
			}
			render(name, frame)
		}
		day := func(y int, m time.Month, d, h, min int) time.Time { return time.Date(y, m, d, h, min, 0, 0, yzrs.JST) }
		frame := base
		frame.Voice.Connected = false
		frame.Data.Status = "OFFLINE / LKG"
		render("CLOCK-offline-lkg", frame)
		// Garbage: before and after the 08:00 deadline, a three-kind day, the
		// New Year exceptions, and dates outside the calendar (no guessing).
		at("CLOCK-garbage-0759", day(2026, 12, 21, 7, 59), nil)
		at("CLOCK-garbage-0800", day(2026, 12, 21, 8, 0), nil)
		at("CLOCK-garbage-2304", day(2026, 12, 21, 23, 4), nil)
		at("CLOCK-garbage-fri-three-kinds", day(2026, 12, 25, 6, 30), nil)
		at("CLOCK-garbage-newyear", day(2026, 12, 30, 9, 0), nil)
		at("CLOCK-garbage-last-days", day(2027, 3, 29, 9, 0), nil)
		at("CLOCK-garbage-out-of-range", day(2027, 4, 3, 9, 0), nil)
		at("CLOCK-0000", day(2026, 12, 22, 0, 0), nil)
		at("CLOCK-2359", day(2026, 12, 22, 23, 59), nil)
		// Pixel shift: consecutive minutes drift the whole picture.
		for m := 0; m < 8; m += 4 {
			at(fmt.Sprintf("CLOCK-shift-%d", m), day(2026, 12, 21, 12, m), nil)
		}
		frame = base
		frame.Voice = yzrs.PTTView{Connected: true, Phase: "IDLE"}
		frame.Route = yzrs.RouteNotice{Dest: "memo", Text: "棚の奥行きは300mmで足りる", At: now.Add(-3 * time.Second)}
		frame.Mode = yzrs.ModeVoice
		frame.WakeOn, frame.WakeWord, frame.Standby = true, "Hey Jarvis", true
		render("VOICE-route-notice-toggles-on", frame)
		frame = base
		frame.Mode = yzrs.ModeVoice
		frame.Voice = yzrs.PTTView{Connected: true, Phase: "LISTENING"}
		frame.Deck = "PAIRED PC READY"
		render("VOICE-listening-fixture", frame)
		frame.Voice.Phase = "TRANSCRIBING"
		render("VOICE-transcribing-fixture", frame)
		frame = base
		frame.Voice = yzrs.PTTView{Connected: true, Phase: "LISTENING", Wake: true}
		render("CLOCK-wake-listening-sign", frame)
	}
	fmt.Println("960x480 native frames rendered")
}
func check(e error) {
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
