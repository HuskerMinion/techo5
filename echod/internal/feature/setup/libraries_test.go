//go:build !panel

package setup

import (
	"context"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/feature/libraries"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

type recordingConnector struct {
	inner *libraries.DirConnector
	mu    sync.Mutex
	last  libraries.Library
}

func (c *recordingConnector) Connect(ctx context.Context, lib libraries.Library) (libraries.Share, error) {
	c.mu.Lock()
	c.last = lib
	c.mu.Unlock()
	return c.inner.Connect(ctx, lib)
}

func (c *recordingConnector) lastLib() libraries.Library {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last
}

type libraryTestEnv struct {
	mgr      *libraries.Manager
	conn     *recordingConnector
	shareDir string
}

func setupTestLibraries(t *testing.T) *libraryTestEnv {
	t.Helper()
	shareDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(shareDir, "roms"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shareDir, "roms", "game.rom"), make([]byte, 8192), 0o644); err != nil {
		t.Fatal(err)
	}
	conn := &recordingConnector{
		inner: &libraries.DirConnector{
			Shares: map[string]string{"games": shareDir},
		},
	}
	mgr, err := libraries.New(libraries.Options{
		ConfigPath: filepath.Join(t.TempDir(), "libraries.json"),
		CacheDir:   filepath.Join(t.TempDir(), "cache"),
		Connector:  conn,
		FreeSpace:  func(string) (int64, error) { return 2 << 30, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mgr.Close() })

	oldHere := librariesHere
	oldMgr := librariesManager
	oldFree := dataFreeBytes
	oldUses := addonLibraryUses
	oldNames := addonDisplayNames
	t.Cleanup(func() {
		librariesHere = oldHere
		librariesManager = oldMgr
		dataFreeBytes = oldFree
		addonLibraryUses = oldUses
		addonDisplayNames = oldNames
	})

	librariesHere = func() bool { return true }
	librariesManager = func() *libraries.Manager { return mgr }
	dataFreeBytes = func() (int64, error) { return 1 << 30, nil }
	addonLibraryUses = func(string) ([]addonapi.LibraryUse, bool) { return nil, false }
	addonDisplayNames = func() map[string]string { return map[string]string{"techo5-games": "Games"} }

	return &libraryTestEnv{mgr: mgr, conn: conn, shareDir: shareDir}
}

// The Libraries section is hidden where there is no screen (Dots, Panel), and its forms refuse
// changes there.
func TestLibrariesSectionHiddenWithoutScreen(t *testing.T) {
	setupTestLibraries(t)
	librariesHere = func() bool { return false }
	addonLibraryUses = func(id string) ([]addonapi.LibraryUse, bool) {
		if id == "techo5-games" {
			return []addonapi.LibraryUse{{ID: "roms", For: "Your game collection"}}, true
		}
		return nil, false
	}

	f, c := in(t)
	sys := get(f, "/setup?tab=system", c).Body.String()
	if strings.Contains(sys, `id="sec-libraries"`) || strings.Contains(sys, `value="library-add"`) {
		t.Error("the Libraries section was drawn on a device without a screen")
	}

	to := post(t, f, c, url.Values{
		"what":  {"library-add"},
		"name":  {"NAS games"},
		"share": {`\\198.51.100.10\games`},
	})
	if to.Query().Get("problem") == "" {
		t.Error("library-add succeeded on a device without a screen")
	}

	w := httptest.NewRecorder()
	addonLibraries(w, "tok", addons.Status{ID: "techo5-games", Name: "Games"})
	if w.Body.Len() != 0 {
		t.Errorf("addonLibraries rendered on a device without a screen: %q", w.Body.String())
	}
}

// A failing share test on Add shows the plain-words error in the Libraries card, keeps what was
// typed in the refill stash, and never puts the password in the redirect or the page.
func TestLibrariesAddFailingTestShowsErrorAndNoPassword(t *testing.T) {
	env := setupTestLibraries(t)
	f, c := in(t)

	const secret = "walnut-failed-lib-pass"
	to := post(t, f, c, url.Values{
		"what":     {"library-add"},
		"name":     {"NAS games"},
		"share":    {`\\198.51.100.10\missing`},
		"folder":   {"roms"},
		"user":     {"player"},
		"password": {secret},
	})
	if to.Query().Get("at") != "libraries" || to.Fragment != "sec-libraries" {
		t.Fatalf("failed add redirected to %s", to)
	}
	if !strings.Contains(to.Query().Get("problem"), "missing") {
		t.Errorf("problem = %q, want plain-words error naming missing share", to.Query().Get("problem"))
	}
	if strings.Contains(to.String(), secret) {
		t.Error("the password appeared in the redirect address")
	}
	if len(env.mgr.Views()) != 0 {
		t.Error("a library whose test failed was saved")
	}

	page := get(f, to.RequestURI(), c).Body.String()
	if strings.Contains(page, secret) {
		t.Error("the password appeared in the page after a failed test")
	}
	if !strings.Contains(page, `<details class="card" id="sec-libraries" open>`) {
		t.Error("the Libraries card was not drawn open after a failed add")
	}
	if !strings.Contains(page, `class="banner bad" role="alert"`) || !strings.Contains(page, "missing") {
		t.Error("the error banner did not show the share test error")
	}
	refill := refillOf(t, page)
	if refill == nil || refill["what"] != "library-add" {
		t.Fatalf("missing refill stash: %v", refill)
	}
	fields, _ := refill["fields"].(map[string]any)
	for k, want := range map[string]string{
		"name":   "NAS games",
		"share":  `\\198.51.100.10\missing`,
		"folder": "roms",
		"user":   "player",
	} {
		vals, _ := fields[k].([]any)
		if len(vals) != 1 || vals[0] != want {
			t.Errorf("refill[%q] = %v, want %q", k, vals, want)
		}
	}
	if _, leaked := fields["password"]; leaked {
		t.Error("the password was kept in the refill stash")
	}
}

// Add, edit (with blank password keeping the saved password, and never echoing any password into
// the page), and remove (requiring confirmation and naming the add-ons that will lose it).
func TestLibrariesAddEditRemoveAndPasswordKept(t *testing.T) {
	env := setupTestLibraries(t)
	f, c := in(t)

	const savedPass = "walnut-kept-lib-pass"
	to := post(t, f, c, url.Values{
		"what":     {"library-add"},
		"name":     {"NAS games"},
		"share":    {"smb://198.51.100.10/games"},
		"folder":   {"roms"},
		"user":     {"player"},
		"password": {savedPass},
	})
	if to.Query().Get("problem") != "" || to.Query().Get("saved") != "1" || to.Query().Get("at") != "libraries" {
		t.Fatalf("add redirected to %s", to)
	}
	views := env.mgr.Views()
	if len(views) != 1 || views[0].Name != "NAS games" || !views[0].HasPassword {
		t.Fatalf("views after add: %+v", views)
	}
	libID := views[0].ID

	// Assign an add-on so we also verify the library card and Remove confirm name it.
	if err := env.mgr.Assign("techo5-games", "roms", libID, ""); err != nil {
		t.Fatal(err)
	}

	page := get(f, "/setup?tab=system&open=libraries", c).Body.String()
	if strings.Contains(page, savedPass) {
		t.Fatal("the saved password appeared in the page")
	}
	for _, want := range []string{
		"NAS games",
		`\\198.51.100.10\games\roms`,
		"Reachable at the last look",
		"Used by: Games.",
		"Removing this library takes its folders away from: Games.",
		tr(secretSaved),
		`type="password" value="" autocomplete="new-password"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}

	// Edit with a blank password keeps the saved password and uses it for the share test.
	to = post(t, f, c, url.Values{
		"what":     {"library-edit"},
		"id":       {libID},
		"name":     {"Arcade"},
		"share":    {`\\198.51.100.10\games`},
		"folder":   {"roms"},
		"user":     {"player"},
		"password": {""},
	})
	if to.Query().Get("problem") != "" || to.Query().Get("saved") != "1" {
		t.Fatalf("edit with blank password redirected to %s", to)
	}
	if got := env.conn.lastLib().Password; got != savedPass {
		t.Errorf("edit with blank password sent %q to connector, want kept password", got)
	}
	views = env.mgr.Views()
	if len(views) != 1 || views[0].Name != "Arcade" || !views[0].HasPassword {
		t.Fatalf("views after edit: %+v", views)
	}
	page = get(f, "/setup?tab=system&open=libraries", c).Body.String()
	if strings.Contains(page, savedPass) {
		t.Fatal("the saved password appeared in the page after edit")
	}

	// Remove without confirmation is refused.
	to = post(t, f, c, url.Values{"what": {"library-remove"}, "id": {libID}})
	if to.Query().Get("problem") == "" || len(env.mgr.Views()) != 1 {
		t.Fatalf("remove without confirm: to=%s views=%d", to, len(env.mgr.Views()))
	}

	// Remove with confirmation deletes the library and its add-on assignments.
	to = post(t, f, c, url.Values{"what": {"library-remove"}, "id": {libID}, "understood": {"yes"}})
	if to.Query().Get("problem") != "" || to.Query().Get("saved") != "removed" {
		t.Fatalf("remove with confirm redirected to %s", to)
	}
	if len(env.mgr.Views()) != 0 {
		t.Errorf("library remained after removal: %+v", env.mgr.Views())
	}
	if _, assigned := env.mgr.Assignment("techo5-games", "roms"); assigned {
		t.Error("add-on assignment remained after library removal")
	}
}

// An installed add-on with library.read shows each use on its card, points to Libraries when none
// exist, assigns valid folders, refuses invalid folders, and unassigns when None is chosen.
func TestAddonLibrariesAssignAndRefuseInvalidFolder(t *testing.T) {
	env := setupTestLibraries(t)
	addonLibraryUses = func(id string) ([]addonapi.LibraryUse, bool) {
		if id == "techo5-games" {
			return []addonapi.LibraryUse{
				{ID: "roms", For: "Your <games> & roms"},
			}, true
		}
		return nil, false
	}

	// With no libraries yet, the card says so and points to the Libraries section.
	w := httptest.NewRecorder()
	addonLibraries(w, "tok", addons.Status{ID: "techo5-games", Name: "Games"})
	emptyCard := w.Body.String()
	if !strings.Contains(emptyCard, "No libraries are added yet.") || !strings.Contains(emptyCard, "#sec-libraries") {
		t.Errorf("no-libraries card: %s", emptyCard)
	}

	view, err := env.mgr.Add(context.Background(), libraries.Library{
		Name: "NAS games", Host: "198.51.100.10", Share: "games",
	})
	if err != nil {
		t.Fatal(err)
	}

	// With a library added, the card shows the escaped description, the library select, and folder.
	w = httptest.NewRecorder()
	addonLibraries(w, "tok", addons.Status{ID: "techo5-games", Name: "Games"})
	card := w.Body.String()
	for _, want := range []string{
		`value="addon-library"`,
		`name="id" value="techo5-games"`,
		`name="use" value="roms"`,
		"Your &lt;games&gt; &amp; roms",
		`<option value="" selected>None</option>`,
		`<option value="` + view.ID + `">NAS games</option>`,
	} {
		if !strings.Contains(card, want) {
			t.Errorf("card lacks %q:\n%s", want, card)
		}
	}

	f, c := in(t)

	// Invalid folders are refused by addonapi.ValidLibraryPath.
	for _, bad := range []string{"../escape", "/abs", `sub\dir`, "name:stream", "a//b", "."} {
		to := post(t, f, c, url.Values{
			"what":    {"addon-library"},
			"id":      {"techo5-games"},
			"use":     {"roms"},
			"library": {view.ID},
			"folder":  {bad},
		})
		if to.Query().Get("problem") == "" || to.Query().Get("at") != "addons" {
			t.Errorf("invalid folder %q was not refused: %s", bad, to)
		}
		if _, ok := env.mgr.Assignment("techo5-games", "roms"); ok {
			t.Errorf("invalid folder %q created an assignment", bad)
		}
	}

	// Assigning a valid folder succeeds and comes back to the Add-ons card.
	to := post(t, f, c, url.Values{
		"what":    {"addon-library"},
		"id":      {"techo5-games"},
		"use":     {"roms"},
		"library": {view.ID},
		"folder":  {"roms"},
	})
	if to.Query().Get("problem") != "" || to.Query().Get("saved") != "1" || to.Query().Get("at") != "addons" {
		t.Fatalf("assign redirected to %s", to)
	}
	got, ok := env.mgr.Assignment("techo5-games", "roms")
	if !ok || got.LibraryID != view.ID || got.Folder != "roms" {
		t.Fatalf("assignment = (%+v, %t)", got, ok)
	}

	// Re-rendering the card shows the saved selection and folder.
	w = httptest.NewRecorder()
	addonLibraries(w, "tok", addons.Status{ID: "techo5-games", Name: "Games"})
	card = w.Body.String()
	if !strings.Contains(card, `<option value="`+view.ID+`" selected>NAS games</option>`) ||
		!strings.Contains(card, `name="folder" value="roms"`) {
		t.Errorf("card did not reflect saved assignment:\n%s", card)
	}

	// Choosing None unassigns the use.
	to = post(t, f, c, url.Values{
		"what":    {"addon-library"},
		"id":      {"techo5-games"},
		"use":     {"roms"},
		"library": {""},
	})
	if to.Query().Get("problem") != "" || to.Query().Get("saved") != "1" {
		t.Fatalf("unassign redirected to %s", to)
	}
	if _, ok := env.mgr.Assignment("techo5-games", "roms"); ok {
		t.Error("assignment remained after choosing None")
	}
}

// The Storage block reports /data free space, cache usage, and bytes written today, and Free up
// space empties the cache only after confirmation.
func TestLibrariesStorageAndFreeUpSpace(t *testing.T) {
	env := setupTestLibraries(t)
	view, err := env.mgr.Add(context.Background(), libraries.Library{
		Name: "NAS games", Host: "198.51.100.10", Share: "games",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.mgr.Assign("techo5-games", "roms", view.ID, "roms"); err != nil {
		t.Fatal(err)
	}
	lf, err := env.mgr.Open(context.Background(), "techo5-games", "roms", "game.rom", true)
	if err != nil {
		t.Fatal(err)
	}
	_ = lf.Close()
	if env.mgr.BytesUsed() != 8192 || env.mgr.BytesWrittenToday() != 8192 {
		t.Fatalf("cache stats before clear: used=%d written=%d", env.mgr.BytesUsed(), env.mgr.BytesWrittenToday())
	}

	f, c := in(t)
	page := get(f, "/setup?tab=system&open=libraries", c).Body.String()
	for _, want := range []string{
		"Free space on /data: 1.0 GB.",
		"Library cache: 8 kB used",
		"Written by the cache today: 8 kB.",
		`value="library-clear"`,
		"Free up space",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("storage block lacks %q", want)
		}
	}

	// Refused without confirmation.
	to := post(t, f, c, url.Values{"what": {"library-clear"}})
	if to.Query().Get("problem") == "" || env.mgr.BytesUsed() != 8192 {
		t.Fatalf("clear without confirm: to=%s used=%d", to, env.mgr.BytesUsed())
	}

	// Confirmed Free up space empties the cache.
	to = post(t, f, c, url.Values{"what": {"library-clear"}, "understood": {"yes"}})
	if to.Query().Get("problem") != "" || to.Query().Get("saved") != "freed" || to.Query().Get("at") != "libraries" {
		t.Fatalf("clear with confirm redirected to %s", to)
	}
	if env.mgr.BytesUsed() != 0 {
		t.Errorf("BytesUsed after clear = %d, want 0", env.mgr.BytesUsed())
	}
	after := get(f, to.RequestURI(), c).Body.String()
	if !strings.Contains(after, "Library cache cleared.") || !strings.Contains(after, "Library cache: 0 B used") {
		t.Errorf("page after clear did not show cleared banner and 0 B used")
	}
}

// Every library form comes back to its own card on System.
func TestLibraryFormsComeBackToTheirCards(t *testing.T) {
	for what, sec := range map[string]string{
		"library-add":    "libraries",
		"library-edit":   "libraries",
		"library-remove": "libraries",
		"library-clear":  "libraries",
		"library-limit":  "libraries",
		"addon-library":  "addons",
	} {
		if sectionOf(what) != sec || tabFor[what] != "system" {
			t.Errorf("%s comes back to %s on %s", what, sectionOf(what), tabFor[what])
		}
		if _, ok := saves[what]; !ok {
			t.Errorf("%s has no save handler", what)
		}
	}
}

// The daily limit for keeping files is chosen on the Storage block from the offered limits only, is
// kept across a restart, and a limit above the default says what it costs the flash.
func TestLibrariesDailyLimit(t *testing.T) {
	env := setupTestLibraries(t)
	f, c := in(t)
	page := get(f, "/setup?tab=system&open=libraries", c).Body.String()
	for _, want := range []string{`value="library-limit"`, `<option value="256" selected>256 MB (default)</option>`, `<option value="4096">4 GB</option>`} {
		if !strings.Contains(page, want) {
			t.Errorf("storage block lacks %q", want)
		}
	}
	if strings.Contains(page, "wears the built-in storage faster") {
		t.Error("the default limit shows the warning")
	}

	if to := post(t, f, c, url.Values{"what": {"library-limit"}, "limit": {"999"}}); to.Query().Get("problem") == "" {
		t.Fatalf("a limit not offered was taken: %s", to)
	}
	to := post(t, f, c, url.Values{"what": {"library-limit"}, "limit": {"1024"}})
	if to.Query().Get("problem") != "" || to.Query().Get("at") != "libraries" {
		t.Fatalf("1 GB redirected to %s", to)
	}
	if got := env.mgr.DailyLimitMB(); got != 1024 {
		t.Fatalf("DailyLimitMB = %d, want 1024", got)
	}
	if got := env.mgr.CacheStats().DailyLimit; got != 1024<<20 {
		t.Fatalf("cache budget = %d, want 1 GB", got)
	}
	after := get(f, "/setup?tab=system&open=libraries", c).Body.String()
	if !strings.Contains(after, `<option value="1024" selected>1 GB</option>`) || !strings.Contains(after, "wears the built-in storage faster") {
		t.Error("page after choosing 1 GB does not show it chosen with the warning")
	}
}
