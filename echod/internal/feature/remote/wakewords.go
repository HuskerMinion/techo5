package remote

import (
	"bytes"
	"errors"
	"mime"
	"mime/multipart"
	"net/http"

	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// A wake word of the owner's own, sent by a script: POST /api/v1/wakewords with the same two files the
// setup page sends, as multipart/form-data, the .json as "manifest" and then the .tflite as "model".
// Somebody who trains their own word again every day, on several devices, sends it to each of them
// this way rather than through each one's setup page. One with the same phrase replaces the one sent
// before under the same id, even while the device is listening for it (wake.Library.AddOwn): the slot
// takes the new model, or keeps the old one if the engine will not load it. What the device listens for
// is not chosen here; Home Assistant is only made to ask again what it can hear.

// wakeWordsPath is the route, under prefix.
const wakeWordsPath = "wakewords"

// wakeWordLib is the device's wake word library; a test has one of its own.
var wakeWordLib = wake.Lib

// bodyLimit is the most a request's body may be: maxBody for every route but a wake word's, whose two
// files are up to wakeword.MaxUpload. It is told from the method and path alone, before anything of the
// body is read.
func bodyLimit(r *http.Request) int {
	if r.Method == http.MethodPost && r.URL.Path == prefix+wakeWordsPath {
		return wakeword.MaxUpload
	}
	return maxBody
}

// wakeWord keeps a wake word sent in a request already checked, and answers what was kept.
func (f *Remote) wakeWord(w http.ResponseWriter, r *http.Request, body []byte) {
	media, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "multipart/form-data" || params["boundary"] == "" {
		http.Error(w, "send the wake word as multipart/form-data: the .json as manifest, then the .tflite as model", http.StatusBadRequest)
		return
	}
	manifest, model, err := wakeword.ReadUpload(multipart.NewReader(bytes.NewReader(body), params["boundary"]))
	var problem *wakeword.UploadProblem
	if errors.As(err, &problem) {
		http.Error(w, problem.Text(""), problem.Status)
		return
	}
	kept, err := wakeword.Keep(wakeWordLib(), manifest, model)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":        kept.Model.ID,
		"phrase":    kept.Model.Phrase,
		"replaced":  kept.Replaced,
		"listening": kept.Listening,
	})
}
