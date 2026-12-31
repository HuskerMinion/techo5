package vendorwake

import (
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
