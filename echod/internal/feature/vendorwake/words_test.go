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
	if got := OfferedWords(t.TempDir(), Locale); len(got) != 0 {
		t.Errorf("OfferedWords with no copy and no adopt script = %v, want none", got)
	}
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
	if want := []WordSet{{"ALEXA", Locale}, {"COMPUTER", Locale}}; !slices.Equal(sets, want) {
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
		if want := []WordSet{{"ALEXA", Locale}}; !slices.Equal(sets, want) {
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
