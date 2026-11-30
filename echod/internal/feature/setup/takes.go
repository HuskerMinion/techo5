package setup

import (
	"bytes"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/takes"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// Recording takes of a word (feature/takes): asking for a recording, and downloading what it was cut
// into. Every route here is the browser's that asked, and no other's: takes are not shared between the
// browsers let in.
func init() {
	routes["/setup/takes"] = (*Feature).takes
	routes["/setup/takes/state"] = (*Feature).takesState
	routes["/setup/takes.zip"] = (*Feature).takesZip
	routes["/setup/takes/take"] = (*Feature).takesTake
}

// recorder is feature/takes.
var recorder = takes.Get

// What the rest of the page asks of the recorder: asking for a recording, the press, and the page closing.
// Variables, so that a test can see them reach it without a microphone to record from.
var (
	armTakes       = func(word string, kind takes.Kind, session string) error { return takes.Get().Arm(word, kind, session) }
	takesOwner     = func() string { return takes.Get().Owner() }
	takesPressed   = func() bool { return takes.Get().Pressed() }
	takesTookPress = func() bool { return takes.Get().TookPress() }
	discardTakes   = func(why string) { takes.Get().DiscardPage(why) }
	armRun         = func(count, gap, slot int, session string) error { return takes.Get().ArmRun(count, gap, slot, session) }
	runBlocked     = func() takes.RunBlock { return takes.Get().PageRunBlocked() }
	runWords       = func() []takes.SlotWord { return takes.Get().RunWords() }
	runWord        = func() (takes.SlotWord, bool) { return takes.Get().RunWord() }
)

// takesWait is how long a download may take to write: three and a half megabytes over the slowest Wi-Fi
// in a house, with room to spare. A browser that stops reading must not hold the takes forever.
const takesWait = 2 * time.Minute

// takes is the section's buttons: record, cancel, stop and throw away.
func (f *Feature) takes(w http.ResponseWriter, r *http.Request) {
	token, in := f.session(r)
	if !in {
		notLetIn(w)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, tr("web_takes_post_to_record"), http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil || !sameToken(r.PostFormValue("token"), token) {
		http.Error(w, tr("web_takes_not_from_page"), http.StatusForbidden)
		return
	}
	rec := recorder()
	problem := ""
	switch r.PostFormValue("do") {
	case "record":
		kind := takes.Word
		if r.PostFormValue("kind") == "not" {
			kind = takes.NotWord
		}
		// Another browser's takes are its own, but not once it has gone: forgotten to make room for
		// another, or left alone for as long as the page would close by itself. Nobody else could ever
		// throw them away until the page closed.
		if owner := takesOwner(); owner != "" && owner != token && !f.stillHere(owner) {
			discardTakes("the browser that recorded them has gone")
		}
		if err := armTakes(r.PostFormValue("word"), kind, token); err != nil {
			problem = err.Error()
		} else if _, in := f.session(r); !in {
			// The page closed while this was being asked for, and threw away the takes before there was
			// an asking to throw away: nothing it asked for outlives it.
			discardTakes("the setup page closed")
		}
	case "run":
		// Record wake word: a counted run of takes of the device's own wake word, for wakesmith.
		count, _ := strconv.Atoi(r.PostFormValue("count"))
		gap, _ := strconv.Atoi(r.PostFormValue("gap"))
		// The wake word chosen, when the page offered a choice: a slot, from 0. None is the one chosen already.
		slot := -1
		if v := r.PostFormValue("slot"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n >= 0 {
				slot = n
			}
		}
		if owner := takesOwner(); owner != "" && owner != token && !f.stillHere(owner) {
			discardTakes("the browser that recorded them has gone")
		}
		if err := armRun(count, gap, slot, token); err != nil {
			problem = err.Error()
		} else if _, in := f.session(r); !in {
			discardTakes("the setup page closed")
		}
	case "stop":
		if rec.State(token).Mine {
			rec.Stop()
		}
	case "discard":
		if rec.State(token).Mine {
			rec.Discard("thrown away on the setup page")
		}
	default:
		problem = tr("web_takes_not_this_section")
	}
	to := back("takes", "", "")
	if problem != "" {
		to = back("takes", "problem", problem)
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// takesState is what the section polls while a recording waits or runs. It is not the page being used
// (watching): the most a recording runs is two minutes, well inside the page's idle time.
func (f *Feature) takesState(w http.ResponseWriter, r *http.Request) {
	token, in := f.session(r)
	if !in {
		http.Error(w, tr("web_takes_not_let_in"), http.StatusForbidden)
		return
	}
	st := recorder().State(token)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	phase := st.Phase.String()
	if !st.Mine && st.Phase != takes.Idle {
		phase = "another"
	}
	fmt.Fprintf(w, `{"phase":%q,"seconds":%.1f,"about":%d,"kept":%d,"take":%d,"sent":%d}`+"\n", phase, st.Elapsed.Seconds(),
		st.About, st.Takes, st.Take, st.Kept)
}

// takesZip is the takes as a zip, for the browser that recorded them.
func (f *Feature) takesZip(w http.ResponseWriter, r *http.Request) {
	token, in := f.session(r)
	if !in {
		notLetIn(w)
		return
	}
	name, write, ok := recorder().Zip(token)
	if !ok {
		http.Error(w, takes.ErrNone.Error(), http.StatusNotFound)
		return
	}
	sendZip(w, name, write)
}

// sendZip writes the zip, and makes a download that could not finish fail as one rather than leave the
// browser a file it keeps as whole: takes thrown away before anything went are a 404, and part of a
// zip, which has no directory to open it by, is a connection broken off.
func sendZip(w http.ResponseWriter, name string, write func(io.Writer) error) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(takesWait))
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	sent := &counted{w: w}
	if err := write(sent); err != nil {
		slog.Warn("setup page: the takes did not all go", "err", err)
		if sent.n == 0 {
			w.Header().Del("Content-Disposition")
			http.Error(w, takes.ErrNone.Error(), http.StatusNotFound)
			return
		}
		panic(http.ErrAbortHandler)
	}
	slog.Info("setup page: takes downloaded")
}

// counted is a writer that knows whether anything has gone through it.
type counted struct {
	w io.Writer
	n int
}

func (c *counted) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += n
	return n, err
}

// stillHere is whether a browser let in is still on the page: let in, and seen within the time the page
// waits before closing itself.
func (f *Feature) stillHere(token string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	seen, ok := f.live[token]
	return ok && time.Since(seen) < idle
}

// takesTake is one take, to listen to on the page before keeping them. Served with ServeContent, which
// answers the byte ranges a phone's browser asks an audio file for before it will play it.
func (f *Feature) takesTake(w http.ResponseWriter, r *http.Request) {
	token, in := f.session(r)
	if !in {
		http.Error(w, tr("web_takes_not_let_in"), http.StatusForbidden)
		return
	}
	n, _ := strconv.Atoi(r.URL.Query().Get("n"))
	wav, at, ok := recorder().Take(n, token)
	if !ok {
		http.NotFound(w, r)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(takesWait))
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "take.wav", at, bytes.NewReader(wav))
}

