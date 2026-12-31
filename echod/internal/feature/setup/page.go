package setup

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/announce"
	"github.com/HuskerMinion/techo5/echod/internal/feature/api"
	"github.com/HuskerMinion/techo5/echod/internal/feature/diag"
	"github.com/HuskerMinion/techo5/echod/internal/feature/firstrun"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/security"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timezone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
)

// The page itself: one document served from the binary, no framework and nothing fetched from the
// internet, so it works on a device with no route out. Forms post and the page reloads; the only
// script polls while a browser waits to be let in, and there is a button to do the same by hand.

// maxBody is the most a request may carry. Everything here is a few short fields.
const maxBody = 16 << 10

// maxDeckBody is a deck page's form: up to 24 buttons of several boxes each, some long.
const maxDeckBody = 128 << 10

// maxOwnCABody is the certificate authority's form (ownca.go): a paste as long as its textarea takes,
// each character of it as many bytes as one can be sent as (nine: three in UTF-8, each escaped as
// three; a line ending, one character to the textarea, is sent as CRLF, six), and the form's other
// fields. Whatever the textarea takes then arrives whole, and a paste too long is told so by
// ownca.Check rather than that the form is too big.
const maxOwnCABody = 9*ownCAPasteMost + maxBody

// brainPromptMost and brainNewsMost are how many characters the assistant's instructions and its news
// list take (brain.go). maxBrainBody is that form with both full, at nine bytes a character as above:
// 6,000 letters of Chinese are 54,000 bytes as sent. The instructions are added to the device's own
// and sent to the model with every conversation, at the start of every session of realtime voice, so
// the limit is also what a long text may cost: 6,000 is what a house of several rooms with its own
// rules needs in a language wordier than English (2,000 at first, 4,000 for #1369).
const (
	brainPromptMost = 6000
	brainNewsMost   = 2000
	maxBrainBody    = 9*(brainPromptMost+brainNewsMost) + maxBody
)

// cookieName is the session a press hands out over plain HTTP, and cookieTLS the one it hands out over
// HTTPS (the TLS port). Two names, not one: a cookie set over HTTPS is Secure, and a browser neither sends
// a Secure cookie to the plain port nor lets the plain port set one of the same name, so with one name a
// browser let in over HTTPS could not be let in over plain HTTP again, once the certificate expired or
// HTTPS was switched off, until the cookie ran out. The names only keep the two apart in the browser:
// both are tokens in one store (f.live), so a token handed out over plain HTTP, which has crossed the
// network in the clear, is let in over HTTPS too when it is sent under the HTTPS name.
const (
	cookieName = "techo5_setup"
	cookieTLS  = "__Secure-techo5_setup"
)

// cookieFor is the session cookie's name for a request: the HTTPS one over the TLS port.
func cookieFor(r *http.Request) string {
	if r.TLS != nil {
		return cookieTLS
	}
	return cookieName
}

// sweptUploads is the sweep of what sound uploads a power cut stopped left behind, made once a process.
// The supervisor runs Run again after it fails, and by then the page may be open with an upload half
// written under its temporary name: a sweep at every Run would delete it from under its writer.
var sweptUploads sync.Once

// Run closes the page when it has been left alone, and keeps Home Assistant's switch honest.
func (f *Feature) Run(ctx context.Context) error {
	// The first thing at a start, before the page can be opened to send one: what an upload a power cut
	// stopped left behind. The wake word library sweeps its own as it is made.
	sweptUploads.Do(speaker.SweepUploads)

	f.refreshHTTPS()
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		f.refreshHTTPSQuiet() // a certificate that expired or was renewed is in the sensor and the log
		f.showAsking()        // a browser that gave up asking is not still asking in Home Assistant
		if !f.On() {
			f.mu.Lock()
			stale := !f.openedAt.IsZero()
			f.mu.Unlock()
			if stale {
				f.Close() // it ran out on its own; say so and forget the sessions
			}
		}
	}
}

func (f *Feature) serve(w http.ResponseWriter, r *http.Request) {
	// Only a browser that has been let in keeps the page open. Anything else on the network can ask
	// for this path as often as it likes, and the idle time is there to close the page when the
	// person who opened it has walked away — a scanner or a stale tab must not hold it open for them.
	// A view polling on its own is not somebody there either (watching).
	if _, in := f.session(r); in && !watching[strings.TrimSuffix(r.URL.Path, "/")] {
		f.used()
	}
	switch strings.TrimSuffix(r.URL.Path, "/") {
	case "/setup":
		f.index(w, r)
	case "/setup/wait":
		f.wait(w, r)
	case "/setup/state":
		f.state(w, r)
	case "/setup/save":
		f.save(w, r)
	case "/setup/photo":
		f.photo(w, r)
	case "/setup/font":
		f.font(w, r)
	case "/setup/sound":
		f.sound(w, r)
	case "/setup/soundpack":
		f.soundPack(w, r)
	case "/setup/wakeword":
		f.wakeWordUpload(w, r)
	case "/setup/diagnostics.txt":
		f.diagnostics(w, r)
	case "/setup/settings.json":
		f.settingsFile(w, r)
	case "/setup/restore":
		f.restore(w, r)
	default:
		if route, ok := routes[strings.TrimSuffix(r.URL.Path, "/")]; ok {
			route(f, w, r)
			return
		}
		http.NotFound(w, r)
	}
}

// watching is the paths a view left up on the page asks for by itself. Answering them is not the page
// being used: a tab left watching the scores would otherwise hold the page open for as long as it ran.
var watching = map[string]bool{"/setup/scores": true, "/setup/takes/state": true, "/setup/log/stream": true}

// diagnostics hands over everything worth having when something is wrong, with the addresses, names,
// keys and serial numbers already replaced — so that somebody can send it to an issue without
// reading it line by line first. Behind the press, like everything else here.
func (f *Feature) diagnostics(w http.ResponseWriter, r *http.Request) {
	if _, in := f.session(r); !in {
		notLetIn(w)
		return
	}
	slog.Info("setup page: diagnostics collected")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `attachment; filename="techo5-diagnostics.txt"`)
	fmt.Fprint(w, diag.Bundle())
}

// letInRequest is what the rest of the web port asks about a request: whether the browser making it
// has been let in by a press on the device. Handed to web.Guard as this feature is built, so that a
// page in another feature can put its own device-changing options behind the same press.
func (f *Feature) letInRequest(r *http.Request) bool {
	_, in := f.session(r)
	return in
}

// session is the cookie this request carries, and whether it has been let in.
func (f *Feature) session(r *http.Request) (string, bool) {
	c, err := r.Cookie(cookieFor(r))
	if err != nil {
		return "", false
	}
	return c.Value, f.letIn(c.Value)
}

