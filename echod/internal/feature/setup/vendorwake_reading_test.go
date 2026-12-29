package setup

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/extract"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/extractproto"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/upload"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
)

// vendorWakeReaderInstalled puts the browser reader's files where the page looks for them.
func vendorWakeReaderInstalled(t *testing.T) {
	t.Helper()
	old := vendorWakeReaderDir
	t.Cleanup(func() { vendorWakeReaderDir = old })
	vendorWakeReaderDir = t.TempDir()
	for _, name := range []string{vendorWakeReaderWasm, vendorWakeReaderExec} {
		if err := os.WriteFile(filepath.Join(vendorWakeReaderDir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// While the owner's computer reads a large file, which takes minutes and sends the device nothing, the
// page asks to stay open, so its idle time does not close it under the read and the copy is still let in
// at the end (#1066). Only the let-in browser with the page's token is answered.
func TestVendorWakeReadingKeepsPageOpen(t *testing.T) {
	f, c := letInBrowser(t)
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	defer srv.Close()
	post := func(method string, q url.Values, cookie bool) int {
		req, _ := http.NewRequest(method, srv.URL+"/setup/vendor-wake/reading?"+q.Encode(), nil)
		if cookie {
			req.AddCookie(c)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	good := url.Values{"token": {vendorWakeToken(c.Value)}}
	if code := post(http.MethodPost, good, false); code != http.StatusForbidden {
		t.Fatalf("no cookie: %d", code)
	}
	if code := post(http.MethodPost, url.Values{"token": {"x"}}, true); code != http.StatusForbidden {
		t.Fatalf("wrong token: %d", code)
	}
	if code := post(http.MethodGet, good, true); code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: %d", code)
	}

	// The page about to close for want of use: the read's asking puts its idle time back to the start.
	f.mu.Lock()
	f.openUntil = time.Now().Add(time.Second)
	f.mu.Unlock()
	if code := post(http.MethodPost, good, true); code != http.StatusOK {
		t.Fatalf("reading: %d", code)
	}
	f.mu.Lock()
	left := time.Until(f.openUntil)
	f.mu.Unlock()
	if left < idle-time.Minute {
		t.Fatalf("the page closes in %v after the read asked to keep it open", left)
	}

	// The reader's script asks while it is busy, whether or not the reader reports progress.
	vendorWakeReaderInstalled(t)
	w := httptest.NewRecorder()
	vendorWakeReaderBlock(w, c.Value)
	for _, want := range []string{"/setup/vendor-wake/reading?", "setInterval(keepOpen"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("the reader's script does not keep the page open: no %q", want)
		}
	}
}

// zeros is a reader of n zero bytes.
type zeros struct{ n int64 }

func (z *zeros) Read(p []byte) (int, error) {
	if z.n <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > z.n {
		p = p[:z.n]
	}
	clear(p)
	z.n -= int64(len(p))
	return len(p), nil
}

// A copy over the size the device keeps (Amazon's engine and Alexa with more words than fit beside
// them) is refused as too large for the words ticked, not as a file that could not be read (#1066).
func TestVendorWakeBrowserCopyTooLarge(t *testing.T) {
	store := newTestVendorWakeStore(t)
	staging := t.TempDir()
	overrideVendorWakeHooks(t, true, "athena", store, staging)
	vendorWakeReaderInstalled(t)
	oldStage, oldAdmit := vendorWakeBrowserStage, vendorWakeAdmit
	t.Cleanup(func() { vendorWakeBrowserStage, vendorWakeAdmit = oldStage, oldAdmit })
	vendorWakeBrowserStage = filepath.Join(staging, "browser-words")
	vendorWakeAdmit = func(int64) (func(), error) { return func() {}, nil }

	f, c := letInBrowser(t)
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	defer srv.Close()

	// What the reader sends: the stream, as the body of a POST, words and token in the query.
	pr, pw := io.Pipe()
	go func() {
		sw := extractproto.NewStreamWriter(pw)
		err := sw.WriteHeader(extractproto.Header{Kind: string(extract.SourceBlockOTA), Device: "athena", OTADevice: "athena", Build: "1"})
		// One file more than a copy keeps, as words ticked past what fits beside the engine are.
		for i := 0; err == nil && i <= extractproto.MaxModelFiles; i++ {
			err = sw.WriteFile(fmt.Sprintf("local/models/keyword/es-ES/ECHO/m%03d", i), 0o644, 1, &zeros{1})
		}
		pw.CloseWithError(err)
	}()
	q := url.Values{"token": {vendorWakeToken(c.Value)}, "full": {"1"}, "word": {"AMAZON", "COMPUTER", "ECHO"}}
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/setup/vendor-wake/words?"+q.Encode(), pr)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.AddCookie(c)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if want := locale.Text("en", "web_vw_err_too_many_words"); resp.StatusCode != http.StatusBadRequest || strings.TrimSpace(string(body)) != want {
		t.Fatalf("copy over the limit: %d %q, want %q", resp.StatusCode, body, want)
	}
}

// The room asked for is what the page says it sends, at most what a copy may be, and all of that when it
// does not say (techo5-dot#127).
func TestVendorWakeBrowserCopyAsksForItsSize(t *testing.T) {
	store := newTestVendorWakeStore(t)
	overrideVendorWakeHooks(t, true, "athena", store, t.TempDir())
	vendorWakeReaderInstalled(t)
	oldAdmit := vendorWakeAdmit
	t.Cleanup(func() { vendorWakeAdmit = oldAdmit })
	var asked int64
	vendorWakeAdmit = func(n int64) (func(), error) { asked = n; return nil, upload.ErrLowResources }

	f, c := letInBrowser(t)
	q := url.Values{"token": {vendorWakeToken(c.Value)}, "full": {"1"}, "word": {"ECHO"}}
	for _, tc := range []struct{ length, want int64 }{
		{12 << 20, 12 << 20},
		{-1, maxBrowserWordsBody},
		{maxBrowserWordsBody + 1, maxBrowserWordsBody},
	} {
		r := httptest.NewRequest(http.MethodPost, "/setup/vendor-wake/words?"+q.Encode(), strings.NewReader(""))
		r.ContentLength = tc.length
		r.AddCookie(c)
		w := httptest.NewRecorder()
		asked = 0
		f.vendorWakeBrowserWords(w, r)
		if asked != tc.want || w.Code != http.StatusConflict {
			t.Errorf("a body of %d: asked for %d, want %d (%d %s)", tc.length, asked, tc.want, w.Code, w.Body)
		}
	}
}