// takesSection is Record takes of a word, on the Voice tab of a device with microphones.
func takesSection(w http.ResponseWriter, token string) {
	if !layout.HasMicrophone() {
		return
	}
	sectionOpen(w, "takes", tr("web_takes_title"), onOff(config.Get().Security.Takes))
	fmt.Fprintf(w, `<p class="note" style="margin-top:0">%s</p>`,
		trf("web_takes_intro_s", onThisDevice(tr("web_takes_starts_at_screen"), tr("web_takes_starts_by_button"))))
	if !config.Get().Security.Takes {
		fmt.Fprintf(w, `<p class="note">%s</p>`,
			trf("web_takes_off_s", onThisDevice(" "+tr("web_takes_off_run_on_device"), "")))
		sectionClose(w)
		return
	}
	st := recorder().State(token)
	if st.Why != "" && st.Phase == takes.Idle {
		fmt.Fprintf(w, `<p>%s</p>`, trf("web_takes_last_recording_s", html.EscapeString(st.Why)))
	}
	switch {
	case !st.Mine && st.Run && (st.Phase == takes.Armed || st.Phase == takes.Recording):
		fmt.Fprintf(w, `<p>%s</p>`, trf("web_takes_device_running_d_d", st.Take, st.Of))
	case st.Mine && st.Run && st.Phase == takes.Armed:
		fmt.Fprintf(w, `<p>%s</p>`, trf("web_takes_run_armed_d_d", st.Of, int(st.Gap.Seconds())))
		takesButtons(w, token, "stop", tr("web_cancel"))
		takesPoll(w, takes.Armed)
	case st.Mine && st.Run && st.Phase == takes.Recording:
		// The numbers that the poll keeps up to date are spans of their own, put into the words as they are.
		fmt.Fprintf(w, `<p>%s</p>`, trf("web_takes_run_recording_s_d_s",
			fmt.Sprintf(`<span id="takestake">%d</span>`, st.Take), st.Of, fmt.Sprintf(`<span id="takessent">%d</span>`, st.Kept)))
		fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_takes_run_recording_note"))
		takesButtons(w, token, "stop", tr("web_stop"))
		takesPoll(w, takes.Recording)
	case !st.Mine && (st.Phase == takes.Armed || st.Phase == takes.Recording):
		fmt.Fprintf(w, `<p>%s</p>`, tr("web_takes_another_recording"))
	case !st.Mine && st.Phase == takes.Kept:
		fmt.Fprintf(w, `<p>%s</p>`, tr("web_takes_another_kept"))
	case st.Mine && st.Phase == takes.Armed:
		fmt.Fprintf(w, `<p>%s</p>`, trf("web_takes_armed_s", html.EscapeString(st.Word)))
		takesButtons(w, token, "stop", tr("web_cancel"))
		takesPoll(w, takes.Armed)
	case st.Mine && st.Phase == takes.Recording:
		fmt.Fprintf(w, `<p>%s</p>`, trf("web_takes_recording_s_s_s_s", html.EscapeString(st.Word),
			`<span id="takestime">`+minSec(st.Elapsed)+`</span>`, minSec(takes.Longest),
			fmt.Sprintf(`<span id="takesabout">%d</span>`, st.About)))
		fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_takes_recording_note"))
		takesButtons(w, token, "stop", tr("web_takes_stop_and_keep"), "discard", tr("web_takes_throw_away"))
		takesPoll(w, takes.Recording)
	case st.Mine && st.Phase == takes.Kept:
		keptSection(w, token, st)
		runForm(w, token)
	default:
		recordForm(w, token, st.Word)
		runForm(w, token)
	}
	sectionClose(w)
}

