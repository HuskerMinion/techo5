package vendorwake

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/sandbox"
)

// writeManifest writes a minimal pryon.manifest for locale into store.
func writeManifest(t *testing.T, store, locale string) {
	t.Helper()
	m, err := sandbox.DefaultManifest(locale)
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

// writeStoreManifest writes a minimal manifest.json into store with buildID and availableLocales.
func writeStoreManifest(t *testing.T, store, buildID string, locales, available []string) {
	t.Helper()
	m := Manifest{
		Version:          manifestVersion,
		BuildID:          buildID,
		Locales:          locales,
		AvailableLocales: available,
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(store, DirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestName), append(data, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

// adoptedStore makes a store that already holds the en-US manifest.
func adoptedStore(t *testing.T) string {
	t.Helper()
	store := t.TempDir()
	writeManifest(t, store, Locale)
	return store
}

type fakeHelper struct {
	mu      sync.Mutex
	frames  int
	lines   chan sandbox.Detection
	closed  bool
	writeFn func([]int16) error
}

func (f *fakeHelper) Write(pcm []int16) error {
	if f.writeFn != nil {
		return f.writeFn(pcm)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.frames++
	return nil
}
func (f *fakeHelper) Lines() <-chan sandbox.Detection { return f.lines }
func (f *fakeHelper) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func swap[T any](t *testing.T, p *T, v T) {
	old := *p
	*p = v
	t.Cleanup(func() { *p = old })
}

func withAdoptScript(t *testing.T) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "techo5-vendor-wake-adopt")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	swap(t, &adoptScript, p)
}

func withoutAdoptScript(t *testing.T) {
	t.Helper()
	swap(t, &adoptScript, filepath.Join(t.TempDir(), "missing-adopt"))
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal(what)
}

// A unit whose Fire OS has no engine gives up with a reason for the owner, and never spawns.
func TestRunnerAdoptFailureIsReported(t *testing.T) {
	withAdoptScript(t)
	swap(t, &adoptRun, func(context.Context, string, string) (string, int, error) { return "no engine\n", 6, nil })
	swap(t, &spawn, func(context.Context, string, []WordSet) (helper, error) {
		t.Error("spawned without an adopted engine")
		return nil, errors.New("no")
	})
	r := Start(t.TempDir(), Locale, nil, nil)
	defer r.Stop()
	eventually(t, "no failure reported", func() bool { _, ok := r.Failed(); return ok })
	if msg, _ := r.Failed(); !strings.Contains(msg, "no Amazon wake engine") {
		t.Errorf("reason %q", msg)
	}
}

// Adopting succeeds when the script leaves the manifest; a script that says 0 but leaves none fails.
func TestEnsureAdopted(t *testing.T) {
	withAdoptScript(t)
	store := t.TempDir()
	swap(t, &adoptRun, func(context.Context, string, string) (string, int, error) { return "", 0, nil })
	if _, err := EnsureAdopted(context.Background(), store, Locale); err == nil {
		t.Fatal("no manifest after adopting: want an error")
	}
	calls := 0
	swap(t, &adoptRun, func(context.Context, string, string) (string, int, error) { calls++; return "", 0, nil })
	if got, err := EnsureAdopted(context.Background(), adoptedStore(t), Locale); err != nil || got != Locale || calls != 0 {
		t.Fatalf("already adopted: locale=%q err=%v calls=%d", got, err, calls)
	}
}

// Requesting a non-default locale adopts and returns it when Fire OS has it, skips adopting once it
// is already in the store, falls back to en-US when Fire OS only has en-US, and fails when neither
// is present.
func TestEnsureAdoptedLocaleAndFallback(t *testing.T) {
	withAdoptScript(t)
	t.Run("requested locale present", func(t *testing.T) {
		store := t.TempDir()
		var gotLocales string
		calls := 0
		swap(t, &adoptRun, func(_ context.Context, locales, _ string) (string, int, error) {
			calls++
			gotLocales = locales
			writeManifest(t, store, Locale)
			for _, loc := range strings.Split(locales, ",") {
				if loc == "fr-FR" {
					writeManifest(t, store, loc)
				}
			}
			return "", 0, nil
		})
		active, err := EnsureAdopted(context.Background(), store, "fr-FR")
		if err != nil || active != "fr-FR" || gotLocales != "fr-FR,fr-CA" || calls != 1 {
			t.Fatalf("first call: active=%q gotLocales=%q calls=%d err=%v", active, gotLocales, calls, err)
		}
		active, err = EnsureAdopted(context.Background(), store, "fr-FR")
		if err != nil || active != "fr-FR" || calls != 1 {
			t.Fatalf("second call should reuse store: active=%q calls=%d err=%v", active, calls, err)
		}
	})

	t.Run("requested locale absent falls back to en-US", func(t *testing.T) {
		store := t.TempDir()
		var gotLocales string
		swap(t, &adoptRun, func(_ context.Context, locales, _ string) (string, int, error) {
			gotLocales = locales
			writeManifest(t, store, Locale)
			return "", 0, nil
		})
		active, err := EnsureAdopted(context.Background(), store, "fr-FR")
		if err != nil || active != Locale || gotLocales != "fr-FR,fr-CA" {
			t.Fatalf("fallback: active=%q gotLocales=%q err=%v", active, gotLocales, err)
		}
	})

	t.Run("neither requested nor en-US present fails", func(t *testing.T) {
		store := t.TempDir()
		swap(t, &adoptRun, func(context.Context, string, string) (string, int, error) { return "", 0, nil })
		if active, err := EnsureAdopted(context.Background(), store, "fr-FR"); err == nil {
			t.Fatalf("expected error, got active=%q", active)
		}
	})
}

// EnsureAdopted keeps <store>/vendor-wake/want aligned with the resolved locale so boot-time
// adoption preserves it: writes once, skips rewriting when unchanged, and removes want when
// plain en-US is chosen or fallen back to.
func TestEnsureAdoptedUpdatesWantFile(t *testing.T) {
	withAdoptScript(t)
	store := t.TempDir()
	wantPath := filepath.Join(store, DirName, WantName)
	calls := 0
	swap(t, &adoptRun, func(_ context.Context, locales, _ string) (string, int, error) {
		calls++
		writeManifest(t, store, Locale)
		for _, loc := range strings.Split(locales, ",") {
			if loc == "es-MX" {
				writeManifest(t, store, loc)
			}
		}
		return "", 0, nil
	})

	active, err := EnsureAdopted(context.Background(), store, "es-MX")
	if err != nil || active != "es-MX" || calls != 1 {
		t.Fatalf("first EnsureAdopted(es-MX): active=%q calls=%d err=%v", active, calls, err)
	}
	got, err := os.ReadFile(wantPath)
	if err != nil || string(got) != "es-MX\n" {
		t.Fatalf("want after es-MX = %q (err=%v), want %q", got, err, "es-MX\n")
	}

	// Second call with the same locale reuses the store and does not rewrite want.
	past := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(wantPath, past, past); err != nil {
		t.Fatal(err)
	}
	active, err = EnsureAdopted(context.Background(), store, "es-MX")
	if err != nil || active != "es-MX" || calls != 1 {
		t.Fatalf("second EnsureAdopted(es-MX): active=%q calls=%d err=%v", active, calls, err)
	}
	st, err := os.Lstat(wantPath)
	if err != nil {
		t.Fatal(err)
	}
	if !st.ModTime().Equal(past) {
		t.Fatalf("want rewritten on unchanged EnsureAdopted: mtime=%v, want %v", st.ModTime(), past)
	}

	// Switching to plain en-US removes want.
	active, err = EnsureAdopted(context.Background(), store, Locale)
	if err != nil || active != Locale || calls != 1 {
		t.Fatalf("EnsureAdopted(en-US): active=%q calls=%d err=%v", active, calls, err)
	}
	if _, err := os.Lstat(wantPath); !os.IsNotExist(err) {
		t.Fatalf("want should be removed for en-US (err=%v)", err)
	}

	// Falling back from a missing locale to en-US also removes any prior want file.
	if err := WriteWantLocales(store, "es-MX"); err != nil {
		t.Fatal(err)
	}
	active, err = EnsureAdopted(context.Background(), store, "de-DE")
	if err != nil || active != Locale || calls != 2 {
		t.Fatalf("EnsureAdopted(de-DE fallback): active=%q calls=%d err=%v", active, calls, err)
	}
	if _, err := os.Lstat(wantPath); !os.IsNotExist(err) {
		t.Fatalf("want should be removed after fallback to en-US (err=%v)", err)
	}
}

// When the requested region is absent from Fire OS, EnsureAdopted tries the unit's other regions
// for the same language (such as Echo 2nd gen's es-MX and es-US when es-ES is absent) before
// falling back to en-US.
func TestEnsureAdoptedSameLanguageRegionalFallback(t *testing.T) {
	withAdoptScript(t)
	t.Run("Echo 2 Spanish without manifest adopts and selects es-US", func(t *testing.T) {
		store := t.TempDir()
		var gotArgs []string
		swap(t, &adoptRun, func(_ context.Context, locales, _ string) (string, int, error) {
			gotArgs = append(gotArgs, locales)
			writeManifest(t, store, Locale)
			for _, loc := range strings.Split(locales, ",") {
				if loc == "es-MX" || loc == "es-US" {
					writeManifest(t, store, loc)
				}
			}
			return "", 0, nil
		})

		active, err := EnsureAdopted(context.Background(), store, "es-ES")
		if err != nil || active != "es-US" {
			t.Fatalf("EnsureAdopted(es-ES) = %q, %v; want es-US, nil", active, err)
		}
		if !slices.Equal(gotArgs, []string{"es-ES,es-US,es-MX"}) {
			t.Fatalf("adoptRun args = %v, want [es-ES,es-US,es-MX]", gotArgs)
		}
		gotWant, err := os.ReadFile(filepath.Join(store, DirName, WantName))
		// Only the locale in use: es-MX, copied too by the first adoption, drops out at the next boot.
		if err != nil || string(gotWant) != "es-US\n" {
			t.Fatalf("want = %q (err=%v), want %q", gotWant, err, "es-US\n")
		}

		// Second call for es-ES remembers es-ES is absent and reuses es-US without re-adopting.
		active, err = EnsureAdopted(context.Background(), store, "es-ES")
		if err != nil || active != "es-US" || len(gotArgs) != 1 {
			t.Fatalf("second EnsureAdopted(es-ES) = %q, %v (calls=%d)", active, err, len(gotArgs))
		}
		// Explicit es-MX is already adopted and reused directly.
		active, err = EnsureAdopted(context.Background(), store, "es-MX")
		if err != nil || active != "es-MX" || len(gotArgs) != 1 {
			t.Fatalf("EnsureAdopted(es-MX) = %q, %v (calls=%d)", active, err, len(gotArgs))
		}
	})

	t.Run("manifest available_locales narrows adoptRun to the unit's matching region", func(t *testing.T) {
		store := adoptedStore(t)
		writeStoreManifest(t, store, "NS6575/8349", []string{"en-US"}, []string{"en-US", "es-MX", "es-US"})
		var gotArgs []string
		swap(t, &adoptRun, func(_ context.Context, locales, _ string) (string, int, error) {
			gotArgs = append(gotArgs, locales)
			for _, loc := range strings.Split(locales, ",") {
				if loc == "es-MX" || loc == "es-US" {
					writeManifest(t, store, loc)
				}
			}
			return "", 0, nil
		})

		active, err := EnsureAdopted(context.Background(), store, "es-ES")
		if err != nil || active != "es-US" {
			t.Fatalf("EnsureAdopted(es-ES) = %q, %v; want es-US, nil", active, err)
		}
		if !slices.Equal(gotArgs, []string{"es-US"}) {
			t.Fatalf("adoptRun args = %v, want [es-US]", gotArgs)
		}
	})

	t.Run("unlisted region discovered in manifest is adopted on follow-up", func(t *testing.T) {
		store := t.TempDir()
		var gotArgs []string
		swap(t, &adoptRun, func(_ context.Context, locales, _ string) (string, int, error) {
			gotArgs = append(gotArgs, locales)
			writeManifest(t, store, Locale)
			adopted := []string{Locale}
			for _, loc := range strings.Split(locales, ",") {
				if loc == "es-AR" {
					writeManifest(t, store, loc)
					adopted = append(adopted, loc)
				}
			}
			writeStoreManifest(t, store, "NS6575/8349", adopted, []string{"en-US", "es-AR"})
			return "", 0, nil
		})

		active, err := EnsureAdopted(context.Background(), store, "es-ES")
		if err != nil || active != "es-AR" {
			t.Fatalf("EnsureAdopted(es-ES) = %q, %v; want es-AR, nil", active, err)
		}
		if !slices.Equal(gotArgs, []string{"es-ES,es-US,es-MX", "es-AR"}) {
			t.Fatalf("adoptRun args = %v, want [es-ES,es-US,es-MX es-AR]", gotArgs)
		}
	})
}

// On an en-US-only unit, EnsureAdopted runs Fire OS adoption once per absent locale, remembers the
// result in memory and on disk without rewriting flash on steady-state starts, and re-checks when
// the wanted locale or Fire OS build changes.
func TestEnsureAdoptedCachesMissingLocales(t *testing.T) {
	withAdoptScript(t)
	t.Run("remembers absent locale across starts and restarts until locale or build changes", func(t *testing.T) {
		store := adoptedStore(t)
		writeStoreManifest(t, store, "NS1000/1", []string{Locale}, nil)
		calls := 0
		swap(t, &adoptRun, func(_ context.Context, _, _ string) (string, int, error) {
			calls++
			writeManifest(t, store, Locale)
			return "", 0, nil
		})

		// First attempt for fr-FR invokes the adopt script once and falls back to en-US.
		active, err := EnsureAdopted(context.Background(), store, "fr-FR")
		if err != nil || active != Locale || calls != 1 {
			t.Fatalf("first fr-FR: active=%q calls=%d err=%v", active, calls, err)
		}

		// Repeat call hits the in-memory cache and skips the adopt script.
		active, err = EnsureAdopted(context.Background(), store, "fr-FR")
		if err != nil || active != Locale || calls != 1 {
			t.Fatalf("second fr-FR (in-memory): active=%q calls=%d err=%v", active, calls, err)
		}

		// Simulate process restart by dropping the in-memory cache; the on-disk cache
		// next to the manifest avoids re-running adopt and is not rewritten.
		missingPath := filepath.Join(store, DirName, MissingName)
		past := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
		if err := os.Chtimes(missingPath, past, past); err != nil {
			t.Fatalf("missing cache file not written: %v", err)
		}
		forgetMissing(store)

		active, err = EnsureAdopted(context.Background(), store, "fr-FR")
		if err != nil || active != Locale || calls != 1 {
			t.Fatalf("third fr-FR (after restart): active=%q calls=%d err=%v", active, calls, err)
		}
		if st, err := os.Lstat(missingPath); err != nil {
			t.Fatalf("stat missing cache after steady-state start: %v", err)
		} else if !st.ModTime().Equal(past) {
			t.Fatalf("missing cache rewritten on steady-state start: mtime=%v want %v", st.ModTime(), past)
		}

		// Switching to a different wanted locale runs the adopt script once for it.
		active, err = EnsureAdopted(context.Background(), store, "de-DE")
		if err != nil || active != Locale || calls != 2 {
			t.Fatalf("de-DE: active=%q calls=%d err=%v", active, calls, err)
		}
		active, err = EnsureAdopted(context.Background(), store, "de-DE")
		if err != nil || active != Locale || calls != 2 {
			t.Fatalf("second de-DE: active=%q calls=%d err=%v", active, calls, err)
		}
		active, err = EnsureAdopted(context.Background(), store, "fr-FR")
		if err != nil || active != Locale || calls != 2 {
			t.Fatalf("fr-FR after de-DE: active=%q calls=%d err=%v", active, calls, err)
		}

		// A new Fire OS build invalidates the cached stamp so the next start checks again.
		writeStoreManifest(t, store, "NS2000/2", []string{Locale}, nil)
		active, err = EnsureAdopted(context.Background(), store, "fr-FR")
		if err != nil || active != Locale || calls != 3 {
			t.Fatalf("fr-FR after Fire OS build change: active=%q calls=%d err=%v", active, calls, err)
		}
	})

	t.Run("manifest available_locales skips adopt and writes no missing file", func(t *testing.T) {
		store := adoptedStore(t)
		writeStoreManifest(t, store, "NS6575/8349", []string{Locale}, []string{Locale})
		calls := 0
		swap(t, &adoptRun, func(context.Context, string, string) (string, int, error) {
			calls++
			return "", 0, nil
		})

		active, err := EnsureAdopted(context.Background(), store, "fr-FR")
		if err != nil || active != Locale || calls != 0 {
			t.Fatalf("fr-FR with manifest available_locales=[en-US]: active=%q calls=%d err=%v", active, calls, err)
		}
		if _, err := os.Lstat(filepath.Join(store, DirName, MissingName)); !os.IsNotExist(err) {
			t.Fatalf("missing file should not be written when manifest already covers it (err=%v)", err)
		}
	})

	t.Run("transient adopt error is not cached as missing", func(t *testing.T) {
		store := adoptedStore(t)
		calls := 0
		swap(t, &adoptRun, func(_ context.Context, locales, _ string) (string, int, error) {
			calls++
			if calls == 1 {
				return "busy", 4, nil
			}
			for _, loc := range strings.Split(locales, ",") {
				if loc == "fr-FR" {
					writeManifest(t, store, loc)
				}
			}
			return "", 0, nil
		})

		if _, err := EnsureAdopted(context.Background(), store, "fr-FR"); !errors.Is(err, errAdoptBusy) {
			t.Fatalf("first call err = %v, want errAdoptBusy", err)
		}
		active, err := EnsureAdopted(context.Background(), store, "fr-FR")
		if err != nil || active != "fr-FR" || calls != 2 {
			t.Fatalf("retry after busy: active=%q calls=%d err=%v", active, calls, err)
		}
	})
}

// Runner spawns the helper with the requested locale when Fire OS has it, and with en-US when Fire
// OS only has en-US.
func TestRunnerSpawnsActiveLocale(t *testing.T) {
	withAdoptScript(t)
	t.Run("uses requested locale", func(t *testing.T) {
		store := t.TempDir()
		swap(t, &adoptRun, func(_ context.Context, locales, _ string) (string, int, error) {
			writeManifest(t, store, Locale)
			for _, loc := range strings.Split(locales, ",") {
				if loc == "fr-FR" {
					writeManifest(t, store, loc)
				}
			}
			return "", 0, nil
		})
		spawnedLocale := make(chan string, 1)
		swap(t, &spawn, func(_ context.Context, _ string, sets []WordSet) (helper, error) {
			select {
			case spawnedLocale <- sets[0].Locale:
			default:
			}
			return &fakeHelper{lines: make(chan sandbox.Detection)}, nil
		})
		r := Start(store, "fr-FR", nil, nil)
		defer r.Stop()
		select {
		case got := <-spawnedLocale:
			if got != "fr-FR" {
				t.Fatalf("spawned locale = %q, want fr-FR", got)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("never spawned")
		}
		if got := r.ActiveLocale(); got != "fr-FR" {
			t.Fatalf("ActiveLocale() = %q, want fr-FR", got)
		}
	})

	t.Run("falls back to en-US", func(t *testing.T) {
		store := t.TempDir()
		swap(t, &adoptRun, func(_ context.Context, _, _ string) (string, int, error) {
			writeManifest(t, store, Locale)
			return "", 0, nil
		})
		spawnedLocale := make(chan string, 1)
		swap(t, &spawn, func(_ context.Context, _ string, sets []WordSet) (helper, error) {
			select {
			case spawnedLocale <- sets[0].Locale:
			default:
			}
			return &fakeHelper{lines: make(chan sandbox.Detection)}, nil
		})
		r := Start(store, "de-DE", nil, nil)
		defer r.Stop()
		select {
		case got := <-spawnedLocale:
			if got != Locale {
				t.Fatalf("spawned locale = %q, want %q", got, Locale)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("never spawned")
		}
		if got := r.ActiveLocale(); got != Locale {
			t.Fatalf("ActiveLocale() = %q, want %q", got, Locale)
		}
		if why, failed := r.Failed(); failed {
			t.Fatalf("gave up on fallback: %s", why)
		}
	})
}

// Frames reach the helper; an accepted detection is heard once, a turned-down candidate never.
func TestRunnerFeedsAndHears(t *testing.T) {
	fh := &fakeHelper{lines: make(chan sandbox.Detection, 4)}
	swap(t, &spawn, func(context.Context, string, []WordSet) (helper, error) { return fh, nil })
	r := Start(adoptedStore(t), Locale, nil, nil)
	defer r.Stop()
	eventually(t, "frames never reached the helper", func() bool {
		r.Feed(make([]int16, 320))
		fh.mu.Lock()
		defer fh.mu.Unlock()
		return fh.frames > 0
	})
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 0}
	time.Sleep(50 * time.Millisecond)
	if r.Heard(wordKeyword) {
		t.Fatal("a turned-down candidate was heard")
	}
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2}
	eventually(t, "accepted detection not heard", r.heardAlexa)
	if r.Heard(wordKeyword) {
		t.Error("heard twice for one detection")
	}
}

// One word reported twice (the Dot 4 and Dot 5 engine's second report, beginning inside the first) wakes
// once, a STOP the ALEXA set spots right after it reports a stop rather than a second wake, and the next
// word wakes again (bench Dot 5).
func TestRunnerHearsEachWordOnce(t *testing.T) {
	fh := &fakeHelper{lines: make(chan sandbox.Detection, 4)}
	swap(t, &spawn, func(context.Context, string, []WordSet) (helper, error) { return fh, nil })
	r := Start(adoptedStore(t), Locale, nil, nil)
	defer r.Stop()
	eventually(t, "never ready", r.Ready)
	feedTo(t, r, fh, 160000)
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 111040, End: 120000}
	eventually(t, "first report not heard", r.heardAlexa)
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 118880, End: 136320}
	fh.lines <- sandbox.Detection{Keyword: "STOP", Type: 2, Begin: 137000, End: 142000}
	eventually(t, "STOP after ALEXA not reported", r.heardStopAlexa)
	if r.Heard(wordKeyword) {
		t.Fatal("the same word, or its STOP, was heard as a wake again")
	}
	if r.HeardStop(wordKeyword) {
		t.Fatal("STOP reported twice for one detection")
	}
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 150560, End: 158400}
	eventually(t, "the next word not heard", r.heardAlexa)
}

