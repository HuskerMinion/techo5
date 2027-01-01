package setup

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/keywords"
)

// "Save my Amazon words" (owner, 2026-12-18): the wake words this device holds besides Alexa, saved to
// the owner's computer as a word file (vendorwake.WriteWordFile) for another of the owner's devices that
// holds Amazon's engine. The engine itself is never in it.

func init() {
	routes["/setup/vendor-wake/words/save"] = (*Feature).vendorWakeSaveWords
}

var vendorWakeWriteWordFile = vendorwake.WriteWordFile

func (f *Feature) vendorWakeSaveWords(w http.ResponseWriter, r *http.Request) {
	token, in := f.session(r)
	if !in {
		http.Error(w, tr("web_wakewords_not_let_in"), http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, tr("web_vw_err_unreadable"), http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	if !sameToken(q.Get("token"), vendorWakeToken(token)) {
		http.Error(w, tr("web_wakewords_not_from_page"), http.StatusForbidden)
		return
	}
	words, ok := keywords.Words(q["word"])
	if !ok {
		http.Error(w, tr("web_vw_words_none"), http.StatusBadRequest)
		return
	}
	// Not while a copy changes the store.
	if !vendorWakeOwnMu.TryLock() {
		http.Error(w, tr("web_vw_own_busy"), http.StatusConflict)
		return
	}
	defer vendorWakeOwnMu.Unlock()
	board := vendorWakeBoard()
	// Built whole before it is sent (at most one copy's size), so a failure is an error, not half a file.
	var buf bytes.Buffer
	got, err := vendorWakeWriteWordFile(&buf, vendorwake.StoreDir, board, words)
	if err != nil {
		slog.Warn("setup page: word file not saved", "err", err)
		msg := tr("web_vw_err_unreadable")
		if errors.Is(err, vendorwake.ErrNoWords) || errors.Is(err, vendorwake.ErrNoEngineCopy) {
			msg = tr("web_vw_words_none")
		}
		http.Error(w, msg, http.StatusConflict)
		return
	}
	slog.Info("setup page: word file saved", "words", got, "bytes", buf.Len())
	f.used()
	name := "amazon-wake-words-" + board + "-" + strings.ToLower(strings.Join(got, "-")) + ".tar"
	w.Header().Set("Content-Type", "application/x-tar")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(buf.Bytes())
}
