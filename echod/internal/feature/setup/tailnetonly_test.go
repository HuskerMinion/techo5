package setup

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
)

// tailnetOnlyTest is a page, this house on 192.0.2.0/24, Tailscale up with this device's own tailnet
// address, and the web port's question of the setting wired to the config as wireRemote does.
func tailnetOnlyTest(t *testing.T, up bool) *Feature {
	t.Helper()
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	f, _ := remoteTest(t)
	wr, ws, wu, wa, wg := web.RemoteSetup, web.SetupTailnetOnly, web.TailscaleUp, web.TailnetAddrs, web.Guarded
	t.Cleanup(func() {
		web.RemoteSetup, web.SetupTailnetOnly, web.TailscaleUp, web.TailnetAddrs, web.Guarded = wr, ws, wu, wa, wg
	})
	web.Guarded = func(netip.Addr) bool { return true }
	f.wireRemote()
	web.TailscaleUp = func() bool { return up }
	web.TailnetAddrs = func() []netip.Addr { return []netip.Addr{netip.MustParseAddr("100.64.0.9")} }
	return f
}

// Off by default, and a switch with the device's own place in the config.
func TestTailnetOnlyIsOffByDefaultAndKept(t *testing.T) {
	f := tailnetOnlyTest(t, true)
	if config.Get().SetupPage.TailnetOnly || web.TailnetOnlyActive() || f.Remote() {
		t.Fatal("on by default")
	}
	f.Open()
	if f.Remote() {
		t.Error("an open page is reachable from away with the setting off")
	}
	if err := f.SetTailnetOnly(true); err != nil || !config.Get().SetupPage.TailnetOnly {
		t.Fatalf("not kept: %v", err)
	}
	if !f.tailnetOnly.Get() {
		t.Error("the switch did not follow")
	}
	f.Restore(config.Get())
	if !f.tailnetOnly.Get() {
		t.Error("restore lost it")
	}
}

// On, every opening is a Remote setup one: the tailnet reaches the page while it is open and not when it
// is closed, with no Remote setup switch.
func TestTailnetOnlyOpensEveryPageAsRemoteSetupDoes(t *testing.T) {
	f := tailnetOnlyTest(t, true)
	if err := f.SetTailnetOnly(true); err != nil {
		t.Fatal(err)
	}
	if f.Remote() {
		t.Error("reachable with the page closed")
	}
	f.Open()
	if !f.Remote() {
		t.Fatal("not reachable with the page open")
	}
	f.Close()
	f.Open()
	if !f.Remote() {
		t.Error("a second opening is not reachable")
	}
	// The same Let in step: a browser asking from away is let in by a press, and by Home Assistant.
	c := askFrom(t, f, "100.64.0.2:5000")
	if !f.letInFromHA() || !letIn(f, c) {
		t.Error("Home Assistant did not let in a browser from away")
	}
	// Off again: nothing from away is let through, and the session goes.
	if err := f.SetTailnetOnly(false); err != nil {
		t.Fatal(err)
	}
	if f.Remote() {
		t.Error("still reachable from away with the setting off")
	}
	if letIn(f, c) {
		t.Error("the browser let in over the tailnet kept its session")
	}
}

// No lockout: with no tailnet connected the setting does nothing and the page is the home network's.
func TestTailnetOnlyWithNoTailnetDoesNothing(t *testing.T) {
	f := tailnetOnlyTest(t, false)
	if err := f.SetTailnetOnly(true); err != nil {
		t.Fatal(err)
	}
	f.Open()
	if f.Remote() || web.TailnetOnlyActive() {
		t.Fatal("active with no tailnet")
	}
	c := askFrom(t, f, "192.0.2.20:5000")
	f.Answer(true)
	if !letIn(f, c) {
		t.Error("the home network was locked out with no tailnet")
	}
	r := httptest.NewRequest(http.MethodGet, "/setup", nil)
	r.RemoteAddr = "192.0.2.20:5000"
	r.AddCookie(c)
	w := httptest.NewRecorder()
	f.serve(w, r)
	if w.Code != http.StatusOK {
		t.Errorf("setup page for the home: %d", w.Code)
	}
}

// Turning it off while Remote setup is on does not turn Remote setup off.
func TestTailnetOnlyOffLeavesRemoteSetup(t *testing.T) {
	f := tailnetOnlyTest(t, true)
	f.setRemote(true)
	if err := f.SetTailnetOnly(false); err != nil {
		t.Fatal(err)
	}
	if !f.Remote() {
		t.Error("Remote setup went off with the other switch")
	}
}

// Remote setup turned off while the page is kept to the tailnet does not let go of the browsers let in
// over it: the tailnet still reaches the page. Turning the setting off then does.
func TestRemoteSetupOffKeepsTheTailnetsBrowsersWhileTailnetOnly(t *testing.T) {
	f := tailnetOnlyTest(t, true)
	if err := f.SetTailnetOnly(true); err != nil {
		t.Fatal(err)
	}
	f.setRemote(true)
	away := askFrom(t, f, "100.64.0.2:5000")
	if !f.letInFromHA() || !letIn(f, away) {
		t.Fatal("the browser from away should be in")
	}
	f.setRemote(false)
	if !f.Remote() || !letIn(f, away) {
		t.Error("Remote setup off let go of a browser the tailnet-only page still admits")
	}
	if err := f.SetTailnetOnly(false); err != nil {
		t.Fatal(err)
	}
	if letIn(f, away) {
		t.Error("the browser from away outlived both")
	}
}