// STOP is reported only once within stopWindowSamples (2 s) after an accepted ALEXA wake; STOP alone,
// outside the window, at or before the wake's end, turned down (Type 0), or after a duplicate ALEXA
// report is ignored.
func TestRunnerStopWindow(t *testing.T) {
	fh := &fakeHelper{lines: make(chan sandbox.Detection, 16)}
	swap(t, &spawn, func(context.Context, string, []WordSet) (helper, error) { return fh, nil })
	r := Start(adoptedStore(t), Locale, nil, nil)
	defer r.Stop()
	eventually(t, "never ready", r.Ready)
	feedTo(t, r, fh, 160000)

	// STOP without a preceding ALEXA is ignored.
	fh.lines <- sandbox.Detection{Keyword: "STOP", Type: 2, Begin: 1000, End: 8000}
	time.Sleep(50 * time.Millisecond)
	if r.Heard(wordKeyword) || r.HeardStop(wordKeyword) {
		t.Fatal("STOP alone woke or stopped without a preceding ALEXA")
	}

	// ALEXA followed by a candidate STOP (Type 0), an out-of-order STOP ending at wakeEnd, and then
	// an accepted STOP right at the 2 s window edge: only the accepted STOP fires, once.
	const wake1End = 32000
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 20000, End: wake1End}
	eventually(t, "wake 1 not heard", r.heardAlexa)
	fh.lines <- sandbox.Detection{Keyword: "STOP", Type: 0, Begin: wake1End + 1000, End: wake1End + 6000}
	fh.lines <- sandbox.Detection{Keyword: "STOP", Type: 2, Begin: wake1End - 4000, End: wake1End}
	time.Sleep(50 * time.Millisecond)
	if r.HeardStop(wordKeyword) {
		t.Fatal("candidate STOP or STOP at wakeEnd fired")
	}
	fh.lines <- sandbox.Detection{Keyword: "STOP", Type: 2, Begin: wake1End + 24000, End: wake1End + stopWindowSamples}
	eventually(t, "STOP at window edge not reported", r.heardStopAlexa)
	// A second STOP for the same wake and a duplicate overlapping ALEXA after it do not fire or re-arm.
	fh.lines <- sandbox.Detection{Keyword: "STOP", Type: 2, Begin: wake1End + 26000, End: wake1End + stopWindowSamples}
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: wake1End - 1000, End: wake1End + 8000}
	fh.lines <- sandbox.Detection{Keyword: "STOP", Type: 2, Begin: wake1End + 9000, End: wake1End + 14000}
	time.Sleep(50 * time.Millisecond)
	if r.Heard(wordKeyword) || r.HeardStop(wordKeyword) {
		t.Fatal("second STOP or duplicate ALEXA woke or re-armed STOP")
	}

	// ALEXA followed by STOP just past the 2 s window (wakeEnd + stopWindowSamples + 1) is ignored.
	const wake2End = 120000
	fh.lines <- sandbox.Detection{Keyword: "ALEXA", Type: 2, Begin: 110000, End: wake2End}
	eventually(t, "wake 2 not heard", r.heardAlexa)
	fh.lines <- sandbox.Detection{Keyword: "STOP", Type: 2, Begin: wake2End + 25000, End: wake2End + stopWindowSamples + 1}
	time.Sleep(50 * time.Millisecond)
	if r.HeardStop(wordKeyword) {
		t.Fatal("STOP outside the 2 s window was reported")
	}
}

