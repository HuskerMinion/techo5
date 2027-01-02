package setup

import (
	"fmt"
	"html"
	"net/http"
	"net/url"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The page's tabs. They follow the screen's own settings sections where they can, so what is learned on
// one is near where it is on the other, and split where a page with every setting on it needs more
// tabs than a screen does. Each is a plain link (?tab=), and only the tab asked for
// is drawn: no script, and a save comes back to the tab it was made on.
//
// There is no Display tab. What the screen shows is set on the screen, which is where it can be seen
// changing - except the clock's look, what a tap on it does, the themes, the dashboard and the slideshow,
// which a device far from its owner or on a wall still needs set from a phone, and which are on Screen.
//
// The tabs were seven, and two of them held half the page: Sound & Voice had sixteen sections, from the
// volume to the wake word scores, and Connections had the Wi-Fi, Bluetooth, eight sections of cameras
// and the tailnets. Voice and Cameras are tabs of their own now, Connections is Network, and General,
// with the place and the calendars' links from what was Weather & Calendar, is System.

// A tab is its id and the keys of its title and of the line under it in the rail, which are read in the
// page's language as the page is drawn (title, blurb).
type tab struct{ id, titleKey, blurbKey string }

var tabs = []tab{
	{"status", "web_tabs_status", "web_tabs_status_blurb"},
	{"alarms", "web_tabs_alarms", "web_tabs_alarms_blurb"},
	{"sound", "web_tabs_sound", "web_tabs_sound_blurb"},
	{"voice", "web_tabs_voice", "web_tabs_voice_blurb"},
	{"screen", "web_tabs_screen", "web_tabs_screen_blurb"},
	{"cameras", "web_tabs_cameras", "web_tabs_cameras_blurb"},
	{"network", "web_tabs_network", "web_tabs_network_blurb"},
	{"privacy", "web_tabs_privacy", "web_tabs_privacy_blurb"},
	{"system", "web_tabs_system", "web_tabs_system_blurb"},
}

// title is the tab's name, and blurb the line under it in the rail.
func (t tab) title() string { return tr(t.titleKey) }
func (t tab) blurb() string { return tr(t.blurbKey) }

// tabTitle is the name of the tab with this id, for a link to it.
func tabTitle(id string) string {
	for _, t := range tabs {
		if t.id == id {
			return t.title()
		}
	}
	return id
}

// shownTabs are the tabs this device has: Screen only where there is a screen, and Voice only where
// there are microphones (layout.HasMicrophone).
func shownTabs() []tab {
	out := make([]tab, 0, len(tabs))
	for _, t := range tabs {
		if t.id == "screen" && !hasScreen || t.id == "voice" && !layout.HasMicrophone() {
			continue
		}
		out = append(out, t)
	}
	return out
}

// movedTabs are the tabs before they were regrouped, and where what was on each is now, for a link or
// a bookmark made before: it opens where most of that tab went rather than on Status.
var movedTabs = map[string]string{
	"connections": "network", "general": "system", "photos": "screen", "weather": "system",
}

// defaultTab is where the page opens: what the device is connected to and running (status.go), with
// every other tab one tap from it. It was Alarms & Timers; a page that opens on a form says nothing of
// whether the device it belongs to is well.
const defaultTab = "status"

// tabOf is the tab a request names, or the default for none or one that is not a tab here.
func tabOf(id string) string {
	if to, ok := movedTabs[id]; ok {
		id = to
	}
	for _, t := range shownTabs() {
		if t.id == id {
			return id
		}
	}
	return defaultTab
}

// head starts every page: the document and its style, in the device's own colors. The five colors
// are the theme's; everything between them is mixed from them, so a Custom theme works as well.
func head(w http.ResponseWriter) {
	p := pageColors()
	c := p.Hex()
	scheme, ok, bad, upd := "dark", "#8bc34a", "#ff8a65", "#64b5f6"
	if p.Light() {
		scheme, ok, bad, upd = "light", "#3f7a1c", "#b3401e", "#1565c0"
	}
	fmt.Fprintf(w, `<!doctype html><html lang="%s"><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>%s</title>
<style>
 :root{--bg:%s;--accent:%s;--text:%s;--dim:%s;--line:%s;--ok:%s;--bad:%s;--upd:%s;color-scheme:%s;
  --field:color-mix(in srgb,var(--text) 6%%,var(--bg));--drawer:color-mix(in srgb,var(--text) 3%%,var(--bg));
  --dimtext:color-mix(in srgb,var(--dim) 70%%,var(--text));
  --edge:color-mix(in srgb,var(--text) 55%%,var(--bg));--tap:2.75rem}
 *{box-sizing:border-box}
 body{font:16px/1.5 system-ui,sans-serif;margin:0;background:var(--bg);color:var(--text)}
 .wrap{max-width:60rem;margin:0 auto;padding:1.5rem 1rem 3rem}
 h1{font-size:1.4rem;margin:0 0 .2rem} h2{font-size:1.2rem;margin:0 0 .8rem} p.sub{color:var(--dimtext);margin:0 0 1.2rem}
 fieldset{border:1px solid var(--line);border-radius:10px;margin:0 0 1rem;padding:1rem;min-width:0}
 fieldset,details{scroll-margin-top:4rem}
 fieldset:target,details:target{border-color:color-mix(in srgb,var(--accent) 60%%,var(--line))}
 legend{padding:0 .4rem;color:var(--accent)}
 h3{font-size:.85rem;margin:1.6rem 0 .6rem;color:var(--dimtext);text-transform:uppercase;letter-spacing:.06em} h2+h3{margin-top:.4rem}
 label{display:block;margin:.6rem 0 .2rem;color:var(--dimtext)}
 select,input,textarea{font:inherit;width:100%%;min-height:var(--tap);padding:.6rem .7rem;border-radius:8px;border:1px solid var(--edge);background:var(--field);color:inherit}
 input[type=checkbox],input[type=radio]{width:1.25rem;height:1.25rem;min-height:0;padding:0;margin-right:.4rem;accent-color:var(--accent);vertical-align:-.2rem}
 input[type=range],input[type=color]{min-height:0;padding:0}
 button{font:inherit;min-height:var(--tap);padding:.6rem 1.2rem;border:0;border-radius:999px;background:var(--accent);color:var(--bg);font-weight:600;cursor:pointer}
 :focus-visible{outline:2px solid var(--accent);outline-offset:2px}
 h4{font-size:1rem;margin:1rem 0 .4rem} code{overflow-wrap:anywhere}
 a{color:var(--accent)}
 .note{color:var(--dimtext);font-size:.9rem;max-width:65ch} .ok{color:var(--ok)} .bad{color:var(--bad)}
 .deckrow{display:grid;grid-template-columns:repeat(auto-fit,minmax(8.5rem,1fr));gap:.4rem;margin-bottom:.4rem} .deckrow>p{grid-column:1/-1}
 button.quiet{background:var(--field);color:var(--text);border:1px solid var(--edge);font-weight:500;padding:.5rem 1rem}
 button.danger{background:transparent;color:var(--bad);border:1px solid var(--bad)}
 .playing{color:var(--ok);display:flex;align-items:center;gap:.7rem;flex-wrap:wrap}
 .banner{border:1px solid color-mix(in srgb,var(--ok) 50%%,var(--bg));background:color-mix(in srgb,var(--ok) 10%%,var(--bg));border-radius:10px;padding:.5rem .8rem;margin:0 0 1rem}
 .body>.banner{margin-top:.9rem}
 .banner.bad{border-color:color-mix(in srgb,var(--bad) 50%%,var(--bg));background:color-mix(in srgb,var(--bad) 10%%,var(--bg))}
 .layout{display:grid;grid-template-columns:14rem minmax(0,1fr);gap:1.5rem;align-items:start}
 .layout>*{min-width:0}
 nav.rail{display:flex;flex-direction:column;gap:.25rem;position:sticky;top:1rem}
 nav.rail a{display:block;padding:.6rem .8rem;border-radius:10px;color:var(--text);text-decoration:none;border:1px solid transparent}
 nav.rail a small{display:block;color:var(--dimtext);font-size:.8rem;line-height:1.3}
 nav.rail a:hover{background:var(--field)}
 nav.rail a.on{background:var(--field);border-color:var(--line);color:var(--accent)}
 nav.rail{max-height:calc(100vh - 2rem);overflow-y:auto}
 nav.rail .toc{list-style:none;margin:.1rem 0 .4rem;padding:0 0 0 .8rem;border-left:1px solid var(--line);margin-left:.8rem}
 nav.rail .toc a{padding:.3rem .6rem;font-size:.88rem;color:var(--dimtext);line-height:1.3}
 nav.rail .toc a:hover{color:var(--text)}
 .also{margin:1rem 0} .also-devs{display:flex;flex-wrap:wrap;gap:.5rem 1.25rem} .also-devs label{display:flex;align-items:center;gap:.4rem;min-height:var(--tap)}
 .also-said ul{margin:.4rem 0 0;padding-left:1.2rem}
 table.devices{border-collapse:collapse;width:100%%} table.devices th,table.devices td{text-align:left;padding:.45rem .6rem;border-bottom:1px solid var(--line);vertical-align:middle}
 table.devices th small{display:block;font-weight:400;color:var(--dim)} table.devices td.diff{background:color-mix(in srgb,var(--accent) 18%%,var(--bg))} table.devices td.na{color:var(--dim)}
 .wrap:has(.cards),.wrap:has(.found){max-width:96rem} .cards .note,.found .note{max-width:none}
 .tabhead{display:flex;flex-direction:row-reverse;flex-wrap:wrap;justify-content:space-between;align-items:center;gap:.6rem 1.5rem;margin:0 0 .8rem}
 .tabhead h2{margin:0}
 form.find{display:flex;gap:.5rem;flex:0 1 24rem;min-width:0}
 form.find input{flex:1;min-width:0;-webkit-appearance:none;appearance:none} form.find button{flex:none}
 .vh{position:absolute;width:1px;height:1px;overflow:hidden;clip:rect(0 0 0 0);white-space:nowrap}
 .found .where{margin:0 0 .3rem}
 .cardbar{display:flex;gap:1.2rem;flex-wrap:wrap;margin:-.4rem 0 .8rem;font-size:.9rem}
 .cardbar a{display:inline-flex;align-items:center;min-height:var(--tap)}
 .cards{display:grid;grid-template-columns:minmax(0,1fr);column-gap:1rem;align-items:start}
 .cards>*{grid-column:1/-1;min-width:0}
 @media (min-width:72rem){
  .cards{grid-template-columns:repeat(2,minmax(0,1fr))}
  .cards>details.card:not([open]){grid-column:auto}
 }
 @media (max-width:44rem){
  .layout{grid-template-columns:minmax(0,1fr);gap:1rem}
  nav.rail{flex-direction:row;overflow-x:auto;position:sticky;top:0;z-index:1;background:var(--bg);padding:.3rem 0;border-bottom:1px solid var(--line);max-height:none}
  nav.rail a{white-space:nowrap;padding:.65rem .9rem}
  nav.rail a small,nav.rail .toc{display:none}
  .tabhead{flex-direction:column;align-items:stretch} form.find{flex:none;width:100%%}
 }
 details{border:1px solid var(--line);border-radius:10px;margin:0 0 .6rem;background:var(--drawer)}
 details>summary{list-style:none;cursor:pointer;padding:.7rem .9rem;display:flex;gap:.7rem;align-items:center;flex-wrap:wrap}
 details>summary::-webkit-details-marker{display:none}
 details>summary::after{content:"›";margin-left:auto;color:var(--dimtext)}
 details[open]>summary::after{transform:rotate(90deg)}
 details .body{padding:0 .9rem .9rem;border-top:1px solid var(--line)}
 details>:not(summary):not(.body){margin:0 .9rem .9rem}
 details.card{border-radius:12px;margin:0 0 1rem}
 details.card>summary{padding:.75rem 1rem;min-height:var(--tap);flex-wrap:nowrap;gap:.8rem;border-radius:12px}
 details.card>summary .ttl{font-weight:600;min-width:0;flex:0 1 auto}
 details.card>summary .sum{flex:1 1 0;min-width:0;color:var(--dimtext);font-size:.9rem;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
 details.card>summary::after{flex:none;font-size:1.2rem;line-height:1}
 details.card[open]>summary{border-bottom:1px solid var(--line);border-radius:12px 12px 0 0}
 details.card>.in{margin:0;padding:.9rem 1rem 1rem}
 details.card>.in>:first-child{margin-top:0} details.card>.in>:last-child{margin-bottom:0}
 .addons{border-top:1px solid var(--edge);margin:.4rem 0 .8rem}
 details.addon{border:0;border-bottom:1px solid var(--edge);border-radius:0;margin:0;background:transparent}
 details.addon>summary{padding:.55rem .2rem;min-height:var(--tap);flex-wrap:nowrap;gap:.7rem}
 details.addon>summary .dot{width:.6em;height:.6em;transform:none}
 details.addon>summary .ttl{font-weight:600;min-width:0;flex:0 1 auto}
 details.addon>summary .sum{flex:1 1 0;min-width:0;color:var(--dimtext);font-size:.9rem;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
 details.addon>summary .ver{flex:0 1 auto;min-width:0;color:var(--dimtext);font-size:.8rem;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
 details.addon[open]>summary .sum,details.addon[open]>summary .ver{display:none}
 details.addon>summary::after{flex:none;font-size:1.1rem;line-height:1}
 details.addon>.in{margin:0;padding:.2rem .2rem .9rem}
 details.addon>.in>:first-child{margin-top:0} details.addon>.in>:last-child{margin-bottom:0}
 @media (max-width:44rem){details.addon>summary .ver{display:none}}
 dialog.addon-dlg{max-width:32rem;width:calc(100%% - 2rem);padding:1rem 1.1rem;border-radius:12px;background:var(--bg);color:var(--text);border:1px solid var(--edge)}
 dialog.addon-dlg::backdrop{background:rgba(0,0,0,.55)}
 dialog.addon-dlg .addon-warn{margin:0} dialog.addon-dlg .addon-warn>:first-child{margin-top:0} dialog.addon-dlg .addon-warn>:last-child{margin-bottom:0}
 dialog.addon-dlg .btns{margin:.8rem 0 0}
 details.addon .btns{display:flex;flex-wrap:wrap;gap:.6rem;align-items:center}
 .when{font-weight:600;font-variant-numeric:tabular-nums;min-width:4.6rem}
 .what{flex:1;min-width:8rem}
 .where{color:var(--dimtext);font-size:.85rem}
 .chip{font-size:.72rem;letter-spacing:.04em;text-transform:uppercase;padding:.1rem .5rem;border-radius:999px;border:1px solid var(--line);color:var(--dimtext)}
 .chip.rem{color:var(--accent);border-color:color-mix(in srgb,var(--accent) 45%%,var(--bg))}
 .chip.tim{color:var(--ok);border-color:color-mix(in srgb,var(--ok) 45%%,var(--bg))}
 .off{opacity:.75}
 .row{display:flex;gap:.6rem;flex-wrap:wrap;align-items:flex-end}
 .row>*{flex:1;min-width:7rem}
 .days{display:flex;gap:.3rem;flex-wrap:wrap;margin:.2rem 0}
 .days label,.kinds label{margin:0;display:flex;align-items:center;min-height:var(--tap);padding:.55rem .8rem;border:1px solid var(--edge);border-radius:999px;color:var(--text);font-size:.9rem}
 .kinds{display:flex;gap:.4rem;flex-wrap:wrap}
 form:has(input[name=kind]:not([value=alarm]):checked) .alarmonly{display:none}
 form:has(select[name=mode] option[value=""]:checked) .directonly{display:none}
 form:has(input[name=spotify]:not(:checked)) .spotifyonly{display:none}
 form:has(select[name=slideshow] option:not([value=screensaver]):checked) .saveronly{display:none}
 form:has(input[name=stylecycle]:not(:checked)) .cycleonly{display:none}
 form:has(select[name=clockstyle] option:not(.world):checked) .worldonly{display:none}
 form:has(input[name=mode][value=dhcp]:checked) .fixedonly{display:none}
 form:has(input[name=mode][value=none]:checked) .theseonly,form:has(input[name=mode][value=all]:checked) .theseonly{display:none}
 .btns{display:flex;gap:.5rem;flex-wrap:wrap;margin-top:.8rem;align-items:center}
 .btns form{display:inline}
 .st{display:flex;gap:.7rem;align-items:baseline;margin:.5rem 0} .st:first-of-type{margin-top:0} .st:last-of-type{margin-bottom:0}
 .dot{flex:none;width:.65rem;height:.65rem;border-radius:50%%;background:var(--dim);transform:translateY(.05rem)}
 .dot.ok{background:var(--ok)} .dot.bad{background:var(--bad)} .dot.upd{background:var(--upd)}details.addon>summary .tags{flex:none;white-space:nowrap}details.addon>summary .tag{font-size:.8em;color:var(--dim);border:1px solid var(--line);border-radius:.6em;padding:0 .4em;margin-left:.3em}
 .top{display:flex;justify-content:space-between;align-items:flex-start;gap:1rem} .top form{flex:none}
 span.busy{margin-left:.6rem} button:disabled{opacity:.6;cursor:default}
 label.show{margin:.3rem 0 0} label.show[hidden]{display:none} p.secret{margin:.2rem 0 .6rem} p.secret label{margin:0}
 .picker{border:1px solid var(--line);border-radius:10px;padding:.8rem 1rem;margin:.8rem 0;background:var(--drawer)}
 ul.folders{list-style:none;padding:0;margin:.6rem 0 0;display:flex;flex-direction:column;gap:.2rem}
 ul.folders a{display:block;padding:.45rem .6rem;border-radius:8px;text-decoration:none}
 ul.folders a:hover{background:var(--field)}
 .checks{display:flex;flex-wrap:wrap;gap:.3rem 1.2rem;margin:.4rem 0 .8rem}
 .checks label{display:flex;align-items:center;margin:0;min-height:var(--tap);color:var(--text)}
 .swipe-list{list-style:none;padding:0;margin:.4rem 0 .6rem;border:1px solid var(--line);border-radius:10px;background:var(--drawer)}
 .swipe-row{display:flex;align-items:center;justify-content:space-between;gap:.6rem;padding:.25rem .6rem;border-bottom:1px solid var(--line)}
 .swipe-row:last-child{border-bottom:0}
 .swipe-row label{display:flex;align-items:center;margin:0;flex:1;min-width:0;min-height:var(--tap);color:var(--text)}
 .swipe-move{display:flex;gap:.35rem;flex:none}
 .swipe-move button{min-width:var(--tap);padding:.4rem .75rem}
</style>`, htmlLang(), html.EscapeString(tr("web_page_title")), c[0], c[1], c[2], c[3], c[4], ok, bad, upd, scheme)
}

// nav is the tabs, the one being shown marked, with its sections listed under it (toc).
func nav(w http.ResponseWriter, on string, cards []card) {
	fmt.Fprint(w, `<nav class="rail">`)
	for _, t := range shownTabs() {
		cls := ""
		if t.id == on {
			cls = ` class="on" aria-current="page"`
		}
		fmt.Fprintf(w, `<a href="/setup?tab=%s"%s>%s<small>%s</small></a>`,
			t.id, cls, html.EscapeString(t.title()), html.EscapeString(t.blurb()))
		if t.id == on {
			toc(w, t.id, cards)
		}
	}
	fmt.Fprint(w, `</nav>`)
}

// tabFor is the tab each form lives on, by what the form saves. It is the one place that says so: a
// form names only what it saves, and a save comes back to the tab found here, so a section is moved
// to another tab by its line here and its call in settingsPage. The names with no form of their own
// through /setup/save are sections: the ones whose own pages send the browser back (the sounds'
// uploads, the settings file, sharing, the takes, the history, the remote key), and the ones several
// forms share (sectionFor).
var tabFor = map[string]string{
	"speaker": "sound", "stations": "sound", "music": "sound", "streaming": "sound", "bluetooth": "sound",
	"sound-play": "sound", "sound-remove": "sound", "sounds": "sound",

	"brain": "voice", "replyplayer": "voice", "realtime": "voice", "listening": "voice",
	"house": "voice", "house-add": "voice", "house-send": "voice", "house-cancel": "voice", "house-decline": "voice", "house-join": "voice", "house-join-stop": "voice",
	"phonebook": "voice", "wakecall": "voice", "wakeword-remove": "voice", "wakeword-remove-stock": "voice", "wakeword-restore": "voice",
	"wakewords": "voice", "takes": "voice", "history": "voice", "wakeclips": "voice", "wakeclips-test": "voice", "wakeclips-trust": "voice", "wakeclips-keep": "voice", "scores": "voice",

	"alarm_add": "alarms", "alarm_edit": "alarms", "alarm_prefs": "alarms",
	"timer_cancel": "alarms", "snoozes_cancel": "alarms", "haalarms": "alarms",

	"screen": "screen", "drawer": "screen", "photosource": "screen", "photosource-pick": "screen",
	"photosource-add": "screen", "photosource-remove": "screen",
	"photosource-unhide": "screen", "photosource-unhide-all": "screen",
	"themes": "screen", "theme-colors": "screen", "font-remove": "screen", "fonts": "screen",
	"dashpanel": "screen", "dashboard": "screen", "calendar-look": "screen", "todo": "screen",
	"immich": "screen", "immich-album": "screen", "immich-show": "screen", "immich-forget": "screen",
	"photos-remove": "screen", "photos": "screen", "video": "screen",
	"deckobs": "screen", "deckgrid": "screen", "deckpage": "screen", "deckpc": "screen", "deck": "screen",

	"reolink": "cameras", "doorbell": "cameras", "doorbell-chime": "cameras", "hacameras": "cameras",
	"go2rtc": "cameras", "cameralist": "cameras", "camerabuttons": "cameras", "talkback": "cameras",
	"camstream": "cameras",

	"wifi": "network", "forget": "network", "address": "network", "adopt": "network", "haaccess": "network", "timeserver": "network",
	"tailscale": "network", "tailnetonly": "network", "netbird": "network", "wallclock": "network", "zigbee": "network", "ownca": "network", "ownca-remove": "network",
	"webtls": "network", "webtls-remove": "network", "webtls-on": "network", "webtls-off": "network",

	"now": "status", "resources": "status", "switchedon": "status", "diagnostics": "status",

	"lock": "privacy", "screenpage": "privacy", "screenkey": "privacy", "baby": "privacy", "babylink": "privacy", "babylight": "privacy", "remote": "privacy", "thispage": "privacy",

	"name": "system", "place": "system", "timezone": "system", "calendars": "system", "calendar": "system", "calendar-remove": "system",
	"updates": "system", "update-install": "system", "update-check": "system", "update-auto": "system", "update-source": "system",
	"storage": "system", "fsck-next": "system", "fsck-cancel": "system", "fsck-reboot": "system",
	"addons": "system", "addon-install": "system", "addon-update": "system", "addon-start": "system",
	"addon-stop": "system", "addon-release": "system", "addon-remove": "system", "addon-check": "system", "addon-settings": "system", "addon-cameras": "system", "addon-listen": "system", "addon-talk": "system", "addon-library": "system",
	"addon-sound": "system", "addon-sound-delete": "system",
	"addon-own-look": "system", "addon-own-install": "system", "addon-own-forget": "system", "addon-own-check": "system",
	"libraries": "system", "library-add": "system", "library-edit": "system", "library-remove": "system", "library-clear": "system", "library-limit": "system",
	"ringwait": "system", "settingsfile": "system", "share": "system", "devices": "system", "giftreset": "system",
}

// formTab is the tab a form is on here: its tabFor, except on a device with no microphones, which has no
// Voice tab and keeps the one form of it it has, the house word, on Sound (settingsPage).
func formTab(what string) string {
	t := tabFor[what]
	if t == "voice" && !layout.HasMicrophone() {
		t = "sound"
	}
	return tabOf(t)
}

// hidden is the fields every form carries: the session it came from and what it saves. Where the
// save comes back to is not the form's to say (tabFor).
func hidden(w http.ResponseWriter, token, what string) {
	fmt.Fprintf(w, `<input type="hidden" name="token" value="%s"><input type="hidden" name="what" value="%s">`,
		html.EscapeString(token), html.EscapeString(what))
}

// back is where a save sends the browser: the tab the form it came from lives on, with what happened,
// and down the page at the section it was made in (section.go), where it is said. Something that is
// not a form here comes back to the tab the page opens on. A rename comes back to the top: the device
// is restarting, and that is said above everything.
func back(what, key, value string) string {
	q := url.Values{"tab": {formTab(what)}}
	if key != "" {
		q.Set(key, value)
	}
	section := sectionNamed(sectionOf(what))
	if section == "" || key == "renamed" {
		return "/setup?" + q.Encode()
	}
	if key != "" {
		q.Set("at", section)
	} else {
		q.Set("open", section) // nothing to say, but the card it came from is opened all the same
	}
	return "/setup?" + q.Encode() + "#sec-" + section
}

// backAddon adds the add-on's id to a redirect from an Add-ons form so the page reopens that row
// (addons.go). Anything that is not a valid add-on id leaves the redirect alone.
func backAddon(to, id string) string {
	id = validAddonRowID(id)
	if id == "" {
		return to
	}
	u, err := url.Parse(to)
	if err != nil {
		return to
	}
	q := u.Query()
	q.Set("addon", id)
	u.RawQuery = q.Encode()
	return u.String()
}
