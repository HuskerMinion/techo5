package detect

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

type fakeVendor struct {
	fed          atomic.Int64
	heard        atomic.Bool
	heardStop    atomic.Bool
	activeLocale atomic.Pointer[string]
	why          atomic.Pointer[string]
	stopped      atomic.Bool
	notUp        atomic.Bool
	done         chan struct{}
}

func (f *fakeVendor) Ready() bool { return !f.notUp.Load() }
func (f *fakeVendor) ActiveLocale() string {
	if p := f.activeLocale.Load(); p != nil {
		return *p
	}
	return ""
}
func (f *fakeVendor) setActiveLocale(loc string) { f.activeLocale.Store(&loc) }
func (f *fakeVendor) Done() <-chan struct{} {
	if f.done == nil {
		return nil
	}
	return f.done
}

func (f *fakeVendor) Feed([]int16)                     { f.fed.Add(1) }
func (f *fakeVendor) Heard(string) bool                { return f.heard.Swap(false) }
func (f *fakeVendor) HeardStop(string) bool            { return f.heardStop.Swap(false) }
func (f *fakeVendor) WordFailed(string) (string, bool) { return "", false }
func (f *fakeVendor) Stop()                            { f.stopped.Store(true) }
func (f *fakeVendor) Failed() (string, bool) {
	if p := f.why.Load(); p != nil {
		return *p, true
	}
	return "", false
}

func useFakeVendor(t *testing.T) *fakeVendor {
	fv := &fakeVendor{}
	was := startVendor
	startVendor = func([]string, string, <-chan struct{}) vendorRunner { return fv }
	t.Cleanup(func() { startVendor = was })
	return fv
}

// An acceptance from the unit's own Amazon engine fires the slot once through the normal engine path,
// with nothing in between counted as a near miss; feeding goes on every frame.
func TestVendorWordFiresThroughEngine(t *testing.T) {
	fv := useFakeVendor(t)
	e := New(2, mic.New())
	t.Cleanup(func() { _ = e.Close() })
	if err := e.Use(0, wake.Model{ID: "vendor_alexa", Phrase: "Alexa (Amazon's engine)", Kind: wake.KindVendor}); err != nil {
		t.Fatal(err)
	}
	e.Threshold = func(int) float64 { return 0.97 }
	frame := make([]int16, mic.FrameSamples)
	for i := 0; i < 5; i++ {
		e.score(frame, e.source)
	}
	if p, _ := e.Detection(0); p != 0 {
		t.Fatalf("fired with nothing heard: %v", p)
	}
	fv.heard.Store(true)
	e.score(frame, e.source)
	if p, c := e.Detection(0); p != 1 || c != 0.97 {
		t.Fatalf("Detection = (%v, %v), want (1, 0.97)", p, c)
	}
	if fv.fed.Load() != 6 {
		t.Errorf("fed %d frames, want 6", fv.fed.Load())
	}
}

// endFake is a fakeVendor that says when the word ended.
type endFake struct {
	fakeVendor
	at time.Time
}

func (f *endFake) EndedAt(string) time.Time { return f.at }

// When the engine says when the word ended, the detection carries it to the turn; when it does not, the
// detection has none, and the turn reaches back its fixed time as ever (#1155).
func TestVendorWordEndReachesTheDetection(t *testing.T) {
	at := time.Now().Add(-150 * time.Millisecond)
	for _, want := range []time.Time{at, {}} {
		fv := &endFake{at: want}
		was := startVendor
		startVendor = func([]string, string, <-chan struct{}) vendorRunner { return fv }
		t.Cleanup(func() { startVendor = was })
		e := New(2, mic.New())
		t.Cleanup(func() { _ = e.Close() })
		if err := e.Use(0, wake.Model{ID: "vendor_alexa", Kind: wake.KindVendor}); err != nil {
			t.Fatal(err)
		}
		e.Threshold = func(int) float64 { return 0.97 }
		frame := make([]int16, mic.FrameSamples)
		e.score(frame, e.source)
		fv.heard.Store(true)
		e.score(frame, e.source)
		if p, _ := e.Detection(0); p != 1 {
			t.Fatal("the word did not fire")
		}
		if got := e.WordEnded(0); !got.Equal(want) {
			t.Errorf("WordEnded = %v, want %v", got, want)
		}
	}
}