// A helper that keeps stopping is restarted with a pause, then given up on after crashCap stops.
func TestRunnerGivesUpAfterCrashes(t *testing.T) {
	swap(t, &backoffMin, time.Millisecond)
	swap(t, &backoffMax, 4*time.Millisecond)
	var mu sync.Mutex
	spawns := 0
	swap(t, &spawn, func(context.Context, string, []WordSet) (helper, error) {
		mu.Lock()
		spawns++
		mu.Unlock()
		lines := make(chan sandbox.Detection)
		close(lines) // ends at once, as a crashed helper's output does
		return &fakeHelper{lines: lines}, nil
	})
	r := Start(adoptedStore(t), Locale, nil, nil)
	defer r.Stop()
	eventually(t, "never gave up", func() bool { _, ok := r.Failed(); return ok })
	mu.Lock()
	defer mu.Unlock()
	if spawns != crashCap {
		t.Errorf("spawned %d times, want %d", spawns, crashCap)
	}
}

// namelessHelper is a helper whose engine has reported n words with no keyword.
type namelessHelper struct {
	fakeHelper
	n atomic.Uint64
}

func (f *namelessHelper) DroppedInvalidKeywords() uint64 { return f.n.Load() }

// An engine that only ever reports words with no keyword (Fire OS 6.5.5.9's, #866) can't wake the device: it
// is given up on, once, with what to do. One that has named a word, as the Echo 2nd gen's does, is kept.
func TestRunnerGivesUpOnANamelessEngine(t *testing.T) {
	for _, named := range []bool{false, true} {
		fh := &namelessHelper{fakeHelper: fakeHelper{lines: make(chan sandbox.Detection, 4)}}
		var spawns atomic.Int64
		swap(t, &spawn, func(context.Context, string, []WordSet) (helper, error) { spawns.Add(1); return fh, nil })
		r := Start(adoptedStore(t), Locale, nil, nil)
		t.Cleanup(r.Stop)
		eventually(t, "never ready", r.Ready)
		if named {
			fh.lines <- sandbox.Detection{Keyword: wordKeyword, Type: 2, Begin: 100, End: 8000}
			eventually(t, "wake not heard", r.heardAlexa)
		}
		fh.n.Store(namelessCap - 1)
		r.Feed(make([]int16, 320))
		time.Sleep(30 * time.Millisecond)
		if why, failed := r.Failed(); failed {
			t.Fatalf("named %v: given up under the cap: %s", named, why)
		}
		fh.n.Store(namelessCap)
		if named {
			r.Feed(make([]int16, 320))
			time.Sleep(30 * time.Millisecond)
			if why, failed := r.Failed(); failed {
				t.Errorf("an engine that names its words was given up on: %s", why)
			}
			continue
		}
		eventually(t, "never gave up", func() bool { r.Feed(make([]int16, 320)); _, ok := r.Failed(); return ok })
		why, _ := r.Failed()
		if !strings.Contains(why, "Fire OS") || !strings.Contains(why, "newer full Fire OS update file") {
			t.Errorf("reason %q does not say what to do", why)
		}
		if spawns.Load() != 1 {
			t.Errorf("started %d times, want 1", spawns.Load())
		}
	}
}

