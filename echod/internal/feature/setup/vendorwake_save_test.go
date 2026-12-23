package setup

import (
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
)

// The word file is given only to the let-in browser with the page's token, for this board, and the
// page's link asks for the held words besides Alexa.
func TestVendorWakeSaveWords(t *testing.T) {
	f, c := letInBrowser(t)
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	defer srv.Close()
	oldWrite, oldBoard := vendorWakeWriteWordFile, vendorWakeBoard
	t.Cleanup(func() { vendorWakeWriteWordFile, vendorWakeBoard = oldWrite, oldBoard })
	vendorWakeBoard = func() string { return "biscuit" }
	var gotBoard string
	var gotWords []string
	vendorWakeWriteWordFile = func(w io.Writer, store, board string, words []string) ([]string, error) {
		gotBoard, gotWords = board, words
		io.WriteString(w, "tar")
		return words, nil
	}
	get := func(q url.Values, cookie bool) *http.Response {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/setup/vendor-wake/words/save?"+q.Encode(), nil)
		if cookie {
			req.AddCookie(c)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	good := url.Values{"token": {vendorWakeToken(c.Value)}, "word": {"COMPUTER", "ECHO"}}
	if r := get(good, false); r.StatusCode != http.StatusForbidden {
		t.Fatalf("no cookie: %d", r.StatusCode)
	}
	if r := get(url.Values{"token": {"x"}, "word": {"ECHO"}}, true); r.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong token: %d", r.StatusCode)
	}
	if r := get(url.Values{"token": good["token"], "word": {"../X"}}, true); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("not a word: %d", r.StatusCode)
	}
	r := get(good, true)
	body, _ := io.ReadAll(r.Body)
	if r.StatusCode != http.StatusOK || string(body) != "tar" || gotBoard != "biscuit" || !slices.Equal(gotWords, []string{"COMPUTER", "ECHO"}) {
		t.Fatalf("save: %d %q board %q words %v", r.StatusCode, body, gotBoard, gotWords)
	}
	if cd := r.Header.Get("Content-Disposition"); cd != `attachment; filename="amazon-wake-words-biscuit-computer-echo.tar"` {
		t.Fatalf("Content-Disposition %q", cd)
	}
	vendorWakeWriteWordFile = func(io.Writer, string, string, []string) ([]string, error) { return nil, vendorwake.ErrNoWords }
	if r := get(good, true); r.StatusCode != http.StatusConflict {
		t.Fatalf("nothing to save: %d", r.StatusCode)
	}

	rec := httptest.NewRecorder()
	vendorWakeSaveWordsLine(rec, []string{"ALEXA", "COMPUTER", "HEY_DISNEY"}, c.Value)
	if s := rec.Body.String(); !strings.Contains(s, "word=COMPUTER&amp;word=HEY_DISNEY") || strings.Contains(s, "ALEXA") {
		t.Fatalf("link %s", s)
	}
	if s := html.UnescapeString(rec.Body.String()); !strings.Contains(s, "Computer (Amazon's engine), Hey Disney (Amazon's engine)") {
		t.Fatalf("the words held are not named: %s", s)
	}
	rec = httptest.NewRecorder()
	vendorWakeSaveWordsLine(rec, []string{"ALEXA"}, c.Value)
	if rec.Body.Len() != 0 {
		t.Fatalf("a link with only Alexa held: %s", rec.Body.String())
	}
}