// runForm is Record wake word: how many takes of the device's own wake word, how far apart, and the
// button that asks for the run, or what has to be set first.
func runForm(w http.ResponseWriter, token string) {
	fmt.Fprintf(w, `<p style="margin:1.2em 0 .3em"><strong>%s</strong></p>
	 <p class="note" style="margin-top:0">%s</p>`, tr("web_takes_run_title"), tr("web_takes_run_about"))
	if b := runBlocked(); b != takes.RunReady {
		fmt.Fprintf(w, `<p class="note"><strong>%s</strong></p>`, trf("web_takes_block_sentence_s", html.EscapeString(sentence(runBlockText(b)))))
		return
	}
	count, gap := recorder().RunPlan()
	fmt.Fprintf(w, `<form method="post" action="/setup/takes"><input type="hidden" name="token" value="%s">
	 <input type="hidden" name="do" value="run">`, html.EscapeString(token))
	runWordChoice(w)
	fmt.Fprintf(w, `
	 <label for="runcount">%s</label>
	 <input id="runcount" name="count" type="number" min="%d" max="%d" value="%d" required>
	 <label for="rungap">%s</label>
	 <input id="rungap" name="gap" type="number" min="%d" max="%d" value="%d" required>
	 <p><button type="submit">%s</button></p></form>
	 <p class="note">%s</p>`,
		tr("web_takes_run_count"), takes.RunCountMin, takes.RunCountMax, count,
		tr("web_takes_run_gap"), takes.RunGapMin, takes.RunGapMax, gap, tr("web_takes_run_button"),
		trf("web_takes_run_starts_s", onThisDevice(tr("web_takes_run_starts_at_screen"), tr("web_takes_starts_by_button"))))
}