// An engine that crashes every time before it is ready (Fire OS 6.5.4's, #866) says to bring a newer one; a
// sandbox that fails to start it does not blame the engine.
func TestRunnerSaysWhyItNeverStarted(t *testing.T) {
	swap(t, &backoffMin, time.Millisecond)
	swap(t, &backoffMax, 4*time.Millisecond)
	for text, newer := range map[string]bool{
		"helper exited before READY (signal: segmentation fault)": true,
		"fork/exec: resource temporarily unavailable":             false,
	} {
		swap(t, &spawn, func(context.Context, string, []WordSet) (helper, error) { return nil, errors.New(text) })
		r := Start(adoptedStore(t), Locale, nil, nil)
		t.Cleanup(r.Stop)
		eventually(t, "never gave up", func() bool { _, ok := r.Failed(); return ok })
		if why, _ := r.Failed(); strings.Contains(why, "newer full Fire OS update file") != newer {
			t.Errorf("%s: reason %q", text, why)
		}
	}
}

// Feed never blocks, however far behind the engine is.
func TestRunnerFeedNeverBlocks(t *testing.T) {
	withAdoptScript(t)
	swap(t, &adoptRun, func(ctx context.Context, _, _ string) (string, int, error) { <-ctx.Done(); return "", 1, nil })
	r := Start(t.TempDir(), Locale, nil, nil)
	defer r.Stop()
	start := time.Now()
	for i := 0; i < 10*frameQueue; i++ {
		r.Feed(make([]int16, 320))
	}
	if time.Since(start) > time.Second || r.dropped.Load() == 0 {
		t.Fatalf("took %v, dropped %d", time.Since(start), r.dropped.Load())
	}
}

