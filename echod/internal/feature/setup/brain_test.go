package setup

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// The assistant's instructions take 6,000 characters in any script (4,000 for #1369): Chinese ones are nine bytes
// each as a form sends them, and the news box beside them may be full too. Sent to the address the form
// itself names, since that is what lets it carry more than the page's other forms.
func TestFullAssistantBoxesAreSaved(t *testing.T) {
	f, c := in(t)
	w := httptest.NewRecorder()
	brainSection(w, c.Value)
	page := w.Body.String()
	form := regexp.MustCompile(`<form method="post" action="([^"]+)">`).FindStringSubmatch(page)
	if form == nil {
		t.Fatal("the section has no form")
	}
	for _, box := range []string{`name="prompt" rows="3" maxlength="6000"`, `name="news" rows="3" maxlength="2000"`} {
		if !strings.Contains(page, box) {
			t.Errorf("the page has no box with %s", box)
		}
	}

	prompt := strings.Repeat("說", brainPromptMost)
	const at = " https://example.com/news.xml"
	news := strings.Repeat("聞", brainNewsMost-len(at)) + at
	v := url.Values{"token": {c.Value}, "what": {"brain"}, "prompt": {prompt}, "news": {news}}
	r := httptest.NewRequest(http.MethodPost, form[1], strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(c)
	got := httptest.NewRecorder()
	f.serve(got, r)
	if got.Code != http.StatusSeeOther || strings.Contains(got.Header().Get("Location"), "problem=") {
		t.Fatalf("saving: %d %.200s %s", got.Code, got.Header().Get("Location"), got.Body.String())
	}
	if b := config.Get().Brain; b.Prompt != prompt || b.News != news {
		t.Errorf("kept %d and %d bytes, want %d and %d", len(b.Prompt), len(b.News), len(prompt), len(news))
	}
}

// saveAssistant posts the voice assistant's form with these instructions, as anything that is not a
// browser can, and gives where the page sends the browser next.
func saveAssistant(t *testing.T, f *Feature, c *http.Cookie, prompt string) string {
	t.Helper()
	v := url.Values{"token": {c.Value}, "what": {"brain"}, "prompt": {prompt}}
	r := httptest.NewRequest(http.MethodPost, "/setup/save?big=brain", strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(c)
	w := httptest.NewRecorder()
	f.serve(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("saving: %d %s", w.Code, w.Body.String())
	}
	return w.Header().Get("Location")
}

// The box's maxlength is kept to by a browser only, so saving checks the length too: instructions of
// exactly the limit are kept, and one character more is refused with what was saved left as it was. A
// line ending is one character to the box and two as the form sends it, and a character outside the
// basic plane is two to the box: neither is refused while the box would take it, and such characters
// are refused once the box would not.
func TestInstructionsLongerThanTheBoxAreRefused(t *testing.T) {
	f, c := in(t)
	full := strings.Repeat("a", brainPromptMost)
	if to := saveAssistant(t, f, c, full); strings.Contains(to, "problem=") {
		t.Fatalf("instructions of exactly the limit were refused: %s", to)
	}
	if got := config.Get().Brain.Prompt; got != full {
		t.Fatalf("kept %d characters, want %d", len(got), len(full))
	}

	to := saveAssistant(t, f, c, full+"a")
	if !strings.Contains(to, "problem=") || !strings.Contains(to, fmt.Sprint(brainPromptMost)) {
		t.Errorf("one character more than the limit went to %s, want a problem that names the limit", to)
	}
	if got := config.Get().Brain.Prompt; got != full {
		t.Errorf("a refused save changed what was kept: %d characters", len(got))
	}

	lines := strings.Repeat("a\r\n", brainPromptMost/2-1) + "ab"
	if to := saveAssistant(t, f, c, lines); strings.Contains(to, "problem=") {
		t.Errorf("a full box of short lines was refused: %s", to)
	}
	pairs := strings.Repeat("\U0001F600", brainPromptMost/2)
	if to := saveAssistant(t, f, c, pairs); strings.Contains(to, "problem=") {
		t.Errorf("a full box of characters outside the basic plane was refused: %s", to)
	}
	if to := saveAssistant(t, f, c, pairs+"a"); !strings.Contains(to, "problem=") {
		t.Errorf("a character more than a full box of characters outside the basic plane was kept: %s", to)
	}
	if got := config.Get().Brain.Prompt; got != pairs {
		t.Errorf("a refused save changed what was kept: %d bytes, want %d", len(got), len(pairs))
	}
}

// The note under the box says the limit the box has, and what a long text costs.
func TestInstructionsNoteNamesTheLimit(t *testing.T) {
	_, c := in(t)
	w := httptest.NewRecorder()
	brainSection(w, c.Value)
	page := w.Body.String()
	at := strings.Index(page, `name="prompt"`)
	if at < 0 {
		t.Fatal("the section has no box for the instructions")
	}
	note := regexp.MustCompile(`^[^<]*>[^<]*</textarea>\s*<p class="note">([^<]+)</p>`).FindStringSubmatch(page[at:])
	if note == nil {
		t.Fatal("the instructions have no note under their box")
	}
	for _, want := range []string{fmt.Sprintf("At most %d characters", brainPromptMost), "every session", "Home Assistant tools"} {
		if !strings.Contains(note[1], want) {
			t.Errorf("the note does not say %q: %s", want, note[1])
		}
	}
}
