package setup

import (
	"encoding/json"
	"fmt"
	"html"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
)

// The page's words are the screen's (#818): the setup page is written in the Screen language setting,
// with the screen's catalogs (lib/locale), and English where a language has no word of its own. There
// is no language choice on the page and no Accept-Language: a household that set its screen to German
// reads its setup page in German too. A device with no screen has the setting empty, and English.
//
// Every word is read as the page is drawn, never as the package starts, so a change of language shows
// on the next page. The keys are the web_ ones in lib/locale/text.go; names, values, entity ids, file
// paths and addresses go into the words as arguments and are never translated.

// pageLang is the language the page is written in: the screen's.
func pageLang() string { return config.Get().Screen.Language }

// htmlLang is the page's lang attribute: the screen's language when it has a catalog, English when not.
func htmlLang() string { return locale.HTMLLang(pageLang()) }

// tr is a word of the page by its key, in the screen's language. What it says may hold the page's
// own inline markup (<b>, <code>, a link), so it is written into the page as it is, between tags;
// in an attribute or a script it goes through trAttr or trJS.
func tr(key string) string { return locale.Text(pageLang(), key) }

// trf is tr with its arguments filled in, in the order the English has them.
func trf(key string, a ...any) string { return fmt.Sprintf(tr(key), a...) }

// trAttr is tr for an attribute's value (a placeholder, a title, a button's value): escaped, so a
// quote in a translation cannot end the attribute.
func trAttr(key string) string { return html.EscapeString(tr(key)) }

// trJS is tr as a string literal for the page's scripts.
func trJS(key string) string {
	b, _ := json.Marshal(tr(key))
	return string(b)
}