// A copy still held by the word's previous run (let go a moment ago) is waited out, not reported.
func TestRunnerWaitsOutABusyCopy(t *testing.T) {
	withAdoptScript(t)
	swap(t, &busyRetry, time.Millisecond)
	store := t.TempDir()
	var mu sync.Mutex
	tries := 0
	swap(t, &adoptRun, func(context.Context, string, string) (string, int, error) {
		mu.Lock()
		defer mu.Unlock()
		if tries++; tries < 3 {
			return "busy", 4, nil
		}
		// The third try finds the copy free and adopts.
		m, _ := sandbox.DefaultManifest(Locale)
		p := filepath.Join(store, DirName, filepath.FromSlash(strings.TrimPrefix(m, "/")))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte("m"), 0o644)
		return "", 0, nil
	})
	fh := &fakeHelper{lines: make(chan sandbox.Detection)}
	spawned := make(chan struct{}, 1)
	swap(t, &spawn, func(context.Context, string, []WordSet) (helper, error) {
		select {
		case spawned <- struct{}{}:
		default:
		}
		return fh, nil
	})
	r := Start(store, Locale, nil, nil)
	defer r.Stop()
	select {
	case <-spawned:
	case <-time.After(3 * time.Second):
		t.Fatal("never spawned after the copy came free")
	}
	if why, failed := r.Failed(); failed {
		t.Fatalf("gave up: %s", why)
	}
}

