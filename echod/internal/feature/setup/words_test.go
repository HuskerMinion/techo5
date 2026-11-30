package setup

import (
	"html"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
)

// inLanguage is a device whose screen is set to lang, for the length of a test.
func inLanguage(t *testing.T, lang string) {
	t.Helper()
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Screen().Language(lang); err != nil {
		t.Fatal(err)
	}
}

// The page is written in the screen's language (#818): its lang attribute and its words, before a
// browser is let in and after.
func TestThePageIsInTheScreensLanguage(t *testing.T) {
	inLanguage(t, "de")
	f := build()
	f.Open()

	body := get(f, "/setup", nil).Body.String()
	if !strings.Contains(body, `<html lang="de">`) {
		t.Errorf("a German screen's page is not lang=de: %q", first(body))
	}
	for _, key := range []string{"web_page_title", "web_setup", "web_ask_to_be_let_in", "web_own_network_no_encryption"} {
		de, en := locale.Text("de", key), locale.Text("en", key)
		if de == en {
			t.Errorf("%s has no German of its own", key)
		}
		if !strings.Contains(body, html.EscapeString(de)) && !strings.Contains(body, de) {
			t.Errorf("the locked page does not say %s in German (%q)", key, de)
		}
		if strings.Contains(body, en) {
			t.Errorf("the locked page says %s in English (%q)", key, en)
		}
	}

	c := ask(t, f)
	f.button(buttons.Event{Name: buttons.Action, Kind: buttons.Tap})
	for _, tb := range shownTabs() {
		body := get(f, "/setup?tab="+tb.id, c).Body.String()
		if !strings.Contains(body, `<html lang="de">`) {
			t.Errorf("tab %s is not lang=de", tb.id)
		}
		// No line of the catalog is left in English on it where German has its own words: only the
		// longer ones are looked for, since a short word may well be a name or a value on the page.
		for _, key := range locale.Keys("web_") {
			en, de := locale.Text("en", key), locale.Text("de", key)
			if len(en) < 30 || en == de || strings.Contains(en, "%") || strings.Contains(en, "<") {
				continue
			}
			if strings.Contains(body, en) {
				t.Errorf("tab %s says %s in English: %q", tb.id, key, en)
			}
		}
	}
}

// A screen language with no catalog of its own, and none at all, write the page in English, and say so.
func TestThePageFallsBackToEnglish(t *testing.T) {
	for _, lang := range []string{"", "pt", "xx"} {
		inLanguage(t, lang)
		f := build()
		f.Open()
		body := get(f, "/setup", nil).Body.String()
		if !strings.Contains(body, `<html lang="en">`) {
			t.Errorf("%q: the page is not lang=en: %q", lang, first(body))
		}
		if !strings.Contains(body, "Ask to be let in") || !strings.Contains(body, "<title>TECHO5 setup</title>") {
			t.Errorf("%q: the page is not in English: %q", lang, first(body))
		}
		f.Close()
	}
}

// The words follow the setting as the page is drawn: a change of language shows on the next page.
func TestALanguageChangeShowsOnTheNextPage(t *testing.T) {
	inLanguage(t, "")
	f := build()
	f.Open()
	if body := get(f, "/setup", nil).Body.String(); !strings.Contains(body, `lang="en"`) {
		t.Fatalf("not English to start with: %q", first(body))
	}
	if err := config.Set().Screen().Language("fr"); err != nil {
		t.Fatal(err)
	}
	body := get(f, "/setup", nil).Body.String()
	if !strings.Contains(body, `lang="fr"`) || !strings.Contains(body, locale.Text("fr", "web_ask_to_be_let_in")) {
		t.Errorf("the page did not follow the screen to French: %q", first(body))
	}
}

// A share section's heading and a dashboard mode follow the page's language; a name no catalog has stays.
func TestOptPageOnly(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	_ = config.Set().Screen().Language("de")
	if got := opt("Calls and cameras"); got != "Anrufe und Kameras" {
		t.Errorf("heading = %q", got)
	}
	if got := opt("Tessera"); got != "Tessera" {
		t.Errorf("name = %q", got)
	}
}

// What an update newly asks of Home Assistant is said in the page's language, its entity and action as
// they are.
func TestMoreAsksHomeAssistant(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	_ = config.Set().Screen().Language("de")
	got := moreWords([]string{"reading light.kitchen from Home Assistant", "the Home Assistant action light.turn_on"})
	want := []string{"das Lesen von light.kitchen aus Home Assistant", "die Home-Assistant-Aktion light.turn_on"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("moreWords = %q, want %q", got, want)
	}
}