// An engine that was given up on (no Fire OS engine, or crashing) leaves its slot, and is stopped.
func TestVendorWordFailureClearsSlot(t *testing.T) {
	fv := useFakeVendor(t)
	e := New(2, mic.New())
	t.Cleanup(func() { _ = e.Close() })
	if err := e.Use(1, wake.Model{ID: "vendor_alexa", Kind: wake.KindVendor}); err != nil {
		t.Fatal(err)
	}
	why := "this unit's Fire OS has no Amazon wake engine"
	fv.why.Store(&why)
	e.score(make([]int16, mic.FrameSamples), e.source)
	if e.slots[1].loaded {
		t.Fatal("slot still holds a failed vendor word")
	}
	for end := time.Now().Add(3 * time.Second); !fv.stopped.Load() && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond) // Stop runs off the audio path
	}
	if !fv.stopped.Load() {
		t.Error("failed engine not stopped")
	}
}

// The vendor engine's id carries the reserved prefix, so nothing uploaded can take it.
func TestVendorWordIDIsReserved(t *testing.T) {
	if m := vendorWord(); !strings.HasPrefix(m.ID, wake.VendorPrefix) || m.Kind != wake.KindVendor {
		t.Fatalf("vendorWord = %+v", m)
	}
}

// A word whose engine is not up yet gets no score at all, so the slot is not counted ready.
func TestVendorWordNotScoredUntilReady(t *testing.T) {
	fv := useFakeVendor(t)
	fv.notUp.Store(true)
	b := newVendorBackend()
	_ = b.load(wake.Model{ID: "vendor_alexa", Kind: wake.KindVendor})
	if scores, _ := b.feed(make([]int16, 160)); len(scores) != 0 {
		t.Fatalf("scored before ready: %v", scores)
	}
	fv.notUp.Store(false)
	if scores, _ := b.feed(make([]int16, 160)); scores["vendor_alexa"] != 0 || len(scores) != 1 {
		t.Fatalf("after ready: %v", scores)
	}
}

// The word chosen again starts its engine after the last one has ended.
func TestVendorWordChosenAgainWaitsForTheLast(t *testing.T) {
	first := &fakeVendor{done: make(chan struct{})}
	var got <-chan struct{}
	calls := 0
	was := startVendor
	startVendor = func(_ []string, _ string, after <-chan struct{}) vendorRunner {
		calls++
		if calls == 1 {
			return first
		}
		got = after
		return &fakeVendor{}
	}
	t.Cleanup(func() { startVendor = was })
	b := newVendorBackend()
	m := wake.Model{ID: "vendor_alexa", Kind: wake.KindVendor}
	_ = b.load(m)
	b.unload(m.ID)
	_ = b.load(m)
	if got == nil || got != (<-chan struct{})(first.done) {
		t.Fatal("the second engine was not told to wait for the first")
	}
}

// A backend built while another still closes (a word chosen right after a mute) starts its engine only
// after the old one has ended: the stop chain is kept outside the backend (release review).
func TestANewVendorBackendWaitsForOneStillClosing(t *testing.T) {
	old := &fakeVendor{done: make(chan struct{})}
	var got []<-chan struct{}
	was := startVendor
	n := 0
	startVendor = func(_ []string, _ string, after <-chan struct{}) vendorRunner {
		got = append(got, after)
		n++
		if n == 1 {
			return old
		}
		return &fakeVendor{}
	}
	t.Cleanup(func() { startVendor = was; takeVendorStop(vendorEngineKey) })

	a := newVendorBackend()
	_ = a.load(vendorWord())
	a.close() // its runner is told to stop; old.done is still open
	b := newVendorBackend()
	_ = b.load(vendorWord())
	if len(got) != 2 || got[1] == nil || got[1] != old.Done() {
		t.Fatalf("the new engine does not wait for the closing one: %v", got)
	}
	close(old.done)
}

// slowVendor is an engine that takes until done is closed to end.
type slowVendor struct{ fakeVendor }

func (s *slowVendor) Stop() { <-s.done }

