//go:build !dot && !spot

// Package yzrs wires the narrow YZRS client to TECHO5's existing microphone and Deck.
package yzrs

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/deck"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/service"
	core "github.com/HuskerMinion/techo5/echod/internal/yzrs"
)

type Settings struct {
	Enabled      bool   `json:"enabled"`
	DashboardURL string `json:"dashboard_url"`
	ReadToken    string `json:"dashboard_read_token"`
	PTTAddr      string `json:"ptt_addr"`
	PCIP         string `json:"pc_ip"`
	PTTToken     string `json:"ptt_token"`
	TLSCert      string `json:"tls_cert"`
	TLSKey       string `json:"tls_key"`
	VoicePage    int    `json:"voice_deck_page"`
	VoiceButton  int    `json:"voice_deck_button"`
}
type Feature struct {
	mu           sync.RWMutex
	enabled      bool
	cfg          Settings
	store        *core.Store
	timeline     *core.Timeline
	sample       []core.Post
	ptt          *core.PTT
	mode         int
	scroll       int
	scrollID     string // the post the timeline was left on, so new posts do not move it
	scrolledAt   time.Time
	route        core.RouteNotice
	wakeWord     string // phase 3B: the phrase the wake listener runs
	actionBusy   bool
	actionStatus string
	ctx          context.Context
}

var shared = &Feature{}