func (f *Feature) index(w http.ResponseWriter, r *http.Request) {
	token, in := f.session(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	// A one-time code from first run's Bluetooth setup lets this browser in with no press
	// (firstrun_code.go).
	if !in && f.enterWithCode(w, r) {
		http.Redirect(w, r, firstRunPath, http.StatusSeeOther)
		return
	}
	q := r.URL.Query()
	if !in {
		f.lockedPage(w, f.asking(token), f.lockedSaid(q, token))
		return
	}
	// First run still to do opens on its own page (firstrun_page.go); "all" is the way past it to
	// every setting.
	if firstrun.Pending() && q.Get("all") == "" && q.Get("tab") == "" && q.Get("find") == "" {
		http.Redirect(w, r, firstRunPath, http.StatusSeeOther)
		return
	}
	// A find with words in it is answered with what it found (find.go); one with none is the tab.
	if words := findWords(q.Get("find")); len(words) > 0 {
		f.findPage(withKeyPaste(r), w, token, findShown(q.Get("find")), words)
		return
	}
	f.settingsPage(withKeyPaste(r), w, token, tabOf(q.Get("tab")), q.Get("saved"), q.Get("renamed"), q.Get("problem"),
		sectionNamed(q.Get("at")), openOf(q.Get("open")), validAddonRowID(q.Get("addon")), q.Get("scan") != "", q.Get("folder"))
}

// wait starts this browser waiting for a press and gives it the cookie the press will let in.
func (f *Feature) wait(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, tr("web_page_post_to_ask"), http.StatusMethodNotAllowed)
		return
	}
	from, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		from = r.RemoteAddr
	}
	token, ok := f.awaitFrom(from, web.AwayRequest(r)) // for Home Assistant's let in (remote.go)
	if !ok {
		if f.ShutOut() {
			refusalPage(w, http.StatusTooManyRequests, tr("web_page_too_many_tries"), tr("web_page_too_many_tries_why"))
			return
		}
		refusalPage(w, http.StatusConflict, tr("web_page_another_browser_waiting"), tr("web_page_another_browser_waiting_why"))
		return
	}
	// The cookie covers the whole port, not just this page: the screenshot page asks the same
	// question about its device-changing options, and a cookie scoped to /setup would never be sent
	// there. Nothing else is served on this port, it cannot be read by script, and Strict keeps it
	// off requests another site started.
	http.SetCookie(w, &http.Cookie{
		Name: cookieFor(r), Value: token, Path: "/",
		HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode, MaxAge: int(life / time.Second),
	})
	f.showAsking()
	f.Changed.Emit(struct{}{}) // the device says a browser is asking
	slog.Info("setup page: a browser is asking to be let in", "from", from)
	http.Redirect(w, r, "/setup", http.StatusSeeOther)
}

// state is what the waiting page polls: whether the press has happened yet, and whether the device is
// still waiting for it, so the page can say when the wait ended with nobody answering.
//
// Waiting is this browser's own wait, not anybody's: a page whose wait ran out would otherwise go on
// saying it was waiting for as long as some other browser was. It is read before whether the browser is
// in, because a press makes it in and ends the wait in one step: read the other way round, a press
// between the two could look like a wait that ended with nobody let in.
func (f *Feature) state(w http.ResponseWriter, r *http.Request) {
	waiting := false
	if c, err := r.Cookie(cookieFor(r)); err == nil {
		waiting = f.asking(c.Value)
	}
	_, in := f.session(r)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprintf(w, `{"in":%t,"waiting":%t}`+"\n", in, waiting)
}

