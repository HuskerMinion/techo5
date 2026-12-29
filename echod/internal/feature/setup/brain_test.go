package setup

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// The assistant's instructions take 4,000 characters in any script (#1369): Chinese ones are nine bytes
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
	for _, box := range []string{`name="prompt" rows="3" maxlength="4000"`, `name="news" rows="3" maxlength="2000"`} {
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