func Get() *Feature { return shared }
func init() {
	component.Register(component.Device, Get(), component.Order(39), component.Supervise(service.Restart(time.Second, 30*time.Second)))
}
func (f *Feature) Name() string  { return "YZRS dashboard / PTT" }
func (f *Feature) Enabled() bool { f.mu.RLock(); defer f.mu.RUnlock(); return f.enabled }
func (f *Feature) Run(ctx context.Context) error {
	// Config is deliberately separate from HA's key and upstream's persisted config.
	file, e := os.Open(layout.StateDir + "/yzrs.json")
	if os.IsNotExist(e) {
		<-ctx.Done()
		return nil
	}
	if e != nil {
		return errors.New("YZRS config unavailable")
	}
	var cfg Settings
	d := json.NewDecoder(io.LimitReader(file, 8193))
	d.DisallowUnknownFields()
	e = d.Decode(&cfg)
	file.Close()
	if e != nil {
		return errors.New("invalid YZRS config")
	}
	if !cfg.Enabled {
		<-ctx.Done()
		return nil
	}
	store, e := core.NewStore(cfg.DashboardURL, cfg.ReadToken, layout.StateDir+"/yzrs-dashboard.json")
	if e != nil {
		return e
	}
	var ptt *core.PTT
	var server *http.Server
	inner, cancel := context.WithCancel(ctx)
	defer cancel()
	if cfg.PTTAddr != "" {
		host, port, e := net.SplitHostPort(cfg.PTTAddr)
		if e != nil || port != "17327" || !privateIPv4(host) || !privateIPv4(cfg.PCIP) || len(cfg.PTTToken) < 32 {
			return errors.New("invalid trusted LAN PTT configuration")
		}
		cert, e := tls.LoadX509KeyPair(cfg.TLSCert, cfg.TLSKey)
		if e != nil {
			return errors.New("PTT TLS identity unavailable")
		}
		cleanup, e := pttFirewall(cfg.PCIP)
		if e != nil {
			return e
		}
		defer cleanup()
		ptt = &core.PTT{Token: cfg.PTTToken, AllowedIP: cfg.PCIP, Listen: func() (<-chan []int16, func()) { return mic.Get().Listen("yzrs-ptt") }}
		server = &http.Server{Handler: ptt.Handler(inner), ReadHeaderTimeout: 3 * time.Second, IdleTimeout: 10 * time.Second, TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}}
	}
	// Restore before exposing the touch control; startup has no network work.
	store.Restore(time.Now())
	timeline := core.NewTimeline(layout.StateDir + "/yzrs-timeline.json")
	timeline.Restore(time.Now())
	// Phase 2A has no reception yet: show dummy posts, never saved, only while
	// the cache is empty. Phase 2B adds reception over the /ptt link.
	var sample []core.Post
	if len(timeline.Posts()) == 0 {
		sample = core.SampleTimeline(time.Now())
	}
	if ptt != nil {
		// Phase 2B: the PC bridge pushes posts and route notices on the /ptt link.
		ptt.OnTimeline = func(posts []core.Post, sync bool) {
			if err := timeline.Add(time.Now(), posts...); err != nil {
				slog.Warn("yzrs timeline cache write failed")
			}
			if sync {
				// The bridge is the source now; the dummy posts never come back.
				f.mu.Lock()
				f.sample = nil
				f.mu.Unlock()
			}
		}
		ptt.OnRoute = func(dest, text string) {
			f.mu.Lock()
			f.route = core.RouteNotice{Dest: dest, Text: text, At: time.Now()}
			f.mu.Unlock()
		}
	}
	f.mu.Lock()
	f.cfg = cfg
	f.ctx = inner
	f.store = store
	f.timeline = timeline
	f.sample = sample
	f.ptt = ptt
	f.enabled = true
	f.mu.Unlock()
	defer func() { f.mu.Lock(); f.enabled = false; f.mu.Unlock() }()
	// The 更新 button is gone (phase 2): fetch once at each Vault snapshot slot.
	go core.RunAutoRefresh(inner, core.SystemClock{}, f.autoRefresh)
	if ptt != nil {
		go f.runWake(inner, ptt)
	}
	if server == nil {
		<-ctx.Done()
		return nil
	}
	// Wi-Fi may not own its reserved address yet. Dashboard remains available while PTT waits.
	var listener net.Listener
	for {
		listener, e = net.Listen("tcp", cfg.PTTAddr)
		if e == nil {
			break
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(2 * time.Second):
		}
	}
	finished := make(chan error, 1)
	go func() { finished <- server.Serve(tls.NewListener(listener, server.TLSConfig)) }()
	defer server.Close()
	select {
	case <-ctx.Done():
		return nil
	case <-finished:
		return errors.New("PTT server stopped")
	}
}
func (f *Feature) Frame(now time.Time) core.Frame {
	f.mu.RLock()
	st, p, mode, status, cfg := f.store, f.ptt, f.mode, f.actionStatus, f.cfg
	scroll, scrollID, scrolledAt, route, wakeWord := f.scroll, f.scrollID, f.scrolledAt, f.route, f.wakeWord
	f.mu.RUnlock()
	v := core.Frame{Now: now, Mode: mode, Data: core.View{Status: "NO DATA"}, Deck: status}
	if st != nil {
		v.Data = st.View(now)
	}
	v.Timeline = f.posts()
	v.Route = route
	v.WakeOn, v.WakeWord = f.WakeOn(), wakeWord
	// A scrolled timeline returns to the newest post after a quiet while.
	if now.Sub(scrolledAt) < scrollHold {
		v.Scroll = core.ScrollIndex(v.Timeline, scrollID, scroll)
	}
	if p != nil {
		v.Voice = p.View()
	}
	if v.Deck == "" {
		b := config.Get().Deck.Button(cfg.VoicePage, cfg.VoiceButton)
		pc, ok := deck.Get().Computers()[b.Computer]
		v.Deck = "UNAVAILABLE"
		if b.Action == config.DeckPCRun && ok && pc.Hello != nil && pc.Err == "" {
			v.Deck = "PAIRED PC READY"
		}
	}
	return v
}

// privateIPv4 reports whether s is a private (LAN) IPv4 address.
func privateIPv4(s string) bool {
	ip := net.ParseIP(s)
	return ip != nil && ip.To4() != nil && ip.IsPrivate()
}

// scrollHold is how long the timeline stays scrolled back after the last tap or
// swipe (60 seconds, owner decision 2026-12-04; it was 3 minutes).
const scrollHold = 60 * time.Second

func (f *Feature) posts() []core.Post {
	f.mu.RLock()
	tl, sample := f.timeline, f.sample
	f.mu.RUnlock()
	if tl != nil {
		if posts := tl.Posts(); len(posts) > 0 {
			return posts
		}
	}
	return sample
}