// save takes the forms. Every write names the setting it changes; nothing here touches keys, runs a
// command or writes anything the page does not list.
func (f *Feature) save(w http.ResponseWriter, r *http.Request) {
	token, in := f.session(r)
	if !in {
		notLetIn(w)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, tr("web_page_post_to_save"), http.StatusMethodNotAllowed)
		return
	}
	limit := int64(maxBody)
	switch r.URL.Query().Get("big") {
	case "deck":
		limit = maxDeckBody
	case "ownca":
		limit = maxOwnCABody
	case "webtls":
		limit = maxHTTPSBody
	case "brain":
		limit = maxBrainBody
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr("web_page_form_too_big"), http.StatusBadRequest)
		return
	}
	// The form carries the session it came from, so a page on another site cannot post here with a
	// browser's cookie.
	if !sameToken(r.PostFormValue("token"), token) {
		slog.Warn("setup page: a save arrived without the page's own token")
		http.Error(w, tr("web_page_form_not_from_page"), http.StatusForbidden)
		return
	}

	var problem string
	var renamed bool
	var done string // what a form says it did, where doneCode cannot tell from the form alone
	switch what := r.PostFormValue("what"); what {
	case "wifi":
		ssid := strings.TrimSpace(r.PostFormValue("ssid"))
		if other := strings.TrimSpace(r.PostFormValue("other")); other != "" {
			ssid = other
		}
		problem = joinWifiFrom(r, ssid)
	case "address":
		var handled bool
		if problem, handled = saveAddress(w, r); handled {
			return
		}
	case "forget":
		ssid := strings.TrimSpace(r.PostFormValue("ssid"))
		ticked := r.PostFormValue("understood") == "yes"
		// The network the device is on is the one this page is being read over: forgetting it is asked
		// for twice, here as on the page, so a form sent without the box does not take the device off it.
		// A Wi-Fi that cannot say which network it is on may be on this one, and is treated so.
		on, known := onNetwork(r.Context())
		switch {
		case ssid == "":
			problem = tr("web_page_no_network_to_forget")
		case !known && !ticked:
			problem = tr("web_page_cannot_tell_network")
		case ssid == on && !ticked:
			problem = tr("web_page_tick_network_on_now")
		default:
			if err := wifi.Forget(r.Context(), ssid); err != nil {
				problem = trf("web_page_could_not_forget_s_s", ssid, err.Error())
			} else {
				slog.Info("setup page: a network was forgotten", "ssid", ssid)
			}
		}
	case "giftreset":
		if r.PostFormValue("understood") != "yes" {
			problem = tr("web_page_tick_everything_cleared")
		} else if err := firstrun.Reset(); err != nil {
			problem = trf("web_page_reset_did_not_finish_s", err.Error())
		} else {
			renamed = true // the same banner: the device is restarting
		}
	case "name":
		problem = rename(r.PostFormValue("name"), r.PostFormValue("understood") == "yes")
		if problem == "" {
			renamed = true
		}
	case "stations":
		// Play and Stop are buttons in the same form as Save, so that a row can be tried with what is
		// typed in it rather than only with what was last kept. Neither of them saves anything.
		switch {
		case r.PostFormValue("stop") != "":
			media.Get().Stop()
		case r.PostFormValue("play") != "":
			problem = playRow(r)
		default:
			problem = saveStations(r)
		}
	case "replyplayer":
		problem = saveReplyPlayer(r.PostFormValue("player"))
	case "house":
		problem = saveHouse(r.PostFormValue("word"))
	case "house-add", "house-send", "house-cancel", "house-decline", "house-join", "house-join-stop":
		problem = saveHandover(r.Context(), what, r.PostFormValue("device"), r.PostFormValue("at"), r.PostFormValue("id"))
	case "update-install", "update-check", "update-auto":
		problem = saveUpdates(what, r.PostFormValue("auto") == "yes")
	case "update-source":
		problem = saveUpdateSource(r.PostFormValue("source"))
	case "brain":
		problem = saveBrain(r)
	case "music":
		problem = saveMusic(r)
	case "streaming":
		problem = saveStreaming(r)
	case "bluetooth":
		problem = saveBluetooth(r)
	case "speaker":
		problem = saveSpeaker(r)
	case "screen":
		problem = saveScreen(r)
	case "themes":
		problem = saveThemes(r)
	case "theme-colors":
		problem = saveThemeColors(r)
	case "listening":
		problem = saveListening(r)
	case "photos-remove":
		problem = removePhotos(r)
	case "immich":
		problem = saveImmich(r)
	case "immich-album":
		problem = chooseImmichAlbum(r)
	case "immich-show":
		problem = saveImmichShow(r)
	case "immich-forget":
		problem = forgetImmich()
	case "font-remove":
		problem = removeFont(r)
	case "sound-play":
		problem = playSound(r)
	case "sound-remove":
		problem = removeSound(r)
	case "wakeword-remove":
		problem = removeWakeWord(r)
	case "wakeword-remove-stock":
		problem = removeStockWakeWord(r)
	case "wakeword-restore":
		problem = restoreStockWakeWords()
	case "hacameras":
		problem = saveHACameras(r)
	case "reolink":
		problem = saveReolink(r)
	case "doorbell":
		problem = saveDoorbell(r)
	case "doorbell-chime":
		chimeDoorbell()
	case "talkback":
		problem = saveTalkBack(r)
	case "lock":
		problem = saveLock(r)
	case "place":
		problem = savePlace(r)
	case "calendars":
		problem = saveCalendarSources(r)
	case "calendar":
		problem = saveCalendarLink(r)
	case "calendar-remove":
		problem = removeCalendarLink(r)
	case "calendar-look":
		problem = saveCalendarLook(r)
	case "todo":
		problem = saveTodo(r)
	case "ringwait":
		if err := config.Set().Ring().NoWaitWalk(r.PostFormValue("walk") == ""); err != nil {
			problem = trf("web_page_could_not_save_it_s", err.Error())
		}
	case "adopt":
		if r.PostFormValue("understood") != "yes" {
			problem = tr("web_page_tick_ha_loses_it")
		} else if _, err := api.Get().OpenAdoption(); err != nil {
			problem = trf("web_page_could_not_open_adoption_s", err.Error())
		}
	case "dashboard":
		problem = saveDashboard(r)
	case "dashpanel":
		problem = saveDashboardPanel(r)
	case "deckobs":
		problem = saveDeckOBS(r)
	case "deckgrid":
		problem = saveDeckGrid(r)
	case "deckpage":
		problem = saveDeckPage(r)
	case "deckpc":
		problem = saveDeckPC(r)
	case "video":
		problem = saveVideo(r)
	case "tailscale":
		problem = saveTailscale(r)
	case "timezone":
		zone := strings.TrimSpace(r.PostFormValue("zone"))
		switch {
		case zone == "":
			if err := timezone.Get().Follow(); err != nil {
				problem = err.Error()
			}
		default:
			if err := timezone.Get().Choose(zone); err != nil {
				problem = trf("web_page_not_a_time_zone_s", err.Error())
			}
		}
	case "timeserver":
		if err := timezone.SetServer(r.PostFormValue("server")); err != nil {
			problem = err.Error()
		}
	case "ownca":
		problem, done = saveOwnCA(r)
	case "ownca-remove":
		problem, done = removeOwnCA(r)
	case "webtls":
		problem, done = f.saveHTTPS(r)
	case "webtls-remove":
		problem, done = f.removeHTTPS(r)
	case "webtls-on":
		problem, done = f.switchHTTPS(true)
	case "webtls-off":
		problem, done = f.switchHTTPS(false)
	default:
		if save, ok := saves[what]; ok {
			problem = save(r)
		} else if !alarmSave(r, what, &problem) {
			problem = tr("web_page_no_such_form")
		}
	}

	what := r.PostFormValue("what")
	if done == "" {
		done = doneCode(what, r)
	}
	to := back(what, "saved", done)
	if renamed {
		to = back(what, "renamed", "1")
	}
	if problem != "" {
		slog.Warn("setup page: a change was refused", "problem", problem)
		to = back(what, "problem", problem)
		f.rejected.keep(token, what, r.PostForm) // so it is not all typed again (stash.go)
	} else {
		alsoOnSave(r, token, what) // and on the devices ticked on the card (alsoon.go)
	}
	// A removed add-on is gone from the installed rows, and its catalog row would open in their place.
	if sectionOf(what) == "addons" && (what != "addon-remove" || problem != "") {
		to = backAddon(to, r.PostFormValue("id"))
	}
	if r.TLS != nil && problem == "" && (done == "https-off" || done == "https-removed") {
		to = overPlain(r.Host, to) // the TLS port this came over is being closed (webtls.go)
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// What the page says was done. Most forms save something, and "Saved." is right for them. Some only do
// something - play a sound, look for an update, forget a network - and the page said "Saved." for
// those too. The redirect carries a short code for which, and only the codes here are ever shown. The
// table is of the words' keys, read in the page's language as the page is drawn (doneWords).
var doneSaid = map[string]string{
	"1":          "web_page_done_saved",
	"playing":    "web_page_done_playing",
	"stopped":    "web_page_done_stopped",
	"chimed":     "web_page_done_chimed",
	"checked":    "web_page_done_checked",
	"installing": "web_page_done_installing",
	"forgotten":  "web_page_done_forgotten",
	"offered":    "web_page_done_offered",
	"handed":     "web_page_done_handed",
	"canceled":   "web_page_done_canceled",
	"joining":    "web_page_done_joining",
	"removed":    "web_page_done_removed",
	"reached":    "web_page_done_reached",
	"trusted":    "web_page_done_trusted",
	"tested":     "web_page_done_tested",
	"own-read":   "web_addons_own_done_read",
	"scheduled":  "web_storage_done_scheduled",
	"restarting": "web_storage_done_restarting",
	"freed":      "web_libraries_done_freed",
	"restored":   "web_wakewords_done_restored",
	"ca-saved":   "web_ownca_done_saved",
	"ca-removed": "web_ownca_done_removed",
	// The same authority saved again, or Remove with none saved: nothing changed, so nothing restarts.
	"ca-unchanged": "web_ownca_done_unchanged",
	"ca-none":      "web_ownca_done_none",

	"https-saved": "web_https_done_saved", "https-unchanged": "web_https_done_unchanged", "https-removed": "web_https_done_removed",
	"https-none": "web_https_done_none", "https-on": "web_https_done_on", "https-off": "web_https_done_off",
}

// doneWords is what the page says for a redirect's code; anything else is a save.
func doneWords(code string) string {
	if code == "word-not-set-up" {
		return wordNotSetUp()
	}
	if s, ok := doneSaid[code]; ok {
		return tr(s)
	}
	return tr(doneSaid["1"])
}

// doneCode is the code for what a form that went through did.
func doneCode(what string, r *http.Request) string {
	switch what {
	case "speaker":
		if m, ok := wake.Find(wake.Lib().AssistantModels(), r.PostFormValue("wakeword")); ok && m.NotSetUp {
			return "word-not-set-up"
		}
	case "sound-play":
		return "playing"
	case "stations":
		switch {
		case r.PostFormValue("stop") != "":
			return "stopped"
		case r.PostFormValue("play") != "":
			return "playing"
		}
	case "doorbell-chime":
		return "chimed"
	case "update-check", "addon-own-check":
		return "checked"
	case "addon-own-look":
		return "own-read"
	case "addon-own-forget":
		return "canceled"
	case "update-install":
		return "installing"
	case "forget", "immich-forget":
		return "forgotten"
	case "house-add":
		return "offered"
	case "house-send":
		return "handed"
	case "house-cancel", "house-decline", "house-join-stop", "fsck-cancel":
		return "canceled"
	case "fsck-next":
		return "scheduled"
	case "fsck-reboot":
		return "restarting"
	case "house-join":
		return "joining"
	case "font-remove", "sound-remove", "wakeword-remove", "wakeword-remove-stock", "library-remove", "addon-sound-delete":
		return "removed"
	case "wakeword-restore":
		return "restored"
	case "library-clear":
		return "freed"
	case "wakeclips-test":
		return "reached"
	case "wakeclips-trust":
		return "trusted"
	case "addon-settings":
		if r.PostFormValue("test") != "" {
			return "tested"
		}
	}
	return "1"
}

// lockedPage is what a browser that has not been let in gets: the way to ask, or what to do at the
// device once it has asked. mine is whether this browser is the one the device is asking about, and
// said is a line about what just happened to it (lockedSaid), or nothing.
//
// The waiting page polls, and stops when the wait is over: it used to say "Waiting for the press" for
// as long as it was left open, a minute after the device had stopped waiting for one.
func (f *Feature) lockedPage(w http.ResponseWriter, mine bool, said string) {
	waiting := f.Waiting()
	head(w)
	fmt.Fprintf(w, `<div class="wrap"><h1>%s</h1><p class="sub">%s</p>`, html.EscapeString(deviceName()), tr("web_setup"))
	defer fmt.Fprint(w, `</div>`)
	ask := tr("web_ask_to_be_let_in")
	if said != "" {
		fmt.Fprintf(w, `<div class="banner" role="status">%s</div>`, html.EscapeString(tr(said)))
		if said == saidNoAnswer {
			ask = tr("web_ask_again")
		}
	}
	switch {
	case !waiting:
		fmt.Fprintf(w, `<form method="post" action="/setup/wait"><p>%s</p>
		 <p><button type="submit">%s</button></p></form>`, trf("web_ask_then_s", letInBy()), ask)
	case mine:
		fmt.Fprintf(w, `<p><strong>%s</strong></p>
		 <p class="note">%s</p>
		 <p><a href="/setup">%s</a></p>
		 <script>setInterval(async()=>{try{const r=await fetch('/setup/state');
		 if(!r.ok){location.href='/setup';return}const s=await r.json();
		 if(s.in)location.href='/setup';else if(!s.waiting)location.href='/setup?waited=1';}catch(e){}},2000)</script>`,
			letInNow(), trf("web_device_showing_asking_d", int(pressWait/time.Second)), tr("web_check_again"))
	default:
		// The device is asking about some other browser. Telling this one to press would have its owner
		// let that one in.
		fmt.Fprintf(w, `<p>%s</p>
		 <p><a href="/setup">%s</a></p>`, tr("web_another_browser_asking"), tr("web_check_again"))
	}
	fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_own_network_no_encryption"))
}

// settingsPage draws a tab. open is which of its cards the address asks to be drawn open (openOf),
// and addon is which add-on row on the Add-ons card should be drawn open (validAddonRowID).
func (f *Feature) settingsPage(ctx context.Context, w http.ResponseWriter, token, tab, saved, renamed, problem, at, open, addon string, scan bool, photoBrowse string) {
	head(w)
	pageTop(w, token)
	// What the last save did is said in the section it was made in (section.go). The sections are
	// drawn first and sent after, so that when none of them is that section it can still be said here,
	// above them; and so that the rail, sent before them, can list the cards they drew.
	page, sections := w, &sectionWriter{ResponseWriter: w, saved: saved, problem: problem, at: at, open: open, addon: addon, photoBrowse: photoBrowse}
	w = sections
	defer func() {
		fmt.Fprint(page, `<div class="layout">`)
		nav(page, tab, sections.cards)
		fmt.Fprint(page, `<section>`)
		for _, t := range shownTabs() {
			if t.id == tab {
				tabHead(page, tab, "", html.EscapeString(t.title()))
			}
		}
		if renamed != "" {
			fmt.Fprintf(page, `<div class="banner ok">%s</div>`, tr("web_page_renamed_restarting"))
		}
		if !sections.said {
			banner(page, saved, problem)
		}
		// A tab of cards has them laid out side by side where there is room (head), and the links that
		// open or shut them all. Status's cards are always open, so it has no links and nothing to keep.
		closable := anyClosable(sections.cards)
		if len(sections.cards) > 0 {
			if closable {
				cardBar(page, tab)
			}
			fmt.Fprint(page, `<div class="cards">`)
		}
		_, _ = page.Write(sections.body.Bytes())
		if len(sections.cards) > 0 {
			fmt.Fprint(page, `</div>`)
			if closable {
				cardScript(page, tab)
			}
		}
		fmt.Fprint(page, `</section></div></div>`)
		// A refused form comes back as it was typed, secrets aside (stash.go).
		if problem != "" {
			if form, ok := f.rejected.take(token, tab); ok {
				writeStash(page, form)
			}
		}
		pageScript(page) // last, after everything it reaches for (script.go)
	}()
	f.drawTab(ctx, w, token, tab, scan)
}

// drawTab draws a tab's sections into w. The tab's page draws them (settingsPage), and so does a find,
// to search them (find.go): what a find finds is what the tab has on this device, drawn the same way.
func (f *Feature) drawTab(ctx context.Context, w http.ResponseWriter, token, tab string, scan bool) {
	// Within a tab, what is changed most comes first; a long tab is split under group headings, with
	// what few will need at its foot, under More.
	switch tab {
	case "status":
		statusSection(w)
		resourcesSection(w)
		switchedOnSection(w)
		diagnosticsSection(w) // somebody who came here to ask for help finds it where the page opens
	case "alarms":
		alarmsSection(w, token)
	case "sound":
		speakerSection(w, token)
		fmt.Fprintf(w, `<h3>%s</h3>`, tr("web_page_group_music"))
		stationsSection(w, token)
		streamingSection(w, token)
		bluetoothSection(w, token)
		musicSection(ctx, w, token)
		// A device that cannot hear has no Voice tab: the announcements it plays are set here.
		if !layout.HasMicrophone() {
			fmt.Fprintf(w, `<h3>%s</h3>`, tr("web_page_announcements"))
			houseSection(w, token)
		}
		fmt.Fprintf(w, `<h3>%s</h3>`, tr("web_page_group_more"))
		soundsSection(w, token)
	case "voice":
		brainSection(w, token)
		listeningSection(w, token)
		replyPlayerSection(w, token)
		fmt.Fprintf(w, `<h3>%s</h3>`, tr("web_page_group_calls"))
		houseSection(w, token)
		phoneBookSection(w, token)
		wakeCallSection(w, token)
		fmt.Fprintf(w, `<h3>%s</h3>`, tr("web_page_group_more"))
		realtimeSection(w, token)
		wakeWordsSection(w, token)
		scoresSection(w)
		takesSection(w, token)
		wakeClipsSendSection(w, token)
		historySection(w, token)
	case "screen":
		screenSection(w, token)
		themeSection(w, token)
		ownFontsSection(w, token)
		dashboardPanelSection(w, token)
		dashboardSection(w, token)
		calendarLookSection(w, token)
		todoSection(w, token)
		fmt.Fprintf(w, `<h3>%s</h3>`, tr("web_page_group_photos"))
		immichSection(w, token)
		photosSection(w, token)
		videoSection(w, token)
		fmt.Fprintf(w, `<h3>%s</h3>`, tr("web_page_group_more"))
		deckSection(w, token)
	case "cameras":
		// Which cameras the screen shows, where their pictures come from and the buttons on their
		// page are a screen's: a Dot has none, and showed all four. The cameras it does use, to hear
		// the doorbell's button and to talk through, stay.
		reolinkSection(w, token)
		doorbellSection(w, token)
		if hasScreen {
			haCamerasSection(w, token)
			go2rtcSection(w, token)
			cameraListSection(w, token)
			cameraButtonsSection(w, token)
		}
		if layout.HasMicrophone() {
			talkBackSection(w, token) // the microphones to a camera's speaker
		}
		camStreamSection(w, token)
	case "network":
		if wifi.Available() {
			f.wifiSection(w, token, scan)
		} else {
			sectionOpen(w, "wifi", tr("web_page_wifi"), tr("web_page_wifi_not_changed_here"))
			fmt.Fprintf(w, `<p class="note" style="margin:0">%s</p>`, tr("web_page_wifi_not_changeable"))
			sectionClose(w)
		}
		haAccessSection(w, token)
		homeAssistantSection(w, token)
		fmt.Fprintf(w, `<h3>%s</h3>`, tr("web_page_group_away"))
		tailscaleSection(w, token)
		tailnetOnlySection(w, token)
		netbirdSection(w, token)
		fmt.Fprintf(w, `<h3>%s</h3>`, tr("web_page_group_more"))
		if wifi.Available() {
			addressSection(w, token)
		}
		timeServerSection(w, token)
		ownCASection(w, token)
		httpsSection(ctx, w, token)
		wallClockSection(w, token)
		zigbeeSection(w, token)
	case "privacy":
		lockSection(w, token)
		screenPageSection(w, token)
		babySection(w, token)
		remoteSection(w, token)
		thisPageSection(w)
	case "system":
		nameSection(w, token)
		placeSection(w, token)
		timezoneSection(w, token)
		calendarSourcesSection(w, token)
		calendarLinksSection(w, token)
		updatesSection(w, token)
		storageSection(w, token)
		addonsSection(w, token)
		librariesSection(w, token)
		if led.HasRing {
			ringWaitSection(w, token)
		}
		settingsFileSection(w, token)
		shareSection(w, token)
		devicesSection(w, token)
		if firstrun.CanReset() {
			resetSection(w, token)
		}
	}
}

// timezoneSection is which zone the clock shows.
func timezoneSection(w http.ResponseWriter, token string) {
	sectionOpen(w, "timezone", tr("web_page_time_zone"), timezoneSummary(timezone.Get().Current(), timezone.Get().SetHere())...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "timezone")
	zoneSelect(w)
	fmt.Fprintf(w, `<p class="note">%s</p><p><button type="submit">%s</button></p></form>`, tr("web_page_time_zone_note"), tr("web_save"))
	sectionClose(w)
}

// timezoneSummary is the line on the shut card: the zone in force, and whether it follows Home Assistant.
func timezoneSummary(zone string, setHere bool) []string {
	if setHere {
		return []string{zone}
	}
	if zone == "" {
		return []string{tr("web_page_follow_home_assistant")}
	}
	return []string{tr("web_page_follow_home_assistant"), zone}
}

// zoneSelect is the list of zones, the one in force chosen: the System tab's and first run's.
func zoneSelect(w io.Writer) {
	cur := timezone.Get().Current()
	fmt.Fprintf(w, `<label for="zone">%s</label><select id="zone" name="zone">`, tr("web_page_zone"))
	fmt.Fprintf(w, `<option value=""%s>%s</option>`, selected(!timezone.Get().SetHere()), tr("web_page_follow_home_assistant"))
	if !timezone.HasDatabase() {
		// An image without the zone database still puts the common zones in force (timezone.Common).
		fmt.Fprintf(w, `<optgroup label="%s">`, trAttr("web_page_zones_common"))
		for _, full := range timezone.Common {
			fmt.Fprintf(w, `<option value="%s"%s>%s</option>`,
				html.EscapeString(full), selected(full == cur && timezone.Get().SetHere()), html.EscapeString(full))
		}
		fmt.Fprint(w, `</optgroup>`)
	}
	for _, region := range timezone.Regions() {
		fmt.Fprintf(w, `<optgroup label="%s">`, html.EscapeString(region))
		for _, z := range timezone.Zones(region) {
			full := region + "/" + z
			fmt.Fprintf(w, `<option value="%s"%s>%s</option>`,
				html.EscapeString(full), selected(full == cur && timezone.Get().SetHere()), html.EscapeString(full))
		}
		fmt.Fprint(w, `</optgroup>`)
	}
	fmt.Fprint(w, `</select>`)
}

// timeServerSection is a time server of the home's own, asked before the internet's.
func timeServerSection(w http.ResponseWriter, token string) {
	if !timezone.ServerSettable {
		return
	}
	server := timezone.Server()
	sectionOpen(w, "timeserver", tr("web_page_time_server"), timeServerSummary(server)...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "timeserver")
	fmt.Fprintf(w, `<label for="ntp">%s</label>
	 <input id="ntp" name="server" value="%s" placeholder="192.168.1.1" maxlength="253" autocomplete="off">
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`, tr("web_page_time_server_label"), html.EscapeString(server),
		trf("web_page_time_server_note_s", serverWhen()), tr("web_save"))
	for _, line := range timeServerStatus(timezone.Peers, timezone.Status) {
		fmt.Fprintf(w, `<p class="note">%s</p>`, html.EscapeString(line))
	}
	sectionClose(w)
}

// timeServerStatus is the card's read-only lines: the servers asked first and where they came from, the
// last sync with the offset measured then, and why the latest attempt failed, if it did. The sources are
// passed in so the tests need no files.
func timeServerStatus(peers func() ([]string, string), status func() timezone.SyncStatus) []string {
	servers, from := peers()
	src := map[string]string{
		timezone.FromSetHere: "web_page_ntp_from_set",
		timezone.FromDHCP:    "web_page_ntp_from_dhcp",
		timezone.FromDefault: "web_page_ntp_from_default",
	}[from]
	if src == "" {
		src = "web_page_ntp_from_default"
	}
	lines := []string{trf("web_page_ntp_using_ss", strings.Join(servers, ", "), tr(src))}
	st := status()
	if st.Synced {
		lines = append(lines, trf("web_page_ntp_synced_ss", st.At.Local().Format("2006-01-02 15:04"), timezone.FormatOffset(st.Offset)))
	}
	if st.Err != "" {
		why := "web_page_ntp_err_lost"
		if st.Err == timezone.ErrNoServer {
			why = "web_page_ntp_err_none"
		}
		lines = append(lines, trf("web_page_ntp_error_ss", st.ErrAt.Local().Format("2006-01-02 15:04"), tr(why)))
	}
	return lines
}

// serverWhenKeys are the words timezone.ServerWhen has on each build, by the key they are translated
// with: the timezone package says them in English, and the page says them in its language.
var serverWhenKeys = map[string]string{
	"It is asked within a minute of saving.": "web_page_ntp_asked_within_minute",
	"It is asked from the next restart on.":  "web_page_ntp_asked_next_restart",
}

// serverWhen is timezone.ServerWhen in the page's language, or as it is when it has no key here.
func serverWhen() string {
	if key, ok := serverWhenKeys[timezone.ServerWhen]; ok {
		return tr(key)
	}
	return timezone.ServerWhen
}

// timeServerSummary is the line on the shut card: the home's own time server, asked first, or the
// internet's only.
func timeServerSummary(server string) []string {
	if server == "" {
		return []string{tr("web_page_time_server_internet_only")}
	}
	return []string{server, tr("web_page_time_server_then_internet")}
}

// securityState is what the security feature reports right now; a variable for the tests.
var securityState = func() security.State { return security.Get().State() }

// switchedOnSection says what the device has open. It shows and does not change: a web page that could
// open SSH would be a bigger hole than the convenience is worth, so these stay on the device's own
// screen and in Home Assistant.
func switchedOnSection(w http.ResponseWriter) {
	sec := securityState()
	onOff := func(on bool) string {
		if on {
			return tr("web_page_switch_on")
		}
		return tr("web_page_switch_off")
	}
	// A panel has no SSH and no camera page at all (privacy_panel.go): "off" would send somebody
	// looking for a switch that is not there.
	ssh, camera, missing := onOff(sec.SSH), onOff(sec.Camera), ""
	if !sshHere {
		ssh = tr("web_page_switch_not_here")
	}
	if !cameraWebHere {
		camera = tr("web_page_switch_not_here")
	}
	if !sshHere || !cameraWebHere {
		missing = " " + tr(notHereWhy)
	}
	sectionOpen(w, "switchedon", tr("web_page_switched_on"))
	fmt.Fprintf(w, `<p style="margin:0">%s</p>`, trf("web_page_switched_on_line_s_s_s", ssh, camera, onOff(sec.Screen)))
	if sshHere && sec.SSHNoKeys {
		fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_page_ssh_no_keys"))
	}
	fmt.Fprintf(w, `<p class="note">%s</p>`, trf("web_page_switched_on_note_s", missing))
	sectionClose(w)
}

// thisPageSection is what this page will never do, and the few things it can that reach past a setting.
func thisPageSection(w http.ResponseWriter) {
	sectionOpen(w, "thispage", tr("web_page_this_page"))
	fmt.Fprintf(w, `<p class="note" style="margin:0">%s</p>`, tr("web_page_this_page_note"))
	sectionClose(w)
}

// wifiSection is the networks: what the device is on, what it remembers, and how to add another.
// Adding one does not drop the network it is on, so a device can be given the network it is going to
// while it is still on the one it is at.
func (f *Feature) wifiSection(w http.ResponseWriter, token string, scan bool) {
	if !wifi.Available() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	st := wifi.Current(ctx)
	saved := wifi.Saved()

	sectionOpen(w, "wifi", tr("web_page_wifi"), wifiSummary(st.Connected, st.SSID, len(saved))...)
	switch {
	case st.Connected:
		at, v6 := wifiAt(st.Address)
		fmt.Fprintf(w, `<p>%s</p>`, trf("web_page_wifi_on_s_at_s", html.EscapeString(st.SSID), at))
		if v6 != "" {
			fmt.Fprintf(w, `<p>%s</p>`, v6)
		}
	default:
		fmt.Fprintf(w, `<p class="bad">%s</p>`, trf("web_page_wifi_not_on_network_s", html.EscapeString(st.State)))
	}
	macNote(w)

	if len(saved) > 0 {
		fmt.Fprintf(w, `<p class="note">%s</p><ul>`, tr("web_page_wifi_remembered"))
		for _, ssid := range saved {
			fmt.Fprintf(w, `<li>%s <form method="post" action="/setup/save" style="display:inline">`, html.EscapeString(ssid))
			hidden(w, token, "forget")
			fmt.Fprintf(w, `<input type="hidden" name="ssid" value="%s">`, html.EscapeString(ssid))
			if st.Connected && strings.TrimSpace(ssid) == strings.TrimSpace(st.SSID) {
				// The one it is on, and so the one this page came over (save's "forget").
				fmt.Fprintf(w, `<label><input type="checkbox" name="understood" value="yes"> %s</label>`, tr("web_page_wifi_forget_understood"))
			}
			fmt.Fprintf(w, ` <button type="submit" class="quiet danger">%s</button></form></li>`, tr("web_page_wifi_forget"))
		}
		fmt.Fprint(w, `</ul>`)
	}

	wifiJoinForm(ctx, w, token, scan)
	sectionClose(w)
}

// wifiSummary is the line on the shut card: the network the device is on, and how many it remembers.
// Network names only; never a passphrase.
func wifiSummary(connected bool, ssid string, remembered int) []string {
	out := []string{tr("web_page_not_connected")}
	if connected {
		out = []string{tr("web_page_connected")}
		if ssid != "" {
			out = []string{trf("web_page_connected_to_s", ssid)}
		}
	}
	if remembered > 0 {
		out = append(out, trf("web_page_d_remembered", remembered))
	}
	return out
}

// wifiScan looks for networks in range; a variable for the tests.
var wifiScan = wifi.Scan

// wifiJoinForm is the form that adds a network. Joining holds the request until the network is up or
// has been given up on, which can be over a minute, so the form says it is at work (script.go).
func wifiJoinForm(ctx context.Context, w http.ResponseWriter, token string, scan bool) {
	fmt.Fprintf(w, `<form method="post" action="/setup/save"%s>`, busy(busyWifi))
	hidden(w, token, "wifi")
	fmt.Fprintf(w, `<label for="ssid">%s</label><select id="ssid" name="ssid">`, tr("web_page_network"))
	if s, ok := w.(*sectionWriter); ok && s.finding {
		scan = false // a find never scans (find.go)
	}
	if scan {
		nets, err := wifiScan(ctx)
		if err != nil {
			fmt.Fprintf(w, `<option value="">%s</option>`, tr("web_page_scan_failed"))
		}
		for _, n := range nets {
			login := ""
			if n.Enterprise {
				login = " " + tr("web_page_scan_username_and_password")
			}
			fmt.Fprintf(w, `<option value="%s">%s%s%s</option>`,
				html.EscapeString(n.SSID), html.EscapeString(n.SSID), lock(n.Secured), login)
		}
	} else {
		fmt.Fprintf(w, `<option value="">%s</option>`, tr("web_page_not_scanned_yet"))
	}
	fmt.Fprint(w, `</select>`)
	if !scan {
		fmt.Fprintf(w, `<p>%s</p>`, trf("web_page_scan_for_networks_s", "/setup?tab=network&amp;scan=1&amp;open=wifi#sec-wifi"))
	}
	// A passphrase typed wrong is only found out after the join has been waited for, so it can be
	// looked at before it is sent (secret.go).
	fmt.Fprintf(w, `<label for="other">%s</label>
	 <input id="other" name="other" autocomplete="off" placeholder="%s">
	 `, tr("web_page_other_network"), trAttr("web_page_network_name"))
	fmt.Fprint(w, passphraseField())
	loginFields(w)
	fmt.Fprintf(w, `
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`, tr("web_page_add_network_note"), tr("web_page_add_network"))
}

// diagnosticsSection offers the bundle. It is on Status, where the page opens, because somebody who
// came here to ask for help should not have to look through the tabs to find it.
func diagnosticsSection(w http.ResponseWriter) {
	sectionOpen(w, "diagnostics", tr("web_page_something_wrong"))
	fmt.Fprintf(w, `<p>%s</p>
	 <p class="note">%s</p>
	 <p>%s</p>`, trf("web_page_download_diagnostics_s", "/setup/diagnostics.txt"), tr("web_page_diagnostics_note"),
		trf("web_page_follow_log_s", "/setup/log"))
	sectionClose(w)
}

// stationsSection is the radio stations kept on the device: a name and the address of the stream,
// which is the thing nobody wants to type on the device's own screen and the reason this page earns
// its place. They play without Home Assistant, which is the only radio a device on its own has.
func stationsSection(w http.ResponseWriter, token string) {
	list := home.OwnStations()
	station, playing := home.Get().NowPlaying()
	sectionOpen(w, "stations", tr("web_page_stations"), stationsSummary(len(list), station, playing)...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "stations")
	// One more row than there are stations, so there is always somewhere to add one; clearing a
	// name takes that station out.
	for i := 0; i <= len(list) && i < config.MaxOwnStations; i++ {
		var st config.Station
		if i < len(list) {
			st = list[i]
		}
		fmt.Fprintf(w, `<label for="n%d">%s</label>
		 <input id="n%d" name="name" value="%s" maxlength="40" autocomplete="off" placeholder="%s">
		 <label for="u%d">%s</label>
		 <input id="u%d" name="url" type="url" inputmode="url" value="%s" autocomplete="off" placeholder="https://…">
		 <p><button type="submit" name="play" value="%d" class="quiet">%s</button></p>`,
			i, tr("web_page_name"), i, html.EscapeString(st.Name), trAttr("web_page_station_name"),
			i, tr("web_page_stream_address"), i, html.EscapeString(st.URL), i, tr("web_page_play_this_one"))
	}

	// What the device is doing, because a page with play buttons and no answer is a remote control
	// with no display — and on a Dot it is the only place this can be seen at all.
	if playing {
		if station == "" {
			station = tr("web_page_something")
		}
		fmt.Fprintf(w, `<p class="playing">%s
		 <button type="submit" name="stop" value="1" class="quiet">%s</button></p>`,
			trf("web_page_playing_s", html.EscapeString(station)), tr("web_stop"))
	}

	fmt.Fprintf(w, `<p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`, tr("web_page_stations_note"), tr("web_page_save_stations"))
	sectionClose(w)
}

// stationsSummary is the stations' line on their shut card: how many are kept, and what plays.
func stationsSummary(n int, station string, playing bool) []string {
	var out []string
	switch n {
	case 0:
		out = append(out, tr("web_page_none_added"))
	case 1:
		out = append(out, tr("web_page_one_station"))
	default:
		out = append(out, trf("web_page_d_stations", n))
	}
	if playing {
		if station == "" {
			station = tr("web_page_something")
		}
		out = append(out, trf("web_page_summary_playing_s", station))
	}
	return out
}

// playRow plays the row whose Play button was pressed, with the name and address as they stand in
// the form. A row with nothing in it is a press on the spare row at the bottom, which is somebody
// asking for nothing.
func playRow(r *http.Request) string {
	i, err := strconv.Atoi(r.PostFormValue("play"))
	names, urls := r.PostForm["name"], r.PostForm["url"]
	if err != nil || i < 0 || i >= len(names) || i >= len(urls) {
		return tr("web_page_row_not_one_of_these")
	}
	name, u := strings.TrimSpace(names[i]), strings.TrimSpace(urls[i])
	switch {
	case name == "" && u == "":
		return tr("web_page_fill_row_first")
	case u == "":
		return trf("web_page_s_has_no_stream_address", name)
	}
	if name == "" {
		name = tr("web_page_that_stream")
	}
	if !home.Get().PlayStream(name, u) {
		return trf("web_page_s_address_must_start_http", name)
	}
	return ""
}

// saveStations takes the rows the form posted, in the order they were in. Names and addresses come
// back as two lists of the same length, one row each. A row whose name was cleared on a station
// already kept is left out, whatever its address still says: that is how the note under the form
// says a station is taken out. A new address typed without a name is a mistake, and said to be.
func saveStations(r *http.Request) string {
	names, urls := r.PostForm["name"], r.PostForm["url"]
	if len(names) != len(urls) {
		return tr("web_page_form_not_whole")
	}
	kept := map[string]bool{}
	for _, s := range home.OwnStations() {
		kept[s.URL] = true
	}
	var list []config.Station
	for i := range names {
		name, u := strings.TrimSpace(names[i]), strings.TrimSpace(urls[i])
		switch {
		case name == "" && (u == "" || kept[u]):
			continue // a row never filled in, or one being taken out
		case name == "":
			return tr("web_page_station_needs_name")
		case u == "":
			return trf("web_page_s_has_no_stream_address", name)
		case !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://"):
			return trf("web_page_s_address_must_start_http", name)
		}
		list = append(list, config.Station{Name: name, URL: u})
	}
	if err := home.SetOwnStations(list); err != nil {
		return trf("web_page_could_not_save_them_s", err.Error())
	}
	return ""
}

// nameSection renames the device, behind what it does and the box that has to be ticked.
//
// What it does was worth checking rather than assuming: Home Assistant keys its entities on the
// device's MAC address (unique ids read "a1:b2:c3:d4:e5:f6/0/media_player/Speaker"), so a renamed
// device is the same device to it and keeps the entity ids it was given. Automations go on working.
// What changes is what Home Assistant shows, and the entity ids then no longer look like the name —
// which is confusing enough to warn about, and reason to rename in Home Assistant as well.
func nameSection(w http.ResponseWriter, token string) {
	name := deviceName()
	sectionOpen(w, "name", tr("web_page_name"), name)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "name")
	fmt.Fprintf(w, `<label for="name">%s</label>
	 <input id="name" name="name" value="%s" maxlength="31" autocomplete="off">
	 <p class="bad">%s</p>
	 <p class="note">%s</p>
	 <p><label><input type="checkbox" name="understood" value="yes" style="width:auto">
	  %s</label></p>
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`,
		tr("web_page_device_is_called"), html.EscapeString(name),
		trf("web_page_rename_keeps_ids_s", html.EscapeString("media_player."+layout.EntitySlug(name)+"_speaker")),
		tr("web_page_rename_no_ha"), tr("web_page_rename_understood"), tr("web_page_rename_restarts"), tr("web_page_rename_and_restart"))
	sectionClose(w)
}

