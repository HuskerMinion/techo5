package setup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/extract"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/extractproto"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
)

// A copy read on the owner's computer that the device refuses says why, and only a file or stream
// that could not be read says "Could not read this file" (#1066): the owner was told that for every
// refusal, and the file was never the problem.
func TestVendorWakeBrowserRefusalSaysWhy(t *testing.T) {
	for _, c := range []struct {
		name     string
		err      error
		timedOut bool
		want     string
	}{
		{"wrong board", fmt.Errorf("x: %w", extract.ErrWrongBoard), false, "web_vw_err_wrong_board"},
		{"timed out", errors.New("read: i/o timeout"), true, "web_vw_err_timeout"},
		{"over the limit", fmt.Errorf("x: %w", extract.ErrLimit), false, "web_vw_err_too_many_words"},
		{"stream over the limit", fmt.Errorf("x: %w", extractproto.ErrLimit), false, "web_vw_err_too_many_words"},
		{"too large a body", &http.MaxBytesError{Limit: 1}, false, "web_vw_err_too_many_words"},
		{"incremental", fmt.Errorf("x: %w", extract.ErrIncremental), false, "web_vw_err_incremental"},
		{"no engine", errBrowserNoEngine, false, "web_vw_err_no_engine"},
		{"the page went away", context.Canceled, false, "web_vw_err_canceled"},
		{"the copy's time ran out", fmt.Errorf("adopt: %w", context.DeadlineExceeded), false, "web_vw_err_timeout"},
		{"a broken stream", fmt.Errorf("x: %w", extractproto.ErrProtocol), false, "web_vw_err_unreadable"},
	} {
		if got, want := browserWordsRefusal(c.err, c.timedOut), tr(c.want); got != want {
			t.Errorf("%s: %q, want %q (%s)", c.name, got, want, c.want)
		}
	}
}

// A copy the device cannot take as the page offered it (the reader gone from the image, Amazon's engine
// no longer offered, or the engine to add words to gone) says to reload the page, not that the file
// could not be read (#1066): the page offers words alone only while the device holds the engine.
func TestVendorWakeBrowserCopyNotTakenSaysWhy(t *testing.T) {
	store := newTestVendorWakeStore(t)
	staging := t.TempDir()
	overrideVendorWakeHooks(t, true, "athena", store, staging)
	f, c := letInBrowser(t)
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	defer srv.Close()
	post := func(full bool) string {
		t.Helper()
		q := url.Values{"token": {vendorWakeToken(c.Value)}, "word": {"AMAZON"}}
		if full {
			q.Set("full", "1")
		}
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/setup/vendor-wake/words?"+q.Encode(), strings.NewReader("x"))
		req.AddCookie(c)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return strings.TrimSpace(string(body))
	}
	// No reader installed.
	if got, want := post(true), locale.Text("en", "web_vw_err_reload"); got != want {
		t.Errorf("reader not installed: %q, want %q", got, want)
	}
	vendorWakeReaderInstalled(t)
	// Words alone with no engine here to add them to.
	if got, want := post(false), locale.Text("en", "web_vw_err_reload"); got != want {
		t.Errorf("words alone, no engine: %q, want %q", got, want)
	}
	// The engine no longer offered on this device.
	overrideVendorWakeHooks(t, false, "athena", store, staging)
	if got, want := post(true), locale.Text("en", "web_vw_err_reload"); got != want {
		t.Errorf("engine not offered: %q, want %q", got, want)
	}
}

