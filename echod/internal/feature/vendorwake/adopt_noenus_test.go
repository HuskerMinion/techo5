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