// homeAssistantSection lets a Home Assistant add the device: for a device that left the Home
// Assistant it had, or came from somebody else's, so its key is one nobody here holds (api/adopt.go).
func homeAssistantSection(w http.ResponseWriter, token string) {
	until := api.Get().AdoptionOpenUntil()
	sectionOpen(w, "adopt", "Home Assistant", adoptSummary(until, statusHome())...)
	if !until.IsZero() {
		fmt.Fprintf(w, `<p style="margin:0">%s</p>
		 <p class="note">%s</p>`,
			trf("web_page_adopt_open_until_s", html.EscapeString(until.Local().Format("3:04 PM"))), tr("web_page_adopt_first_sets_key"))
		sectionClose(w)
		return
	}
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "adopt")
	fmt.Fprintf(w, `<p style="margin:0">%s</p>
	 <p class="bad">%s</p>
	 <p><label><input type="checkbox" name="understood" value="yes">
	  %s</label></p>
	 <p><button type="submit" class="danger">%s</button></p></form>`,
		tr("web_page_adopt_how"), tr("web_page_adopt_loses_it"), tr("web_page_adopt_understood"), tr("web_page_adopt_button"))
	sectionClose(w)
}

// adoptSummary is the line on the shut card: open to be added until when, or whether a Home Assistant
// is connected to the device now.
func adoptSummary(until time.Time, connected bool) []string {
	switch {
	case !until.IsZero():
		return []string{trf("web_page_adopt_summary_until_s", until.Local().Format("3:04 PM"))}
	case connected:
		return []string{tr("web_page_connected")}
	}
	return []string{tr("web_page_not_connected")}
}

