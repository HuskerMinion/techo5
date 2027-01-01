package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

var browserRequired = os.Getenv("DASHCAST_REQUIRE_BROWSER") != ""

func noBrowser(t *testing.T, why string, args ...any) {
	t.Helper()
	if browserRequired {
		t.Fatalf(why, args...)
	}
	t.Skipf(why, args...)
}

// A tab opens in the browser started for it. The first device's connection panicked in chromedp
// ("WithBrowserOption can only be used when allocating a new browser") because open handed the tab a
// browser option (techo5#26); nothing ran a real browser, so no test saw it. This one does.
//
// Where there is no browser - a PC without Chrome - it is skipped, unless DASHCAST_REQUIRE_BROWSER
// is set: the image build runs it inside the image with that set, so the browser dashcast ships
// failing to start is a failure there, never a skip.
func TestOpenATabInTheRunningBrowser(t *testing.T) {
	if chromePath("") == "" {
		noBrowser(t, "no Chrome or headless-shell to run")
	}
	ha := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<!doctype html><title>dashboard</title><p>a dashboard"))
	}))
	defer ha.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	b, err := newBrowser(ctx, config{ha: ha.URL})
	if err != nil {
		noBrowser(t, "the browser did not start: %v", err)
	}
	defer b.close()

	for i, kiosk := range []bool{false, true} { // a second tab too: every device gets one
		tab, closeTab, err := b.open(ctx, "/lovelace/0", 480, 480, "", map[string]bool{"lovelace": true}, kiosk)
		if err != nil {
			t.Fatalf("tab %d: %v", i+1, err)
		}
		if tab == nil {
			t.Fatalf("tab %d: no tab", i+1)
		}
		// The script put in before the page ran, whole: a mistake anywhere in it, the kiosk part
		// included, stops all of it, and the history guard is its last word before kiosk's.
		var guarded bool
		if err := chromedp.Run(tab, chromedp.Evaluate(`history.pushState.toString().includes("ok(url)")`, &guarded)); err != nil {
			t.Fatalf("tab %d: %v", i+1, err)
		}
		if !guarded {
			t.Errorf("tab %d (kiosk %v): the script put in before the page did not run", i+1, kiosk)
		}
		// With kiosk, a dashboard's root has the header hidden from the moment it makes its shadow
		// root, before it draws (techo5-spot#12); without, it is left alone.
		var dressed bool
		if err := chromedp.Run(tab, chromedp.Evaluate(`!!document.createElement("hui-root").attachShadow({mode: "open"}).getElementById("techo5-kiosk")`, &dressed)); err != nil {
			t.Fatalf("tab %d: %v", i+1, err)
		}
		if dressed != kiosk {
			t.Errorf("tab %d (kiosk %v): header hidden as the shadow root is made: %v", i+1, kiosk, dressed)
		}
		closeTab()
	}
}

// The top bar is hidden only for a screen that asks, and asking changes nothing else.
func TestKioskIsOnlyWhereAsked(t *testing.T) {
	plain := initScript([]byte(`"http://ha"`), []byte(`"{}"`), []byte(`["lovelace"]`), false)
	kiosk := initScript([]byte(`"http://ha"`), []byte(`"{}"`), []byte(`["lovelace"]`), true)
	if strings.Contains(plain, "techo5-kiosk") {
		t.Error("a screen that did not ask has its header hidden")
	}
	if !strings.Contains(kiosk, "techo5-kiosk") || strings.Replace(kiosk, kioskScript, "", 1) != plain {
		t.Error("kiosk is not the plain script with the header hidden after it")
	}
}

func TestValidateZoom(t *testing.T) {
	invalidExamples := []string{"garbage", "120%%", "10.01", "0.09", "1001%", "9%", "NaN"}
	for _, invalid := range invalidExamples {
		if len(validateZoom(invalid)) > 0 {
			t.Errorf("should not accept %s", invalid)
		}
	}
	validExamples := []string{"10%", "100%", "120%", "123.4%", "1000%", "0.1", "1", "1.0", "1.2345678901234567890123456789", "10"}
	for _, valid := range validExamples {
		if validateZoom(valid) != valid {
			t.Errorf("should accept %s and return it unchanged", valid)
		}
	}
}

func TestZoomNotAppliedWithinIFrames(t *testing.T) {
	if chromePath("") == "" {
		noBrowser(t, "no Chrome or headless-shell to run")
	}
	ha := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/lovelace/iframe" {
			_, _ = w.Write([]byte(`<!doctype html><title>framed</title><p>frame content`))
		} else {
			_, _ = w.Write([]byte(`<!doctype html><title>dashboard with frame</title><iframe src="/lovelace/iframe"></iframe>`))
		}
	}))
	defer ha.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	b, err := newBrowser(ctx, config{ha: ha.URL})
	if err != nil {
		noBrowser(t, "the browser did not start: %v", err)
	}
	defer b.close()

	tab, closeTab, err := b.open(ctx, "/lovelace/0", 480, 480, "1.2", map[string]bool{"lovelace": true}, false)
	if err != nil {
		t.Fatalf("error opening tab: %v", err)
	}
	if tab == nil {
		t.Fatal("no tab")
	}

	var got struct {
		TopZoom   string `json:"topZoom"`
		FrameZoom string `json:"frameZoom"`
	}
	if err := chromedp.Run(tab, chromedp.Evaluate(
		`({topZoom: document.documentElement.style.zoom,
					 frameZoom: document.querySelector('iframe').contentWindow.document.documentElement.style.zoom})`, &got)); err != nil {
		t.Fatal(err)
	}
	if got.TopZoom != "1.2" || got.FrameZoom != "" {
		t.Errorf("zoom styles not as expected: %+v", got)
	}
	closeTab()
}
