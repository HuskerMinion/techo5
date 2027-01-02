package setup

import (
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

func TestDrawerEditor(t *testing.T) {
	t.Cleanup(config.UseWithRestore(filepath.Join(t.TempDir(), "state.json")))
	SetScreen(&ScreenChoices{})
	t.Cleanup(func() { SetScreen(nil) })
	w := httptest.NewRecorder()
	drawerSection(w, "tok")
	if w.Body.Len() != 0 || saveDrawer(form(url.Values{})) == "" {
		t.Fatal("drawer editor available on a screen without a drawer")
	}

	notified := 0
	SetScreen(&ScreenChoices{DrawerTabsChanged: func() { notified++ }})
	w = httptest.NewRecorder()
	drawerSection(w, "tok")
	body := w.Body.String()
	if !hasScreen {
		if body != "" || saveDrawer(form(url.Values{"drawer_reset": {"yes"}})) == "" {
			t.Fatal("drawer settings available on a device with no screen")
		}
		return
	}
	for _, want := range []string{`id="sec-drawer"`, `name="what" value="drawer"`, `name="drawer_order" value="cameras"`,
		`name="drawer_tab" value="radio" style="width:auto" checked`, `value="up:cameras" class="quiet swipe-up" aria-label="Move Cameras up" disabled`,
		`value="down:addons" class="quiet swipe-down" aria-label="Move Add-ons down" disabled`, `name="drawer_reset" value="yes"`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if got := formTab("drawer"); got != "screen" {
		t.Errorf("save returns to %q, want screen", got)
	}

	// The owner's exact example: Radio and Announce first, with Cameras and Call unchecked.
	v := url.Values{"drawer_order": {"radio", "announce", "cameras", "call", "todo", "addons"}, "drawer_tab": {"radio", "announce", "todo", "addons"}}
	if problem := saveDrawer(form(v)); problem != "" {
		t.Fatal(problem)
	}
	assertSaved := func(order, exclude []string, updates int) {
		t.Helper()
		sc := config.Get().Screen
		if !slices.Equal(sc.DrawerOrder, order) || !slices.Equal(sc.DrawerExclude, exclude) || notified != updates {
			t.Fatalf("order=%v exclude=%v updates=%d", sc.DrawerOrder, sc.DrawerExclude, notified)
		}
	}
	assertSaved(v["drawer_order"], []string{"cameras", "call"}, 1)
	w = httptest.NewRecorder()
	drawerSection(w, "tok")
	body = w.Body.String()
	for _, key := range []string{"cameras", "call"} {
		if strings.Contains(body, `name="drawer_tab" value="`+key+`" style="width:auto" checked`) {
			t.Errorf("hidden tab %q is still checked", key)
		}
	}
	if strings.Index(body, `name="drawer_order" value="radio"`) > strings.Index(body, `name="drawer_order" value="announce"`) {
		t.Error("radio not first")
	}
	// The no-JavaScript move buttons save the same adjacent swap as the script performs.
	v.Set("drawer_move", "down:radio")
	if problem := saveDrawer(form(v)); problem != "" {
		t.Fatal(problem)
	}
	wantOrder := []string{"announce", "radio", "cameras", "call", "todo", "addons"}
	assertSaved(wantOrder, []string{"cameras", "call"}, 2)
	v.Del("drawer_move")
	v.Del("drawer_tab")
	if problem := saveDrawer(form(v)); problem != tr("web_drawer_empty") {
		t.Fatalf("all hidden: %q", problem)
	}
	assertSaved(wantOrder, []string{"cameras", "call"}, 2)
	if problem := saveDrawer(form(url.Values{})); problem == "" {
		t.Fatal("missing form accepted")
	}
	assertSaved(wantOrder, []string{"cameras", "call"}, 2)
	if problem := saveDrawer(form(url.Values{"drawer_reset": {"yes"}})); problem != "" {
		t.Fatal(problem)
	}
	assertSaved(nil, nil, 3)
}

// Exercise the real authenticated setup endpoint, including the redirect back to the drawer card.
func TestDrawerEditorSetupRoundTrip(t *testing.T) {
	if !hasScreen {
		t.Skip("the setup page has no Screen tab")
	}
	f, c := in(t)
	notified := 0
	SetScreen(&ScreenChoices{Styles: []string{"Classic"}, Current: func() int { return 0 }, Choose: func(int) {}, DrawerTabsChanged: func() { notified++ }})
	t.Cleanup(func() { SetScreen(nil) })
	body := get(f, "/setup?tab=screen&open=drawer", c).Body.String()
	if !strings.Contains(body, `<details class="card" id="sec-drawer" open>`) || !strings.Contains(body, `name="drawer_order" value="radio"`) {
		t.Fatal("the drawer editor is not on the Screen tab")
	}
	to := post(t, f, c, url.Values{"what": {"drawer"},
		"drawer_order": {"radio", "announce", "cameras", "call", "todo", "addons"},
		"drawer_tab":   {"radio", "announce", "todo", "addons"}})
	if to.Query().Get("tab") != "screen" || to.Query().Get("problem") != "" || to.Fragment != "sec-drawer" || notified != 1 {
		t.Fatalf("drawer save redirected to %s, notified %d times", to, notified)
	}
	body = get(f, to.RequestURI(), c).Body.String()
	if !strings.Contains(body, `<details class="card" id="sec-drawer" open>`) ||
		!strings.Contains(body, `name="drawer_tab" value="radio" style="width:auto" checked`) ||
		strings.Contains(body, `name="drawer_tab" value="cameras" style="width:auto" checked`) {
		t.Fatal("saved drawer selection did not come back on the actual setup page")
	}
}