// ringWaitSection is whether the ring walks after a start while Home Assistant has not connected, for
// a device used without one, such as an AirPlay speaker (techo5-dot#39).
func ringWaitSection(w http.ResponseWriter, token string) {
	sectionOpen(w, "ringwait", tr("web_page_ring_while_starting"), onOff(!config.Get().Ring.NoWaitWalk))
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "ringwait")
	checked := ""
	if !config.Get().Ring.NoWaitWalk {
		checked = " checked"
	}
	fmt.Fprintf(w, `<p><label><input type="checkbox" name="walk" value="1" style="width:auto"%s>
	  %s</label></p>
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`, checked, tr("web_page_ring_walk"), tr("web_page_ring_walk_note"), tr("web_save"))
	sectionClose(w)
}

// houseSection is the word the devices in one house share.
//
// It is the whole of the security on announcements: a device takes one from anything on the network
// that knows the word, and ignores everything else. That is the right size for the thing — an
// announcement is a voice in a room, not a door — but it does mean the word is worth typing rather
// than leaving as something guessable, and it means the same word has to go on every device here.
func houseSection(w http.ResponseWriter, token string) {
	word := config.Get().Home.HouseWord
	sectionOpen(w, "house", tr("web_page_announcements"), houseSummary(word)...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "house")
	fmt.Fprintf(w, `<label for="word">%s</label>
	 <input id="word" name="word" value="%s" maxlength="63" autocomplete="off">
	 <p class="note">%s</p>
	 <p class="note">%s</p>%s
	 <p class="note">%s</p>
	 <p class="note">%s</p>%s
	 <p><button type="submit">%s</button></p></form>`,
		tr("web_page_house_word"), html.EscapeString(word), tr("web_page_house_word_same"), tr("web_page_house_word_case"),
		otherWordNote(announce.OtherWords()), tr("web_page_house_word_empty"), trf("web_page_house_word_long_d", longHouseWord),
		shortWordNote(word)+nearestWordNote(word, config.Get().Nearest.Enabled()), tr("web_save"))
	handoverPart(w, token, word)
	sectionClose(w)
}

