package setup

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
)

// The wake word scores: what each word the device listens for is scoring, so a threshold can be picked
// by watching the scores instead of reading the device's log over SSH. The numbers come from the engine
// (wakeword.Scores); nothing here is audio. The engine keeps the last few events it logged, and the
// scores from moment to moment only while a view is watching.

func init() { routes["/setup/scores"] = (*Feature).scores }

// readScores is the device's scores; a test has its own.
var readScores = func(after uint64, from int64, watch bool) wakeword.Scores {
	if wakeword.ReadScores == nil {
		return wakeword.Scores{}
	}
	return wakeword.ReadScores(after, from, watch)
}

// shownEvents is how many of the latest events the section lists.
const shownEvents = 20

// scores answers the live view's poll, for a let-in browser only. It is a read, so it takes no token,
// as the diagnostics do. It is not use of the page either (serve): a view left running in a tab must
// not keep the page open.
func (f *Feature) scores(w http.ResponseWriter, r *http.Request) {
	if _, in := f.session(r); !in {
		http.Error(w, tr("web_scores_not_let_in"), http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, tr("web_scores_read_with_get"), http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	after, _ := strconv.ParseUint(q.Get("after"), 10, 64)
	from, _ := strconv.ParseInt(q.Get("from"), 10, 64)
	sc := readScores(after, from, true)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_ = json.NewEncoder(w).Encode(sc)
}

// scoresSummary is the line on the shut card: whether the microphones are cut, and how many words are
// listened for now.
func scoresSummary(sc wakeword.Scores) []string {
	if sc.Muted {
		return []string{tr("web_scores_microphones_cut")}
	}
	if len(sc.Rows) == 0 {
		return []string{tr("web_scores_nothing_listened_for")}
	}
	n := len(sc.Rows)
	return []string{trf(plural(n, "web_scores_d_word_listened_for", "web_scores_d_words_listened_for"), n)}
}

// scoresSection is the words being listened for, their thresholds and what was last heard, drawn as a
// plain table that Refresh brings up to date. With script, Watch polls and draws each word's scores as
// they come. Reading it for the table does not start the engine keeping the peaks: only watching does.
func scoresSection(w http.ResponseWriter) {
	sc := readScores(0, 0, false)
	sectionOpen(w, "scores", tr("web_scores_title"), scoresSummary(sc)...)
	fmt.Fprint(w, `<div id="scores">
	 <style>
	  table.scores{width:100%;border-collapse:collapse;font-variant-numeric:tabular-nums}
	  table.scores th,table.scores td{text-align:left;padding:.3rem .4rem;border-bottom:1px solid var(--line);vertical-align:middle}
	  table.scores th{color:var(--dimtext);font-weight:500;font-size:.85rem}
	  .scbar{position:relative;display:inline-block;width:9rem;height:.9rem;border-radius:999px;background:var(--field);vertical-align:middle;overflow:hidden}
	  .scbar b{position:absolute;left:0;top:0;bottom:0;background:var(--accent)}
	  .scbar b.over{background:var(--ok)}
	  .scbar i{position:absolute;top:0;bottom:0;width:2px;background:var(--text)}
	  ul.scevents{padding-left:1.2rem;margin:.4rem 0;font-variant-numeric:tabular-nums}
	 </style>
	 <p style="margin-top:0" class="note">`+tr("web_scores_about")+`</p>`)

	muted := " hidden"
	if sc.Muted {
		muted = ""
	}
	fmt.Fprintf(w, `<p class="bad" id="scmuted"%s>%s</p>`, muted, tr("web_scores_muted"))
	if len(sc.Rows) == 0 {
		fmt.Fprintf(w, `<p id="scnone">%s</p>`, tr("web_scores_none"))
	}
	fmt.Fprintf(w, `<div style="overflow-x:auto"><table class="scores"><thead><tr><th>%s</th><th>%s</th>
	 <th>%s</th><th>%s</th><th>%s</th><th>%s</th></tr></thead><tbody id="scrows">`, tr("web_scores_word"),
		tr("web_scores_model"), tr("web_scores_in_the_log"), tr("web_scores_threshold"), tr("web_scores_judged_against"),
		tr("web_scores_lately"))
	for _, row := range sc.Rows {
		scoreRow(w, row)
	}
	fmt.Fprint(w, `</tbody></table></div>`)

	var seen uint64
	for _, ev := range sc.Events {
		seen = max(seen, ev.Seq)
	}
	fmt.Fprintf(w, `<p style="margin-bottom:0"><strong>%s</strong></p><ul class="scevents" id="scevents" data-after="%d">`,
		tr("web_scores_last_heard"), seen)
	events := sc.Events
	if len(events) > shownEvents {
		events = events[len(events)-shownEvents:]
	}
	for i := len(events) - 1; i >= 0; i-- {
		fmt.Fprintf(w, `<li>%s</li>`, html.EscapeString(eventLine(events[i], sc.Rows)))
	}
	if len(events) == 0 {
		fmt.Fprintf(w, `<li id="scquiet" class="note">%s</li>`, tr("web_scores_nothing_yet"))
	}
	// Refresh differs from the page's own address in more than its fragment, so following it reloads.
	fmt.Fprintf(w, `</ul>
	 <div class="btns"><button type="button" id="scwatch">%s</button><a href="/setup?tab=voice&amp;scores=%d&amp;open=scores#sec-scores">%s</a>
	  <span id="scsays" class="note"></span></div>`, tr("web_scores_watch"), time.Now().Unix(), tr("web_scores_refresh"))
	fmt.Fprint(w, scoresScript())
	fmt.Fprint(w, `</div>`)
	sectionClose(w)
}

// scoreRow is one word's line in the table. The phrase and the model's id are the model's own text, so
// they are escaped.
func scoreRow(w http.ResponseWriter, row wakeword.ScoreRow) {
	ready := ""
	if !row.Ready {
		ready = ` <span class="note">` + tr("web_scores_starting") + `</span>`
	}
	judged := fmt.Sprintf("%.2f", row.Cutoff)
	if row.Slack {
		judged += ` <span class="note">` + tr("web_scores_slack") + `</span>`
	}
	fmt.Fprintf(w, `<tr data-slot="%d" data-id="%s"><td class="scname">%s%s</td><td class="scmodel">%s <span class="note">%s</span></td><td>slot=%d</td>
	 <td class="scthr">%.2f</td><td class="sccut">%s</td><td class="sclate">%s</td></tr>`,
		row.Slot, html.EscapeString(row.ID), html.EscapeString(row.Role), ready, html.EscapeString(row.Phrase),
		html.EscapeString(row.ID), row.Slot, row.Threshold, judged, lately(row))
}

// lately is a row's highest score in what the read brought, leaving out what was heard while its
// detections were held back. Scores are kept only while somebody watches, so with none it says to.
func lately(row wakeword.ScoreRow) string {
	best := float32(-1)
	for i, b := range row.Best {
		if i < len(row.Settling) && row.Settling[i] {
			continue
		}
		best = max(best, b)
	}
	if best <= 0 {
		return tr("web_scores_press_watch")
	}
	return fmt.Sprintf("%.2f", best)
}

// eventLine is one event as a person reads it, with the word named as its row is.
func eventLine(ev wakeword.ScoreEvent, rows []wakeword.ScoreRow) string {
	who := fmt.Sprintf("slot=%d", ev.Slot)
	for _, row := range rows {
		if row.Slot == ev.Slot {
			who = row.Role
		}
	}
	at := ev.At.Local().Format("15:04:05")
	switch ev.What {
	case "detected":
		return trf("web_scores_ev_detected", at, who, ev.Peak, ev.Crossing, ev.Cutoff)
	case "near miss":
		return trf("web_scores_ev_near_miss", at, who, ev.Peak, ev.Cutoff)
	case "unsure":
		return trf("web_scores_ev_unsure", at, who, ev.Peak, ev.AskedFrom, ev.Cutoff)
	case "ready":
		return trf("web_scores_ev_ready", at, who, ev.ID)
	case "dropped":
		return trf("web_scores_ev_dropped", at, who, ev.ID)
	}
	return fmt.Sprintf("%s %s: %s", at, who, ev.What)
}

// scoresScript polls while Watch is on and draws what comes back: each row's bar from the last two
// seconds of peaks, and the events as they arrive. Everything that came from a model is put in as text.
// Each Watch is a poll loop of its own, numbered, so a loop from before a Stop finds itself stale and
// ends instead of running beside the new one. Its words are the page's, put in as string literals where
// the {{...}} marks are; an event's line is filled in from the same words eventLine uses (put).
func scoresScript() string {
	return strings.NewReplacer(
		"{{stopped}}", trJS("web_scores_stopped"),
		"{{stopwatching}}", trJS("web_scores_stop_watching"),
		"{{watching}}", trJS("web_scores_watching"),
		"{{watch}}", trJS("web_scores_watch"),
		"{{notletin}}", trJS("web_scores_no_longer_let_in"),
		"{{closed}}", trJS("web_scores_page_closed"),
		"{{noanswer}}", trJS("web_scores_stopped_answering"),
		"{{tryagain}}", trJS("web_scores_could_not_read"),
		"{{starting}}", trJS("web_scores_starting"),
		"{{slack}}", trJS("web_scores_slack"),
		"{{heldback}}", trJS("web_scores_held_back"),
		"{{notnow}}", trJS("web_scores_not_listening_now"),
		"{{detected}}", trJS("web_scores_ev_detected"),
		"{{nearmiss}}", trJS("web_scores_ev_near_miss"),
		"{{unsure}}", trJS("web_scores_ev_unsure"),
		"{{ready}}", trJS("web_scores_ev_ready"),
		"{{dropped}}", trJS("web_scores_ev_dropped"),
	).Replace(scoresScriptText)
}

const scoresScriptText = `<script>
(() => {
  const btn = document.getElementById('scwatch'), says = document.getElementById('scsays');
  const rowsEl = document.getElementById('scrows'), evEl = document.getElementById('scevents');
  const mutedEl = document.getElementById('scmuted');
  let gen = 0, on = false, timer = null, failed = 0;
  let after = Number(evEl.dataset.after || 0), from = 0, peaks = {}, roles = {};
  const window2s = 8;
  const put = (f, ...a) => { let i = 0; return f.replace(/%(?:\.2f|s|d)/g, () => String(a[i++])); };
  btn.addEventListener('click', () => { if (on) stop({{stopped}}); else start(); });
  function start() {
    on = true; failed = 0; btn.textContent = {{stopwatching}}; says.textContent = {{watching}};
    poll(++gen);
  }
  function stop(why) {
    on = false; gen++; if (timer) clearTimeout(timer); timer = null;
    btn.textContent = {{watch}}; says.textContent = why;
  }
  function again(g, ms) { if (on && g === gen) timer = setTimeout(() => poll(g), ms); }
  async function poll(g) {
    let s;
    try {
      const r = await fetch('/setup/scores?after=' + after + '&from=' + from, {cache: 'no-store'});
      if (!on || g !== gen) return;
      if (r.status === 403) { stop({{notletin}}); return; }
      if (r.status === 404) { stop({{closed}}); return; }
      if (!r.ok) throw new Error(String(r.status));
      s = await r.json();
    } catch (e) {
      if (!on || g !== gen) return;
      if (++failed >= 5) { stop({{noanswer}}); return; }
      says.textContent = {{tryagain}};
      again(g, 2000);
      return;
    }
    if (!on || g !== gen) return;
    failed = 0;
    draw(s);
    says.textContent = {{watching}};
    again(g, 500);
  }
  function cell(tr, cls) { return tr.querySelector('.' + cls); }
  function rowFor(row) {
    let tr = rowsEl.querySelector('tr[data-slot="' + row.slot + '"]');
    if (tr) return tr;
    tr = document.createElement('tr');
    tr.dataset.slot = row.slot;
    for (const cls of ['scname', 'scmodel', 'sclog', 'scthr', 'sccut', 'sclate']) {
      const td = document.createElement('td'); td.className = cls; tr.append(td);
    }
    cell(tr, 'sclog').textContent = 'slot=' + row.slot;
    rowsEl.append(tr);
    const none = document.getElementById('scnone'); if (none) none.remove();
    return tr;
  }
  function draw(s) {
    if (s.lost) peaks = {};
    mutedEl.hidden = !s.muted;
    const seen = new Set();
    for (const row of (s.rows || [])) {
      seen.add(String(row.slot));
      roles[row.slot] = row.role;
      const tr = rowFor(row);
      if (tr.dataset.id !== row.id) { peaks[row.slot] = {}; tr.dataset.id = row.id; }
      cell(tr, 'scname').textContent = row.role + (row.ready ? '' : ' ' + {{starting}});
      cell(tr, 'scmodel').textContent = row.phrase + ' (' + row.id + ')';
      cell(tr, 'scthr').textContent = row.threshold.toFixed(2);
      cell(tr, 'sccut').textContent = row.cutoff.toFixed(2) + (row.slack ? ' ' + {{slack}} : '');
      const p = peaks[row.slot] || (peaks[row.slot] = {});
      (row.best || []).forEach((b, i) => { p[s.from + i] = {b: b, held: !!(row.settling || [])[i]}; });
      for (const k of Object.keys(p)) if (k < s.bucket - 120) delete p[k];
      let best = 0, held = 0;
      for (let k = s.bucket - window2s + 1; k <= s.bucket; k++) {
        const v = p[k]; if (!v) continue;
        if (v.held) held = Math.max(held, v.b); else best = Math.max(best, v.b);
      }
      const late = cell(tr, 'sclate');
      late.textContent = '';
      const bar = document.createElement('span'); bar.className = 'scbar';
      const fill = document.createElement('b'); fill.style.width = (best * 100).toFixed(1) + '%';
      if (best >= row.cutoff) fill.className = 'over';
      const line = document.createElement('i'); line.style.left = (row.cutoff * 100).toFixed(1) + '%';
      bar.append(fill, line);
      late.append(bar, ' ' + best.toFixed(2) + (held > best ? ' ' + put({{heldback}}, held.toFixed(2)) : ''));
    }
    for (const tr of rowsEl.querySelectorAll('tr[data-slot]')) {
      if (!seen.has(tr.dataset.slot)) { const late = cell(tr, 'sclate'); if (late) late.textContent = {{notnow}}; }
    }
    from = s.bucket;
    for (const ev of (s.events || [])) {
      after = Math.max(after, ev.seq);
      const quiet = document.getElementById('scquiet'); if (quiet) quiet.remove();
      const li = document.createElement('li');
      li.textContent = line(ev);
      evEl.prepend(li);
      while (evEl.children.length > 20) evEl.lastElementChild.remove();
    }
  }
  function line(ev) {
    const who = roles[ev.slot] || ('slot=' + ev.slot);
    const at = new Date(ev.at).toLocaleTimeString([], {hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false});
    const n = (v) => (v || 0).toFixed(2);
    switch (ev.what) {
      case 'detected': return put({{detected}}, at, who, n(ev.peak), n(ev.crossing), n(ev.cutoff));
      case 'near miss': return put({{nearmiss}}, at, who, n(ev.peak), n(ev.cutoff));
      case 'unsure': return put({{unsure}}, at, who, n(ev.peak), n(ev.asked_from), n(ev.cutoff));
      case 'ready': return put({{ready}}, at, who, ev.id);
      case 'dropped': return put({{dropped}}, at, who, ev.id);
    }
    return at + ' ' + who + ': ' + ev.what;
  }
})();
</script>`