// A Runner waits for the one before it to end, and is not ready until its helper is up.
func TestRunnerWaitsForThePreviousAndReportsReady(t *testing.T) {
	fh := &fakeHelper{lines: make(chan sandbox.Detection)}
	swap(t, &spawn, func(context.Context, string, []WordSet) (helper, error) { return fh, nil })
	prev := make(chan struct{})
	r := Start(adoptedStore(t), Locale, nil, prev)
	defer r.Stop()
	time.Sleep(50 * time.Millisecond)
	if r.Ready() {
		t.Fatal("ready while the previous one still runs")
	}
	close(prev)
	eventually(t, "never ready", r.Ready)
}

// Stopped while it waits for the previous one, a Runner ends without starting anything, and is done only
// once the previous one is: a word chosen again after it must still wait for that helper (release review).
func TestRunnerStoppedWhileWaiting(t *testing.T) {
	swap(t, &spawn, func(context.Context, string, []WordSet) (helper, error) {
		t.Error("spawned")
		return nil, errors.New("no")
	})
	prev := make(chan struct{})
	r := Start(adoptedStore(t), Locale, nil, prev)
	if r.StopWithin(100 * time.Millisecond) {
		t.Fatal("done while the previous one still runs")
	}
	close(prev)
	if !r.StopWithin(time.Second) {
		t.Fatal("did not stop")
	}
}

// Stopped mid-copy, the script's whole process group gets SIGTERM: its long child ends at once and its
// trap runs (which on a Dot unmounts Fire OS and frees the lock), well inside the wait.
func TestAdoptRunStopsTheScriptsGroupGently(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "adopt")
	mark := filepath.Join(dir, "trapped")
	body := "#!/bin/sh\ntrap 'echo yes > " + mark + "; exit 143' TERM\nsleep 60\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	swap(t, &adoptScript, script)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _, err := adoptRun(ctx, Locale, "")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want the deadline", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("took %v: the child was not stopped with the script", took)
	}
	if b, _ := os.ReadFile(mark); strings.TrimSpace(string(b)) != "yes" {
		t.Error("the script's TERM trap did not run")
	}
}

type capturedRecord struct {
	level slog.Level
	msg   string
	attrs map[string]any
}

type logCapture struct {
	mu      sync.Mutex
	records []capturedRecord
}

func (c *logCapture) Enabled(context.Context, slog.Level) bool { return true }

func (c *logCapture) Handle(_ context.Context, r slog.Record) error {
	attrs := make(map[string]any, r.NumAttrs())
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.Any()
		return true
	})
	c.mu.Lock()
	c.records = append(c.records, capturedRecord{
		level: r.Level,
		msg:   r.Message,
		attrs: attrs,
	})
	c.mu.Unlock()
	return nil
}

func (c *logCapture) WithAttrs([]slog.Attr) slog.Handler { return c }
func (c *logCapture) WithGroup(string) slog.Handler      { return c }

func (c *logCapture) matching(level slog.Level, msg string) []capturedRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []capturedRecord
	for _, r := range c.records {
		if r.level == level && r.msg == msg {
			out = append(out, r)
		}
	}
	return out
}

func captureLogs(t *testing.T) *logCapture {
	t.Helper()
	prev := slog.Default()
	c := &logCapture{}
	slog.SetDefault(slog.New(c))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return c
}

func wantUint64Attr(t *testing.T, rec capturedRecord, key string, want uint64) {
	t.Helper()
	got, ok := rec.attrs[key]
	if !ok {
		t.Errorf("log %q missing attr %q (attrs=%v)", rec.msg, key, rec.attrs)
		return
	}
	v, ok := got.(uint64)
	if !ok {
		t.Errorf("log %q attr %q has type %T (%v), want uint64(%d)", rec.msg, key, got, got, want)
		return
	}
	if v != want {
		t.Errorf("log %q attr %q = %d, want %d", rec.msg, key, v, want)
	}
}

// No drop warning is logged when frames flow without queue drops or helper stalls.
func TestRunnerNoDropLogWhenHealthy(t *testing.T) {
	logs := captureLogs(t)
	ticks := make(chan time.Time)
	gotInterval := make(chan time.Duration, 1)
	swap(t, &newDropTicker, func(d time.Duration) (<-chan time.Time, func()) {
		select {
		case gotInterval <- d:
		default:
		}
		return ticks, func() {}
	})
	fh := &fakeHelper{lines: make(chan sandbox.Detection)}
	swap(t, &spawn, func(context.Context, string, []WordSet) (helper, error) { return fh, nil })

	r := Start(adoptedStore(t), Locale, nil, nil)
	defer r.Stop()
	eventually(t, "never ready", r.Ready)
	if got := <-gotInterval; got != time.Minute {
		t.Fatalf("drop ticker interval = %v, want %v", got, time.Minute)
	}

	const nFrames = 10
	for range nFrames {
		r.Feed(make([]int16, 320))
	}
	eventually(t, "frames not sent", func() bool { return r.sent.Load() == nFrames })

	ticks <- time.Now()
	ticks <- time.Now()
	r.Stop()

	if warns := logs.matching(slog.LevelWarn, "vendor wake: frames dropped"); len(warns) != 0 {
		t.Fatalf("logged %d drop warnings when healthy: %+v", len(warns), warns)
	}
}

