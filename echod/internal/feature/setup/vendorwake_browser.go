package setup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/extract"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/extractproto"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/keywords"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/sandbox"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/upload"
)

// Files read on the owner's computer (owner, 2026-12-18): the setup page runs TECHO5's extractor in the
// browser, as WebAssembly, and sends this device only what it keeps: from a file for its own model,
// Amazon's engine with Alexa and the words ticked; from a file of another of the owner's Echo devices,
// the ticked words alone, added to the engine copy it already holds. The device checks that stream as
// it checks its own sandboxed extractor's, and copies from it as it copies from that extractor's.

func init() {
	routes["/setup/vendor-wake/words"] = (*Feature).vendorWakeBrowserWords
	routes["/setup/vendor-wake/reader.wasm"] = (*Feature).vendorWakeReaderFile
	routes["/setup/vendor-wake/wasm_exec.js"] = (*Feature).vendorWakeReaderFile
	routes["/setup/vendor-wake/reader.js"] = (*Feature).vendorWakeReaderWorker
	routes["/setup/vendor-wake/reading"] = (*Feature).vendorWakeReading
}

// The browser reader's files, installed beside Amazon's engine helper by the images that offer it.
var (
	vendorWakeReaderDir     = filepath.Dir(sandbox.DefaultHelperPath)
	vendorWakeReaderWasm    = "vendorwake.wasm.gz"
	vendorWakeReaderExec    = "wasm_exec.js"
	vendorWakeBrowserStage  = filepath.Join(upload.StagingRoot, "browser-words")
	vendorWakeAdoptWords    = vendorwake.AdoptWords
	vendorWakeAdopt         = vendorwake.Adopt
	maxBrowserWordsBody     = extract.DefaultStageLimits().MaxBytes + 1<<20
	browserWordsReadTimeout = 2 * time.Minute
	browserCopyTimeout      = 4 * time.Minute
	vendorWakeAdmit         = upload.Admit
)

// deadlineBody is the request body with the connection's read deadline under it: http.MaxBytesReader
// hides the deadline, so without it the stream's idle timeout never reached the socket and a stalled
// upload held the copy forever. Each deadline set is capped at the copy's own end (ctx),
// and when ctx ends a blocked read is woken at once.
type deadlineBody struct {
	r     io.Reader
	rc    *http.ResponseController
	ctx   context.Context
	end   time.Time
	after func() bool
	hit   atomic.Bool
	woken chan struct{} // closed when the AfterFunc callback has finished
}

func newDeadlineBody(ctx context.Context, rc *http.ResponseController, r io.Reader) *deadlineBody {
	b := &deadlineBody{r: r, rc: rc, ctx: ctx, woken: make(chan struct{})}
	if end, ok := ctx.Deadline(); ok {
		b.end = end
	}
	_ = b.SetReadDeadline(time.Now().Add(browserWordsReadTimeout))
	b.after = context.AfterFunc(ctx, func() {
		defer close(b.woken)
		b.hit.Store(true)
		_ = rc.SetReadDeadline(time.Now())
	})
	return b
}

func (b *deadlineBody) Read(p []byte) (int, error) {
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := b.r.Read(p)
	if err != nil && isTimeout(err) {
		b.hit.Store(true)
	}
	return n, err
}

// SetReadDeadline is called by the stream reader before each read (its idle timeout); a zero time, its
// reset when it ends, leaves the copy's own end in place.
func (b *deadlineBody) SetReadDeadline(t time.Time) error {
	if b.ctx.Err() != nil {
		return b.rc.SetReadDeadline(time.Now())
	}
	if !b.end.IsZero() && (t.IsZero() || t.After(b.end)) {
		t = b.end
	}
	return b.rc.SetReadDeadline(t)
}

func (b *deadlineBody) timedOut() bool { return b.hit.Load() }

// stop ends the watch and clears the deadline for the reply. When the callback has already started,
// stop waits for it to finish, so its deadline cannot land after the clear.
func (b *deadlineBody) stop() {
	if !b.after() {
		<-b.woken
	}
	_ = b.rc.SetReadDeadline(time.Time{})
}

