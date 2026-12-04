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
	// Phase 2A: the timeline shows the same dummy posts as the device.
	base := yzrs.Frame{Now: now, Data: view, Voice: yzrs.PTTView{Connected: *connected, Phase: "IDLE"}, Deck: "UNAVAILABLE",
		Timeline: yzrs.SampleTimeline(now)}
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
		frame := base
		frame.Scroll = 2
		render("CLOCK-scrolled", frame)
		frame = base
		frame.Timeline = nil
		render("CLOCK-empty-timeline", frame)
		frame = base
		frame.Voice.Connected = false
		frame.Data.Status = "OFFLINE / LKG"
		render("CLOCK-offline-lkg", frame)
		for _, at := range []struct{ name, clock string }{{"CLOCK-0000", "00:00"}, {"CLOCK-2359", "23:59"}} {
			frame = base
			hm, _ := time.ParseInLocation("15:04", at.clock, yzrs.JST)
			local := now.In(yzrs.JST)
			frame.Now = time.Date(local.Year(), local.Month(), local.Day(), hm.Hour(), hm.Minute(), 0, 0, yzrs.JST)
			frame.Timeline = yzrs.SampleTimeline(frame.Now)
			frame.Weather = yzrs.Weather{Condition: "partlycloudy", Temp: "12°C", Updated: frame.Now.Add(-50 * time.Minute)}
			render(at.name, frame)
		}
		frame = base
		frame.Mode = yzrs.ModeMuse
		frame.Voice = yzrs.PTTView{Connected: true, Phase: "LISTENING"}
		render("MUSE-listening", frame)
		frame.Voice.Phase = "TRANSCRIBING"
		render("MUSE-transcribing", frame)
		frame.Voice = yzrs.PTTView{Phase: "IDLE"}
		render("MUSE-disconnected", frame)
		frame.Voice = yzrs.PTTView{Connected: true, Phase: "IDLE"}
		frame.Scroll = 6
		render("MUSE-long-post", frame)
		frame = base
		frame.Mode = yzrs.ModeMuse
		frame.Voice = yzrs.PTTView{Connected: true, Phase: "IDLE"}
		frame.Route = yzrs.RouteNotice{Dest: "muse", Text: "明日の天気は？", At: now.Add(-3 * time.Second)}
		render("MUSE-route-notice", frame)
		frame.Mode = yzrs.ModeVoice
		frame.Route = yzrs.RouteNotice{Dest: "memo", Text: "棚の奥行きは300mmで足りる", At: now.Add(-3 * time.Second)}
		render("VOICE-route-notice", frame)
		frame = base
		frame.Mode = yzrs.ModeVoice
		frame.Voice = yzrs.PTTView{Connected: true, Phase: "LISTENING"}
		frame.Deck = "PAIRED PC READY"
		render("VOICE-listening-fixture", frame)
		frame.Voice.Phase = "TRANSCRIBING"
		render("VOICE-transcribing-fixture", frame)
	}
	fmt.Println("960x480 native frames rendered")
}
func check(e error) {
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
