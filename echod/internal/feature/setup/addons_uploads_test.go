//go:build !panel

package setup

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// fakeUploads stands in for the add-on host: meals takes uploads, in a folder of the test's.
type fakeUploads struct{ dir string }

func (f fakeUploads) folder(id string) (string, error) {
	if id != "meals" {
		return "", errors.New("this add-on takes no uploaded sounds")
	}
	return f.dir, nil
}

func (f fakeUploads) Uploads(id string) (addonapi.Uploads, bool) {
	dir, err := f.folder(id)
	if err != nil {
		return addonapi.Uploads{}, false
	}
	u, _ := serve.ListUploads(dir)
	return u, true
}

func (f fakeUploads) SaveUpload(id, name string, r io.Reader) error {
	dir, err := f.folder(id)
	if err != nil {
		return err
	}
	return serve.SaveUpload(dir, name, r)
}

func (f fakeUploads) DeleteUpload(id, name string) error {
	dir, err := f.folder(id)
	if err != nil {
		return err
	}
	return serve.DeleteUpload(dir, name)
}

func uploadsHere(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "uploads")
	was := uploadsHost
	uploadsHost = func() soundUploader { return fakeUploads{dir: dir} }
	t.Cleanup(func() { uploadsHost = was })
	return dir
}

// A sound for an add-on is kept only from a browser let in, with the page's token ahead of it, for an
// add-on that takes them, and only when it plays; the browser's name for the file is made a sound's name,
// never a path.
func TestASoundIsUploadedForAnAddon(t *testing.T) {
	dir := uploadsHere(t)
	f, c := letInPage(t)
	send := func(r *http.Request) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		f.serve(w, r)
		return w
	}
	files := map[string]bool{"file": true}
	up := func(token, id, filename, body string, c *http.Cookie) *http.Request {
		var fields [][2]string
		if token != "" {
			fields = append(fields, [2]string{"token", token})
		}
		fields = append(fields, [2]string{"id", id}, [2]string{"file", body})
		return multipartPost("/setup/addonsound", fields, files, filename, c)
	}
	good := wav(16000, 1, 200)
	for what, w := range map[string]*httptest.ResponseRecorder{
		"without the cookie": send(up(c.Value, "meals", "rain.wav", good, nil)),
		"with another token": send(up("wrong", "meals", "rain.wav", good, c)),
		"with no token":      send(up("", "meals", "rain.wav", good, c)),
	} {
		if w.Code != http.StatusForbidden {
			t.Errorf("%s: %d", what, w.Code)
		}
	}
	problem := func(w *httptest.ResponseRecorder) string {
		loc, err := url.Parse(w.Header().Get("Location"))
		if w.Code != http.StatusSeeOther || err != nil {
			return "no redirect"
		}
		return loc.Query().Get("problem")
	}
	for what, r := range map[string]*http.Request{
		"another add-on":   up(c.Value, "plex", "rain.wav", good, c),
		"not an add-on id": up(c.Value, "../meals", "rain.wav", good, c),
		"stereo":           up(c.Value, "meals", "rain.wav", wav(16000, 2, 200), c),
		"not a .wav":       up(c.Value, "meals", "rain.mp3", good, c),
		"over the limit":   up(c.Value, "meals", "rain.wav", good+strings.Repeat("x", addonapi.MaxWAV), c),
	} {
		if p := problem(send(r)); p == "" {
			t.Errorf("%s: kept", what)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("kept %d files from requests that were refused", len(entries))
	}
	w := send(up(c.Value, "meals", "../../etc/Thinking Hmm.WAV", good, c))
	if w.Code != http.StatusSeeOther || problem(w) != "" || !strings.Contains(w.Header().Get("Location"), "addon=meals") {
		t.Fatalf("a good sound: %d %s", w.Code, w.Header().Get("Location"))
	}
	if b, err := os.ReadFile(filepath.Join(dir, "thinking-hmm.wav")); err != nil || string(b) != good {
		t.Errorf("kept as thinking-hmm.wav: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "etc")); err == nil {
		t.Error("the browser's file name became a path")
	}

	// The card lists it with a Delete, and has the upload form with the token.
	cw := httptest.NewRecorder()
	addonSounds(cw, "tok", "meals")
	body := cw.Body.String()
	for _, want := range []string{"Its sounds", "thinking-hmm.wav", `value="addon-sound-delete"`, `action="/setup/addonsound"`,
		`enctype="multipart/form-data"`, `name="token" value="tok"`, "1 of at most 32 sounds", "Mono 16-bit WAV files, at most 5 seconds and 512 KB each"} {
		if !strings.Contains(body, want) {
			t.Errorf("the card has no %q:\n%s", want, body)
		}
	}
	cw = httptest.NewRecorder()
	addonSounds(cw, "tok", "plex")
	if cw.Body.Len() != 0 {
		t.Errorf("an add-on without sound.upload has sounds on its card: %s", cw.Body.String())
	}

	// Delete goes through the page's save, with its token.
	if p := saveAddonSoundDelete(form(url.Values{"id": {"meals"}, "name": {"../thinking-hmm.wav"}})); p == "" {
		t.Error("a path was deleted")
	}
	if p := saveAddonSoundDelete(form(url.Values{"id": {"meals"}, "name": {"thinking-hmm.wav"}})); p != "" {
		t.Errorf("deleting it: %s", p)
	}
	if _, err := os.Stat(filepath.Join(dir, "thinking-hmm.wav")); err == nil {
		t.Error("not deleted")
	}
	if tabFor["addon-sound-delete"] != "system" || sectionOf("addon-sound") != "addons" {
		t.Error("the forms do not come back to the add-on's row")
	}
}