// The reader's script, run as sent to the browser: a copy whose connection to the device is lost (the
// page closed under it, the network dropped) says so, where it said "Could not read this file" (#1066);
// the device's own answer is shown as it is, and the reader's errors as theirs.
func TestVendorWakeReaderScriptSaysWhy(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("the reader script test needs Node.js")
	}
	store := newTestVendorWakeStore(t)
	overrideVendorWakeHooks(t, true, "athena", store, t.TempDir())
	vendorWakeReaderInstalled(t)
	w := httptest.NewRecorder()
	vendorWakeReaderBlock(w, "tok")
	_, tail, ok := strings.Cut(w.Body.String(), "<script>")
	script, _, closed := strings.Cut(tail, "</script>")
	if !ok || !closed {
		t.Fatal("no reader script")
	}
	const browser = `
const assert = require('assert').strict;
const handlers = new Map(), els = {}, boxes = [];
class El {
  constructor(id){ this.id=id; this.hidden=false; this.disabled=false; this.textContent=''; this.style={}; this.files=[{name:'f.bin'}]; }
  addEventListener(ev, fn){ handlers.set(this.id+':'+ev, fn); }
  append(...xs){ for (const x of xs) if (x instanceof El && x.type==='checkbox') boxes.push(x); }
  querySelectorAll(){ return boxes.filter((b)=>b.checked && !b.disabled); }
}
const document = {
  getElementById: (id) => els[id] || (els[id] = new El(id)),
  createElement: (tag) => new El(tag),
  addEventListener: () => {},
};
const window = {Worker: true, WebAssembly: true};
let reply = null, workers = 0;
class Worker {
  constructor(){ workers++; }
  postMessage(m){ setImmediate(() => reply(this, m)); }
}
function setInterval(){ return 1; }
function clearInterval(){}
const location = {reload(){}};
let fetched = null;
async function fetch(url, opts){
  if (url.startsWith('/setup/vendor-wake/reading')) return {ok:true, status:200, text: async()=>''};
  return fetched(url, opts);
}
const click = async (id) => { await handlers.get(id+':click')(); };
`
	exercise := fmt.Sprintf(`
process.exitCode = 1;
(async () => {
  const says = () => document.getElementById('vwrsays').textContent;
  const listThenCopy = async (stream) => {
    boxes.length = 0;
    reply = (wk, m) => wk.onmessage({data: m.op === 'list' ? {op:'list', list:1, found:['AMAZON'], own:true} : stream});
    await click('vwrlook');
    assert.equal(boxes.length, 1);
    boxes[0].checked = true;
    await click('vwrcopy');
  };
  // The connection to the device lost under the copy.
  fetched = async () => { throw new TypeError('Failed to fetch'); };
  await listThenCopy({op:'stream', data:new Uint8Array(1), words:['AMAZON']});
  assert.equal(says(), %[1]s);
  // The device's answer, whatever it is.
  fetched = async () => ({ok:false, status:400, headers:{get:()=>'text/plain; charset=utf-8'}, text: async () => 'the device says'});
  await listThenCopy({op:'stream', data:new Uint8Array(1), words:['AMAZON']});
  assert.equal(says(), 'the device says');
  // The page closed under the copy, on a port still open for another page: its closed page is no answer.
  fetched = async () => ({ok:false, status:404, headers:{get:()=>'text/html; charset=utf-8'}, text: async () => '<!doctype html>'});
  await listThenCopy({op:'stream', data:new Uint8Array(1), words:['AMAZON']});
  assert.equal(says(), %[1]s);
  // The reader's own errors.
  await listThenCopy({op:'error', kind:'no_engine', msg:'x'});
  assert.equal(says(), %[2]s);
  await listThenCopy({op:'error', kind:'encrypted', msg:'x'});
  assert.equal(says(), %[3]s);
  await listThenCopy({op:'error', kind:'unreadable', msg:'x'});
  assert.equal(says(), %[4]s);
  process.exitCode = 0;
})().catch((err) => { console.error(err); });
`, jsString(locale.Text("en", "web_vw_err_lost")), jsString(locale.Text("en", "web_vw_err_no_engine")),
		jsString(locale.Text("en", "web_vw_err_encrypted")), jsString(locale.Text("en", "web_vw_err_unreadable")))
	cmd := exec.CommandContext(t.Context(), node, "-")
	cmd.Stdin = strings.NewReader(browser + script + "\n" + exercise)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("reader script: %v\n%s", err, out)
	}
}