// When frames are dropped from the queue or stalled by the helper, Runner logs one warning per
// minute with that minute's counts and cumulative totals, and stays silent in a following quiet
// minute.
func TestRunnerDropLogPerMinute(t *testing.T) {
	logs := captureLogs(t)
	ticks := make(chan time.Time)
	swap(t, &newDropTicker, func(time.Duration) (<-chan time.Time, func()) {
		return ticks, func() {}
	})

	inWrite := make(chan struct{}, 1)
	releaseWrite := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseWrite) }) }

	var (
		mu         sync.Mutex
		stallNext  int
		blockFirst = true
	)
	fh := &fakeHelper{
		lines: make(chan sandbox.Detection),
		writeFn: func([]int16) error {
			mu.Lock()
			block := blockFirst
			blockFirst = false
			mu.Unlock()
			if block {
				inWrite <- struct{}{}
				<-releaseWrite
			}
			mu.Lock()
			stall := stallNext > 0
			if stall {
				stallNext--
			}
			mu.Unlock()
			if stall {
				return sandbox.ErrHelperStalled
			}
			return nil
		},
	}
	swap(t, &spawn, func(context.Context, string, []WordSet) (helper, error) { return fh, nil })

	r := Start(adoptedStore(t), Locale, nil, nil)
	defer r.Stop()
	defer release()
	eventually(t, "never ready", r.Ready)

	// Minute 1: block the helper in Write, fill the queue, drop 5 frames, then stall 3 and send the rest.
	const (
		wantDrop1  = 5
		wantStall1 = 3
		wantSent1  = 1 + frameQueue - wantStall1
	)
	mu.Lock()
	stallNext = wantStall1
	mu.Unlock()
	r.Feed(make([]int16, 320))
	select {
	case <-inWrite:
	case <-time.After(3 * time.Second):
		t.Fatal("helper Write did not start")
	}
	for range frameQueue + wantDrop1 {
		r.Feed(make([]int16, 320))
	}
	if got := r.dropped.Load(); got != wantDrop1 {
		t.Fatalf("dropped = %d, want %d", got, wantDrop1)
	}
	release()

	eventually(t, "minute 1 frames not processed", func() bool {
		return r.stalled.Load() == wantStall1 && r.sent.Load() == wantSent1
	})

	if warns := logs.matching(slog.LevelWarn, "vendor wake: frames dropped"); len(warns) != 0 {
		t.Fatalf("logged %d drop warnings before tick", len(warns))
	}

	ticks <- time.Now()
	eventually(t, "minute 1 drop warning not logged", func() bool {
		return len(logs.matching(slog.LevelWarn, "vendor wake: frames dropped")) == 1
	})
	w1 := logs.matching(slog.LevelWarn, "vendor wake: frames dropped")[0]
	wantUint64Attr(t, w1, "dropped", wantDrop1)
	wantUint64Attr(t, w1, "stalled", wantStall1)
	wantUint64Attr(t, w1, "sent", wantSent1)
	wantUint64Attr(t, w1, "dropped_total", wantDrop1)
	wantUint64Attr(t, w1, "stalled_total", wantStall1)
	wantUint64Attr(t, w1, "sent_total", wantSent1)

	// Minute 2: 2 more stalls and 4 normal frames, no queue drops.
	const (
		wantStall2 = 2
		wantSent2  = 4
	)
	mu.Lock()
	stallNext = wantStall2
	mu.Unlock()
	for range wantStall2 + wantSent2 {
		r.Feed(make([]int16, 320))
	}
	eventually(t, "minute 2 frames not processed", func() bool {
		return r.stalled.Load() == wantStall1+wantStall2 && r.sent.Load() == wantSent1+wantSent2
	})

	ticks <- time.Now()
	eventually(t, "minute 2 drop warning not logged", func() bool {
		return len(logs.matching(slog.LevelWarn, "vendor wake: frames dropped")) == 2
	})
	w2 := logs.matching(slog.LevelWarn, "vendor wake: frames dropped")[1]
	wantUint64Attr(t, w2, "dropped", 0)
	wantUint64Attr(t, w2, "stalled", wantStall2)
	wantUint64Attr(t, w2, "sent", wantSent2)
	wantUint64Attr(t, w2, "dropped_total", wantDrop1)
	wantUint64Attr(t, w2, "stalled_total", wantStall1+wantStall2)
	wantUint64Attr(t, w2, "sent_total", wantSent1+wantSent2)

	// Minute 3: healthy frames only; the next tick must stay silent.
	const wantSent3 = 6
	for range wantSent3 {
		r.Feed(make([]int16, 320))
	}
	eventually(t, "minute 3 frames not processed", func() bool {
		return r.sent.Load() == wantSent1+wantSent2+wantSent3
	})
	ticks <- time.Now()
	r.Stop()

	if warns := logs.matching(slog.LevelWarn, "vendor wake: frames dropped"); len(warns) != 2 {
		t.Fatalf("got %d drop warnings after quiet minute, want 2: %+v", len(warns), warns)
	}
}

// The restart warning includes cumulative dropped and stalled frame totals.
func TestRunnerRestartWarningIncludesDropCounts(t *testing.T) {
	logs := captureLogs(t)
	swap(t, &backoffMin, time.Millisecond)
	swap(t, &backoffMax, 4*time.Millisecond)
	swap(t, &newDropTicker, func(time.Duration) (<-chan time.Time, func()) {
		return make(chan time.Time), func() {}
	})

	inWrite := make(chan struct{}, 1)
	releaseWrite := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseWrite) }) }

	var (
		mu         sync.Mutex
		spawns     int
		blockFirst = true
	)
	swap(t, &spawn, func(context.Context, string, []WordSet) (helper, error) {
		mu.Lock()
		spawns++
		n := spawns
		mu.Unlock()
		if n == 1 {
			return &fakeHelper{
				lines: make(chan sandbox.Detection),
				writeFn: func([]int16) error {
					mu.Lock()
					block := blockFirst
					blockFirst = false
					mu.Unlock()
					if block {
						inWrite <- struct{}{}
						<-releaseWrite
					}
					return sandbox.ErrHelperStalled
				},
			}, nil
		}
		return &fakeHelper{lines: make(chan sandbox.Detection)}, nil
	})

	r := Start(adoptedStore(t), Locale, nil, nil)
	defer r.Stop()
	defer release()
	eventually(t, "never ready", r.Ready)

	const wantDropped = 4
	r.Feed(make([]int16, 320))
	select {
	case <-inWrite:
	case <-time.After(3 * time.Second):
		t.Fatal("helper Write did not start")
	}
	for range frameQueue + wantDropped {
		r.Feed(make([]int16, 320))
	}
	release()

	const restartMsg = "vendor wake: the engine stopped; starting it again"
	eventually(t, "restart warning not logged", func() bool {
		return len(logs.matching(slog.LevelWarn, restartMsg)) >= 1
	})
	rec := logs.matching(slog.LevelWarn, restartMsg)[0]
	wantUint64Attr(t, rec, "dropped", wantDropped)
	wantUint64Attr(t, rec, "stalled", 10)
	r.Stop()
}