// Scroll moves the timeline by one post: -1 newer, +1 older. VOICE has no
// timeline, so its taps there do nothing.
func (f *Feature) Scroll(dir int) {
	posts := f.posts()
	now := time.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.mode == core.ModeVoice {
		return
	}
	at := 0
	if now.Sub(f.scrolledAt) < scrollHold {
		at = core.ScrollIndex(posts, f.scrollID, f.scroll)
	}
	f.scroll = min(max(at+dir, 0), max(len(posts)-1, 0))
	f.scrollID = ""
	if f.scroll > 0 {
		f.scrollID = posts[f.scroll].ID
	}
	f.scrolledAt = now
}

// TapWake switches the wake word when a tap on the tab on screen is on its switch.
func (f *Feature) TapWake(x, y int) bool {
	f.mu.RLock()
	mode := f.mode
	f.mu.RUnlock()
	if !core.WakeToggleAt(mode, x, y) {
		return false
	}
	f.ToggleWake()
	return true
}

// Swipe scrolls by one post when a vertical swipe starts on the timeline of the
// tab on screen, and reports whether it did. Finger up shows older posts (+1),
// down newer (-1), as a list moves under the finger. Phase 3A.
func (f *Feature) Swipe(x, y, dir int) bool {
	f.mu.RLock()
	mode := f.mode
	f.mu.RUnlock()
	if !core.TimelineAt(mode, x, y) {
		return false
	}
	f.Scroll(dir)
	return true
}

// autoRefresh runs at a snapshot slot and logs the outcome once, without data.
func (f *Feature) autoRefresh(slot time.Time) {
	f.mu.RLock()
	st := f.store
	f.mu.RUnlock()
	label := slot.In(core.JST).Format("01/02 15:04")
	if st == nil {
		return
	}
	slog.Info("yzrs auto refresh started", "slot", label)
	if !f.Refresh() {
		slog.Info("yzrs auto refresh skipped", "slot", label, "reason", "busy")
		return
	}
	go func() {
		for deadline := time.Now().Add(70 * time.Second); time.Now().Before(deadline); time.Sleep(time.Second) {
			if s := st.RefreshStatus(); s != "更新中" {
				slog.Info("yzrs auto refresh finished", "slot", label, "result", s, "vault", st.View(time.Now()).Status)
				return
			}
		}
		slog.Info("yzrs auto refresh finished", "slot", label, "result", "timeout")
	}()
}

func (f *Feature) Refresh() bool {
	f.mu.RLock()
	st, p, ctx := f.store, f.ptt, f.ctx
	f.mu.RUnlock()
	if st == nil || ctx == nil {
		return false
	}
	var measure func(context.Context) (core.Metrics, error)
	if p != nil {
		measure = p.RequestMetrics
	}
	return st.Refresh(ctx, measure)
}
func (f *Feature) Select(mode int) {
	if mode < 0 || mode >= len(core.Modes) {
		return
	}
	f.mu.Lock()
	f.mode = mode
	f.scroll, f.scrollID = 0, ""
	f.mu.Unlock()
	if mode == core.ModeVoice {
		f.EnsureVoice()
	}
}
func (f *Feature) EnsureVoice() {
	f.mu.Lock()
	if f.actionBusy {
		f.mu.Unlock()
		return
	}
	cfg := f.cfg
	f.actionBusy = true
	f.actionStatus = "STARTING"
	f.mu.Unlock()
	go func() {
		b := config.Get().Deck.Button(cfg.VoicePage, cfg.VoiceButton)
		status := "UNAVAILABLE"
		// Only a named, configured script on an already paired computer. No shell commands here.
		if cfg.VoicePage >= 0 && cfg.VoiceButton >= 0 && b.Action == config.DeckPCRun && b.Value != "" {
			if deck.Get().Press(cfg.VoicePage, cfg.VoiceButton) == nil {
				status = "START REQUEST SENT"
			}
		}
		f.mu.Lock()
		f.actionStatus = status
		f.actionBusy = false
		f.mu.Unlock()
	}()
}