// A mute does not wait for the engine to end, and an unmute in that time starts an engine that does.
func TestAMuteDoesNotWaitForTheVendorEngine(t *testing.T) {
	slow := &slowVendor{fakeVendor{done: make(chan struct{})}}
	var after []<-chan struct{}
	was := startVendor
	startVendor = func(_ []string, _ string, last <-chan struct{}) vendorRunner {
		after = append(after, last)
		if len(after) == 1 {
			return slow
		}
		return &fakeVendor{}
	}
	t.Cleanup(func() { startVendor = was; takeVendorStop(vendorEngineKey) })

	e := New(2, mic.New())
	if err := e.Use(0, vendorWord()); err != nil {
		t.Fatal(err)
	}
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		e.Quiet(true)
		e.Quiet(false)
	}()
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Error("the mute waited for the engine")
	}
	close(slow.done)
	<-returned
	if len(after) != 2 || after[1] != slow.Done() {
		t.Errorf("the engine after the unmute does not wait for the last one: %v", after)
	}
	_ = e.Close()
}

// A follow-up STOP from the vendor engine is routed through Engine.OnVendorStop rather than as a
// second wake crossing, and waits one frame behind a concurrent Heard so OnDetect runs first.
func TestVendorWordStopRoutesThroughEngine(t *testing.T) {
	fv := useFakeVendor(t)
	e := New(2, mic.New())
	t.Cleanup(func() { _ = e.Close() })
	if err := e.Use(0, wake.Model{ID: "vendor_alexa", Phrase: "Alexa (Amazon's engine)", Kind: wake.KindVendor}); err != nil {
		t.Fatal(err)
	}
	e.Threshold = func(int) float64 { return 0.9 }

	stops := make(chan string, 2)
	e.OnVendorStop = func(id string) { stops <- id }

	frame := make([]int16, mic.FrameSamples)
	fv.heard.Store(true)
	fv.heardStop.Store(true)
	e.score(frame, e.source)
	if p, _ := e.Detection(0); p != 1 {
		t.Fatalf("Detection after Heard = %v, want 1", p)
	}
	select {
	case id := <-stops:
		t.Fatalf("OnVendorStop(%q) fired on the same frame as Heard", id)
	case <-time.After(30 * time.Millisecond):
	}

	e.score(frame, e.source)
	select {
	case id := <-stops:
		if id != "vendor_alexa" {
			t.Fatalf("OnVendorStop id = %q, want vendor_alexa", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OnVendorStop did not fire on the frame after Heard")
	}
}

func useVendorStore(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	was := vendorwake.StoreDir
	vendorwake.StoreDir = dir
	t.Cleanup(func() { vendorwake.StoreDir = was })
	return dir
}

func writeVendorStoreFixture(t *testing.T, store, buildID string, adopted, available []string) {
	t.Helper()
	for _, loc := range adopted {
		p := filepath.Join(store, vendorwake.DirName, "system", "local", "models", "keyword", loc, "ALEXA", "pryon.manifest")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("m"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := vendorwake.Manifest{
		Version:          1,
		BuildID:          buildID,
		Locales:          adopted,
		AvailableLocales: available,
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(store, vendorwake.DirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, vendorwake.ManifestName), append(data, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The vendor engine chooses its locale from Screen.Language, falling back to Brain.Language when
// Screen.Language is empty, and en-US when neither is set.
func TestVendorWordUsesConfiguredLanguage(t *testing.T) {
	useVendorStore(t)
	t.Cleanup(config.UseWithRestore(filepath.Join(t.TempDir(), "state.json")))

	closedDone := make(chan struct{})
	close(closedDone)

	var got []string
	was := startVendor
	startVendor = func(_ []string, locale string, _ <-chan struct{}) vendorRunner {
		got = append(got, locale)
		return &fakeVendor{done: closedDone}
	}
	t.Cleanup(func() { startVendor = was; takeVendorStop(vendorEngineKey) })

	startOnce := func() {
		b := newVendorBackend()
		_ = b.load(vendorWord())
		b.close()
	}

	startOnce()

	if err := config.Set().Brain().Set(config.Brain{Language: "en-GB"}); err != nil {
		t.Fatal(err)
	}
	startOnce()

	if err := config.Set().Screen().Language("fr"); err != nil {
		t.Fatal(err)
	}
	startOnce()

	if err := config.Set().Screen().Language("de"); err != nil {
		t.Fatal(err)
	}
	startOnce()

	want := []string{"en-US", "en-GB", "fr-FR", "de-DE"}
	if !slices.Equal(got, want) {
		t.Fatalf("started locales = %v, want %v", got, want)
	}
}

// Changing the vendor locale stops the previous runner, chains its Done channel into the new runner,
// resets slot readiness until the new helper is ready, and ignores a no-op change to the same locale.
func TestVendorWordRestartsOnLanguageChange(t *testing.T) {
	useVendorStore(t)
	t.Cleanup(config.UseWithRestore(filepath.Join(t.TempDir(), "state.json")))

	first := &fakeVendor{done: make(chan struct{})}
	second := &fakeVendor{done: make(chan struct{})}
	second.notUp.Store(true)

	var (
		mu      sync.Mutex
		locales []string
		afters  []<-chan struct{}
	)
	was := startVendor
	startVendor = func(_ []string, locale string, after <-chan struct{}) vendorRunner {
		mu.Lock()
		defer mu.Unlock()
		locales = append(locales, locale)
		afters = append(afters, after)
		if len(locales) == 1 {
			return first
		}
		return second
	}
	t.Cleanup(func() { startVendor = was; takeVendorStop(vendorEngineKey) })

	e := New(2, mic.New())
	t.Cleanup(func() { _ = e.Close() })
	if err := e.Use(0, vendorWord()); err != nil {
		t.Fatal(err)
	}
	frame := make([]int16, mic.FrameSamples)
	e.score(frame, e.source)
	if !e.Ready(0) {
		t.Fatal("slot 0 not ready before language change")
	}

	// Same locale is a no-op.
	e.SetVendorLocale("en-US")
	mu.Lock()
	n := len(locales)
	mu.Unlock()
	if n != 1 {
		t.Fatalf("same-locale change restarted engine: %v", locales)
	}

	// Switching to fr-FR stops the first runner, chains its Done, and waits for the new helper.
	e.SetVendorLocale("fr-FR")
	for end := time.Now().Add(3 * time.Second); !first.stopped.Load() && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	if !first.stopped.Load() {
		t.Fatal("first runner was not stopped on locale change")
	}
	close(first.done)

	mu.Lock()
	gotLocales := slices.Clone(locales)
	gotAfter := afters[1]
	mu.Unlock()
	if !slices.Equal(gotLocales, []string{"en-US", "fr-FR"}) {
		t.Fatalf("locales = %v, want [en-US fr-FR]", gotLocales)
	}
	if gotAfter != first.Done() {
		t.Fatal("replacement runner did not wait for the previous runner's Done")
	}
	if e.Ready(0) {
		t.Fatal("slot 0 remained ready while replacement helper was starting")
	}
	e.score(frame, e.source)
	if e.Ready(0) {
		t.Fatal("slot 0 became ready before replacement helper reported READY")
	}
	second.notUp.Store(false)
	e.score(frame, e.source)
	if !e.Ready(0) {
		t.Fatal("slot 0 did not become ready after replacement helper reported READY")
	}
	close(second.done)
}

// Config changes to Screen.Language or Brain.Language drive Engine.SetVendorLocale, re-adopting when
// the mapped locale changes and skipping restarts when the mapped locale stays the same.
func TestVendorWordFollowsConfigLanguageChange(t *testing.T) {
	useVendorStore(t)
	t.Cleanup(config.UseWithRestore(filepath.Join(t.TempDir(), "state.json")))

	closedDone := make(chan struct{})
	close(closedDone)

	var (
		mu      sync.Mutex
		locales []string
	)
	was := startVendor
	startVendor = func(_ []string, locale string, _ <-chan struct{}) vendorRunner {
		mu.Lock()
		locales = append(locales, locale)
		mu.Unlock()
		return &fakeVendor{done: closedDone}
	}
	t.Cleanup(func() { startVendor = was; takeVendorStop(vendorEngineKey) })

	e := New(2, mic.New())
	t.Cleanup(func() { _ = e.Close() })
	if err := e.Use(0, vendorWord()); err != nil {
		t.Fatal(err)
	}

	var active atomic.Bool
	active.Store(true)
	t.Cleanup(func() { active.Store(false) })
	update := func(string) {
		if active.Load() {
			e.SetVendorLocale(vendorLocale())
		}
	}
	config.OnScreenLanguage(update)
	config.OnBrainLanguage(update)

	// "" -> "en" both map to en-US, so no restart.
	if err := config.Set().Screen().Language("en"); err != nil {
		t.Fatal(err)
	}
	// "en" -> "fr" restarts for fr-FR.
	if err := config.Set().Screen().Language("fr"); err != nil {
		t.Fatal(err)
	}
	// Clearing Screen.Language falls back to Brain.Language when set.
	if err := config.Set().Brain().Set(config.Brain{Language: "en-GB"}); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Screen().Language(""); err != nil {
		t.Fatal(err)
	}
	// Changing Brain.Language while Screen.Language is empty restarts for de-DE.
	if err := config.Set().Brain().Set(config.Brain{Language: "de"}); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	got := slices.Clone(locales)
	mu.Unlock()
	want := []string{"en-US", "fr-FR", "en-GB", "de-DE"}
	if !slices.Equal(got, want) {
		t.Fatalf("locales = %v, want %v", got, want)
	}
}

// Home.Place.Country prefers the device's own region when the language setting has no region subtag,
// and the adopted manifest's available_locales list narrows the choice to what is actually on the unit.
func TestVendorLocaleUsesPlaceCountryAndUnitAvailable(t *testing.T) {
	store := useVendorStore(t)

	// Without a manifest yet, Home.Place.Country picks the matching regional variant.
	c := config.Config{}
	c.Screen.Language = "es"
	c.Home.Place.Country = "MX"
	if got := vendorLocaleFrom(c); got != "es-MX" {
		t.Fatalf("es + MX without manifest = %q, want es-MX", got)
	}
	c.Screen.Language = "en"
	c.Home.Place.Country = "GB"
	if got := vendorLocaleFrom(c); got != "en-US" { // a country alone never moves English off en-US
		t.Fatalf("en + GB without manifest = %q, want en-US", got)
	}
	c.Screen.Language = "es-ES"
	c.Home.Place.Country = "MX"
	if got := vendorLocaleFrom(c); got != "es-ES" {
		t.Fatalf("explicit es-ES + MX = %q, want es-ES", got)
	}

	// With an Echo 2nd gen manifest (es-MX, es-US, no es-ES), Spanish picks es-US by default and
	// es-MX when Home.Place.Country is MX; German falls back to en-US.
	writeVendorStoreFixture(t, store, "NS6575/8349", []string{"en-US"}, []string{"en-US", "es-MX", "es-US"})

	c.Screen.Language = "es"
	c.Home.Place.Country = ""
	if got := vendorLocaleFrom(c); got != "es-US" {
		t.Fatalf("Echo 2 es + no country = %q, want es-US", got)
	}
	c.Home.Place.Country = "MX"
	if got := vendorLocaleFrom(c); got != "es-MX" {
		t.Fatalf("Echo 2 es + MX = %q, want es-MX", got)
	}
	c.Home.Place.Country = "ES"
	if got := vendorLocaleFrom(c); got != "es-US" {
		t.Fatalf("Echo 2 es + ES (absent) = %q, want es-US", got)
	}
	c.Screen.Language = "de"
	c.Home.Place.Country = "DE"
	if got := vendorLocaleFrom(c); got != "en-US" {
		t.Fatalf("Echo 2 de + DE = %q, want en-US", got)
	}
}

// setLocale restarts the engine only when the effective keyword model set changes: switching de -> fr
// on an en-US-only unit (or es-ES -> es-US on an Echo 2 already running es-US) leaves the running
// helper untouched, while switching es-US -> es-MX restarts it.
func TestVendorWordSkipsRestartWhenEffectiveLocaleUnchanged(t *testing.T) {
	t.Run("en-US-only manifest skips de to fr restart", func(t *testing.T) {
		store := useVendorStore(t)
		t.Cleanup(config.UseWithRestore(filepath.Join(t.TempDir(), "state.json")))
		writeVendorStoreFixture(t, store, "NS6575/8349", []string{"en-US"}, []string{"en-US"})

		closedDone := make(chan struct{})
		close(closedDone)
		var (
			mu      sync.Mutex
			locales []string
		)
		was := startVendor
		startVendor = func(_ []string, locale string, _ <-chan struct{}) vendorRunner {
			mu.Lock()
			locales = append(locales, locale)
			mu.Unlock()
			fv := &fakeVendor{done: closedDone}
			fv.setActiveLocale("en-US")
			return fv
		}
		t.Cleanup(func() { startVendor = was; takeVendorStop(vendorEngineKey) })

		e := New(2, mic.New())
		t.Cleanup(func() { _ = e.Close() })
		if err := e.Use(0, vendorWord()); err != nil {
			t.Fatal(err)
		}
		frame := make([]int16, mic.FrameSamples)
		e.score(frame, e.source)
		if !e.Ready(0) {
			t.Fatal("slot 0 not ready")
		}

		e.SetVendorLocale("de-DE")
		e.SetVendorLocale("fr-FR")

		mu.Lock()
		got := slices.Clone(locales)
		mu.Unlock()
		if !slices.Equal(got, []string{"en-US"}) {
			t.Fatalf("started locales = %v, want single [en-US] start with no restarts", got)
		}
		if !e.Ready(0) {
			t.Fatal("slot 0 lost readiness on no-op effective locale change")
		}
	})

	t.Run("missing cache and runner ActiveLocale skip de to fr restart", func(t *testing.T) {
		store := useVendorStore(t)
		t.Cleanup(config.UseWithRestore(filepath.Join(t.TempDir(), "state.json")))
		writeVendorStoreFixture(t, store, "NS1000/1", []string{"en-US"}, nil)
		missingPath := filepath.Join(store, vendorwake.DirName, vendorwake.MissingName)
		missingBody := `{"stamp":"NS1000/1|en-US","locales":["de-AT","de-CH","de-DE","fr-CA","fr-FR"]}` + "\n"
		if err := os.WriteFile(missingPath, []byte(missingBody), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Screen().Language("de"); err != nil {
			t.Fatal(err)
		}

		closedDone := make(chan struct{})
		close(closedDone)
		var (
			mu      sync.Mutex
			locales []string
		)
		was := startVendor
		startVendor = func(_ []string, locale string, _ <-chan struct{}) vendorRunner {
			mu.Lock()
			locales = append(locales, locale)
			mu.Unlock()
			fv := &fakeVendor{done: closedDone}
			fv.setActiveLocale("en-US")
			return fv
		}
		t.Cleanup(func() { startVendor = was; takeVendorStop(vendorEngineKey) })

		e := New(2, mic.New())
		t.Cleanup(func() { _ = e.Close() })
		if err := e.Use(0, vendorWord()); err != nil {
			t.Fatal(err)
		}

		e.SetVendorLocale("fr-FR")
		e.SetVendorLocale("en-US")

		mu.Lock()
		got := slices.Clone(locales)
		mu.Unlock()
		if !slices.Equal(got, []string{"de-DE"}) {
			t.Fatalf("started locales = %v, want single [de-DE] start with no restarts", got)
		}
	})

	t.Run("Echo 2 skips es-ES to es-US restart and restarts on es-MX", func(t *testing.T) {
		store := useVendorStore(t)
		t.Cleanup(config.UseWithRestore(filepath.Join(t.TempDir(), "state.json")))
		writeVendorStoreFixture(t, store, "NS6575/8349", []string{"en-US", "es-US"}, []string{"en-US", "es-MX", "es-US"})
		if err := config.Set().Screen().Language("es"); err != nil {
			t.Fatal(err)
		}

		closedDone := make(chan struct{})
		close(closedDone)
		var (
			mu      sync.Mutex
			locales []string
		)
		was := startVendor
		startVendor = func(_ []string, locale string, _ <-chan struct{}) vendorRunner {
			mu.Lock()
			locales = append(locales, locale)
			mu.Unlock()
			fv := &fakeVendor{done: closedDone}
			eff, _ := vendorwake.ResolveKnown(store, locale)
			fv.setActiveLocale(eff)
			return fv
		}
		t.Cleanup(func() { startVendor = was; takeVendorStop(vendorEngineKey) })

		e := New(2, mic.New())
		t.Cleanup(func() { _ = e.Close() })
		if err := e.Use(0, vendorWord()); err != nil {
			t.Fatal(err)
		}

		// es-ES resolves to es-US, which is already running: no restart.
		e.SetVendorLocale("es-ES")
		// es-MX resolves to es-MX, a different model set: restarts.
		e.SetVendorLocale("es-MX")

		mu.Lock()
		got := slices.Clone(locales)
		mu.Unlock()
		if !slices.Equal(got, []string{"es-US", "es-MX"}) {
			t.Fatalf("started locales = %v, want [es-US es-MX]", got)
		}
	})
}

// wordFake is a vendorRunner that hears per word, for the tests of two words in one engine.
type wordFake struct {
	fakeVendor
	words  []string
	heardW sync.Map // word -> struct{}
	failW  sync.Map // word -> reason
}

func (f *wordFake) Heard(w string) bool { _, ok := f.heardW.LoadAndDelete(w); return ok }
func (f *wordFake) WordFailed(w string) (string, bool) {
	v, ok := f.failW.Load(w)
	if !ok {
		return "", false
	}
	return v.(string), true
}

// Two Amazon words run in one engine: the second word restarts it with both (after the first has
// ended), each word scores only its own slot, and letting one go restarts it with the other alone.
func TestVendorTwoWordsOneEngine(t *testing.T) {
	var (
		mu      sync.Mutex
		started []*wordFake
		afters  []<-chan struct{}
	)
	was := startVendor
	startVendor = func(words []string, _ string, after <-chan struct{}) vendorRunner {
		mu.Lock()
		defer mu.Unlock()
		f := &wordFake{words: words}
		f.done = make(chan struct{})
		started = append(started, f)
		afters = append(afters, after)
		return f
	}
	t.Cleanup(func() { startVendor = was; takeVendorStop(vendorEngineKey) })

	b := newVendorBackend()
	alexa, computer := vendorWordFor("ALEXA"), vendorWordFor("COMPUTER")
	if computer.ID != "vendor_computer" || computer.Phrase != "Computer (Amazon's engine)" {
		t.Fatalf("vendorWordFor(COMPUTER) = %+v", computer)
	}
	_ = b.load(alexa)
	_ = b.load(computer)
	mu.Lock()
	if len(started) != 2 || !slices.Equal(started[1].words, []string{"ALEXA", "COMPUTER"}) {
		t.Fatalf("engines started: %d, last words %v; want 2, [ALEXA COMPUTER]", len(started), started[len(started)-1].words)
	}
	if afters[1] != started[0].Done() {
		t.Fatal("the engine with both words does not wait for the first")
	}
	both := started[1]
	mu.Unlock()

	both.heardW.Store("COMPUTER", struct{}{})
	scores, _ := b.feed(make([]int16, 160))
	if scores["vendor_computer"] != 1 || scores["vendor_alexa"] != 0 {
		t.Fatalf("scores = %v, want computer 1, alexa 0", scores)
	}

	b.unload(computer.ID)
	mu.Lock()
	last := started[len(started)-1]
	mu.Unlock()
	if !slices.Equal(last.words, []string{"ALEXA"}) {
		t.Fatalf("after letting Computer go the engine runs %v, want [ALEXA]", last.words)
	}
	b.unload(alexa.ID)
	if b.runner != nil {
		t.Fatal("an engine still runs with no word loaded")
	}
}

// A word the unit has no copy of leaves its slot alone; the other word keeps running.
func TestVendorWordMissingLeavesTheOther(t *testing.T) {
	var last *wordFake
	was := startVendor
	startVendor = func(words []string, _ string, _ <-chan struct{}) vendorRunner {
		last = &wordFake{words: words}
		return last
	}
	t.Cleanup(func() { startVendor = was; takeVendorStop(vendorEngineKey) })

	b := newVendorBackend()
	_ = b.load(vendorWordFor("ALEXA"))
	_ = b.load(vendorWordFor("ECHO"))
	last.failW.Store("ECHO", "Echo (Amazon's engine) is not in this unit's copy of Amazon's engine")
	b.feed(make([]int16, 160))
	if gone := b.failed(); !slices.Equal(gone, []string{"vendor_echo"}) {
		t.Fatalf("failed = %v, want [vendor_echo]", gone)
	}
	if !slices.Equal(last.words, []string{"ALEXA"}) {
		t.Fatalf("engine restarted with %v, want [ALEXA]", last.words)
	}
	if why, ok := vendorDropReason("vendor_echo"); !ok || !strings.Contains(why, "Echo") {
		t.Errorf("drop reason = %q, %v", why, ok)
	}
}

// Only ids of Amazon's words load into the vendor backend.
func TestVendorBackendRefusesOtherIDs(t *testing.T) {
	useFakeVendor(t)
	b := newVendorBackend()
	if err := b.load(wake.Model{ID: "alexa", Kind: wake.KindVendor}); err == nil {
		t.Fatal("loaded a word that is not Amazon's")
	}
}
