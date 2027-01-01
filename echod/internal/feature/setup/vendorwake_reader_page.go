package setup

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
)

// vendorWakeReaderBlock renders, where the browser reader is installed, the section that reads a Fire
// OS file on the owner's computer: one for this model gives Amazon's engine, Alexa and the ticked
// words; one from another of the owner's Echo devices gives the ticked words, once the engine is here.
// Where the browser cannot run the reader, it hides itself and the device-read upload stays.
func vendorWakeReaderBlock(w http.ResponseWriter, token string) {
	held := vendorwake.HeldWords(vendorwake.StoreDir)
	if held == nil {
		held = []string{}
	}
	heldJS, _ := json.Marshal(held)
	locales := vendorWakeLocales()
	if locales == nil {
		locales = []string{}
	}
	localesJS, _ := json.Marshal(locales)
	labels := map[string]string{}
	for _, word := range []string{"AMAZON", "COMPUTER", "ECHO", "HEY_DISNEY", "ZIGGY"} {
		labels[word] = vendorwake.PhraseFor(word)
	}
	labelsJS, _ := json.Marshal(labels)
	hasEngine := vendorWakeHasEngine(vendorwake.StoreDir)
	offerable := vendorWakeOfferable()
	// The device-read upload is there to fall back to only where it is offered.
	deviceAttr := ""
	if !offerable {
		deviceAttr = " hidden"
	}
	fmt.Fprintf(w, `<div id="vwreader"><hr style="border:0;border-top:1px solid var(--line);margin:1.2rem 0">
	 <p style="margin-top:0"><strong>%s</strong></p>
	 <p class="note" style="margin-top:.2em">%s</p>
	 <p class="note" style="margin-top:.2em">%s</p>
	 <input id="vwrfile" type="file" aria-label="%s">
	 <p><button type="button" id="vwrlook">%s</button></p>
	 <p id="vwrsays" class="note"></p>
	 <div id="vwrwords" hidden>
	  <p id="vwrfound">%s</p>
	  <div id="vwrlist"></div>
	  <p><button type="button" id="vwrcopy"></button></p>
	 </div>
	 <p><button type="button" id="vwrdevice" class="quiet"%s>%s</button></p>
	 </div>
	 <script>
	 (() => {
	   const input = document.getElementById('vwrfile');
	   const look = document.getElementById('vwrlook');
	   const copy = document.getElementById('vwrcopy');
	   const say = document.getElementById('vwrsays');
	   const box = document.getElementById('vwrwords');
	   const list = document.getElementById('vwrlist');
	   const held = %s, locales = %s, labels = %s, board = %s, token = %s, hasEngine = %t, offerable = %t;
	   const heldNote = %s, reading = %s, errs = {wrong_board: %s, incremental: %s, unreadable: %s, no_engine: %s, encrypted: %s, lost: %s};
%s	   const copyWords = %s, copyEngine = %s, tooMany = %s;
	   // The device-read upload comes after this section on the page: found once the page is read.
	   const device = () => document.getElementById('vwdevice');
	   const reader = document.getElementById('vwreader');
	   if (!window.Worker || !window.WebAssembly) { reader.hidden = true; return; }
	   document.addEventListener('DOMContentLoaded', () => { if (device()) device().hidden = true; });
	   document.getElementById('vwrdevice').addEventListener('click', () => { reader.hidden = true; if (device()) device().hidden = false; });
	   let worker = null, file = null, full = false, listId = 0;
	   input.addEventListener('change', () => { box.hidden = true; listId = 0; });
	   // Reading takes minutes and sends this device nothing until the copy: while it runs, the page is
	   // asked to stay open, or its idle time would close it under the read (#1066).
	   let keeping = null;
	   const keepOpen = () => { fetch('/setup/vendor-wake/reading?' + new URLSearchParams({token}), {method: 'POST'}).catch(() => {}); };
	   const busy = (on) => {
	     look.disabled = on; copy.disabled = on; input.disabled = on;
	     clearInterval(keeping); keeping = null;
	     if (on) { keepOpen(); keeping = setInterval(keepOpen, 60000); }
	   };
	   // limit is what a copy over the size this device keeps says: the words ticked are more than fit.
	   const ask = (msg, limit) => new Promise((resolve, reject) => {
	     if (!worker) worker = new Worker('/setup/vendor-wake/reader.js');
	     worker.onmessage = (e) => {
	       const m = e.data;
	       if (m.op === 'progress') { say.textContent = reading.replace('%%s', Math.round(m.read / 1048576)); return; }
	       if (m.op === 'error') { console.warn('reader:', m.msg); reject((m.kind === 'limit' && limit) || errs[m.kind] || errs.unreadable); return; }
	       resolve(m);
	     };
	     worker.onerror = () => reject(errs.unreadable);
	     worker.postMessage(Object.assign({file, board, locales}, msg));
	   });
	   look.addEventListener('click', async () => {
	     file = input.files && input.files[0];
	     if (!file) { say.textContent = %s; return; }
	     box.hidden = true; busy(true);
	     try {
	       listId = 0;
	       const m = await ask({op: 'list', words: [], full: offerable});
	       listId = m.list || 0;
	       full = m.own && offerable;
	       if (!full && !hasEngine) { say.textContent = %s; return; }
	       if (!full && !m.found.length) { say.textContent = %s; return; }
	       copy.textContent = full ? copyEngine : copyWords;
	       document.getElementById('vwrfound').hidden = !m.found.length;
	       list.textContent = '';
	       for (const {word, locales} of m.found) {
	         const label = document.createElement('label');
	         label.style.display = 'block';
	         const b = document.createElement('input');
	         b.type = 'checkbox'; b.value = word;
	         const isHeld = held.includes(word);
	         if (isHeld) { b.checked = true; b.disabled = true; }
	         label.append(b, ' ' + (labels[word] || word) + inLangs(locales) + (isHeld ? ' ' + heldNote : ''));
	         list.append(label);
	       }
	       say.textContent = '';
	       box.hidden = false;
	     } catch (e) { say.textContent = e; } finally { busy(false); }
	   });
	   copy.addEventListener('click', async () => {
	     const words = Array.from(list.querySelectorAll('input:checked:not(:disabled)')).map((b) => b.value);
	     if (!full && !words.length) { say.textContent = %s; return; }
	     busy(true);
	     try {
	       // A full copy also keeps the words this device holds: the reader stages them again.
	       const m = await ask({op: 'stream', list: listId, full, words: full ? words.concat(held.filter((w) => !words.includes(w))) : words}, tooMany);
	       say.textContent = %s;
	       const q = new URLSearchParams({token});
	       if (full) q.append('full', '1');
	       for (const w of words) q.append('word', w);
	       const r = await fetch('/setup/vendor-wake/words?' + q, {method: 'POST', body: m.data, headers: {'Content-Type': 'application/octet-stream'}});
	       const text = await r.text();
	       // The device's own line is plain text; anything else (the closed page's) is not its answer.
	       say.textContent = (r.headers.get('Content-Type') || '').startsWith('text/plain') ? text : errs.lost;
	       if (r.ok) setTimeout(() => location.reload(), 1500);
	     } catch (e) {
	       // The reader's errors are its lines; a failed send is the connection to this device lost (the
	       // page closed under it, the network dropped), not the file unreadable (#1066).
	       say.textContent = typeof e === 'string' ? e : errs.lost;
	     } finally { busy(false); }
	   });
	 })();
	 </script>`,
		tr("web_vw_pc_heading"),
		tr("web_vw_pc_note"),
		tr("web_vw_words_language"),
		html.EscapeString(tr("web_vw_file_label")),
		tr("web_vw_pc_look"),
		tr("web_vw_words_found"),
		deviceAttr, tr("web_vw_pc_device_instead"),
		heldJS, localesJS, labelsJS, jsString(vendorWakeBoard()), jsString(vendorWakeToken(token)), hasEngine, offerable,
		trJS("web_vw_words_held"), trJS("web_vw_pc_reading"),
		trJS("web_vw_err_wrong_board"), trJS("web_vw_err_incremental"), trJS("web_vw_err_unreadable"),
		trJS("web_vw_err_no_engine"), trJS("web_vw_err_encrypted"), trJS("web_vw_err_lost"),
		vendorWakeLanguagesJS,
		trJS("web_vw_words_copy"), trJS("web_vw_pc_engine_copy"), trJS("web_vw_err_too_many_words"),
		trJS("web_vw_choose_file"),
		trJS("web_vw_pc_need_engine"),
		trJS("web_vw_pc_none"),
		trJS("web_vw_words_none"),
		trJS("web_vw_pc_sending"),
	)
	vendorWakeSaveWordsLine(w, held, token)
}

// vendorWakeSaveWordsLine names the words this device holds besides Alexa and offers them as a word file for
// the owner's other Echo devices (vendorWakeSaveWords). It is the one place that shows a word that came from
// another Echo's file: the list of a Dot's own Fire OS leaves those out (#1162).
func vendorWakeSaveWordsLine(w http.ResponseWriter, held []string, token string) {
	q := url.Values{"token": {vendorWakeToken(token)}}
	var names []string
	for _, word := range held {
		if word != "ALEXA" {
			q.Add("word", word)
			names = append(names, vendorwake.PhraseFor(word))
		}
	}
	if !q.Has("word") {
		return
	}
	fmt.Fprintf(w, `<p class="note" id="vwheld"><strong>%s</strong><br>
	 <a href="/setup/vendor-wake/words/save?%s" download>%s</a><br>%s</p>`,
		html.EscapeString(strings.Join(names, ", ")), html.EscapeString(q.Encode()), html.EscapeString(tr("web_vw_save_words")), html.EscapeString(tr("web_vw_save_note")))
}