// runBlockText is what stands in the way of a run, in the page's words: the recorder's own (RunBlock's
// Text) for one this page has no words for.
func runBlockText(b takes.RunBlock) string {
	switch b {
	case takes.RunNoMicrophone:
		return tr("web_takes_block_no_microphone")
	case takes.RunSwitchOff:
		return tr("web_takes_block_switch_off")
	case takes.RunNotWakesmith:
		return tr("web_takes_block_not_wakesmith")
	case takes.RunClockNotSet:
		return tr("web_takes_block_clock_not_set")
	case takes.RunNoWakeWord:
		return tr("web_takes_block_no_wake_word")
	case takes.RunTakesKept:
		return tr("web_takes_block_takes_kept")
	}
	return b.Text()
}

// runWordChoice is which of the loaded wake words the run is of, with two or more loaded: one alone
// is the run's word with nothing to choose, as before there was a choice.
func runWordChoice(w http.ResponseWriter) {
	words := runWords()
	if len(words) < 2 {
		return
	}
	now, _ := runWord()
	fmt.Fprintf(w, `
	 <label for="runslot">%s</label>
	 <select id="runslot" name="slot">`, tr("web_takes_run_wake_word"))
	for _, sw := range words {
		sel := ""
		if sw.Slot == now.Slot {
			sel = " selected"
		}
		fmt.Fprintf(w, `<option value="%d"%s>%s</option>`, sw.Slot, sel, html.EscapeString(sw.Name()))
	}
	fmt.Fprint(w, `</select>`)
}

