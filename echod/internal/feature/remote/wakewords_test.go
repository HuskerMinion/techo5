package remote

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/detect/assets"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// wakeWordForm is the two files a script sends, as multipart/form-data, and its content type.
func wakeWordForm(t *testing.T, manifest string, model []byte) ([]byte, string) {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for _, p := range []struct {
		name, file string
		body       []byte
	}{{"manifest", "hey_x.json", []byte(manifest)}, {"model", "hey_x.tflite", model}} {
		w, err := mw.CreateFormFile(p.name, p.file)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write(p.body)
	}
	_ = mw.Close()
	return b.Bytes(), mw.FormDataContentType()
}

// send is a request from an address of the test's own, so the failures it makes are counted apart
// from the other tests', signed with key unless key is empty.
func send(f *Remote, key, method, path, contentType string, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.RemoteAddr = "192.0.2.77:4000"
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if key != "" {
		req.Header.Set(authHeader, Sign(key, method, path, body, time.Now()))
	}
	w := httptest.NewRecorder()
	f.serve(w, req)
	return w
}

// testWakeWords is the API with a wake word library of the test's own, and the stop word's model as
// a model to send; it counts the times Home Assistant was made to ask again.
func testWakeWords(t *testing.T) (*Remote, *wake.Library, []byte, *int) {
	t.Helper()
	f, _, _ := testRemote(t)
	lib := wake.NewLibrary(t.TempDir())
	wasLib, wasAsk := wakeWordLib, wakeword.ReconnectWhenIdle
	asked := 0
	wakeWordLib = func() *wake.Library { return lib }
	wakeword.ReconnectWhenIdle = func() { asked++ }
	t.Cleanup(func() { wakeWordLib, wakeword.ReconnectWhenIdle = wasLib, wasAsk })
	t.Cleanup(func() { tries.Lock(); delete(tries.by, "192.0.2.77"); tries.Unlock() })

	path, err := assets.Stop(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	model, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return f, lib, model, &asked
}

const heyX = `{"type":"micro","wake_word":"Hey X","micro":{"sliding_window_size":5,"feature_step_size":10}}`

// A wake word sent by a script is kept as one sent from the setup page is, and one the device is
// listening for is replaced in place; Home Assistant is made to ask again each time.
func TestAWakeWordIsSentThroughTheAPI(t *testing.T) {
	f, lib, model, asked := testWakeWords(t)
	body, ct := wakeWordForm(t, heyX, model)

	w := send(f, testKey, "POST", "/api/v1/wakewords", ct, body)
	var got struct {
		ID        string `json:"id"`
		Phrase    string `json:"phrase"`
		Replaced  bool   `json:"replaced"`
		Listening bool   `json:"listening"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); w.Code != http.StatusOK || err != nil {
		t.Fatalf("a good wake word: %d %s", w.Code, w.Body)
	}
	if got.ID != "hey_x" || got.Phrase != "Hey X" || got.Replaced || got.Listening || *asked != 1 {
		t.Errorf("answered %+v, asked %d times; want hey_x new, not listened for, asked once", got, *asked)
	}
	if _, ok := wake.Find(lib.Ours(), "hey_x"); !ok {
		t.Error("not in the library")
	}

	// The same word again, while slot 1 listens for it, replaces it there.
	if err := config.Set().Wake(0).ID("hey_x"); err != nil {
		t.Fatal(err)
	}
	var swapped []string
	lib.SetSwap(func(replace func() (string, func() error)) error {
		if id, _ := replace(); id != "" {
			swapped = append(swapped, id)
		}
		return nil
	})
	retrained, ct := wakeWordForm(t, heyX, append(bytes.Clone(model), make([]byte, 64)...)) // a different file, still a model
	w = send(f, testKey, "POST", "/api/v1/wakewords", ct, retrained)
	if err := json.Unmarshal(w.Body.Bytes(), &got); w.Code != http.StatusOK || err != nil {
		t.Fatalf("the word listened for, retrained: %d %s", w.Code, w.Body)
	}
	if !got.Replaced || !got.Listening || len(swapped) != 1 || *asked != 2 {
		t.Errorf("answered %+v, swapped %v, asked %d times; want replaced in place while listening", got, swapped, *asked)
	}
}

// The same files sent again (a script run twice) are the word already kept: nothing is written, no
// slot is loaded again, and Home Assistant's connection is not dropped.
func TestTheSameWakeWordSentAgainChangesNothing(t *testing.T) {
	f, lib, model, asked := testWakeWords(t)
	body, ct := wakeWordForm(t, heyX, model)
	if w := send(f, testKey, "POST", "/api/v1/wakewords", ct, body); w.Code != http.StatusOK {
		t.Fatalf("a good wake word: %d %s", w.Code, w.Body)
	}
	if err := config.Set().Wake(0).ID("hey_x"); err != nil {
		t.Fatal(err)
	}
	swaps := 0
	lib.SetSwap(func(replace func() (string, func() error)) error {
		if id, _ := replace(); id != "" {
			swaps++
		}
		return nil
	})
	path := filepath.Join(lib.Dir(), "hey_x.tflite")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	version := lib.Version()

	w := send(f, testKey, "POST", "/api/v1/wakewords", ct, body)
	var got struct {
		Replaced  bool `json:"replaced"`
		Listening bool `json:"listening"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); w.Code != http.StatusOK || err != nil {
		t.Fatalf("the same files again: %d %s", w.Code, w.Body)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Replaced || !got.Listening || swaps != 0 || *asked != 1 || lib.Version() != version || !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("answered %+v, %d swaps, asked %d times, version %d→%d, same file %v; want nothing done",
			got, swaps, *asked, version, lib.Version(), os.SameFile(before, after))
	}
}

// A wake word is signed like every other request, and one whose signature does not check out keeps
// nothing.
func TestAWakeWordNeedsTheSignature(t *testing.T) {
	f, lib, model, asked := testWakeWords(t)
	body, ct := wakeWordForm(t, heyX, model)

	if w := send(f, "", "POST", "/api/v1/wakewords", ct, body); w.Code != http.StatusUnauthorized {
		t.Errorf("unsigned: %d", w.Code)
	}
	if w := send(f, NewKey(), "POST", "/api/v1/wakewords", ct, body); w.Code != http.StatusUnauthorized {
		t.Errorf("signed with another key: %d", w.Code)
	}
	// The signature covers the body: one signed for other files does not take these.
	req := httptest.NewRequest("POST", "/api/v1/wakewords", bytes.NewReader(body))
	req.RemoteAddr = "192.0.2.77:4000"
	req.Header.Set("Content-Type", ct)
	req.Header.Set(authHeader, Sign(testKey, "POST", "/api/v1/wakewords", []byte("other files"), time.Now()))
	w := httptest.NewRecorder()
	f.serve(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("signed for another body: %d", w.Code)
	}
	if _, ok := wake.Find(lib.Ours(), "hey_x"); ok || *asked != 0 {
		t.Errorf("kept a wake word, asked %d times, from requests that did not check out", *asked)
	}
}

// Only the wake word route takes a body bigger than maxBody, and it too has a most it may be. What is
// wrong with the files is answered as the setup page answers it, in plain words.
func TestAWakeWordsLimitsAndProblems(t *testing.T) {
	f, lib, model, _ := testWakeWords(t)

	big, ct := wakeWordForm(t, heyX, append(bytes.Clone(model), make([]byte, wakeword.MaxUpload)...))
	if w := send(f, testKey, "POST", "/api/v1/wakewords", ct, big); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("a wake word over the most a request may be: %d %s", w.Code, w.Body)
	}
	// One that says it is too big is refused before any of it is read.
	var read countingReader
	req := httptest.NewRequest("POST", "/api/v1/wakewords", &read)
	req.RemoteAddr = "192.0.2.77:4000"
	req.ContentLength = wakeword.MaxUpload + 1
	req.Header.Set("Content-Type", ct)
	req.Header.Set(authHeader, Sign(testKey, "POST", "/api/v1/wakewords", nil, time.Now()))
	rec := httptest.NewRecorder()
	f.serve(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge || read.n != 0 {
		t.Errorf("a Content-Length over the limit: %d, %d reads", rec.Code, read.n)
	}
	// Bigger than maxBody but within the wake word's limit: refused everywhere else.
	mid := []byte(`{"state":true,"pad":"` + strings.Repeat("x", maxBody+1) + `"}`)
	if w := send(f, testKey, "POST", "/api/v1/entities/lyrics", "application/json", mid); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("an entity set over maxBody: %d", w.Code)
	}
	if w := send(f, testKey, "PUT", "/api/v1/deck/pages/p1", "application/json", mid); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("a deck page over maxBody: %d", w.Code)
	}
	tries.Lock()
	delete(tries.by, "192.0.2.77")
	tries.Unlock()

	if w := send(f, testKey, "POST", "/api/v1/wakewords", "application/json", []byte(heyX)); w.Code != http.StatusBadRequest {
		t.Errorf("not multipart: %d", w.Code)
	}
	tooBigModel, ct := wakeWordForm(t, heyX, append(bytes.Clone(model), make([]byte, wake.MaxOwnModel)...))
	if w := send(f, testKey, "POST", "/api/v1/wakewords", ct, tooBigModel); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "bigger") {
		t.Errorf("a model over its own most: %d %s", w.Code, w.Body)
	}
	notModel, ct := wakeWordForm(t, heyX, []byte("not a model"))
	if w := send(f, testKey, "POST", "/api/v1/wakewords", ct, notModel); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "TensorFlow Lite") {
		t.Errorf("not a model: %d %s", w.Code, w.Body)
	}
	var onlyModel bytes.Buffer
	mw := multipart.NewWriter(&onlyModel)
	fw, _ := mw.CreateFormFile("model", "hey_x.tflite")
	_, _ = fw.Write(model)
	_ = mw.Close()
	if w := send(f, testKey, "POST", "/api/v1/wakewords", mw.FormDataContentType(), onlyModel.Bytes()); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "no .json") {
		t.Errorf("no .json: %d %s", w.Code, w.Body)
	}
	if len(lib.Ours()) != 0 {
		t.Errorf("kept %d wake words from requests that were refused", len(lib.Ours()))
	}
}

// countingReader is an empty body that counts the times it is read.
type countingReader struct{ n int }

func (c *countingReader) Read([]byte) (int, error) {
	c.n++
	return 0, io.EOF
}
