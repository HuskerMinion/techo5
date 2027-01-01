// dashcast shows Home Assistant dashboards on TECHO5 screens that are too small to run a browser.
//
// It runs a headless Chrome next to Home Assistant, opens the dashboard a device asks for at that
// device's screen size, and streams what changes to the device as pictures; the device sends back
// where it was touched, and that is replayed on the page. The device only ever decodes a picture and
// draws it, which an Echo can do, where running Home Assistant's frontend itself is beyond it.
//
// Configuration is from the environment:
//
//	HA_URL        Home Assistant's address, as the browser should open it (http://homeassistant:8123)
//	HA_TOKEN      a long-lived access token the browser signs in with
//	DASHCAST_KEY  what a device has to present before it is shown anything
//	LISTEN        where devices connect (default :9555)
//	CHROME        the browser to run (default: found on the PATH, or the headless-shell image's)
//
// and, optionally, DASHCAST_PAGES (pages.go), and DASHCAST_WARM_FOR and DASHCAST_WARM_COUNT, how long
// a screen's parked tab is kept for it and how many are kept (warm.go).
package main

import (
	"context"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))

	cfg := config{
		ha:     strings.TrimRight(os.Getenv("HA_URL"), "/"),
		token:  strings.TrimSpace(os.Getenv("HA_TOKEN")),
		key:    strings.TrimSpace(os.Getenv("DASHCAST_KEY")),
		listen: os.Getenv("LISTEN"),
		chrome: os.Getenv("CHROME"),
		zoom:   validateZoom(strings.TrimSpace(os.Getenv("DASHCAST_ZOOM"))),
	}
	if cfg.listen == "" {
		cfg.listen = ":9555"
	}
	if cfg.ha == "" || cfg.token == "" || cfg.key == "" {
		slog.Error("HA_URL, HA_TOKEN and DASHCAST_KEY all have to be set")
		os.Exit(2)
	}
	pages, err := parsePages(os.Getenv("DASHCAST_PAGES"))
	if err != nil {
		slog.Error("DASHCAST_PAGES: " + err.Error())
		os.Exit(2)
	}
	cfg.pages = pages
	warmFor, warmCount = warmSettings(os.Getenv("DASHCAST_WARM_FOR"), os.Getenv("DASHCAST_WARM_COUNT"))
	if warmFor != warmForDefault || warmCount != warmCountDefault {
		slog.Info("parked dashboards", "kept_for", warmFor, "kept", warmCount)
	}
	for _, p := range pages {
		slog.Info("web page", "name", p.name, "address", logged(p.addr), "refresh", p.refresh)
	}
	// The key is what the encryption is keyed by, and one captured handshake is enough to guess a
	// short one at leisure.
	if len(cfg.key) < minKey {
		slog.Error("DASHCAST_KEY is too short: use at least 16 characters, random ones (README)", "has", len(cfg.key))
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	b, err := newBrowser(ctx, cfg)
	if err != nil {
		slog.Error("starting the browser failed", "err", err)
		os.Exit(1)
	}
	defer b.close()

	g := &guard{cfg: cfg}
	go warnIfAdmin(ctx, cfg) // a question for the log, which starting up does not wait on
	ln, err := net.Listen("tcp", cfg.listen)
	if err != nil {
		slog.Error("listening failed", "addr", cfg.listen, "err", err)
		os.Exit(1)
	}
	slog.Info("dashcast ready", "listen", cfg.listen, "home_assistant", cfg.ha)
	go func() {
		<-ctx.Done()
		ln.Close()
	}()

	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			slog.Warn("accept", "err", err)
			continue
		}
		go serve(ctx, b, g, cfg, c)
	}
}

func validateZoom(input string) string {
	if len(input) < 1 {
		return ""
	}
	unsuffixed, hadPercent := strings.CutSuffix(input, "%")
	zoom, err := strconv.ParseFloat(unsuffixed, 64)
	if err != nil {
		slog.Warn("DASHCAST_ZOOM does not look valid (e.g. 1.3 or 130%); ignoring it", "input", input)
		return ""
	}
	if hadPercent {
		zoom /= 100
	}
	if !(zoom >= 0.1 && zoom <= 10) { // not a number is neither
		slog.Warn("DASHCAST_ZOOM is outside of range 10% to 1000%; ignoring it", "input", input)
		return ""
	}
	// Valid, now pass the exact input into CSS to avoid introducing rounding errors
	return input
}

// minKey is the shortest DASHCAST_KEY accepted.
const minKey = 16

type config struct {
	ha, token, key, listen, chrome, zoom string

	// pages is the web pages a device may be shown besides the dashboards (pages.go).
	pages []webPage
}
