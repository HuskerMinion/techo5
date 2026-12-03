package setup

import (
	"context"
	"html"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// formTags are the opening tags of the forms in a page.
var formTags = regexp.MustCompile(`(?s)<form\b[^>]*>`)

// busyForms are the words of the forms in a page that are marked as taking a while, by where they post.
func busyForms(t *testing.T, body string) map[string]string {
	t.Helper()
	said := regexp.MustCompile(`data-busy="([^"]*)"`)
	action := regexp.MustCompile(`action="([^"]*)"`)
	out := map[string]string{}
	for _, tag := range formTags.FindAllString(body, -1) {
		if m := said.FindStringSubmatch(tag); m != nil {
			out[action.FindStringSubmatch(tag)[1]] = m[1]
		}
	}
	// The mark is the form's and nothing else's: every one of them is inside a form's own tag.
	if all, in := strings.Count(body, "data-busy="), len(said.FindAllString(strings.Join(formTags.FindAllString(body, -1), ""), -1)); all != in {
		t.Errorf("%d marks, %d of them on a form's tag", all, in)
	}
	return out
}

// The forms that hold their request for a while say so: a mark on the form's tag, which the page's
// script reads. Without the script the form is the form it was: the same fields, the same button, the
// same place to post.
func TestFormsThatTakeAWhileAreMarked(t *testing.T) {
	f, c := in(t)
	ownSoundsHere(t)

	w := httptest.NewRecorder()
	wifiJoinForm(context.Background(), w, c.Value, false)
	join := w.Body.String()
	if got := busyForms(t, join)["/setup/save"]; got != tr(busyWifi) || !strings.Contains(got, "up to a minute") {
		t.Errorf("joining a network says %q", got)
	}
	for _, want := range []string{`<form method="post" action="/setup/save" data-busy=`, `name="what" value="wifi"`,
		`name="passphrase"`, `<button type="submit">Add network</button>`} {
		if !strings.Contains(join, want) {
			t.Errorf("the form that joins a network lacks %q", want)
		}
	}

	sound := get(f, "/setup?tab=sound", c).Body.String()
	marks := busyForms(t, sound)
	if marks["/setup/sound"] != tr(busySound) || marks["/setup/soundpack"] != tr(busyPack) {
		t.Errorf("the sound uploads say %q", marks)
	}
	if _, saves := marks["/setup/save"]; saves {
		t.Error("an ordinary save on Sound is marked as taking a while")
	}

	// Several forms on System post to /setup/save: the update check, and the library form that tests
	// a share before it saves it. Each says its own.
	system := get(f, "/setup?tab=system", c).Body.String()
	busyForms(t, system)
	if !strings.Contains(system, `data-busy="`+html.EscapeString(tr(busyCheck))+`"`) {
		t.Error("looking for an update is not marked as taking a while")
	}
	if librariesHere() && !strings.Contains(system, `data-busy="`+html.EscapeString(tr(busyLibrary))+`"`) {
		t.Error("adding a library is not marked as taking a while")
	}
}

// The tailnets' joins are marked too, on the builds that have them.
func TestJoiningATailnetIsMarked(t *testing.T) {
	for what, form := range tailnetForms() {
		w := httptest.NewRecorder()
		form.draw(w, "walnut-token", "Not on it.")
		body := w.Body.String()
		if got := busyForms(t, body)["/setup/save"]; got != tr(form.says) {
			t.Errorf("joining %s says %q", what, got)
		}
		if !strings.Contains(body, `<button type="submit">Join</button>`) || !strings.Contains(body, `name="key"`) {
			t.Errorf("the form that joins %s lost its key or its button", what)
		}
	}
}

// Every tab carries the script once, at its foot, and the pages a browser that is not in gets carry
// none of it.
func TestThePagesScriptIsOnEveryTabOnce(t *testing.T) {
	f, c := in(t)
	for _, tb := range shownTabs() {
		body := get(f, "/setup?tab="+tb.id, c).Body.String()
		if n := strings.Count(body, "getAttribute('data-busy')"); n != 1 {
			t.Errorf("tab %s carries the script %d times", tb.id, n)
		}
	}
	if strings.Contains(get(f, "/setup", nil).Body.String(), "data-busy") {
		t.Error("the locked page carries the settings' script")
	}
}

// What a form says is the page's own words, escaped into the attribute.
func TestBusyEscapesItsWords(t *testing.T) {
	if got := busy(`a "b" <c>`); got != ` data-busy="a &#34;b&#34; &lt;c&gt;"` {
		t.Errorf("busy wrote %s", got)
	}
}

// The other forms that wait on something before they answer are marked as well: a Reolink recorder
// logged in to and asked for its cameras, an Immich server asked for its albums, a settings file read
// and then restored.
func TestTheSlowSavesAreMarked(t *testing.T) {
	f, c := in(t)
	for name, draw := range map[string]func(*httptest.ResponseRecorder){
		"Reolink": func(w *httptest.ResponseRecorder) { reolinkSection(w, c.Value) },
		"Immich":  func(w *httptest.ResponseRecorder) { immichSection(w, c.Value) },
		"restore": func(w *httptest.ResponseRecorder) { settingsFileSection(w, c.Value) },
	} {
		w := httptest.NewRecorder()
		draw(w)
		marks := busyForms(t, w.Body.String())
		want := tr(map[string]string{"Reolink": busyReolink, "Immich": busyImmich, "restore": busyLook}[name])
		got := marks["/setup/save"]
		if name == "restore" {
			got = marks["/setup/restore"]
		}
		if got != want {
			t.Errorf("%s says %q", name, got)
		}
	}

	// The page that asks before a restore carries the script, and its button says it is at work.
	file := `{"format":"techo5-settings","version":1,"settings":{"screen":{"clock_24":true}}}`
	w := httptest.NewRecorder()
	f.serve(w, multipartPost("/setup/restore", [][2]string{{"token", c.Value}, {"file", file}}, map[string]bool{"file": true}, "s.json", c))
	body := w.Body.String()
	if got := busyForms(t, body)["/setup/restore"]; got != tr(busyRestore) {
		t.Errorf("restoring says %q", got)
	}
	if strings.Count(body, "getAttribute('data-busy')") != 1 {
		t.Error("the restore page does not carry the script once")
	}
}
