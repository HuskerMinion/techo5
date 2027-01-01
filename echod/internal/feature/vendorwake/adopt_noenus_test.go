package vendorwake

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var noUSInspector = fakeInspector{byName: map[string]ELFInfo{
	"linker": arm32(), "libpryon.so": arm32("libc.so"), "libc.so": arm32("libm.so"), "libm.so": arm32(),
}}

// noUSSystem is a Fire OS without US English that holds Alexa in locales, as a UK Echo Dot 4 does.
func noUSSystem(t *testing.T, locales ...string) string {
	t.Helper()
	sys := makeFakeSystem(t, "NS6575/8349")
	kw := filepath.Join(sys, "local", "models", "keyword")
	if err := os.RemoveAll(filepath.Join(kw, "en-US")); err != nil {
		t.Fatal(err)
	}
	for _, l := range locales {
		writeFile(t, filepath.Join(kw, l, "ALEXA", "pryon.manifest"), l)
	}
	return sys
}

func TestAdoptWithoutUSEnglish(t *testing.T) {
	for name, c := range map[string]struct{ held, asked, want []string }{
		"UK unit, nothing asked":      {[]string{"en-GB"}, nil, []string{"en-GB"}},
		"UK unit, US asked":           {[]string{"en-GB"}, []string{"en-US"}, []string{"en-GB"}},
		"asked for and held":          {[]string{"de-DE", "en-GB"}, []string{"de-DE"}, []string{"de-DE"}},
		"asked for and not held":      {[]string{"de-DE", "en-AU", "en-GB"}, []string{"fr-FR"}, []string{"en-GB"}},
		"an English we don't know of": {[]string{"de-DE", "en-ZA"}, nil, []string{"en-ZA"}},
		"no English at all":           {[]string{"it-IT", "de-DE"}, nil, []string{"de-DE"}},
	} {
		t.Run(name, func(t *testing.T) {
			store := t.TempDir()
			res, err := Adopt(Options{SystemDir: noUSSystem(t, c.held...), StoreDir: store, Locales: c.asked, Inspector: noUSInspector})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(res.Locales, c.want) || !slices.Equal(AdoptedLocales(store), c.want) {
				t.Errorf("adopted %v (in the store %v), want %v", res.Locales, AdoptedLocales(store), c.want)
			}
		})
	}

	t.Run("no Alexa at all", func(t *testing.T) {
		_, err := Adopt(Options{SystemDir: noUSSystem(t), StoreDir: t.TempDir(), Inspector: noUSInspector})
		if err == nil || !strings.Contains(err.Error(), "in any language") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("a folder with no manifest doesn't stand in", func(t *testing.T) {
		sys := noUSSystem(t, "en-GB")
		writeFile(t, filepath.Join(sys, "local", "models", "keyword", "de-DE", "ALEXA", "readme"), "x")
		res, err := Adopt(Options{SystemDir: sys, StoreDir: t.TempDir(), Locales: []string{"de-DE"}, Inspector: noUSInspector})
		if err != nil || !slices.Equal(res.Locales, []string{"en-GB"}) {
			t.Errorf("adopted %v, %v; want en-GB", res.Locales, err)
		}
	})
}

// A UK unit set to US English, or to a language it doesn't hold, runs en-GB, and copies only once.
func TestEnsureAdoptedWithoutUSEnglish(t *testing.T) {
	script := filepath.Join(t.TempDir(), "adopt")
	writeFile(t, script, "#!/bin/sh\n")
	swap(t, &adoptScript, script)
	for _, locale := range []string{"", "en-US", "en-GB", "fr-FR"} {
		t.Run("asked "+locale, func(t *testing.T) {
			sys, store, runs := noUSSystem(t, "en-GB"), t.TempDir(), 0
			swap(t, &adoptRun, func(_ context.Context, locales, _ string) (string, int, error) {
				runs++
				_, err := Adopt(Options{SystemDir: sys, StoreDir: store, Locales: strings.Split(locales, ","),
					Inspector: noUSInspector})
				return "", 0, err
			})
			for range 3 {
				if got, err := EnsureAdopted(context.Background(), store, locale); err != nil || got != "en-GB" {
					t.Fatalf("EnsureAdopted(%q) = %q, %v; want en-GB", locale, got, err)
				}
			}
			if runs != 1 {
				t.Errorf("copied %d times, want once", runs)
			}
			if got := WordLocale(store, "en-GB", "ALEXA"); got != "en-GB" {
				t.Errorf("WordLocale = %q", got)
			}
		})
	}
}

// With no Fire OS to copy from, a store holding en-GB and de-DE alone still offers what it can run.
func TestOfferedWithoutUSEnglish(t *testing.T) {
	store := t.TempDir()
	swap(t, &StoreDir, store)
	withoutAdoptScript(t)
	writeWord(t, store, "en-GB", wordKeyword)
	writeWord(t, store, "de-DE", wordKeyword)
	writeOpConfig(t, store, "en-GB", wordKeyword, wordKeyword, "HEY_DISNEY", "STOP")
	for asked, want := range map[string]string{"en-US": "en-GB", "en-GB": "en-GB", "fr-FR": "en-GB", "de-DE": "de-DE"} {
		if got, err := EnsureAdopted(context.Background(), store, asked); err != nil || got != want {
			t.Errorf("EnsureAdopted(%s) = %q, %v; want %s", asked, got, err, want)
		}
		if got, notSetUp := OfferedPhrase(store, asked, wordKeyword); got != WordPhrase || notSetUp {
			t.Errorf("OfferedPhrase(%s) = %q, %v", asked, got, notSetUp)
		}
		if got := OfferedWords(store, asked); !slices.Equal(got, []string{wordKeyword, "HEY_DISNEY"}) {
			t.Errorf("OfferedWords(%s) = %v", asked, got)
		}
		if got := WordLocale(store, asked, "HEY_DISNEY"); got != "en-GB" {
			t.Errorf("WordLocale(%s, HEY_DISNEY) = %q", asked, got)
		}
	}
}

// Over the limit without US English, the first requested locale is the one that stays (#866).
func TestFitWithoutUSEnglish(t *testing.T) {
	f := func(loc string) plannedFile {
		return plannedFile{rel: "system/local/models/keyword/" + loc + "/ALEXA/m.onnx", size: 20}
	}
	_, locales, dropped, total := dropVariantsToFit([]plannedFile{f("es-ES"), f("es-US"), f("es-MX")},
		[]string{"es-ES", "es-MX", "es-US"}, []string{"es-ES", "es-US", "es-MX"}, 60, 10)
	if total != 20 || !slices.Equal(locales, []string{"es-ES"}) || !slices.Equal(dropped, []string{"es-MX", "es-US"}) {
		t.Errorf("kept %v, dropped %v, %d bytes", locales, dropped, total)
	}
}
