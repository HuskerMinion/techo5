package vendorwake

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type davsSet struct{ folder, locale, expiry, word string }

// fakeDavs is Fire OS's downloads: a model set in each folder, and a request naming its language when it has one.
func fakeDavs(t *testing.T, sets ...davsSet) string {
	t.Helper()
	davs := t.TempDir()
	for i, s := range sets {
		dir := filepath.Join(davs, "resources", s.folder, "unpacked")
		writeFile(t, filepath.Join(dir, "pryon.manifest"), s.folder)
		writeFile(t, filepath.Join(dir, "BDPGeneratedFiles", "op.cfg.json"), "{}")
		if s.locale != "" {
			writeFile(t, filepath.Join(davs, "requests", "r"+string(rune('a'+i))), `{"artifactType":"wakeword","artifactKey":"`+s.word+
				`","filters":{"engineCompatibilityIdList":["1","2"],"locale":["`+s.locale+`"],"modelClass":["B"]},"unpack":true,"resourceId":"`+
				s.folder+`","requestExpiry":`+s.expiry+`}`)
		}
	}
	return davs
}

func readAlexa(t *testing.T, store, locale string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(store, DirName, "system/local/models/keyword", locale, "ALEXA/pryon.manifest"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAdoptTakesTheDownloadedAlexa(t *testing.T) {
	davs := fakeDavs(t,
		davsSet{"wakeword_alexa_old_unpack", "en-GB", "100", "alexa"}, davsSet{"wakeword_alexa_new_unpack", "en-GB", "200", "alexa"},
		davsSet{"wakeword_alexa_de_unpack", "de-DE", "300", "alexa"}, davsSet{"wakeword_ziggy_x_unpack", "en-US", "300", "ziggy"},
		davsSet{"wakeword_alexa_lost_unpack", "", "", ""})
	writeFile(t, filepath.Join(davs, "requests", "broken"), "{")
	writeFile(t, filepath.Join(davs, "requests", "escape"),
		`{"artifactType":"wakeword","artifactKey":"alexa","filters":{"locale":["en-US"]},"resourceId":"../requests"}`)

	store := t.TempDir()
	opts := Options{SystemDir: noUSSystem(t), DavsDir: davs, StoreDir: store, Locales: []string{"en-US"}, Inspector: noUSInspector}
	res, err := Adopt(opts)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Locales, []string{"en-GB"}) || !slices.Equal(res.AvailableLocales, []string{"de-DE", "en-GB"}) {
		t.Errorf("took %v of %v", res.Locales, res.AvailableLocales)
	}
	if got := readAlexa(t, store, "en-GB"); got != "wakeword_alexa_new_unpack" {
		t.Errorf("took %q, want the newer one", got)
	}
	if res, err = Adopt(opts); err != nil || !res.UpToDate {
		t.Errorf("a second copy: up to date %v, %v", res.UpToDate, err)
	}
	opts.Locales = []string{"de-DE"}
	if res, err = Adopt(opts); err != nil || !slices.Equal(res.Locales, []string{"de-DE"}) {
		t.Errorf("German asked for: %v, %v", res.Locales, err)
	}
}

// A system that has Alexa in any language is all that is read.
func TestTheSystemsAlexaGoesFirst(t *testing.T) {
	store := t.TempDir()
	res, err := Adopt(Options{SystemDir: noUSSystem(t, "it-IT"), StoreDir: store, Inspector: noUSInspector,
		DavsDir: fakeDavs(t, davsSet{"wakeword_alexa_gb_unpack", "en-GB", "1", "alexa"})})
	if err != nil || !slices.Equal(res.Locales, []string{"it-IT"}) || readAlexa(t, store, "it-IT") != "it-IT" {
		t.Errorf("took %v, %v", res.Locales, err)
	}
}

func TestDownloadedAlexaIsRefused(t *testing.T) {
	linked := fakeDavs(t, davsSet{"wakeword_alexa_gb_unpack", "en-GB", "1", "alexa"})
	secret := filepath.Join(t.TempDir(), "secret")
	writeFile(t, secret, "x")
	if err := os.Symlink(secret, filepath.Join(linked, "resources/wakeword_alexa_gb_unpack/unpacked/key")); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ davs, want string }{
		"no language":              {fakeDavs(t, davsSet{"wakeword_alexa_x_unpack", "", "", ""}), "in which language"},
		"nothing downloaded":       {t.TempDir(), "in any language"},
		"a link out of its folder": {linked, "outside"},
	} {
		store := t.TempDir()
		_, err := Adopt(Options{SystemDir: noUSSystem(t), DavsDir: c.davs, StoreDir: store, Inspector: noUSInspector})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
		if len(AdoptedLocales(store)) != 0 {
			t.Errorf("%s: something was copied", name)
		}
	}
}

// A link in place of one of the folders is not followed out of the downloads.
func TestDownloadsThroughALinkAreRefused(t *testing.T) {
	for _, linked := range []string{"requests", "resources", ""} {
		davs := fakeDavs(t, davsSet{"wakeword_alexa_gb_unpack", "en-GB", "1", "alexa"})
		outside := filepath.Join(t.TempDir(), "outside")
		if err := os.Rename(filepath.Join(davs, linked), outside); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(davs, linked)); err != nil {
			t.Fatal(err)
		}
		store := t.TempDir()
		_, err := Adopt(Options{SystemDir: noUSSystem(t), DavsDir: davs, StoreDir: store, Inspector: noUSInspector})
		if !errors.Is(err, errNoAlexa) || len(AdoptedLocales(store)) != 0 {
			t.Errorf("%q a link: %v, copied %v", linked, err, AdoptedLocales(store))
		}
	}
}

// A copy at boot after the downloads went leaves the one the store has.
func TestTheCopyStaysWhenTheDownloadsGo(t *testing.T) {
	store := t.TempDir()
	davs := fakeDavs(t, davsSet{"wakeword_alexa_gb_unpack", "en-GB", "1", "alexa"})
	opts := Options{SystemDir: noUSSystem(t), DavsDir: davs, StoreDir: store, Inspector: noUSInspector}
	if _, err := Adopt(opts); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(store, DirName, "manifest.json")
	before, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(davs); err != nil {
		t.Fatal(err)
	}
	if _, err := Adopt(opts); !errors.Is(err, errNoAlexa) {
		t.Errorf("without the downloads: %v", err)
	}
	after, err := os.ReadFile(manifest)
	if err != nil || string(after) != string(before) || readAlexa(t, store, "en-GB") != "wakeword_alexa_gb_unpack" {
		t.Errorf("the store changed (%v)", err)
	}
}

// Words the system has are copied beside the downloaded Alexa.
func TestTheSystemsWordsComeWithTheDownloadedAlexa(t *testing.T) {
	sys, store := noUSSystem(t), t.TempDir()
	writeFile(t, filepath.Join(sys, "local/models/keyword/en-GB/COMPUTER/pryon.manifest"), "computer")
	res, err := Adopt(Options{SystemDir: sys, StoreDir: store, Words: []string{"COMPUTER"}, Inspector: noUSInspector,
		DavsDir: fakeDavs(t, davsSet{"wakeword_alexa_gb_unpack", "en-GB", "1", "alexa"})})
	if err != nil || !slices.Equal(res.Words, []string{"COMPUTER"}) || !slices.Equal(res.Locales, []string{"en-GB"}) {
		t.Errorf("words %v, locales %v, %v", res.Words, res.Locales, err)
	}
}
