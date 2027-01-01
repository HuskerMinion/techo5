package vendorwake

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/sandbox"
)

// writeWord puts a word's manifest for locale into store.
func writeWord(t *testing.T, store, locale, word string) {
	t.Helper()
	m, err := sandbox.WordManifest(locale, word)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(store, DirName, filepath.FromSlash(strings.TrimPrefix(m, "/")))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("m"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestWordIDs(t *testing.T) {
	if got := WordIDFor("COMPUTER"); got != "vendor_computer" {
		t.Errorf("WordIDFor(COMPUTER) = %q", got)
	}
	if WordIDFor(wordKeyword) != WordID {
		t.Errorf("WordIDFor(ALEXA) = %q, want %q", WordIDFor(wordKeyword), WordID)
	}
	for id, want := range map[string]string{"vendor_alexa": "ALEXA", "vendor_hey_disney": "HEY_DISNEY"} {
		if got, ok := WordOf(id); !ok || got != want {
			t.Errorf("WordOf(%q) = %q, %v; want %q", id, got, ok, want)
		}
	}
	for _, bad := range []string{"alexa", "vendor_", "vendor_stop", "vendor__wakewordfree_", "vendor_a/b", "vendor_" + strings.Repeat("a", 33)} {
		if w, ok := WordOf(bad); ok {
			t.Errorf("WordOf(%q) = %q, want not a word", bad, w)
		}
	}
	for word, want := range map[string]string{
		"ALEXA":      "Alexa (Amazon's engine)",
		"COMPUTER":   "Computer (Amazon's engine)",
		"HEY_DISNEY": "Hey Disney (Amazon's engine)",
	} {
		if got := PhraseFor(word); got != want {
			t.Errorf("PhraseFor(%q) = %q, want %q", word, got, want)
		}
	}
	if PhraseFor(wordKeyword) != WordPhrase {
		t.Errorf("PhraseFor(ALEXA) = %q, want WordPhrase %q", PhraseFor(wordKeyword), WordPhrase)
	}
}

// Each word is offered once: from the device's language when the copy has it there, else from en-US
// (owner, 2026-12-18); STOP and folders without a manifest are not words.
func TestOfferedWordsAndWordLocale(t *testing.T) {
	swap(t, &adoptScript, filepath.Join(t.TempDir(), "none"))
	store := t.TempDir()
	for _, w := range []string{"ALEXA", "AMAZON", "COMPUTER", "ECHO"} {
		writeWord(t, store, Locale, w)
	}
	for _, w := range []string{"ALEXA", "AMAZON", "ECHO"} {
		writeWord(t, store, "es-ES", w)
	}
	writeWord(t, store, Locale, "STOP")
	if err := os.MkdirAll(filepath.Join(store, DirName, "system/local/models/keyword/en-US/EMPTY"), 0o755); err != nil {
		t.Fatal(err)
	}

	want := []string{"ALEXA", "AMAZON", "COMPUTER", "ECHO"}
	if got := OfferedWords(store, "es-ES"); !slices.Equal(got, want) {
		t.Errorf("OfferedWords(es-ES) = %v, want %v", got, want)
	}
	if got := WordLocale(store, "es-ES", "ECHO"); got != "es-ES" {
		t.Errorf("WordLocale(es-ES, ECHO) = %q, want es-ES", got)
	}
	if got := WordLocale(store, "es-ES", "COMPUTER"); got != Locale {
		t.Errorf("WordLocale(es-ES, COMPUTER) = %q, want the en-US fallback", got)
	}
	if got := WordLocale(store, "es-ES", "HEY_DISNEY"); got != "" {
		t.Errorf("WordLocale for a word not on the unit = %q, want empty", got)
	}
	if got := OfferedWords(t.TempDir(), Locale); !slices.Equal(got, []string{"ALEXA"}) {
		t.Errorf("OfferedWords with no copy = %v, want ALEXA alone", got)
	}
}

// Alexa reads "not set up" only where choosing it cannot work: no copy of the engine, and no Fire OS to
// copy it from.
func TestOfferedPhrase(t *testing.T) {
	t.Cleanup(func() { noFireOS.Store(false) })
	const missing = "Alexa (Amazon, not set up)"
	store := t.TempDir()
	swap(t, &StoreDir, store)
	check := func(what, locale, want string) {
		t.Helper()
		got, notSetUp := OfferedPhrase(store, locale, wordKeyword)
		if got != want || notSetUp != (want == missing) {
			t.Errorf("%s: %q, %v; want %q", what, got, notSetUp, want)
		}
	}
	withoutAdoptScript(t)
	check("a Show with no copy", Locale, missing)
	withAdoptScript(t)
	check("a Dot with Fire OS", Locale, WordPhrase)
	noFireOS.Store(true)
	check("a Dot whose script found no Fire OS", Locale, missing)
	noFireOS.Store(false)
	if err := os.WriteFile(filepath.Join(store, slotVolumesName), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	check("a Dot converted to TECHO5 only", Locale, missing)
	writeWord(t, store, "es-ES", wordKeyword)
	check("a copy for another language alone, which runs in that one", "de-DE", WordPhrase)
	check("a copy for the device's language", "es-ES", WordPhrase)
	writeWord(t, store, Locale, wordKeyword)
	check("a copy", "de-DE", WordPhrase)
}

// One helper hears two words: each set's word wakes only its own slot, and a STOP belongs to the set
// that reported it.
func TestRunnerTwoWordsOneHelper(t *testing.T) {
	store := t.TempDir()
	writeWord(t, store, Locale, "ALEXA")
	writeWord(t, store, Locale, "COMPUTER")
	fh := &fakeHelper{lines: make(chan sandbox.Detection, 8)}
	gotSets := make(chan []WordSet, 1)
	swap(t, &spawn, func(_ context.Context, _ string, sets []WordSet) (helper, error) {
		select {
		case gotSets <- sets:
		default:
		}
		return fh, nil
	})
	r := Start(store, Locale, []string{"ALEXA", "COMPUTER"}, nil)
	defer r.Stop()
	eventually(t, "never ready", r.Ready)
	sets := <-gotSets
	if want := []WordSet{{Word: "ALEXA", Locale: Locale}, {Word: "COMPUTER", Locale: Locale}}; !slices.Equal(sets, want) {
		t.Fatalf("spawned with %v, want %v", sets, want)
	}
	feedTo(t, r, fh, 200000)

	fh.lines <- sandbox.Detection{Keyword: "COMPUTER", Type: 2, Begin: 20000, End: 30000, Set: 1}
	eventually(t, "COMPUTER not heard", func() bool { return r.Heard("COMPUTER") })
	if r.Heard("ALEXA") {
		t.Fatal("COMPUTER woke ALEXA's slot")
	}
	// A keyword reported by the other word's set wakes nothing.
	fh.lines <- sandbox.Detection{Keyword: "COMPUTER", Type: 2, Begin: 80000, End: 90000, Set: 0}
	fh.lines <- sandbox.Detection{Keyword: "STOP", Type: 2, Begin: 31000, End: 40000, Set: 1}
	eventually(t, "COMPUTER's STOP not reported", func() bool { return r.HeardStop("COMPUTER") })
	if r.Heard("ALEXA") || r.HeardStop("ALEXA") || r.Heard("COMPUTER") {
		t.Fatal("a detection crossed sets")
	}
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 120000, End: 130000, Set: 0}
	eventually(t, "ALEXA not heard", func() bool { return r.Heard("ALEXA") })
	if r.Heard("COMPUTER") {
		t.Fatal("ALEXA woke COMPUTER's slot")
	}
}

// A word the unit has no copy of is given up on alone; the rest still run.
func TestRunnerWordNotAdopted(t *testing.T) {
	store := adoptedStore(t)
	fh := &fakeHelper{lines: make(chan sandbox.Detection, 1)}
	spawned := make(chan []WordSet, 1)
	swap(t, &spawn, func(_ context.Context, _ string, sets []WordSet) (helper, error) {
		select {
		case spawned <- sets:
		default:
		}
		return fh, nil
	})
	r := Start(store, Locale, []string{"ALEXA", "ECHO"}, nil)
	defer r.Stop()
	select {
	case sets := <-spawned:
		if want := []WordSet{{Word: "ALEXA", Locale: Locale}}; !slices.Equal(sets, want) {
			t.Fatalf("spawned with %v, want %v", sets, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("never spawned")
	}
	if why, ok := r.WordFailed("ECHO"); !ok || !strings.Contains(why, "Echo (Amazon's engine)") {
		t.Errorf("WordFailed(ECHO) = %q, %v", why, ok)
	}
	if _, ok := r.WordFailed("ALEXA"); ok {
		t.Error("ALEXA marked failed")
	}
	if _, failed := r.Failed(); failed {
		t.Error("the engine was given up on for one missing word")
	}
}

// writeOpConfig gives a held set the rules naming the words it wakes on, where Amazon's assembler puts
// them.
func writeOpConfig(t *testing.T, store, locale, folder string, names ...string) {
	t.Helper()
	var rules []string
	for _, n := range names {
		rules = append(rules, `{"name": "`+n+`", "next": "awake"}`)
	}
	cfg := `{"initial": "sleep", "awake": {"rules": [{"name": "STOP", "next": "sleep"}]}, "sleep": {"rules": [` + strings.Join(rules, ",") + `]}}`
	p := filepath.Join(store, DirName, "system/local/models/keyword", locale, folder, "BDPGeneratedFiles/op.cfg.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Hey Disney lives in the Alexa set: it is offered when that set wakes on it, runs in it (one decoder
// for both), wakes only its own slot, and takes the STOP that follows it.
func TestHeyDisneyInTheAlexaSet(t *testing.T) {
	swap(t, &adoptScript, filepath.Join(t.TempDir(), "none"))
	store := t.TempDir()
	writeWord(t, store, Locale, "ALEXA")
	writeWord(t, store, Locale, "COMPUTER")
	if got := OfferedWords(store, Locale); !slices.Equal(got, []string{"ALEXA", "COMPUTER"}) {
		t.Fatalf("without the rules OfferedWords = %v", got)
	}
	writeOpConfig(t, store, Locale, "ALEXA", "ALEXA", "HEY_DISNEY", "STOP")
	if got := OfferedWords(store, Locale); !slices.Equal(got, []string{"ALEXA", "COMPUTER", "HEY_DISNEY"}) {
		t.Fatalf("OfferedWords = %v, want Hey Disney beside Alexa", got)
	}
	if got := WordFolder(store, Locale, "HEY_DISNEY"); got != "ALEXA" {
		t.Fatalf("WordFolder(HEY_DISNEY) = %q", got)
	}
	if got := WordLocale(store, "de-DE", "HEY_DISNEY"); got != Locale {
		t.Fatalf("WordLocale(de-DE, HEY_DISNEY) = %q", got)
	}

	fh := &fakeHelper{lines: make(chan sandbox.Detection, 8)}
	gotSets := make(chan []WordSet, 1)
	swap(t, &spawn, func(_ context.Context, _ string, sets []WordSet) (helper, error) {
		select {
		case gotSets <- sets:
		default:
		}
		return fh, nil
	})
	r := Start(store, Locale, []string{"HEY_DISNEY", "COMPUTER", "ALEXA"}, nil)
	defer r.Stop()
	eventually(t, "never ready", r.Ready)
	if want := []WordSet{{Word: "ALEXA", Locale: Locale}, {Word: "COMPUTER", Locale: Locale}}; !slices.Equal(<-gotSets, want) {
		t.Fatal("the Alexa set was not loaded once for both of its words")
	}
	feedTo(t, r, fh, 400000)

	fh.lines <- sandbox.Detection{Keyword: "HEY_DISNEY", Type: 2, Begin: 20000, End: 30000, Set: 0}
	eventually(t, "HEY_DISNEY not heard", func() bool { return r.Heard("HEY_DISNEY") })
	if r.Heard("ALEXA") || r.Heard("COMPUTER") {
		t.Fatal("Hey Disney woke another slot")
	}
	fh.lines <- sandbox.Detection{Keyword: "STOP", Type: 2, Begin: 31000, End: 40000, Set: 0}
	eventually(t, "Hey Disney's STOP not reported", func() bool { return r.HeardStop("HEY_DISNEY") })
	if r.HeardStop("ALEXA") {
		t.Fatal("the STOP went to Alexa, which was not woken")
	}
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 100000, End: 110000, Set: 0}
	eventually(t, "ALEXA not heard", func() bool { return r.Heard("ALEXA") })
	if r.Heard("HEY_DISNEY") {
		t.Fatal("Alexa woke Hey Disney's slot")
	}

	// Alexa alone: the set's Hey Disney wakes nothing.
	r.Stop()
	fh2 := &fakeHelper{lines: make(chan sandbox.Detection, 8)}
	swap(t, &spawn, func(context.Context, string, []WordSet) (helper, error) { return fh2, nil })
	r2 := Start(store, Locale, []string{"ALEXA"}, nil)
	defer r2.Stop()
	eventually(t, "never ready", r2.Ready)
	feedTo(t, r2, fh2, 200000)
	fh2.lines <- sandbox.Detection{Keyword: "HEY_DISNEY", Type: 2, Begin: 20000, End: 30000, Set: 0}
	fh2.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 60000, End: 70000, Set: 0}
	eventually(t, "ALEXA not heard", func() bool { return r2.Heard("ALEXA") })
	if r2.Heard("HEY_DISNEY") {
		t.Fatal("Hey Disney heard though not chosen")
	}
}

// A word held in one other language alone is offered and runs in it, whatever the device speaks
// (techo5-dot#127: a German Ziggy beside an engine copy that lists no German).
func TestAWordHeldInAnotherLanguageIsOffered(t *testing.T) {
	swap(t, &adoptScript, filepath.Join(t.TempDir(), "none"))
	store := t.TempDir()
	for _, w := range []string{"ALEXA", "ECHO"} {
		writeWord(t, store, Locale, w)
	}
	writeWord(t, store, "de-DE", "ECHO")
	writeWord(t, store, "de-DE", "ZIGGY")
	for _, active := range []string{Locale, "fr-FR", "de-DE"} {
		if got := OfferedWords(store, active); !slices.Equal(got, []string{"ALEXA", "ECHO", "ZIGGY"}) {
			t.Errorf("OfferedWords(%s) = %v", active, got)
		}
		if got := WordLocale(store, active, "ZIGGY"); got != "de-DE" {
			t.Errorf("WordLocale(%s, ZIGGY) = %q", active, got)
		}
	}
	if got := WordLocale(store, "fr-FR", "ECHO"); got != Locale {
		t.Errorf("WordLocale(fr-FR, ECHO) = %q, want en-US before any other", got)
	}
}
