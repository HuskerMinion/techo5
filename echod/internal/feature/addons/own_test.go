package addons

import (
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/internal/update"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// ownStream is a stream that carries nothing, for the Panel's shape of the API grant: the supervisor
// hands the stream to Serve, and what the test checks is that it wired one with the grant.
type ownStream struct{}

func (ownStream) Read([]byte) (int, error)    { return 0, io.EOF }
func (ownStream) Write(p []byte) (int, error) { return len(p), nil }
func (ownStream) Close() error                { return nil }

// ownHost stands for wherever the owner keeps the entry of an add-on of their own: entries by address,
// and a count of what was fetched through the rules for such an add-on rather than the catalog's.
type ownHost struct {
	mu        sync.Mutex
	entries   map[string][]byte
	fetched   []string
	downloads int
	// listed is that the catalog has come to list "mine" too, whose files are then its to fetch.
	listed bool
}

const ownURL = "https://example.net/mine/entry.json"

// ownRig is a running supervisor with a catalog that lists one add-on, and a host for own entries.
func ownRig(t *testing.T) (*rig, *ownHost) {
	t.Helper()
	r := newRig(t)
	r.serve(catalog.Catalog{Format: 1, Serial: 1, Addons: []catalog.Addon{entry("techo5-plex", r.version("techo5-plex", "0.1.0", nil))}})
	h := &ownHost{entries: map[string][]byte{}}
	r.m.ownFetch = func(_ context.Context, url string, max int64) ([]byte, bool, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.fetched = append(h.fetched, url)
		b, ok := h.entries[url]
		if !ok {
			return nil, false, update.ErrNotFound
		}
		if int64(len(b)) > max {
			return nil, false, errors.New("too large")
		}
		// As update.FetchOwn says it: the last hop's scheme, here the address's, with no redirects.
		return b, strings.HasPrefix(url, "http://"), nil
	}
	r.m.ownDownload = func(ctx context.Context, b update.Binary, to string, progress func(float32)) error {
		h.mu.Lock()
		h.downloads++
		h.mu.Unlock()
		return r.assets.download(ctx, b, to, progress)
	}
	// The catalog's own downloads are not to be used for an add-on of the owner's own.
	catalogDownload := r.m.download
	r.m.download = func(ctx context.Context, b update.Binary, to string, progress func(float32)) error {
		h.mu.Lock()
		listed := h.listed
		h.mu.Unlock()
		if strings.Contains(b.URL, "/mine/") && !listed {
			t.Errorf("%s was fetched as a catalog add-on's file is", b.URL)
		}
		return catalogDownload(ctx, b, to, progress)
	}
	r.run()
	return r, h
}

// put serves an entry at ownURL.
func (h *ownHost) put(t *testing.T, a catalog.Addon) {
	t.Helper()
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.entries[ownURL] = b
	h.mu.Unlock()
}

// installOwn looks at the entry at ownURL and installs it with the box ticked.
func installOwn(t *testing.T, r *rig) {
	t.Helper()
	if err := r.m.LookOwn(context.Background(), ownURL); err != nil {
		t.Fatal(err)
	}
	seen, ok := r.m.OwnSeen()
	if !ok {
		t.Fatal("nothing for the page to show")
	}
	if err := r.m.InstallOwn(context.Background(), seen.Shown, true); err != nil {
		t.Fatal(err)
	}
}

// An add-on of the owner's own installs like a catalog add-on, as a user of its own with its ports,
// from the entry the page showed; it is marked as the owner's own, and the mark and the address are in
// its record, so they are still there after a restart.
func TestOwnInstallsLikeACatalogAddonAndStaysMarked(t *testing.T) {
	r, h := ownRig(t)
	h.put(t, entry("mine", r.version("mine", "0.1.0", nil)))
	if err := r.m.LookOwn(context.Background(), "  "+ownURL+" "); err != nil {
		t.Fatal(err)
	}
	seen, _ := r.m.OwnSeen()
	if seen.URL != ownURL || seen.Addon.ID != "mine" || seen.Version.Version != "0.1.0" {
		t.Fatalf("the page would show %+v", seen)
	}
	if exists(r.dir("mine")) || h.downloads != 0 {
		t.Fatal("looking at an entry installed or downloaded something")
	}
	if err := r.m.InstallOwn(context.Background(), seen.Shown, false); !errors.Is(err, ErrNotAgreed) {
		t.Fatalf("without the box: %v", err)
	}
	if err := r.m.InstallOwn(context.Background(), "something else", true); !errors.Is(err, ErrOwnNotSeen) {
		t.Fatalf("an entry the page did not show: %v", err)
	}
	if exists(r.dir("mine")) {
		t.Fatal("something was installed")
	}
	if err := r.m.InstallOwn(context.Background(), seen.Shown, true); err != nil {
		t.Fatal(err)
	}
	r.waitState("mine", StateRunning)
	if _, still := r.m.OwnSeen(); still {
		t.Error("the entry is still shown for install after it was installed")
	}
	if h.downloads != 2 {
		t.Errorf("%d files came by the rules for an add-on of the owner's own, want its manifest and its program", h.downloads)
	}
	if !wasmHost {
		sp := r.procs.last().spec
		if sp.Cred == nil || sp.Cred.UID != firstUID {
			t.Errorf("runs as %+v, want a user of its own", sp.Cred)
		}
		if got := r.tables.rules(tools[0], chain); !slices.Equal(got, plexRules) {
			t.Errorf("ports open: %q", got)
		}
	}
	s := r.state("mine")
	if !s.Own || s.OwnURL != ownURL || s.AsRoot || s.InCatalog || s.Icon != "" || s.Repo != "" {
		t.Errorf("status: %+v", s)
	}
	if st := entityState(s); st.Title != "Test mine (your own)" || !strings.Contains(st.ReleaseSummary, "Your own add-on") {
		t.Errorf("Home Assistant's entity: %+v", st)
	}
	if log := strings.Join(r.m.Tail("mine", 5), "\n"); !strings.Contains(log, "your own add-on, not from the catalog") {
		t.Errorf("its log does not say whose it is: %q", log)
	}

	// The record is what says so, and a supervisor started again reads it.
	var rec record
	b, _ := os.ReadFile(filepath.Join(r.dir("mine"), "installed.json"))
	if err := json.Unmarshal(b, &rec); err != nil || !rec.Own || rec.OwnURL != ownURL {
		t.Fatalf("the record: %+v, %v", rec, err)
	}
	r.stopRun()
	again := newManager(r.m.root, r.clock, r.tables.run)
	again.load()
	found := false
	for _, s := range again.Installed() {
		if s.ID == "mine" {
			found = s.Own && s.OwnURL == ownURL
		}
	}
	if !found {
		t.Error("after a restart it is no longer marked as the owner's own")
	}
}

// Nothing in an entry or a manifest can set or clear the mark: neither has a field for it, and a key
// with no field is refused.
func TestOwnMarkIsNotTheEntrysToSet(t *testing.T) {
	r, h := ownRig(t)
	b, _ := json.Marshal(entry("mine", r.version("mine", "0.1.0", nil)))
	for _, key := range []string{`"own":false,`, `"own_url":"https://example.org/",`, `"reviewed":true,`} {
		h.mu.Lock()
		h.entries[ownURL] = append([]byte(`{`+key), b[1:]...)
		h.mu.Unlock()
		if err := r.m.LookOwn(context.Background(), ownURL); err == nil {
			t.Errorf("an entry with %s was read", key)
		}
	}
	if _, err := catalog.ParseManifest([]byte(`{"id":"mine","version":"0.1.0","command":["mine"],"ports":[],"root":false,"memory_mb":10,"own":false}`)); err == nil {
		t.Error("a manifest with a key for the mark was read")
	}
}

// It never runs as root: an entry that asks to is refused, whichever version asks; a manifest that asks
// while its entry does not is refused; and a device that cannot run it as another user installs none.
func TestOwnNeverRunsAsRoot(t *testing.T) {
	r, h := ownRig(t)

	root := r.version("mine", "0.2.0", nil)
	root.Root = true
	h.put(t, entry("mine", r.version("mine", "0.1.0", nil), root))
	if err := r.m.LookOwn(context.Background(), ownURL); !errors.Is(err, catalog.ErrOwnRoot) {
		t.Fatalf("an entry with a version asking for root: %v", err)
	}
	// The older version asks, and the one that would be installed does not: refused all the same.
	oldRoot := r.version("mine", "0.0.9", nil)
	oldRoot.Root = true
	h.put(t, entry("mine", oldRoot, r.version("mine", "0.1.0", nil)))
	if err := r.m.LookOwn(context.Background(), ownURL); !errors.Is(err, catalog.ErrOwnRoot) {
		t.Fatalf("an entry with an older version asking for root: %v", err)
	}
	// Root asked for under another spelling, or as a port only root can listen on.
	b, _ := json.Marshal(entry("mine", r.version("mine", "0.1.0", nil)))
	for _, alt := range []string{`"Root":true`, `"privileged":true`, `"user":"root"`, `"uid":0`} {
		h.mu.Lock()
		h.entries[ownURL] = []byte(strings.Replace(string(b), `"root":false`, `"root":false,`+alt, 1))
		h.mu.Unlock()
		if err := r.m.LookOwn(context.Background(), ownURL); err == nil {
			t.Errorf("an entry with %s was read", alt)
		}
	}
	low := r.version("mine", "0.1.0", nil)
	low.Ports = []catalog.Port{{Proto: "tcp", Port: 80, Why: "web"}}
	h.put(t, entry("mine", low))
	if err := r.m.LookOwn(context.Background(), ownURL); err == nil {
		t.Error("an entry asking for a port only root can listen on was read")
	}

	// The entry says it does not, and the manifest it pins says it does.
	v := r.version("mine", "0.1.0", nil)
	asRoot := v
	asRoot.Root = true
	m := r.assets.put("/mine/0.1.0/addon.json", manifestFor("mine", asRoot))
	v.Manifest = &m
	h.put(t, entry("mine", v))
	if err := r.m.LookOwn(context.Background(), ownURL); err != nil {
		t.Fatal(err)
	}
	seen, _ := r.m.OwnSeen()
	if err := r.m.InstallOwn(context.Background(), seen.Shown, true); err == nil {
		t.Fatal("a manifest asking for root was installed")
	}
	if exists(filepath.Join(r.dir("mine"), "installed.json")) || r.procs.count() != 0 {
		t.Fatal("something was installed or run")
	}

	// A device that cannot drop root would run it as root: nothing is shown, and nothing installed.
	h.put(t, entry("mine", r.version("mine", "0.1.0", nil)))
	if err := r.m.LookOwn(context.Background(), ownURL); err != nil {
		t.Fatal(err)
	}
	seen, _ = r.m.OwnSeen()
	canDrop = func() bool { return false }
	if err := r.m.InstallOwn(context.Background(), seen.Shown, true); !errors.Is(err, ErrOwnRoot) {
		t.Fatalf("on a device that cannot drop root: %v", err)
	}
	if err := r.m.LookOwn(context.Background(), ownURL); !errors.Is(err, ErrOwnRoot) {
		t.Fatalf("looking, on a device that cannot drop root: %v", err)
	}
	if r.procs.count() != 0 {
		t.Error("something was run")
	}
}

// One installed is not started as root either, should the device it is on stop being able to run it
// as another user: the record's mark decides, not the files.
func TestOwnInstalledIsNotStartedAsRoot(t *testing.T) {
	if wasmHost {
		t.Skip("a Panel runs the module inside the daemon under the runtime's cap, with no per-add-on user to drop to")
	}
	r, h := ownRig(t)
	h.put(t, entry("mine", r.version("mine", "0.1.0", nil)))
	installOwn(t, r)
	r.waitState("mine", StateRunning)
	if err := r.m.Stop("mine"); err != nil {
		t.Fatal(err)
	}
	r.waitState("mine", StateStopped)
	started := r.procs.count()
	canDrop = func() bool { return false }
	if err := r.m.Start("mine"); err != nil {
		t.Fatal(err)
	}
	r.waitState("mine", StateFailed)
	if r.procs.count() != started {
		t.Error("it was started as root")
	}
}

// It cannot use an id the catalog has, whether that is known when the entry is looked at or only by
// the time the box is ticked.
func TestOwnCannotTakeACatalogID(t *testing.T) {
	r, h := ownRig(t)
	h.put(t, entry("techo5-plex", r.version("techo5-plex", "9.9.9", nil)))
	if err := r.m.LookOwn(context.Background(), ownURL); !errors.Is(err, ErrOwnInCatalog) {
		t.Fatalf("an entry under a catalog add-on's id: %v", err)
	}
	if _, ok := r.m.OwnSeen(); ok {
		t.Error("it is shown for install all the same")
	}

	// The catalog comes to list the id between the page and the press.
	h.put(t, entry("mine", r.version("mine", "0.1.0", nil)))
	if err := r.m.LookOwn(context.Background(), ownURL); err != nil {
		t.Fatal(err)
	}
	seen, _ := r.m.OwnSeen()
	r.serve(catalog.Catalog{Format: 1, Serial: 2, Addons: []catalog.Addon{
		entry("techo5-plex", r.version("techo5-plex", "0.1.0", nil)), entry("mine", r.version("mine", "1.0.0", nil))}})
	if err := r.m.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := r.m.InstallOwn(context.Background(), seen.Shown, true); !errors.Is(err, ErrOwnInCatalog) {
		t.Fatalf("installing under an id the catalog has since listed: %v", err)
	}
	if exists(r.dir("mine")) {
		t.Error("something was installed")
	}
}

// A file that is not the one its entry pins is refused, and nothing of the add-on is installed.
func TestOwnAWrongHashIsRefused(t *testing.T) {
	r, h := ownRig(t)
	v := r.version("mine", "0.1.0", nil)
	h.put(t, entry("mine", v))
	// What is served is no longer what the entry pinned.
	r.assets.mu.Lock()
	r.assets.files["/mine/0.1.0/arm"] = []byte("program mine 0.1.X")
	r.assets.mu.Unlock()
	if err := r.m.LookOwn(context.Background(), ownURL); err != nil {
		t.Fatal(err)
	}
	seen, _ := r.m.OwnSeen()
	if err := r.m.InstallOwn(context.Background(), seen.Shown, true); err == nil || !strings.Contains(err.Error(), "hash") {
		t.Fatalf("a program with another hash: %v", err)
	}
	if exists(filepath.Join(r.dir("mine"), "bin")) || r.procs.count() != 0 {
		t.Error("something was installed or run")
	}
	if !strings.Contains(r.m.LastProblem(), "hash") {
		t.Errorf("the card is not told why: %q", r.m.LastProblem())
	}
}

// An entry fetched over https names https downloads only; one fetched over plain http, which is only
// ever the owner's network, may name plain http ones.
func TestOwnPlainDownloadsOnlyWithAPlainEntry(t *testing.T) {
	r, h := ownRig(t)
	v := r.version("mine", "0.1.0", nil)
	b := v.Binaries["arm"]
	b.URL = "http://laptop.local:8000/mine"
	v.Binaries = map[string]update.Binary{"arm": b}
	h.put(t, entry("mine", v))
	if err := r.m.LookOwn(context.Background(), ownURL); err == nil {
		t.Error("an entry fetched over https naming a plain http download was read")
	}
	plain := "http://laptop.local:8000/entry.json"
	h.mu.Lock()
	h.entries[plain] = h.entries[ownURL]
	h.mu.Unlock()
	if err := r.m.LookOwn(context.Background(), plain); err != nil {
		t.Errorf("an entry fetched over plain http naming a plain http download: %v", err)
	}
	for _, bad := range []string{"ftp://laptop.local/entry.json", "https://user:pw@example.net/entry.json", "example.net/entry.json", ""} {
		if err := r.m.LookOwn(context.Background(), bad); err == nil {
			t.Errorf("%q was taken as an address", bad)
		}
	}
}

// ownUpdateRig has "mine" 0.1.0 installed and running, and its entry now listing 0.2.0 too, as next
// makes it.
func ownUpdateRig(t *testing.T, next func(r *rig) catalog.Version) (*rig, *ownHost) {
	t.Helper()
	r, h := ownRig(t)
	first := r.version("mine", "0.1.0", nil)
	h.put(t, entry("mine", first))
	installOwn(t, r)
	r.waitState("mine", StateRunning)
	h.put(t, entry("mine", first, next(r)))
	return r, h
}

// Nothing checks an add-on of the owner's own for an update by itself: its entry is fetched again when
// the owner asks, and only then is the newer version offered.
func TestOwnIsCheckedOnlyWhenAsked(t *testing.T) {
	r, h := ownUpdateRig(t, func(r *rig) catalog.Version { return r.version("mine", "0.2.0", nil) })
	h.mu.Lock()
	before := len(h.fetched)
	h.mu.Unlock()
	if err := r.m.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(catalogEvery)
	if s := r.state("mine"); s.Update != nil {
		t.Fatalf("an update was offered without a check: %+v", s.Update)
	}
	h.mu.Lock()
	after := len(h.fetched)
	h.mu.Unlock()
	if after != before {
		t.Fatalf("its entry was fetched %d times with nobody asking", after-before)
	}
	if err := r.m.CheckOwn(context.Background(), "mine"); err != nil {
		t.Fatal(err)
	}
	if s := r.state("mine"); s.Update == nil || s.Update.Version != "0.2.0" || len(s.Update.More) != 0 || s.OwnChecked.IsZero() {
		t.Fatalf("after the check: %+v", s)
	}
	if err := r.m.CheckOwn(context.Background(), "techo5-plex"); err == nil {
		t.Error("an add-on that is not installed was checked")
	}
}

// An update is never installed from Home Assistant, even one that asks for nothing more; from the
// setup page it is, with the same trial a catalog add-on's update gets.
func TestOwnUpdateIsOnlyFromTheSetupPage(t *testing.T) {
	r, _ := ownUpdateRig(t, func(r *rig) catalog.Version { return r.version("mine", "0.2.0", nil) })
	if err := r.m.CheckOwn(context.Background(), "mine"); err != nil {
		t.Fatal(err)
	}
	s := r.state("mine")
	if err := r.m.Update(context.Background(), "mine", "", false, true); !errors.Is(err, ErrOwnSetup) {
		t.Fatalf("from Home Assistant: %v", err)
	}
	if err := r.m.Update(context.Background(), "mine", r.offered("mine"), true, true); !errors.Is(err, ErrOwnSetup) {
		t.Fatalf("from Home Assistant, with what the page shows and the box: %v", err)
	}
	if n, ok := updateNote(s, ErrOwnSetup); !ok || !strings.Contains(n.Message, "setup page") {
		t.Errorf("the screen's note: %+v %v", n, ok)
	}
	if st := entityState(s); st.LatestVersion != "0.2.0" || st.Title != "Test mine (your own): install from setup page" {
		t.Errorf("Home Assistant's entity: %+v", st)
	}
	if r.procs.count() != 1 {
		t.Fatal("something was started")
	}
	if err := r.m.Update(context.Background(), "mine", "not what was shown", false, false); !errors.Is(err, ErrChanged) {
		t.Fatalf("an update the page did not show: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- r.m.Update(context.Background(), "mine", r.offered("mine"), false, false) }()
	eventually(t, "the new version to start", func() bool {
		b, _ := os.ReadFile(r.procs.last().spec.Path)
		return r.procs.count() == 2 && string(b) == "program mine 0.2.0"
	})
	r.clock.waitPending(t, 1, trialFor)
	r.clock.Advance(trialFor)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	r.waitState("mine", StateRunning)
	if s := r.state("mine"); s.Version != "0.2.0" || !s.Own || s.OwnURL != ownURL || s.Update != nil {
		t.Errorf("after the update: %+v", s)
	}
}

// An update that asks for more than was agreed to, a capability among it, shows the consent screen
// again: it is not installed without the box.
func TestOwnUpdateAskingForMoreAsksAgain(t *testing.T) {
	r, _ := ownUpdateRig(t, func(r *rig) catalog.Version { return r.apiVersion("mine", "0.2.0") })
	if err := r.m.CheckOwn(context.Background(), "mine"); err != nil {
		t.Fatal(err)
	}
	s := r.state("mine")
	if s.Update == nil || !slices.Contains(s.Update.More, "the speak capability") {
		t.Fatalf("offered: %+v", s.Update)
	}
	if err := r.m.Update(context.Background(), "mine", r.offered("mine"), false, false); !errors.Is(err, ErrNotAgreed) {
		t.Fatalf("without the box: %v", err)
	}
	if r.procs.count() != 1 {
		t.Fatal("something was started")
	}
	done := make(chan error, 1)
	go func() { done <- r.m.Update(context.Background(), "mine", r.offered("mine"), true, false) }()
	eventually(t, "the new version to start", func() bool { return r.procs.count() == 2 })
	r.clock.waitPending(t, 1, trialFor)
	r.clock.Advance(trialFor)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if g, ok := r.m.APIGrantOf("mine"); !ok || !slices.Contains(g.Capabilities(), "speak") {
		t.Errorf("the capability agreed to is not granted: %+v", g)
	}
}

// An update whose entry has come to ask for root is refused when it is checked, and what is installed
// stays.
func TestOwnUpdateAskingForRootIsRefused(t *testing.T) {
	r, _ := ownUpdateRig(t, func(r *rig) catalog.Version {
		v := r.version("mine", "0.2.0", nil)
		v.Root = true
		m := r.assets.put("/mine/0.2.0/addon.json", manifestFor("mine", v))
		v.Manifest = &m
		return v
	})
	if err := r.m.CheckOwn(context.Background(), "mine"); !errors.Is(err, catalog.ErrOwnRoot) {
		t.Fatalf("the check: %v", err)
	}
	s := r.state("mine")
	if s.Update != nil || s.OwnProblem == "" || s.Version != "0.1.0" || s.State != StateRunning {
		t.Errorf("after the check: %+v", s)
	}
}

// When the catalog later lists the id, the add-on keeps running and stays the owner's own: nothing of
// the catalog's is offered for it, shown as its, or installed over it, from Home Assistant or anywhere.
// Removing it, keeping what it keeps, and installing the catalog's carries its state and settings over.
func TestOwnStaysOwnWhenTheCatalogListsItsIDLater(t *testing.T) {
	r, h := ownRig(t)
	h.put(t, entry("mine", r.version("mine", "0.1.0", nil)))
	installOwn(t, r)
	r.waitState("mine", StateRunning)
	state := filepath.Join(r.dir("mine"), "state")
	if err := os.WriteFile(filepath.Join(state, "kept"), []byte("its own"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.dir("mine"), "settings.json"), []byte(`{"token":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	listed := r.version("mine", "1.0.0", nil)
	r.serve(catalog.Catalog{Format: 1, Serial: 2, Addons: []catalog.Addon{
		entry("techo5-plex", r.version("techo5-plex", "0.1.0", nil)), entry("mine", listed)}})
	if err := r.m.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	s := r.state("mine")
	if !s.Own || !s.InCatalog || s.Update != nil || s.Version != "0.1.0" || s.State != StateRunning || s.Repo != "" {
		t.Fatalf("after the catalog listed its id: %+v", s)
	}
	if err := r.m.Update(context.Background(), "mine", "", false, true); !errors.Is(err, ErrOwnSetup) {
		t.Errorf("Home Assistant's install: %v", err)
	}
	if err := r.m.Update(context.Background(), "mine", r.shown("mine", "1.0.0"), true, false); err == nil {
		t.Error("the catalog's version was installed over the owner's own")
	}
	if err := r.m.Install(context.Background(), "mine", "1.0.0", r.shown("mine", "1.0.0"), true); err == nil {
		t.Error("the catalog's add-on was installed over the owner's own")
	}
	if b, _ := os.ReadFile(r.procs.last().spec.Path); string(b) != "program mine 0.1.0" || r.procs.count() != 1 {
		t.Fatalf("running %q after %d starts", b, r.procs.count())
	}

	// The owner moves to the catalog's: remove, keeping what it keeps, then install from the list.
	if err := r.m.Remove("mine", true); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.listed = true
	h.mu.Unlock()
	if err := r.m.Install(context.Background(), "mine", "1.0.0", r.shown("mine", "1.0.0"), true); err != nil {
		t.Fatal(err)
	}
	r.waitState("mine", StateRunning)
	s = r.state("mine")
	if s.Own || s.OwnURL != "" || s.Version != "1.0.0" {
		t.Errorf("the catalog's add-on is marked as the owner's own: %+v", s)
	}
	if b, _ := os.ReadFile(filepath.Join(state, "kept")); string(b) != "its own" {
		t.Error("its state did not come along")
	}
	if b, _ := os.ReadFile(filepath.Join(r.dir("mine"), "settings.json")); string(b) != `{"token":"x"}` {
		t.Error("its settings did not come along")
	}
}

// An entry is held to every limit a catalog entry is, and to its size.
func TestOwnEntryIsHeldToTheCatalogsLimits(t *testing.T) {
	r, h := ownRig(t)
	good := entry("mine", r.version("mine", "0.1.0", nil))
	for name, change := range map[string]func(a *catalog.Addon){
		"an id that walks a path":   func(a *catalog.Addon) { a.ID = "../mine" },
		"an id with a capital":      func(a *catalog.Addon) { a.ID = "Mine" },
		"no memory use":             func(a *catalog.Addon) { a.Versions[0].MemoryMB = 0 },
		"a hash that is not one":    func(a *catalog.Addon) { m := *a.Versions[0].Manifest; m.SHA256 = "abc"; a.Versions[0].Manifest = &m },
		"one of TECHO5's own ports": func(a *catalog.Addon) { a.Versions[0].Ports = []catalog.Port{{Proto: "tcp", Port: 6053, Why: "x"}} },
		"a hidden character in the name": func(a *catalog.Addon) {
			a.Name = "Mine\u202e"
		},
	} {
		a := good
		a.Versions = slices.Clone(good.Versions)
		change(&a)
		h.put(t, a)
		if err := r.m.LookOwn(context.Background(), ownURL); err == nil {
			t.Errorf("an entry with %s was read", name)
		}
	}
	h.mu.Lock()
	h.entries[ownURL] = []byte(`{"id":"mine"}],"addons":[{"id":"other"`)
	h.mu.Unlock()
	if err := r.m.LookOwn(context.Background(), ownURL); err == nil {
		t.Error("text that is not one JSON object was read")
	}
	b, _ := json.Marshal(good)
	h.mu.Lock()
	h.entries[ownURL] = append(b, []byte(strings.Repeat(" ", catalog.MaxEntry))...)
	h.mu.Unlock()
	if err := r.m.LookOwn(context.Background(), ownURL); err == nil {
		t.Error("an entry over the size bound was read")
	}
}

// An add-on of the owner's own is installed, looked at and checked from the setup page and nowhere
// else: nothing in the daemon but the page's own forms calls the supervisor for it. Home Assistant, the
// add-on API, the screen and the device's other pages have no call that reaches it; a new one fails
// here, where the reason is.
func TestOnlyTheSetupPageAsksForAnOwnAddon(t *testing.T) {
	const page = "internal/feature/setup/addons_own.go"
	root := filepath.Join("..", "..", "..")
	calls := map[string]bool{"InstallOwn": true, "LookOwn": true, "CheckOwn": true, "ForgetOwn": true}
	seen := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && calls[sel.Sel.Name] {
				seen++
				if rel != page {
					t.Errorf("%s calls %s: an add-on of the owner's own is asked for only from the setup page (%s)", rel, sel.Sel.Name, page)
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen < 4 {
		t.Errorf("found %d calls from the setup page, want each of the four", seen)
	}
}

// A token in the query of the entry's address is kept only where it is fetched from, in the record,
// which only the daemon can read: what the page is given, the card's last problem and the add-on's own
// log never have it.
func TestOwnAddressWithATokenIsKeptButNeverShown(t *testing.T) {
	r, h := ownRig(t)
	const secret = "s3cret-token"
	typed := ownURL + "?token=" + secret
	b, _ := json.Marshal(entry("mine", r.version("mine", "0.1.0", nil)))
	h.mu.Lock()
	h.entries[typed] = b
	h.mu.Unlock()
	if err := r.m.LookOwn(context.Background(), typed); err != nil {
		t.Fatal(err)
	}
	seen, _ := r.m.OwnSeen()
	if seen.From != ownURL+"?…" || strings.Contains(seen.From, secret) {
		t.Errorf("the page would show %q", seen.From)
	}
	if err := r.m.InstallOwn(context.Background(), seen.Shown, true); err != nil {
		t.Fatal(err)
	}
	r.waitState("mine", StateRunning)
	if s := r.state("mine"); s.OwnURL != ownURL+"?…" {
		t.Errorf("the row would show %q", s.OwnURL)
	}
	path := filepath.Join(r.dir("mine"), "installed.json")
	var rec record
	raw, _ := os.ReadFile(path)
	if err := json.Unmarshal(raw, &rec); err != nil || rec.OwnURL != typed {
		t.Fatalf("the record keeps %q, %v", rec.OwnURL, err)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("the record's mode is %v, want 0600: %v", st.Mode().Perm(), err)
	}
	// The check asks the whole address, and a failure of it is said without the token.
	h.mu.Lock()
	delete(h.entries, typed)
	asked := len(h.fetched)
	h.mu.Unlock()
	err := r.m.CheckOwn(context.Background(), "mine")
	h.mu.Lock()
	last := h.fetched[len(h.fetched)-1]
	h.mu.Unlock()
	if err == nil || len(h.fetched) != asked+1 || last != typed {
		t.Fatalf("the check asked %q: %v", last, err)
	}
	for what, text := range map[string]string{"the check's error": err.Error(), "the row's problem": r.state("mine").OwnProblem,
		"the add-on's log": strings.Join(r.m.Tail("mine", 20), "\n"), "the card's last problem": r.m.LastProblem()} {
		if strings.Contains(text, secret) {
			t.Errorf("%s says the token: %q", what, text)
		}
	}
	if s := r.state("techo5-plex"); s.OwnURL != "" {
		t.Errorf("an add-on that is not installed has an address: %q", s.OwnURL)
	}
}

// The record is the daemon's alone, whichever add-on it is: one an older build left readable by every
// add-on's user is put right when the add-on is next loaded or started, and every write keeps it so.
func TestTheRecordIsTheDaemonsAlone(t *testing.T) {
	r, _ := plexRig(t)
	if err := r.m.Install(context.Background(), "techo5-plex", "0.1.0", r.shown("techo5-plex", "0.1.0"), true); err != nil {
		t.Fatal(err)
	}
	r.waitState("techo5-plex", StateRunning)
	path := filepath.Join(r.dir("techo5-plex"), "installed.json")
	mode := func() os.FileMode {
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return st.Mode().Perm()
	}
	if mode() != 0o600 {
		t.Fatalf("after an install the record is %v", mode())
	}
	// As an older build wrote it.
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := r.m.Stop("techo5-plex"); err != nil {
		t.Fatal(err)
	}
	if mode() != 0o600 {
		t.Errorf("after a write over an older build's record it is %v", mode())
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	r.stopRun()
	again := newManager(r.m.root, r.clock, r.tables.run)
	again.load()
	if mode() != 0o600 {
		t.Errorf("after a restart over an older build's record it is %v", mode())
	}
	if len(again.Installed()) != 1 {
		t.Error("the daemon no longer reads the record")
	}
}

// An update offered for an add-on of the owner's own carries the hash its entry pins the new program
// by, for the card to show before the press; a catalog add-on's does not.
func TestOwnUpdateOfferCarriesTheProgramsHash(t *testing.T) {
	var next catalog.Version
	r, _ := ownUpdateRig(t, func(r *rig) catalog.Version { next = r.version("mine", "0.2.0", nil); return next })
	if err := r.m.CheckOwn(context.Background(), "mine"); err != nil {
		t.Fatal(err)
	}
	if u := r.state("mine").Update; u == nil || u.SHA256 != next.Binaries["arm"].SHA256 || len(u.SHA256) != 64 {
		t.Errorf("offered: %+v", u)
	}
}

// An add-on of the owner's own that speaks the add-on API gets it as a catalog add-on with the same
// entry would: its socket before it starts, as its own user, with the capabilities agreed to and its
// version's requires, and the API's door lets its user in only while it is installed and switched on.
func TestOwnAddonGetsTheAPIAsACatalogOneDoes(t *testing.T) {
	r, h := ownRig(t)
	api := &fakeAPI{}
	r.m.SetAPI(api)
	h.put(t, entry("mine", r.apiVersion("mine", "0.1.0")))
	installOwn(t, r)
	r.waitState("mine", StateRunning)
	sp := r.procs.last().spec
	if wasmHost {
		// A Panel carries the API over the add-on's standard input and output, with no socket and no
		// other user: Serve gets this start's grant.
		if sp.Serve == nil {
			t.Fatal("the add-on was started with no stream to the API")
		}
		if !slices.Contains(sp.Env, addonapi.EnvStdio+"=1") {
			t.Errorf("environment %q", sp.Env)
		}
		if slices.ContainsFunc(sp.Env, func(e string) bool { return strings.HasPrefix(e, addonapi.EnvSocket+"=") }) {
			t.Errorf("a Panel names no socket: %q", sp.Env)
		}
		if err := sp.Serve(ownStream{}); err != nil {
			t.Fatalf("serving the stream: %v", err)
		}
		if got := api.saw(); !slices.Contains(got, "serve mine") {
			t.Errorf("the stream was not served with the grant: %v", got)
		}
	} else if !slices.Contains(sp.Env, "TECHO5_ADDON_API=/run/techo5-addons/mine/api.sock") || sp.Cred == nil || sp.Cred.UID != firstUID {
		t.Fatalf("environment %q, as %+v", sp.Env, sp.Cred)
	}
	api.mu.Lock()
	g := api.opened[0]
	api.mu.Unlock()
	if (!wasmHost && g.UID != firstUID) || !slices.Equal(g.Capabilities(), []string{"commands", "speak", "settings"}) || !slices.Equal(g.Requires, []string{"api1"}) {
		t.Errorf("grant %+v, capabilities %v", g, g.Capabilities())
	}
	if wasmHost && g.Dir != r.dir("mine") {
		t.Errorf("grant's folder %q, want %q", g.Dir, r.dir("mine"))
	}
	if !r.m.InstalledUID(firstUID) || r.m.InstalledUID(0) {
		t.Error("the API's door does not know the add-on's user, or knows root")
	}
	if err := r.m.Stop("mine"); err != nil {
		t.Fatal(err)
	}
	if r.m.InstalledUID(firstUID) {
		t.Error("the API's door lets in the user of an add-on that is switched off")
	}
}

// What a catalog add-on with the same entry would be refused, an add-on of the owner's own is refused
// too: a TECHO5 newer than this one, or only versions that require what this build does not know.
func TestOwnIsRefusedWhatACatalogAddonIsRefused(t *testing.T) {
	r, h := ownRig(t)
	newer := r.version("mine", "0.1.0", nil)
	newer.MinTECHO5 = map[string]string{"show": "v99.0.0", "spot": "v99.0.0", "dot": "v99.0.0"}
	h.put(t, entry("mine", newer))
	if err := r.m.LookOwn(context.Background(), ownURL); err == nil {
		t.Error("an entry for a newer TECHO5 was shown for install")
	}
	b, _ := json.Marshal(entry("mine", r.version("mine", "0.1.0", nil)))
	h.mu.Lock()
	h.entries[ownURL] = []byte(strings.Replace(string(b), `{"version":"0.1.0"`, `{"version":"0.1.0","requires":["something-new"]`, 1))
	h.mu.Unlock()
	if err := r.m.LookOwn(context.Background(), ownURL); err == nil || !strings.Contains(err.Error(), "newer TECHO5") {
		t.Errorf("an entry whose only version requires what this build does not know: %v", err)
	}
	if _, ok := r.m.OwnSeen(); ok {
		t.Error("a refused entry is shown for install")
	}
}

// What a removed catalog add-on kept, its state and its settings, is not taken over by an entry of the
// owner's own naming its id once the catalog no longer has it; what an add-on of the owner's own kept
// is its own again, removed and installed as often as its author likes.
func TestOwnDoesNotTakeOverACatalogAddonsKeptState(t *testing.T) {
	r, h := ownRig(t)
	if err := r.m.Install(context.Background(), "techo5-plex", "0.1.0", r.shown("techo5-plex", "0.1.0"), true); err != nil {
		t.Fatal(err)
	}
	r.waitState("techo5-plex", StateRunning)
	if err := os.WriteFile(filepath.Join(r.dir("techo5-plex"), "settings.json"), []byte(`{"token":"plex"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.m.Remove("techo5-plex", true); err != nil {
		t.Fatal(err)
	}
	r.serve(catalog.Catalog{Format: 1, Serial: 2, Addons: []catalog.Addon{}})
	if err := r.m.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.put(t, entry("techo5-plex", r.version("techo5-plex", "0.2.0", nil)))
	if err := r.m.LookOwn(context.Background(), ownURL); !errors.Is(err, ErrOwnKept) {
		t.Fatalf("an entry naming the id of a removed catalog add-on with kept state: %v", err)
	}

	h.put(t, entry("mine", r.version("mine", "0.1.0", nil)))
	installOwn(t, r)
	r.waitState("mine", StateRunning)
	kept := filepath.Join(r.dir("mine"), "state", "kept")
	if err := os.WriteFile(kept, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.m.Remove("mine", true); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(r.dir("mine"), ownKeptMark)) {
		t.Fatal("the removal did not say whose the kept state was")
	}
	installOwn(t, r)
	r.waitState("mine", StateRunning)
	if b, _ := os.ReadFile(kept); string(b) != "mine" {
		t.Error("its own kept state did not come back")
	}
	if exists(filepath.Join(r.dir("mine"), ownKeptMark)) {
		t.Error("the mark outlived the install that took the state up")
	}
}

// A removal that keeps state and is cut off part way, with the add-on's files gone but its record still
// there (so it is not loaded at start), leaves a record that proves nothing: an entry of the owner's own
// under that id is refused while the record is a catalog add-on's, unreadable or another id's, and
// taken only for a whole record of the owner's own or the mark.
func TestOwnDoesNotTakeOverAPartlyRemovedCatalogAddon(t *testing.T) {
	r, h := ownRig(t)
	if err := r.m.Install(context.Background(), "techo5-plex", "0.1.0", r.shown("techo5-plex", "0.1.0"), true); err != nil {
		t.Fatal(err)
	}
	r.waitState("techo5-plex", StateRunning)
	dir := r.dir("techo5-plex")
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"token":"plex"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	catRec, err := os.ReadFile(filepath.Join(dir, "installed.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.m.Remove("techo5-plex", true); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(dir, ownKeptMark)) {
		t.Fatal("a catalog add-on's removal left the mark of the owner's own")
	}
	r.serve(catalog.Catalog{Format: 1, Serial: 2, Addons: []catalog.Addon{}})
	if err := r.m.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.put(t, entry("techo5-plex", r.version("techo5-plex", "0.2.0", nil)))
	var own record
	if err := json.Unmarshal(catRec, &own); err != nil {
		t.Fatal(err)
	}
	own.Own = true
	ownRec, _ := json.Marshal(own)
	other := own
	other.ID = "someone-else"
	otherRec, _ := json.Marshal(other)
	for _, c := range []struct {
		name string
		rec  []byte
		ok   bool
	}{
		{"the catalog add-on's record", catRec, false},
		{"an unreadable record", []byte("{not json"), false},
		{"another id's record of the owner's own", otherRec, false},
		{"a whole record of the owner's own", ownRec, true},
	} {
		if err := os.WriteFile(filepath.Join(dir, "installed.json"), c.rec, 0o600); err != nil {
			t.Fatal(err)
		}
		err := r.m.LookOwn(context.Background(), ownURL)
		if c.ok && err != nil {
			t.Errorf("%s: refused: %v", c.name, err)
		}
		if !c.ok && !errors.Is(err, ErrOwnKept) {
			t.Errorf("%s: want ErrOwnKept, got %v", c.name, err)
		}
	}
}

// A record written for an update or a switch keeps the mark and the address: nothing after the install
// clears them, and a supervisor started again reads them back.
func TestOwnMarkOutlivesAnUpdateAndARestart(t *testing.T) {
	r, _ := ownUpdateRig(t, func(r *rig) catalog.Version { return r.version("mine", "0.2.0", nil) })
	if err := r.m.CheckOwn(context.Background(), "mine"); err != nil {
		t.Fatal(err)
	}
	s := r.state("mine")
	if s.Update == nil {
		t.Fatal("no update offered")
	}
	done := make(chan error, 1)
	go func() { done <- r.m.Update(context.Background(), "mine", s.Update.Shown, false, false) }()
	r.clock.waitPending(t, 1, trialFor)
	r.clock.Advance(trialFor)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := r.m.Stop("mine"); err != nil {
		t.Fatal(err)
	}
	var rec record
	b, _ := os.ReadFile(filepath.Join(r.dir("mine"), "installed.json"))
	if err := json.Unmarshal(b, &rec); err != nil || !rec.Own || rec.OwnURL != ownURL || rec.Version != "0.2.0" {
		t.Fatalf("the record after an update and a stop: %+v, %v", rec, err)
	}
}