func isTimeout(err error) bool {
	var ne interface{ Timeout() bool }
	return errors.As(err, &ne) && ne.Timeout()
}

// vendorWakeReaderReady is whether the page can read files on the owner's computer: the reader is
// installed and this device can take Amazon's engine from a file, or holds it to add words to.
func vendorWakeReaderReady() bool {
	for _, name := range []string{vendorWakeReaderWasm, vendorWakeReaderExec} {
		st, err := os.Stat(filepath.Join(vendorWakeReaderDir, name))
		if err != nil || !st.Mode().IsRegular() {
			return false
		}
	}
	return vendorWakeOfferable() || vendorWakeHasEngine(vendorwake.StoreDir)
}

func (f *Feature) vendorWakeReaderFile(w http.ResponseWriter, r *http.Request) {
	if _, in := f.session(r); !in {
		http.Error(w, tr("web_wakewords_not_let_in"), http.StatusForbidden)
		return
	}
	name, ctype := vendorWakeReaderExec, "text/javascript; charset=utf-8"
	if strings.HasSuffix(r.URL.Path, ".wasm") {
		name, ctype = vendorWakeReaderWasm, "application/wasm"
		w.Header().Set("Content-Encoding", "gzip")
	}
	file, err := os.Open(filepath.Join(vendorWakeReaderDir, name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = io.Copy(w, file)
}

// vendorWakeReaderWorkerJS is the worker that runs the reader; the page posts it the file.
const vendorWakeReaderWorkerJS = `importScripts('/setup/vendor-wake/wasm_exec.js');
let ready = null;
const start = () => {
  if (ready) return ready;
  const go = new Go();
  ready = WebAssembly.instantiateStreaming(fetch('/setup/vendor-wake/reader.wasm'), go.importObject)
    .then((r) => { go.run(r.instance); });
  return ready;
};
onmessage = (e) => {
  start().then(() => self.techo5WakeWords(e.data),
    (err) => postMessage({op: 'error', kind: 'unreadable', msg: String(err)}));
};
`

func (f *Feature) vendorWakeReaderWorker(w http.ResponseWriter, r *http.Request) {
	if _, in := f.session(r); !in {
		http.Error(w, tr("web_wakewords_not_let_in"), http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprint(w, vendorWakeReaderWorkerJS)
}

// vendorWakeBrowserWords takes the reader's stream (POST body; token, words and full in the query): with
// full, Amazon's engine and Alexa from a file for this model plus the ticked words; else the ticked
// words alone, added to this device's engine copy.
func (f *Feature) vendorWakeBrowserWords(w http.ResponseWriter, r *http.Request) {
	token, in := f.session(r)
	if !in {
		http.Error(w, tr("web_wakewords_not_let_in"), http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, tr("web_vw_err_unreadable"), http.StatusMethodNotAllowed)
		return
	}
	// The device no longer takes the copy as the page offered it: the page is older than what changed,
	// not the file unreadable (#1066).
	if !vendorWakeReaderReady() {
		http.Error(w, tr("web_vw_err_reload"), http.StatusConflict)
		return
	}
	q := r.URL.Query()
	if !sameToken(q.Get("token"), vendorWakeToken(token)) {
		http.Error(w, tr("web_wakewords_not_from_page"), http.StatusForbidden)
		return
	}
	full := q.Get("full") == "1"
	words, ok := keywords.Words(q["word"])
	if !ok || (!full && len(words) == 0) || slices.Contains(words, "ALEXA") {
		http.Error(w, tr("web_vw_words_none"), http.StatusBadRequest)
		return
	}
	// The page offers words alone only to a device that held the engine when it was opened, so the
	// engine gone since is a page older than what changed too, whichever model the file is for.
	if (full && !vendorWakeOfferable()) || (!full && !vendorWakeHasEngine(vendorwake.StoreDir)) {
		http.Error(w, tr("web_vw_err_reload"), http.StatusConflict)
		return
	}
	if !vendorWakeOwnMu.TryLock() {
		http.Error(w, tr("web_vw_own_busy"), http.StatusConflict)
		return
	}
	defer vendorWakeOwnMu.Unlock()
	// The same one-job slot, lock and free-memory check as an upload the device reads, so the two never
	// run together on a 1 GB Dot.
	// It is asked for what the page says it sends, not the most a copy may be: a word of 12 MB is refused on
	// no device for want of 81 (techo5-dot#127). What is staged is the body's own files, never more than it.
	size := r.ContentLength
	if size < 0 || size > maxBrowserWordsBody {
		size = maxBrowserWordsBody
	}
	release, err := vendorWakeAdmit(size)
	if err != nil {
		slog.Warn("setup page: copy read on the owner's computer not started", "err", err)
		http.Error(w, formatVendorWakeError(err).Message, http.StatusConflict)
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), browserCopyTimeout)
	defer cancel()
	body := newDeadlineBody(ctx, http.NewResponseController(w), http.MaxBytesReader(w, r.Body, size))
	defer body.stop()

	res, err := receiveBrowserFiles(ctx, body, vendorWakeBoard(), words, full)
	if err != nil {
		slog.Warn("setup page: words read on the owner's computer refused", "words", words, "err", err)
		http.Error(w, browserWordsRefusal(err, body.timedOut()), http.StatusBadRequest)
		return
	}
	slog.Info("setup page: read on the owner's computer and copied", "engine", full, "words", words, "held", res.Words,
		"build_id", res.BuildID, "pryon_sha256", res.PryonSHA256, "unseen_build", res.UnseenBuild)
	f.used()
	registerVendorWords(vendorwake.StoreDir)
	if full && len(words) == 0 {
		fmt.Fprint(w, tr("web_vw_done"))
		return
	}
	fmt.Fprint(w, tr("web_vw_words_done"))
}

// errBrowserNoEngine is a full copy whose staged files hold no Amazon wake engine.
var errBrowserNoEngine = fmt.Errorf("%w: the file holds no Amazon wake engine", upload.ErrNoEngine)

// browserWordsRefusal is the page's line for a copy refused. Only a stream that could not be read says
// the file could not be: one over the size a copy keeps is the words ticked being more than fit beside
// Amazon's engine, and a copy whose time ran out, or whose page went away, says that (#1066).
func browserWordsRefusal(err error, timedOut bool) string {
	var tooBig *http.MaxBytesError
	switch {
	case errors.Is(err, extract.ErrWrongBoard):
		return tr("web_vw_err_wrong_board")
	case timedOut, errors.Is(err, context.DeadlineExceeded):
		return tr("web_vw_err_timeout")
	case errors.Is(err, extract.ErrLimit), errors.Is(err, extractproto.ErrLimit), errors.As(err, &tooBig):
		return tr("web_vw_err_too_many_words")
	case errors.Is(err, extract.ErrIncremental):
		return tr("web_vw_err_incremental")
	case errors.Is(err, upload.ErrNoEngine):
		return tr("web_vw_err_no_engine")
	case errors.Is(err, context.Canceled):
		return tr("web_vw_err_canceled")
	}
	return tr("web_vw_err_unreadable")
}

// vendorWakeReading is asked by the page now and then while the owner's computer reads a file (POST,
// token in the query). Reading a large update file there takes minutes and sends this device nothing
// until the copy, so without it the page's idle time ran out under the read and the copy that followed
// was refused (#1066). It keeps the page open as any other use of it does, and only for a browser let
// in with the page's token; the hour the page is open at most still holds.
func (f *Feature) vendorWakeReading(w http.ResponseWriter, r *http.Request) {
	token, in := f.session(r)
	if !in {
		http.Error(w, tr("web_wakewords_not_let_in"), http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, tr("web_vw_err_unreadable"), http.StatusMethodNotAllowed)
		return
	}
	if !sameToken(r.URL.Query().Get("token"), vendorWakeToken(token)) {
		http.Error(w, tr("web_wakewords_not_from_page"), http.StatusForbidden)
		return
	}
	f.used()
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
}

// receiveBrowserFiles stages the reader's stream, checked record by record as the sandboxed
// extractor's output is. With full, the file must be for this board and its staged /system is copied as
// the device-read upload copies it (Adopt: the engine's closure and architecture checked, Alexa, and the
// asked and held words). Else it is kept only if it holds nothing but the asked words' keyword folders
// from a file for an Echo TECHO5 knows, and those words are added to the store.
func receiveBrowserFiles(ctx context.Context, body io.Reader, board string, words []string, full bool) (vendorwake.Result, error) {
	stage := vendorWakeBrowserStage
	if err := os.RemoveAll(stage); err != nil {
		return vendorwake.Result{}, err
	}
	if err := os.MkdirAll(filepath.Dir(stage), 0o700); err != nil {
		return vendorwake.Result{}, err
	}
	defer os.RemoveAll(stage)

	onHeader := func(h extractproto.Header) error {
		info := extract.SourceInfo{
			Kind:      extract.SourceKind(h.Kind),
			Device:    h.Device,
			OTADevice: h.OTADevice,
		}
		if full {
			return extract.CheckBoard(info, board)
		}
		_, err := extract.CheckBoardWords(info, board)
		return err
	}
	got, err := extractproto.ReceiveAndStageWithTimeouts(body, stage, onHeader, browserWordsReadTimeout, 10*time.Second)
	if err != nil {
		return vendorwake.Result{}, err
	}
	if full {
		if !got.HasHeader || got.End.WordsOnly {
			return vendorwake.Result{}, errors.New("the stream is not a full copy")
		}
		// The board from the copy's own build.prop, read here, as a file read here is checked; the
		// browser's say on it must agree.
		if _, err := extract.CheckStagedBoard(stage, extract.SourceInfo{Kind: extract.SourceKind(got.Header.Kind),
			Device: got.Header.Device, OTADevice: got.Header.OTADevice, Incremental: got.Header.Incremental}, board); err != nil {
			return vendorwake.Result{}, err
		}
		asked, _ := keywords.Words(append(slices.Clone(words), vendorwake.HeldWords(vendorwake.StoreDir)...))
		res, err := vendorWakeAdopt(vendorwake.Options{
			FromFile:    true,
			SystemDir:   stage,
			StoreDir:    vendorwake.StoreDir,
			Locales:     vendorWakeLocales(),
			Words:       asked,
			TECHO5Build: vendorwake.TECHO5Build,
			Ctx:         ctx,
		})
		if err != nil {
			return vendorwake.Result{}, err
		}
		if !res.Found {
			return vendorwake.Result{}, errBrowserNoEngine
		}
		return res, nil
	}
	if !got.HasHeader || !got.End.WordsOnly || got.Libs != 0 {
		return vendorwake.Result{}, errors.New("the stream is not words alone")
	}
	if err := onlyWordFolders(stage, words); err != nil {
		return vendorwake.Result{}, err
	}
	return vendorWakeAdoptWords(vendorwake.WordsOptions{
		WordsDir:    stage,
		StoreDir:    vendorwake.StoreDir,
		Locales:     vendorWakeLocales(),
		Words:       words,
		TECHO5Build: vendorwake.TECHO5Build,
		Ctx:         ctx,
	})
}

// onlyWordFolders is nil when every file under dir is inside local/models/keyword/<locale>/<WORD>/ for
// one of words, and there is at least one.
func onlyWordFolders(dir string, words []string) error {
	files := 0
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		parts := strings.Split(rel, "/")
		prefix := []string{"local", "models", "keyword"}
		for i := 0; i < len(parts) && i < len(prefix); i++ {
			if parts[i] != prefix[i] {
				return fmt.Errorf("the stream holds %s", rel)
			}
		}
		if len(parts) >= 5 && !slices.Contains(words, parts[4]) {
			return fmt.Errorf("the stream holds a word not asked for: %s", rel)
		}
		switch {
		case d.Type().IsRegular():
			if len(parts) < 6 {
				return fmt.Errorf("the stream holds %s", rel)
			}
			files++
		case d.IsDir():
		default:
			return fmt.Errorf("the stream holds %s, not a file", rel)
		}
		if path.Clean(rel) != rel {
			return fmt.Errorf("the stream holds %s", rel)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if files == 0 {
		return errors.New("the stream holds no words")
	}
	return nil
}