// houseSummary is the announcements' line on their shut card: on with a house word, off without one.
// The word itself is never said: what the devices send each other is signed with it.
func houseSummary(word string) []string {
	if word == "" {
		return []string{tr("web_off")}
	}
	return []string{tr("web_on"), tr("web_page_house_word_set")}
}

// nearestWordNote is the warning for Nearest device answers switched on with no house word, which
// leaves it doing nothing: the claims the devices send each other are signed with the word.
func nearestWordNote(word string, nearest bool) string {
	if word != "" || !nearest {
		return ""
	}
	return `
	 <p class="note">` + tr("web_page_nearest_needs_word") + `</p>`
}

// otherWordNote names the devices here that refused this one's announcements in the last hour, for
// having another house word.
func otherWordNote(names []string) string {
	if len(names) == 0 {
		return ""
	}
	said := plural(len(names), "web_page_other_word_one_d_s", "web_page_other_word_many_d_s")
	return `
	 <p class="note">` + trf(said, len(names), html.EscapeString(strings.Join(names, ", "))) + `</p>`
}

// longHouseWord is how long a house word has to be before the page stops saying it is short. A short
// one still works: it is a warning, not a refusal.
const longHouseWord = 16

// shortWordNote is the warning for a house word that is set and short.
func shortWordNote(word string) string {
	if word == "" || len([]rune(word)) >= longHouseWord {
		return ""
	}
	return `
	 <p class="note">` + tr("web_page_house_word_short") + `</p>`
}