// Offerable requires both helper binaries. With the Dot adopt script present it offers the word on
// an empty store; without an adopt script (Shows and Spot) it offers the word only once an adopted
// copy is in StoreDir. On the Panel it is always false.
func TestOfferable(t *testing.T) {
	binDir := t.TempDir()
	hPath := filepath.Join(binDir, "pryon_stream")
	ePath := filepath.Join(binDir, "vendorwake-exec")
	store := t.TempDir()

	swap(t, &helperPath, hPath)
	swap(t, &execPath, ePath)
	swap(t, &StoreDir, store)
	withoutAdoptScript(t)

	if Offerable() {
		t.Fatal("Offerable() = true without helper binaries, want false")
	}

	if err := os.WriteFile(hPath, []byte("helper"), 0o755); err != nil {
		t.Fatal(err)
	}
	if Offerable() {
		t.Fatal("Offerable() = true with only pryon_stream, want false")
	}

	if err := os.WriteFile(ePath, []byte("exec"), 0o755); err != nil {
		t.Fatal(err)
	}
	if Offerable() {
		t.Fatal("Offerable() = true without adopt script or adopted copy, want false")
	}

	// On Panel builds, Offerable stays false even with helpers, adopt script, and an adopted copy.
	if isPanel {
		writeManifest(t, store, Locale)
		withAdoptScript(t)
		if Offerable() {
			t.Fatal("Offerable() = true on panel build, want false")
		}
		return
	}

	// Without an adopt script, an adopted copy in StoreDir makes the word offerable.
	writeManifest(t, store, Locale)
	if !Offerable() {
		t.Fatal("Offerable() = false with helpers and adopted copy in StoreDir, want true")
	}

	// An empty StoreDir is never offerable without an adopt script.
	swap(t, &StoreDir, "")
	if Offerable() {
		t.Fatal("Offerable() = true with empty StoreDir and no adopt script, want false")
	}

	// With the Dot adopt script present, the word is offered even when the store is still empty.
	swap(t, &StoreDir, t.TempDir())
	withAdoptScript(t)
	if !Offerable() {
		t.Fatal("Offerable() = false with helpers and adopt script, want true")
	}
}

// On a board with no adopt script (Shows and Spot), EnsureAdopted never invokes adoptRun: with an
// adopted copy present it returns the best available locale without touching want or missing;
// without a copy it tells the owner to bring their own Fire OS backup or update file on the setup
// page.
func TestEnsureAdoptedWithoutAdoptScript(t *testing.T) {
	withoutAdoptScript(t)
	adoptCalls := 0
	swap(t, &adoptRun, func(context.Context, string, string) (string, int, error) {
		adoptCalls++
		return "", 0, nil
	})

	t.Run("copy absent returns setup page guidance and never calls adoptRun", func(t *testing.T) {
		store := t.TempDir()
		active, err := EnsureAdopted(context.Background(), store, Locale)
		if err == nil {
			t.Fatalf("EnsureAdopted on empty store = %q, nil; want error", active)
		}
		if !strings.Contains(err.Error(), "setup page") || !strings.Contains(err.Error(), "Fire OS") {
			t.Errorf("error %q does not guide owner to the setup page", err.Error())
		}
		if adoptCalls != 0 {
			t.Fatalf("adoptRun called %d times without adopt script, want 0", adoptCalls)
		}
	})

	t.Run("copy present uses matching adopted locale and falls back to en-US", func(t *testing.T) {
		store := adoptedStore(t)
		writeManifest(t, store, "es-US")

		active, err := EnsureAdopted(context.Background(), store, Locale)
		if err != nil || active != Locale {
			t.Fatalf("EnsureAdopted(en-US) = %q, %v; want %q, nil", active, err, Locale)
		}
		active, err = EnsureAdopted(context.Background(), store, "es-ES")
		if err != nil || active != "es-US" {
			t.Fatalf("EnsureAdopted(es-ES) = %q, %v; want es-US, nil", active, err)
		}
		active, err = EnsureAdopted(context.Background(), store, "fr-FR")
		if err != nil || active != Locale {
			t.Fatalf("EnsureAdopted(fr-FR) = %q, %v; want %q, nil", active, err, Locale)
		}
		if adoptCalls != 0 {
			t.Fatalf("adoptRun called %d times without adopt script, want 0", adoptCalls)
		}
		for _, name := range []string{WantName, MissingName} {
			if _, err := os.Lstat(filepath.Join(store, DirName, name)); !os.IsNotExist(err) {
				t.Errorf("unexpected %s file written without adopt script (err=%v)", name, err)
			}
		}
	})

	t.Run("runner reports guidance without spawning when copy absent", func(t *testing.T) {
		swap(t, &spawn, func(context.Context, string, []WordSet) (helper, error) {
			t.Error("spawned without an adopted copy")
			return nil, errors.New("no")
		})
		r := Start(t.TempDir(), Locale, nil, nil)
		defer r.Stop()
		eventually(t, "no failure reported", func() bool { _, ok := r.Failed(); return ok })
		if msg, _ := r.Failed(); !strings.Contains(msg, "setup page") {
			t.Errorf("failure reason = %q, want setup page guidance", msg)
		}
		if adoptCalls != 0 {
			t.Fatalf("adoptRun called %d times without adopt script, want 0", adoptCalls)
		}
	})
}

// heardAlexa and heardStopAlexa are Heard and HeardStop for the Alexa set, for eventually.
func (r *Runner) heardAlexa() bool     { return r.Heard(wordKeyword) }
func (r *Runner) heardStopAlexa() bool { return r.HeardStop(wordKeyword) }
