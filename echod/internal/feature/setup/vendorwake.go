package setup

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/rangefeed"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/upload"
	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

func init() {
	routes["/setup/vendor-wake/upload"] = (*Feature).vendorWakeUpload
	routes["/setup/vendor-wake/own"] = (*Feature).vendorWakeOwn
}

// Package hooks overridden in tests.
var (
	vendorWakeOfferable = upload.Offerable
	// vendorWakeOwnable is whether this unit copies Amazon's engine from its own Fire OS (the Dots), and
	// vendorWakeAdoptOwn runs that copy with the ticked words; tests replace them.
	vendorWakeOwnable   = vendorwake.OwnFireOS
	vendorWakeHasEngine = vendorwake.HasEngineCopy
	vendorWakeAdoptOwn  = vendorwake.AdoptOwn
	vendorWakeOwnMu     sync.Mutex // one copy from the unit's own Fire OS at a time from this page
	vendorWakeBoard     = func() string { return layout.Board }

	vwTokenOnce sync.Once
	vwTokenKey  [32]byte
)

// vendorWakeToken derives a session-bound WebSocket handshake token via HMAC-SHA256
// under a per-process random key so the HttpOnly session cookie value is never embedded
// directly in rendered HTML or inline script.
func vendorWakeToken(sessionToken string) string {
	vwTokenOnce.Do(func() {
		if _, err := rand.Read(vwTokenKey[:]); err != nil {
			panic("setup: vendor-wake token key: " + err.Error())
		}
	})
	mac := hmac.New(sha256.New, vwTokenKey[:])
	mac.Write([]byte("vendor-wake-ws:"))
	mac.Write([]byte(sessionToken))
	return hex.EncodeToString(mac.Sum(nil))
}

func callCancels(cancels []context.CancelFunc) {
	for _, fn := range cancels {
		if fn != nil {
			fn()
		}
	}
}

func (f *Feature) cancelVendorWakeTokenLocked(token string) []context.CancelFunc {
	m := f.vwCancels[token]
	if len(m) == 0 {
		return nil
	}
	delete(f.vwCancels, token)
	out := make([]context.CancelFunc, 0, len(m))
	for _, fn := range m {
		out = append(out, fn)
	}
	return out
}

func (f *Feature) cancelAllVendorWakeLocked() []context.CancelFunc {
	if len(f.vwCancels) == 0 {
		return nil
	}
	var out []context.CancelFunc
	for token, m := range f.vwCancels {
		for _, fn := range m {
			out = append(out, fn)
		}
		delete(f.vwCancels, token)
	}
	return out
}

// claimVendorWake reserves the single WebSocket upload slot ahead of protocol upgrade
// and returns the setup page's hard closing deadline.
func (f *Feature) claimVendorWake(token string) (id uint64, deadline time.Time, ok, busy bool) {
	now := time.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.on(now) {
		return 0, time.Time{}, false, false
	}
	if _, live := f.live[token]; !live {
		return 0, time.Time{}, false, false
	}
	if f.vwOpen > 0 {
		return 0, time.Time{}, false, true
	}
	f.vwOpen++
	f.vwNextID++
	return f.vwNextID, f.openedAt.Add(life), true, false
}

// attachVendorWakeCancel binds cancel to an active vendor-wake slot; it returns false
// if the session ended or the page closed while the handshake was completing.
func (f *Feature) attachVendorWakeCancel(token string, id uint64, cancel context.CancelFunc) bool {
	now := time.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.on(now) {
		return false
	}
	if _, live := f.live[token]; !live {
		return false
	}
	if f.vwCancels == nil {
		f.vwCancels = map[string]map[uint64]context.CancelFunc{}
	}
	if f.vwCancels[token] == nil {
		f.vwCancels[token] = map[uint64]context.CancelFunc{}
	}
	f.vwCancels[token][id] = cancel
	return true
}

func (f *Feature) releaseVendorWake(token string, id uint64) {
	f.mu.Lock()
	if f.vwOpen > 0 {
		f.vwOpen--
	}
	if m := f.vwCancels[token]; m != nil {
		delete(m, id)
		if len(m) == 0 {
			delete(f.vwCancels, token)
		}
	}
	f.mu.Unlock()
}