// saveHouse keeps the word, and then tells the web feature to look again: the port announcements
// arrive on is only listening while the word is set, and without the nudge it opens on that
// feature's own next look, up to a minute later. The first announcement after setup is exactly the
// one somebody is standing there waiting for. Home Assistant's House word sensor is told too, so the
// device page stops showing it as not set the moment it is.
func saveHouse(v string) string {
	word := strings.TrimSpace(v)
	if strings.ContainsAny(word, "\r\n") {
		return tr("web_page_house_word_one_line")
	}
	if err := config.Set().Home().HouseWord(word); err != nil {
		return trf("web_page_could_not_save_it_s", err.Error())
	}
	slog.Info("setup page: the house word was set", "set", word != "")
	web.Wake()
	diag.HouseWordChanged()
	return ""
}

// onNetwork is the name of the Wi-Fi network the device is on now (nothing when it is on none), and
// whether the Wi-Fi could say: a supplicant that did not answer in time leaves it unknown. The name is
// trimmed as the forms' names are. A variable for the tests.
var onNetwork = func(ctx context.Context) (string, bool) {
	if !wifi.Available() {
		return "", true
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	st := wifi.Current(ctx)
	if st.State == "no supplicant" {
		return "", false
	}
	if st.Connected {
		return strings.TrimSpace(st.SSID), true
	}
	return "", true
}

// passphraseField is the Wi-Fi passphrase, on the Network tab and in first run: used to join and
// handed to the Wi-Fi, never kept by the page.
func passphraseField() string {
	return onceField("passphrase", tr("web_page_passphrase"), "passphrase", "")
}

func lock(secured bool) string {
	if secured {
		return " 🔒"
	}
	return ""
}

// joinWifi adds a network and reports what went wrong, if anything. The library puts the old
// configuration back when the new network never comes up, so a wrong passphrase does not strand it.
func joinWifi(ctx context.Context, ssid, passphrase string) string {
	return joinWifiWith(ctx, ssid, passphrase, nil)
}

// joinWifiFrom is joinWifi for a posted form: a username filled in makes it a school or work login
// (loginFields), with the passphrase field as its password.
func joinWifiFrom(r *http.Request, ssid string) string {
	pass := r.PostFormValue("passphrase")
	// Not "username": a password manager fills a field by that name next to a password one, and an
	// ordinary passphrase join would turn into a login.
	id := strings.TrimSpace(r.PostFormValue("eap_identity"))
	if id == "" {
		return joinWifiWith(r.Context(), ssid, pass, nil)
	}
	return joinWifiWith(r.Context(), ssid, "", &wifi.Login{
		Method:    r.PostFormValue("eap"),
		Identity:  id,
		Password:  pass,
		Anonymous: r.PostFormValue("anonymous"),
		Server:    r.PostFormValue("server"),
		NoCheck:   r.PostFormValue("nocheck") != "",
	})
}

func joinWifiWith(ctx context.Context, ssid, passphrase string, login *wifi.Login) string {
	if ssid == "" {
		return tr("web_page_no_network_named")
	}
	wifi.SettingUp(true)
	defer wifi.SettingUp(false)
	ctx, cancel := context.WithTimeout(ctx, 70*time.Second)
	defer cancel()
	var err error
	if login != nil {
		err = wifi.JoinLogin(ctx, ssid, *login)
	} else {
		err = wifi.Join(ctx, ssid, passphrase)
	}
	if err != nil {
		// In the log as well as on the page: a join that failed used to be told to the browser only,
		// and was gone with the tab (#894). The library adds how far it came and the link's evidence.
		slog.Warn("setup page: a network could not be joined", "ssid", ssid, "login", login != nil, "err", err)
		return joinProblem(err)
	}
	slog.Info("setup page: a network was added", "ssid", ssid, "login", login != nil)
	return ""
}

// joinProblem is a failed join in words for the page: how far the join came, where the library can
// say, rather than the supplicant's name for the state it stopped in (#894). Anything the library put
// after its own text (the hint a school or work login gets) stays after it.
func joinProblem(err error) string {
	var je *wifi.JoinError
	if !errors.As(err, &je) {
		return err.Error()
	}
	var key string
	switch je.Stage() {
	case wifi.JoinNoAnswer:
		key = "web_page_join_no_answer_s"
	case wifi.JoinDropped:
		key = "web_page_join_dropped_s"
	case wifi.JoinKeys:
		key = "web_page_join_keys_s"
	default:
		return err.Error()
	}
	return trf(key, je.SSID) + strings.TrimPrefix(err.Error(), je.Error())
}

// loginFields are the extra fields for a network that signs each person in (a school's, a college's,
// a workplace's), folded away under the passphrase, which is their password.
func loginFields(w io.Writer) { io.WriteString(w, loginFieldsHTML()) }

func loginFieldsHTML() string {
	var w strings.Builder
	fmt.Fprintf(&w, `<details><summary>%s</summary>
	 <p class="note">%s</p>
	 <label for="identity">%s</label>
	 <input id="identity" name="eap_identity" autocomplete="off" data-lpignore="true" data-1p-ignore data-bwignore placeholder="name@school.edu">
	 <label for="eap">%s</label><select id="eap" name="eap">`,
		tr("web_page_login_school_or_work"), tr("web_page_login_note"), tr("web_page_login_username"), tr("web_page_login_method"))
	for _, m := range wifi.Methods {
		fmt.Fprintf(&w, `<option value="%s">%s</option>`, m.Name, html.EscapeString(m.Label))
	}
	fmt.Fprintf(&w, `</select>
	 <label for="server">%s</label>
	 <input id="server" name="server" autocomplete="off" placeholder="school.edu">
	 <p class="note">%s</p>
	 <label><input type="checkbox" name="nocheck" value="1"> %s</label>
	 <label for="anonymous">%s</label>
	 <input id="anonymous" name="anonymous" autocomplete="off" placeholder="anonymous@school.edu">
	 </details>`, tr("web_page_login_server"), tr("web_page_login_server_note"), tr("web_page_login_nocheck"), tr("web_page_login_anonymous"))
	return w.String()
}

// macNote is the device's Wi-Fi hardware address, which many school networks ask for to register a
// device that has no web browser to sign in with.
func macNote(w io.Writer) {
	if mac := wifi.MAC(); mac != "" {
		fmt.Fprintf(w, `<p class="note">%s</p>`, trf("web_page_mac_note_s", html.EscapeString(mac)))
	}
}

func selected(on bool) string {
	if on {
		return " selected"
	}
	return ""
}

func deviceName() string {
	if n := config.Get().Device.Name; n != "" {
		return n
	}
	return layout.DefaultName
}

// sameToken is whether a form's token is the page's, compared in the same time whatever it holds.
func sameToken(got, token string) bool {
	return subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}