// sentence is s with a capital letter first.
func sentence(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

// recordForm asks for a recording: the word, and whether the takes are of it or of something like it.
func recordForm(w http.ResponseWriter, token, word string) {
	fmt.Fprintf(w, `<form method="post" action="/setup/takes"><input type="hidden" name="token" value="%s">
	 <input type="hidden" name="do" value="record">
	 <label for="takesword">%s</label>
	 <input id="takesword" name="word" maxlength="%d" list="takeswords" value="%s" required>`,
		html.EscapeString(token), tr("web_takes_the_word"), takes.MaxWord, html.EscapeString(word))
	fmt.Fprint(w, `<datalist id="takeswords">`)
	for _, m := range models().Ours() {
		fmt.Fprintf(w, `<option value="%s">`, html.EscapeString(m.Phrase))
	}
	fmt.Fprintf(w, `</datalist>
	 <div class="kinds"><label><input type="radio" name="kind" value="word" checked>%s</label>
	 <label><input type="radio" name="kind" value="not">%s</label></div>
	 <p><button type="submit">%s</button></p></form>
	 <p class="note">%s</p>`, tr("web_takes_kind_word"), tr("web_takes_kind_not"), tr("web_takes_record"),
		tr("web_takes_record_note"))
}

// keptSection is the takes a recording was cut into: listen to them, download them, or throw them away.
func keptSection(w http.ResponseWriter, token string, st takes.State) {
	fmt.Fprintf(w, `<p>%s`, trf(plural(st.Takes, "web_takes_kept_one_d_s_s", "web_takes_kept_many_d_s_s"), st.Takes,
		html.EscapeString(st.Word), minSec(st.Elapsed)))
	if len(st.LeftOut) > 0 {
		counts, order := map[string]int{}, []string{}
		for _, l := range st.LeftOut {
			if counts[l.Why] == 0 {
				order = append(order, l.Why)
			}
			counts[l.Why]++
		}
		var parts []string
		for _, why := range order {
			parts = append(parts, fmt.Sprintf("%d %s", counts[why], why))
		}
		fmt.Fprint(w, " "+trf("web_takes_left_out_s", html.EscapeString(strings.Join(parts, ", "))))
	}
	fmt.Fprint(w, `</p>`)
	if st.Lost {
		fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_takes_audio_lost"))
	}
	if st.Takes == 0 {
		fmt.Fprintf(w, `<p>%s</p>`, tr("web_takes_nothing_stood_out"))
	} else {
		fmt.Fprintf(w, `<details><summary>%s</summary><div class="body">`, tr("web_takes_listen"))
		for n := 1; n <= st.Takes; n++ {
			fmt.Fprintf(w, `<p style="margin:.3em 0">%d <audio controls preload="none" src="/setup/takes/take?n=%d"></audio></p>`, n, n)
		}
		fmt.Fprintf(w, `</div></details>
		 <p>%s</p>`, trf("web_takes_download_s", kb(st.Bytes)))
	}
	takesButtons(w, token, "discard", tr("web_takes_throw_away"))
	fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_takes_again_replaces"))
	recordForm(w, token, st.Word)
}

// takesButtons is a form of the section's buttons, as pairs of what each does and what it says.
func takesButtons(w http.ResponseWriter, token string, pairs ...string) {
	fmt.Fprintf(w, `<form method="post" action="/setup/takes"><input type="hidden" name="token" value="%s"><p>`,
		html.EscapeString(token))
	for i := 0; i+1 < len(pairs); i += 2 {
		class := ""
		if i > 0 {
			class = ` class="quiet"`
		}
		fmt.Fprintf(w, `<button type="submit" name="do" value="%s"%s>%s</button> `, pairs[i], class, html.EscapeString(pairs[i+1]))
	}
	fmt.Fprint(w, `</p></form>`)
}

// takesPoll keeps the line up to date while a recording waits or runs, and reloads the section when it
// has moved on from shown, the phase the page was drawn in. Without script, Check again does the same.
func takesPoll(w http.ResponseWriter, shown takes.Phase) {
	fmt.Fprintf(w, `<p class="note"><a href="/setup?tab=voice&amp;open=takes#sec-takes">%s</a></p>
	 <script>(()=>{const time=document.getElementById('takestime'),about=document.getElementById('takesabout');
	 const t=s=>Math.floor(s/60)+':'+String(Math.floor(s%%60)).padStart(2,'0');const shown=%q;
	 const tick=async()=>{try{const r=await fetch('/setup/takes/state',{cache:'no-store'});if(!r.ok){location.reload();return}
	  const s=await r.json();
	  if(s.phase!==shown){location.reload();return}
	  if(time)time.textContent=t(s.seconds);if(about)about.textContent=s.about;
	  const take=document.getElementById('takestake'),sent=document.getElementById('takessent');
	  if(take)take.textContent=s.take;if(sent)sent.textContent=s.sent;
	 }catch(e){}setTimeout(tick,1000)};setTimeout(tick,1000)})()</script>`, tr("web_check_again"), shown.String())
}

// minSec is a duration as minutes and seconds.
func minSec(d time.Duration) string {
	s := int(d.Seconds())
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// kb is a number of bytes, said the way a download link says it.
func kb(n int) string {
	if n < 1<<20 {
		return fmt.Sprintf("%d KB", (n+512)>>10)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}