// vendorWakeLocales returns the candidate Fire OS keyword locales for this unit's
// current language and region settings, matching detect's vendor backend.
func vendorWakeLocales() []string {
	c := config.Get()
	lang := strings.TrimSpace(c.Screen.Language)
	if lang == "" {
		lang = c.Brain.Language
	}
	return vendorwake.CandidateLocales(lang, c.Home.Place.Country)
}

// vendorWakePreferred is the locale the engine runs in for the device's language, from what store holds
// (the same choice detect makes).
func vendorWakePreferred(store string) string {
	c := config.Get()
	lang := strings.TrimSpace(c.Screen.Language)
	if lang == "" {
		lang = c.Brain.Language
	}
	return vendorwake.PreferredLocale(store, lang, c.Home.Place.Country)
}

// vendorWakeUpload upgrades a signed-in setup-page WebSocket and adopts Amazon's
// Pryon wake-word engine from an owner-selected Fire OS backup or update file
// streamed on demand over rangefeed.
func (f *Feature) vendorWakeUpload(w http.ResponseWriter, r *http.Request) {
	if !vendorWakeOfferable() {
		web.Refuse(w, "not found", http.StatusNotFound)
		return
	}
	token, in := f.session(r)
	if !in {
		web.Refuse(w, tr("web_wakewords_not_let_in"), http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet {
		web.Refuse(w, tr("web_vw_get_only"), http.StatusMethodNotAllowed)
		return
	}
	if upload.Busy() {
		web.Refuse(w, tr("web_vw_err_busy"), http.StatusConflict)
		return
	}
	slotID, pageDeadline, ok, busy := f.claimVendorWake(token)
	if busy {
		web.Refuse(w, tr("web_vw_err_busy"), http.StatusConflict)
		return
	}
	if !ok {
		web.Refuse(w, tr("web_wakewords_not_let_in"), http.StatusForbidden)
		return
	}
	defer f.releaseVendorWake(token, slotID)

	up := rangefeed.NewUpgrader()
	up.Error = func(w http.ResponseWriter, r *http.Request, status int, reason error) {
		web.Refuse(w, reason.Error(), status)
	}
	conn, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}

	wsCtx, wsCancel := context.WithDeadline(r.Context(), pageDeadline)
	defer wsCancel()
	if !f.attachVendorWakeCancel(token, slotID, wsCancel) {
		wsCancel()
		_ = conn.Close()
		return
	}

	touchSession := func() {
		if !f.letIn(token) {
			wsCancel()
			return
		}
		f.used()
	}

	board := vendorWakeBoard()
	store := vendorwake.StoreDir
	locales := vendorWakeLocales()

	srcOpts := upload.SourceOptions()
	srcOpts.OnFetch = func(_, _ int64) {
		touchSession()
	}

	opts := rangefeed.ServeOptions{
		ExpectedToken: vendorWakeToken(token),
		JobTimeout:    rangefeed.DefaultJobTimeout,
		// A job still reading the file goes on past the 20 minutes, up to the page's own hour (#866).
		JobMaxTimeout: rangefeed.DefaultJobMaxTimeout,
		Source:        srcOpts,
		FormatError:   formatVendorWakeError,
	}

	var adopted vendorwake.Result
	err = rangefeed.ServeConn(wsCtx, conn, opts, func(jobCtx context.Context, job *rangefeed.Job) (rangefeed.Done, error) {
		res, err := upload.RunWithHooks(jobCtx, job, board, store, locales, upload.Hooks{
			Words:          job.Words,
			FormatProgress: formatVendorWakeProgress,
			OnActivity:     touchSession,
		})
		if err != nil {
			return rangefeed.Done{}, err
		}
		adopted = res
		touchSession()
		// Register Amazon's wake word in the live library before asking Home Assistant
		// to refresh, so a unit that booted without an adopted copy stops calling it
		// not set up right away, without a reboot.
		registerVendorWords(store)
		dev, _ := upload.BoardFor(board)
		return rangefeed.Done{
			Device:       dev,
			Build:        res.BuildID,
			PryonSHA256:  res.PryonSHA256,
			LinkerSHA256: res.LinkerSHA256,
			UnseenBuild:  res.UnseenBuild,
			Locales:      res.Locales,
			Message:      vendorWakeDoneMessage(res, job.Words),
			Words:        vendorWakeDoneWords(res),
		}, nil
	})
	if err != nil {
		slog.Warn("setup page: vendor-wake upload ended with error", "err", err)
		return
	}
	if adopted.WordsOnly {
		slog.Info("setup page: vendor-wake words from another file", "words", adopted.Words, "found", adopted.FoundWords.Words(),
			"build_id", adopted.BuildID)
		return
	}
	slog.Info("setup page: vendor-wake engine adopted from browser file",
		"build_id", adopted.BuildID,
		"pryon_sha256", adopted.PryonSHA256,
		"linker_sha256", adopted.LinkerSHA256,
		"unseen_build", adopted.UnseenBuild)
}

// vendorWakeDoneMessage says what an upload did: Amazon's engine copied, or the words ticked copied. A
// first pass over a file that gives words alone copied nothing: with words left to tick the list says the
// rest (no message), else it says the file has none to add.
func vendorWakeDoneMessage(res vendorwake.Result, asked []string) string {
	if len(asked) > 0 {
		return tr("web_vw_words_done")
	}
	if !res.WordsOnly {
		return tr("web_vw_done")
	}
	if len(res.FoundWords) == 0 {
		return tr("web_vw_pc_none")
	}
	for _, w := range vendorWakeDoneWords(res) {
		if !w.Held {
			return ""
		}
	}
	return tr("web_vw_words_done")
}

// registerVendorWords offers the words the store now holds in the live library and has Home Assistant
// ask again what the device can hear, so a new word is offered with no restart.
func registerVendorWords(store string) {
	var words []wake.Model
	locale := vendorWakePreferred(store)
	for _, w := range vendorwake.OfferedWords(store, locale) {
		phrase, notSetUp := vendorwake.OfferedPhrase(store, locale, w)
		words = append(words, wake.Model{
			ID:        vendorwake.WordIDFor(w),
			Phrase:    phrase,
			Languages: []string{"en"},
			Kind:      wake.KindVendor,
			NotSetUp:  notSetUp,
		})
	}
	models().SetVendorWords(words)
	whenIdle.ask()
}

// vendorWakeOwn copies Amazon's engine from the unit's own Fire OS (a Dot) with the words the owner
// ticked (form fields "word"), or with none to find out which words that Fire OS holds; it answers with
// a line for the page.
func (f *Feature) vendorWakeOwn(w http.ResponseWriter, r *http.Request) {
	token, in := f.session(r)
	if !in {
		http.Error(w, tr("web_wakewords_not_let_in"), http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost || !vendorWakeOwnable() {
		http.Error(w, tr("web_vw_err_unreadable"), http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil || !sameToken(r.PostForm.Get("token"), vendorWakeToken(token)) {
		http.Error(w, tr("web_wakewords_not_from_page"), http.StatusForbidden)
		return
	}
	words := r.PostForm["word"]
	if !vendorWakeOwnMu.TryLock() {
		http.Error(w, tr("web_vw_own_busy"), http.StatusConflict)
		return
	}
	defer vendorWakeOwnMu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Minute)
	defer cancel()
	store := vendorwake.StoreDir
	if err := vendorWakeAdoptOwn(ctx, store, words); err != nil {
		slog.Warn("setup page: copy from the unit's own Fire OS failed", "words", words, "err", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	slog.Info("setup page: copied from the unit's own Fire OS", "words", words)
	registerVendorWords(store)
	if len(words) > 0 {
		fmt.Fprint(w, tr("web_vw_words_done"))
		return
	}
	fmt.Fprint(w, tr("web_vw_own_looked"))
}

// vendorWakeOwnBlock renders, on a unit that copies Amazon's engine from its own Fire OS (a Dot), the tick
// list of the words that Fire OS holds besides Alexa (owner, 2026-12-18: the same tick list as the
// Shows), or, before any copy, a button that makes one and finds them.
func vendorWakeOwnBlock(w http.ResponseWriter, token string) {
	store := vendorwake.StoreDir
	found, known := vendorwake.OwnFoundWords(store)
	held := vendorwake.HeldWords(store)
	fmt.Fprintf(w, `<hr style="border:0;border-top:1px solid var(--line);margin:1.2rem 0">
	 <p style="margin-top:0"><strong>%s</strong></p>`, tr("web_vw_own_heading"))
	switch {
	case !known:
		fmt.Fprintf(w, `<p class="note" style="margin-top:.2em">%s</p>
	 <p><button type="button" id="vwownlook">%s</button></p>`, tr("web_vw_own_look_note"), tr("web_vw_own_look"))
	case len(found) == 0:
		fmt.Fprintf(w, `<p class="note" style="margin-top:.2em">%s</p>`, tr("web_vw_own_none"))
	default:
		fmt.Fprintf(w, `<p class="note" style="margin-top:.2em">%s</p>
	 <p>%s</p><div id="vwownlist">`, tr("web_vw_words_language"), tr("web_vw_own_found"))
		for _, word := range found.Words() {
			isHeld := slices.Contains(held, word)
			extra, attr := "", ""
			if isHeld {
				extra, attr = " "+tr("web_vw_words_held"), " checked disabled"
			}
			fmt.Fprintf(w, `<label style="display:block"><input type="checkbox" value="%s"%s> %s<span data-locales="%s"></span>%s</label>`,
				html.EscapeString(word), attr, html.EscapeString(vendorwake.PhraseFor(word)), html.EscapeString(strings.Join(found[word], " ")), html.EscapeString(extra))
		}
		fmt.Fprintf(w, `</div><p><button type="button" id="vwowncopy">%s</button></p>`, tr("web_vw_words_copy"))
	}
	fmt.Fprintf(w, `<p id="vwownsays" class="note"></p>
	 <script>
	 (() => {
	   const say = document.getElementById('vwownsays');
%s	   for (const s of document.querySelectorAll('#vwownlist span[data-locales]')) s.textContent = inLangs(s.dataset.locales.split(' ').filter(Boolean));
	   const run = async (btn, words) => {
	     btn.disabled = true;
	     say.textContent = %s;
	     const body = new URLSearchParams();
	     body.append('token', %s);
	     for (const w of words) body.append('word', w);
	     try {
	       const r = await fetch('/setup/vendor-wake/own', {method: 'POST', body});
	       say.textContent = await r.text();
	       if (r.ok) setTimeout(() => location.reload(), 1500);
	       else btn.disabled = false;
	     } catch (e) { say.textContent = %s; btn.disabled = false; }
	   };
	   const look = document.getElementById('vwownlook');
	   if (look) look.addEventListener('click', () => run(look, []));
	   const copy = document.getElementById('vwowncopy');
	   if (copy) copy.addEventListener('click', () => {
	     const words = Array.from(document.querySelectorAll('#vwownlist input:checked:not(:disabled)')).map((b) => b.value);
	     if (!words.length) { say.textContent = %s; return; }
	     run(copy, words);
	   });
	 })();
	 </script>`, vendorWakeLanguagesJS, trJS("web_vw_own_copying"), jsString(vendorWakeToken(token)), trJS("web_vw_err_unreadable"), trJS("web_vw_words_none"))
}

// vendorWakeLanguagesJS is the page script's inLangs: what follows a word in a list, the languages it is in, in
// the page's language, the one it is copied in first (owner, 2026-12-28).
const vendorWakeLanguagesJS = `	   const langs = (locales) => (locales || []).map((l) => {
	     try { return new Intl.DisplayNames([document.documentElement.lang || 'en', 'en'], {type: 'language'}).of(l); } catch (_) { return l; }
	   }).join(', ');
	   const inLangs = (locales) => locales && locales.length ? ' · ' + langs(locales) : '';
`

// vendorWakeDoneWords is the words the file holds besides Alexa, for the owner to tick (owner,
// 2026-12-18: a word is copied only when chosen), with those this device now holds marked.
func vendorWakeDoneWords(res vendorwake.Result) []rangefeed.DoneWord {
	var out []rangefeed.DoneWord
	for _, w := range res.FoundWords.Words() {
		out = append(out, rangefeed.DoneWord{Word: w, Label: vendorwake.PhraseFor(w), Held: slices.Contains(res.Words, w), Locales: res.FoundWords[w]})
	}
	return out
}

func formatVendorWakeProgress(ev upload.ProgressEvent) string {
	switch ev.Stage {
	case upload.StageChecking:
		return tr("web_vw_checking")
	case upload.StageIdentified:
		if ev.Build != "" {
			return trf("web_vw_identified_build_s_s", ev.Device, ev.Build)
		}
		return trf("web_vw_identified_s", ev.Device)
	case upload.StageReading:
		return trf("web_vw_read_s", upload.FormatMB(ev.Read))
	case upload.StageCopying:
		return tr("web_vw_copying")
	case upload.StageVerifying:
		return tr("web_vw_verifying")
	case upload.StageDone:
		// The done message says what was copied (vendorWakeDoneMessage).
		return ""
	default:
		return ""
	}
}

func formatVendorWakeError(err error) rangefeed.ErrorMsg {
	kind, got, want := upload.ClassifyError(err)
	switch kind {
	case upload.ErrKindWrongBoard:
		if got != "" && want != "" {
			return rangefeed.ErrorMsg{
				Code:    string(kind),
				Message: trf("web_vw_err_wrong_board_s_s", got, want),
			}
		}
		return rangefeed.ErrorMsg{Code: string(kind), Message: tr("web_vw_err_wrong_board")}
	case upload.ErrKindIncremental:
		return rangefeed.ErrorMsg{Code: string(kind), Message: tr("web_vw_err_incremental")}
	case upload.ErrKindEncrypted:
		return rangefeed.ErrorMsg{Code: string(kind), Message: tr("web_vw_err_encrypted")}
	case upload.ErrKindNoEngine:
		return rangefeed.ErrorMsg{Code: string(kind), Message: tr("web_vw_err_no_engine")}
	case upload.ErrKindTooLarge:
		return rangefeed.ErrorMsg{Code: string(kind), Message: tr("web_vw_err_too_large")}
	case upload.ErrKindTimeout:
		return rangefeed.ErrorMsg{Code: string(kind), Message: tr("web_vw_err_timeout")}
	case upload.ErrKindCanceled:
		return rangefeed.ErrorMsg{Code: string(kind), Message: tr("web_vw_err_canceled")}
	case upload.ErrKindBusy:
		return rangefeed.ErrorMsg{Code: string(kind), Message: tr("web_vw_err_busy")}
	case upload.ErrKindAuth:
		return rangefeed.ErrorMsg{Code: string(kind), Message: tr("web_vw_err_auth")}
	case upload.ErrKindLowResources:
		return rangefeed.ErrorMsg{Code: string(kind), Message: "Not enough free memory or temporary storage on this device to run adoption right now."}
	default:
		return rangefeed.ErrorMsg{Code: string(upload.ErrKindUnreadable), Message: tr("web_vw_err_unreadable")}
	}
}

func jsString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// vendorWakeBlock renders the browser-driven Fire OS wake-engine adoption block
// inside the Wake words section. Callers only invoke it when vendorWakeOfferable
// is true. A first run copies the engine (with Alexa) and lists the other words
// the file holds; the owner ticks the ones to copy and a second run, from the same
// file, copies only those.
func vendorWakeBlock(w http.ResponseWriter, token string) {
	// With Amazon's engine already copied, a file from the owner's other Echo devices is taken for its
	// wake words alone.
	otherNote := ""
	if vendorWakeHasEngine(vendorwake.StoreDir) {
		otherNote = " " + tr("web_vw_note_other")
	}
	fmt.Fprintf(w, `<hr style="border:0;border-top:1px solid var(--line);margin:1.2rem 0">
	 <p style="margin-top:0"><strong>%s</strong></p>
	 <p class="note" style="margin-top:.2em">%s%s</p>
	 <p class="note" style="margin-top:.2em">%s</p>
	 <label for="vwfile">%s</label>
	 <input id="vwfile" type="file">
	 <p><button type="button" id="vwstart">%s</button>
	 <button type="button" id="vwcancel" class="quiet" hidden style="margin-left:.5em">%s</button></p>
	 <p id="vwsays" class="note"></p>
	 <div id="vwwords" hidden>
	  <p>%s</p>
	  <div id="vwwordlist"></div>
	  <p><button type="button" id="vwcopy">%s</button></p>
	 </div>
	 <script>
	 (() => {
	   const input = document.getElementById('vwfile');
	   const start = document.getElementById('vwstart');
	   const cancel = document.getElementById('vwcancel');
	   const say = document.getElementById('vwsays');
	   const wordsBox = document.getElementById('vwwords');
	   const wordList = document.getElementById('vwwordlist');
	   const copy = document.getElementById('vwcopy');
	   const heldNote = %s;
%s	   let ws = null;
	   let finished = false;
	   const reset = () => {
	     ws = null;
	     start.disabled = false;
	     input.disabled = false;
	     copy.disabled = false;
	     cancel.hidden = true;
	     cancel.disabled = false;
	   };
	   const showWords = (words) => {
	     wordList.textContent = '';
	     let offer = false;
	     for (const w of words) {
	       const row = document.createElement('label');
	       row.style.display = 'block';
	       const box = document.createElement('input');
	       box.type = 'checkbox';
	       box.value = w.word;
	       box.checked = !!w.held;
	       box.disabled = !!w.held;
	       row.appendChild(box);
	       row.appendChild(document.createTextNode(' ' + w.label + inLangs(w.locales) + (w.held ? ' ' + heldNote : '')));
	       wordList.appendChild(row);
	       if (!w.held) offer = true;
	     }
	     wordsBox.hidden = !offer;
	     return offer;
	   };
	   const sendSlice = async (sock, file, msg) => {
	     try {
	       const buf = await file.slice(msg.off, msg.off + msg.len).arrayBuffer();
	       if (sock !== ws || sock.readyState !== WebSocket.OPEN || finished) return;
	       const out = new Uint8Array(8 + buf.byteLength);
	       const dv = new DataView(out.buffer);
	       dv.setUint32(0, Math.floor(msg.id / 4294967296), false);
	       dv.setUint32(4, msg.id >>> 0, false);
	       out.set(new Uint8Array(buf), 8);
	       sock.send(out.buffer);
	     } catch (e) {
	       if (sock === ws && !finished) {
	         finished = true;
	         say.textContent = %s;
	         try { sock.close(); } catch (_) {}
	         reset();
	       }
	     }
	   };
	   const run = (words) => {
	     const file = input.files[0];
	     if (!file) { say.textContent = %s; return; }
	     finished = false;
	     start.disabled = true;
	     input.disabled = true;
	     copy.disabled = true;
	     cancel.hidden = false;
	     cancel.disabled = false;
	     say.textContent = %s;
	     const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
	     const sock = new WebSocket(proto + '//' + location.host + '/setup/vendor-wake/upload');
	     sock.binaryType = 'arraybuffer';
	     ws = sock;
	     sock.addEventListener('open', () => {
	       sock.send(JSON.stringify({op: 'hello', token: %s, size: file.size, name: file.name, words: words}));
	     });
	     sock.addEventListener('message', (ev) => {
	       if (typeof ev.data !== 'string') return;
	       let msg;
	       try { msg = JSON.parse(ev.data); } catch (e) { return; }
	       if (msg.op === 'read') {
	         sendSlice(sock, file, msg);
	       } else if (msg.op === 'progress') {
	         if (msg.message) say.textContent = msg.message;
	       } else if (msg.op === 'done') {
	         finished = true;
	         say.textContent = msg.message || ((msg.words || []).length ? '' : %s);
	         reset();
	         // Words left to tick keep the page here; otherwise it shows what the device now offers.
	         if (!showWords(msg.words || [])) setTimeout(() => location.reload(), 1500);
	       } else if (msg.op === 'error') {
	         finished = true;
	         say.textContent = msg.message || %s;
	         reset();
	       }
	     });
	     sock.addEventListener('close', () => {
	       if (!finished) {
	         finished = true;
	         say.textContent = %s;
	         reset();
	       }
	     });
	   };
	   start.addEventListener('click', () => { wordsBox.hidden = true; run([]); });
	   copy.addEventListener('click', () => {
	     const words = Array.from(wordList.querySelectorAll('input:checked:not(:disabled)')).map((b) => b.value);
	     if (!words.length) { say.textContent = %s; return; }
	     run(words);
	   });
	   cancel.addEventListener('click', () => {
	     if (!ws || finished) return;
	     cancel.disabled = true;
	     say.textContent = %s;
	     if (ws.readyState === WebSocket.OPEN) {
	       ws.send(JSON.stringify({op: 'cancel'}));
	     } else {
	       try { ws.close(); } catch (_) {}
	     }
	   });
	 })();
	 </script>`,
		tr("web_vw_heading"),
		tr("web_vw_note"),
		otherNote,
		tr("web_vw_words_language"),
		tr("web_vw_file_label"),
		tr("web_vw_start"),
		tr("web_vw_cancel"),
		tr("web_vw_words_found"),
		tr("web_vw_words_copy"),
		trJS("web_vw_words_held"),
		vendorWakeLanguagesJS,
		trJS("web_vw_err_unreadable"),
		trJS("web_vw_choose_file"),
		trJS("web_vw_checking"),
		jsString(vendorWakeToken(token)),
		trJS("web_vw_done"),
		trJS("web_vw_err_unreadable"),
		trJS("web_vw_err_canceled"),
		trJS("web_vw_words_none"),
		trJS("web_vw_canceling"),
	)
}
