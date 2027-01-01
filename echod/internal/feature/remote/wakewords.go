package remote

import (
	"bytes"
	"errors"
	"fmt"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"sync"
	"time"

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

const (
	// wakeWordWrites is how many wake words that change what the device keeps the API writes in
	// wakeWordWritesPer, rolling: each is up to a megabyte of flash, a reload of the library and Home
	// Assistant asking again what the device can hear, so a script that loops cannot wear the flash or
	// keep Home Assistant reconnecting. A daily retrain on every device is well inside it. The same files
	// sent again write nothing and are not counted.
	wakeWordWrites    = 6
	wakeWordWritesPer = time.Hour
)

// wakeWordBodyWithin is how long a wake word's body has to arrive: a megabyte takes longer than the
// other routes' bodies on a slow or busy Wi-Fi link (bodyWithin). A variable for the tests.
var wakeWordBodyWithin = 30 * time.Second

// written is when the API last wrote a wake word, within wakeWordWritesPer. Its lock is held for the
// whole of a wake word sent, so two at once cannot both take the last place.
var written struct {
	sync.Mutex
	at []time.Time
}

// wakeWordNow is the time, for the rolling hour; a test's own clock.
var wakeWordNow = time.Now

// isWakeWord is whether a request is a wake word sent.
func isWakeWord(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Path == prefix+wakeWordsPath
}

// bodyDeadline is how long a request's body has to arrive.
func bodyDeadline(r *http.Request) time.Duration {
	if isWakeWord(r) {
		return wakeWordBodyWithin
	}
	return bodyWithin
}

// bodyLimit is the most a request's body may be: maxBody for every route but a wake word's, whose two
// files are up to wakeword.MaxUpload. It is told from the method and path alone, before anything of the
// body is read.
func bodyLimit(r *http.Request) int {
	if isWakeWord(r) {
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
	written.Lock()
	defer written.Unlock()
	var wait time.Duration
	kept, err := wakeword.KeepIf(wakeWordLib(), manifest, model, func() bool {
		now := wakeWordNow()
		kept := written.at[:0]
		for _, at := range written.at {
			if now.Sub(at) < wakeWordWritesPer {
				kept = append(kept, at)
			}
		}
		written.at = kept
		if len(written.at) >= wakeWordWrites {
			wait = written.at[0].Add(wakeWordWritesPer).Sub(now)
			return false
		}
		written.at = append(written.at, now)
		return true
	})
	if errors.Is(err, wake.ErrNotNow) {
		minutes := int((wait + time.Minute - 1) / time.Minute)
		w.Header().Set("Retry-After", strconv.Itoa(int((wait+time.Second-1)/time.Second)))
		http.Error(w, fmt.Sprintf("too many changed wake words sent: the remote API writes at most %d an hour, and nothing was written; try again in %d minutes (the same files sent again are always taken)", wakeWordWrites, minutes), http.StatusTooManyRequests)
		return
	}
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
