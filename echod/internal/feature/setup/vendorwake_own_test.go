package setup

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// On a Dot the page copies from the unit's own Fire OS: first with no words to find them, then with the
// ticked ones; a post without the page's token copies nothing.
func TestVendorWakeOwnCopiesTickedWords(t *testing.T) {
	storeDir := newTestVendorWakeStore(t)
	overrideVendorWakeHooks(t, false, "", storeDir, "")
	oldOwnable, oldAdopt := vendorWakeOwnable, vendorWakeAdoptOwn
	t.Cleanup(func() { vendorWakeOwnable, vendorWakeAdoptOwn = oldOwnable, oldAdopt })
	vendorWakeOwnable = func() bool { return true }
	var got [][]string
	vendorWakeAdoptOwn = func(_ context.Context, _ string, words []string) error {
		got = append(got, slices.Clone(words))
		return nil
	}

	f := build()
	c := signInSession(t, f)
	srv := vendorWakeServer(t, f)
	post := func(form url.Values) (int, string) {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/setup/vendor-wake/own", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(c)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	tok := vendorWakeToken(c.Value)
	if code, _ := post(url.Values{"token": {"wrong"}, "word": {"ECHO"}}); code != http.StatusForbidden || len(got) != 0 {
		t.Fatalf("a post without the token: %d, copies %v", code, got)
	}
	if code, body := post(url.Values{"token": {tok}}); code != http.StatusOK || body != tr("web_vw_own_looked") {
		t.Fatalf("looking: %d %q", code, body)
	}
	if code, body := post(url.Values{"token": {tok}, "word": {"ECHO", "COMPUTER"}}); code != http.StatusOK || body != tr("web_vw_words_done") {
		t.Fatalf("copying: %d %q", code, body)
	}
	if len(got) != 2 || len(got[0]) != 0 || !slices.Equal(got[1], []string{"ECHO", "COMPUTER"}) {
		t.Fatalf("copies %v", got)
	}

	// Before any copy the block offers to look; the Show block's upload is not on a Dot.
	w := httptest.NewRecorder()
	vendorWakeOwnBlock(w, c.Value)
	if !strings.Contains(w.Body.String(), `id="vwownlook"`) || strings.Contains(w.Body.String(), c.Value) {
		t.Errorf("block before a copy: %s", w.Body.String())
	}
}
