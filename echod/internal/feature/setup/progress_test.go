package setup

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The progress of an install is the browser's that was let in, and says how far the work is and when it
// is over. Names from a catalog are escaped, since the page puts the line in as HTML.
func TestProgressIsAnsweredInPlace(t *testing.T) {
	f, c := in(t)
	wasA, wasU := addonsBusy, updateBusy
	t.Cleanup(func() { addonsBusy, updateBusy = wasA, wasU })
	on := true
	addonsBusy = func() (string, string, string, float32, bool) { return "a<b>", "1.2", "downloading", 0.42, on }
	updateBusy = func() (string, float32, bool) { return "v9<i>", 0.07, on }

	ask := func(path string, c *http.Cookie) (busy bool, line string, code int) {
		w := get(f, path, c)
		var s struct {
			Busy bool
			Line string
		}
		if w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil {
				t.Fatalf("%s: %v in %q", path, err, w.Body.String())
			}
		}
		return s.Busy, s.Line, w.Code
	}
	for path, want := range map[string][]string{
		"/setup/progress/addons": {"a&lt;b&gt; 1.2", "42%"},
		"/setup/progress/update": {"v9&lt;i&gt;", "7%"},
	} {
		on = true
		if _, _, code := ask(path, nil); code == http.StatusOK {
			t.Errorf("%s answers a browser that was not let in", path)
		}
		busy, line, _ := ask(path, c)
		if !busy {
			t.Errorf("%s: not busy while it is", path)
		}
		for _, s := range want {
			if !strings.Contains(line, s) {
				t.Errorf("%s says %q, want %q in it", path, line, s)
			}
		}
		on = false
		if busy, line, _ := ask(path, c); busy || line != "" {
			t.Errorf("%s: busy %v, %q once it is over", path, busy, line)
		}
	}
}

// The Updates card asks for its line, and does not load the whole page again every three seconds.
func TestTheUpdatesCardKeepsThePage(t *testing.T) {
	was := updateBusy
	t.Cleanup(func() { updateBusy = was })
	updateBusy = func() (string, float32, bool) { return "v9", 0.5, true }
	w := httptest.NewRecorder()
	updatesSection(w, "tok")
	body := w.Body.String()
	if !strings.Contains(body, `id="updateat"`) || !strings.Contains(body, "/setup/progress/update") {
		t.Errorf("the card does not follow its progress:\n%s", body)
	}
	if strings.Contains(body, "setTimeout(()=>location.reload()") {
		t.Error("the card still loads the whole page again")
	}
}
