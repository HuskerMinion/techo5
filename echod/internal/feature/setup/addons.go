package setup

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/internal/feature/diag"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// The Add-ons card: what the catalog offers this device, what is installed, and what was put on it by
// hand (feature/addons). It is a manager, not a setting: nothing here is a choice the device keeps
// beyond which add-ons are installed and whether each is on.
//
// Installing is only possible here, behind the page's own let-in, never from Home Assistant, a voice
// command or the screen, so the warning below is always read first, and its box ticked, for every
// install whether or not the add-on is in the catalog. An update that asks for more than the version
// before (a new port, root) asks again. An add-on that is not in the catalog is installed here too,
// from an entry of the owner's own (addons_own.go).

func init() {
	findKeywords["addons"] = []string{"addon", "addons", "add-on", "plugin", "plex", "extension", "rc.local"}
	saves["addon-install"] = saveAddonInstall
	saves["addon-update"] = saveAddonUpdate
	saves["addon-start"] = saveAddonStart
	saves["addon-stop"] = saveAddonStop
	saves["addon-release"] = saveAddonRelease
	saves["addon-remove"] = saveAddonRemove
	saves["addon-check"] = saveAddonCheck
	saves["addon-settings"] = saveAddonSettings
}

// addonWarning is the warning every install shows, word for word as it was agreed
// (TECHO5-ADDONS-PLAN.md), and what a hand-installed add-on is listed under, without the box.
func addonWarning() string { return `<p>` + tr("web_addons_warning") + `</p>` }

// addonsBox is the box under the warning, naming the add-on and its author.
func addonsBox(name, author string) string {
	return `<p><label><input type="checkbox" name="understood" value="yes" required>
	 ` + trf("web_addons_box_s_s", html.EscapeString(name), html.EscapeString(author)) + `</label></p>`
}

// addonsAsk is what a version asks of the device, as the card lists it before an install: with the
// extra files this device's build brings, so the owner sees everything that is downloaded.
func addonsAsk(w http.ResponseWriter, v catalog.Version, files []catalog.File, asRoot bool) {
	fmt.Fprint(w, `<ul class="note" style="margin:.3rem 0">`)
	if len(v.Ports) == 0 {
		fmt.Fprintf(w, `<li>%s</li>`, tr("web_addons_ports_none"))
	} else {
		var ps []string
		for _, p := range v.Ports {
			ps = append(ps, html.EscapeString(p.String()+" ("+p.Why+")"))
		}
		fmt.Fprintf(w, `<li>%s</li>`, trf("web_addons_ports_s", strings.Join(ps, ", ")))
	}
	if asRoot {
		if v.Root {
			fmt.Fprintf(w, `<li><strong>%s</strong></li>`, tr("web_addons_runs_as_root"))
		} else {
			fmt.Fprintf(w, `<li><strong>%s</strong></li>`, tr("web_addons_runs_as_root_here"))
		}
	} else {
		fmt.Fprintf(w, `<li>%s</li>`, tr("web_addons_runs_as_user"))
	}
	if len(files) > 0 {
		var fs []string
		for _, f := range files {
			fs = append(fs, "<code>"+html.EscapeString(f.Name)+"</code> ("+fileSize(f.Size)+")")
		}
		fmt.Fprintf(w, `<li>%s</li>`, trf("web_addons_downloads_s", strings.Join(fs, ", ")))
	}
	addonsCapabilities(w, v)
	fmt.Fprintf(w, `<li>%s</li></ul>`, trf("web_addons_uses_d_d", v.MemoryMB+v.TmpMB, v.DiskMB))
}

// capabilityLines are the keys of what each capability of the add-on API says on the consent screen,
// word for word: what the daemon lets an add-on with it do, and nothing it does not. The words are in
// the screen's catalogs (lib/locale, web_addon_cap_ and the capability), so the consent screen is in
// the page's language; the %s in two is the list of what the add-on declares, as its catalog entry
// pins it, and is never translated. Each capability has a line; a test holds every one of
// pkg/addonapi's to having one, and its key to having English words. A new capability is a line here
// and its English in lib/locale/text.go.
var capabilityLines = map[string]string{
	addonapi.CapCommands:         "web_addon_cap_commands",
	addonapi.CapAssistant:        "web_addon_cap_assistant",
	addonapi.CapEvents:           "web_addon_cap_events",
	addonapi.CapSpeak:            "web_addon_cap_speak",
	addonapi.CapSound:            "web_addon_cap_sound",
	addonapi.CapSoundTone:        "web_addon_cap_sound_tone",
	addonapi.CapVolumeSet:        "web_addon_cap_volume_set",
	addonapi.CapButtonsClaim:     "web_addon_cap_buttons_claim",
	addonapi.CapTimers:           "web_addon_cap_timers",
	addonapi.CapKeepAwake:        "web_addon_cap_keepawake",
	addonapi.CapSettings:         "web_addon_cap_settings",
	addonapi.CapEntities:         "web_addon_cap_entities",
	addonapi.CapMedia:            "web_addon_cap_media",
	addonapi.CapRadioControl:     "web_addon_cap_radio_control",
	addonapi.CapAudioPlay:        "web_addon_cap_audio_play",
	addonapi.CapNowPlaying:       "web_addon_cap_nowplaying",
	addonapi.CapScreen:           "web_addon_cap_screen",
	addonapi.CapScreenHold:       "web_addon_cap_screen_hold",
	addonapi.CapScreenFull:       "web_addon_cap_screen_full",
	addonapi.CapScreenFace:       "web_addon_cap_screen_face",
	addonapi.CapScreenStandIn:    "web_addon_cap_screen_standin",
	addonapi.CapPanel:            "web_addon_cap_panel",
	addonapi.CapVideoStream:      "web_addon_cap_video_stream",
	addonapi.CapTurnStyle:        "web_addon_cap_turn_style",
	addonapi.CapScreenSkin:       "web_addon_cap_screen_skin",
	addonapi.CapVoiceEvents:      "web_addon_cap_voice_events",
	addonapi.CapVoiceTranscripts: "web_addon_cap_voice_transcripts",
	addonapi.CapAnswerEntities:   "web_addon_cap_answer_entities",
	addonapi.CapAnswerControl:    "web_addon_cap_answer_control",
	addonapi.CapMicListen:        "web_addon_cap_mic_listen",
	addonapi.CapWakeDetect:       "web_addon_cap_wake_detect",
	addonapi.CapHARead:           "web_addon_cap_ha_read",
	addonapi.CapHACall:           "web_addon_cap_ha_call",
	addonapi.CapLibraryRead:      "web_addon_cap_library_read",
	addonapi.CapButtons:          "web_addon_cap_buttons",
	addonapi.CapDeviceState:      "web_addon_cap_device_state",
	addonapi.CapAlarmsRead:       "web_addon_cap_alarms_read",
	addonapi.CapWeatherRead:      "web_addon_cap_weather_read",
	addonapi.CapCalendarRead:     "web_addon_cap_calendar_read",
	addonapi.CapSoundUpload:      "web_addon_cap_sound_upload",
}

// boldCapabilities are the capabilities whose line is in bold, as running as root is: what they let an
// add-on have reaches past the device (the words said to it, and the rest of the home through Home
// Assistant, or the AI service the assistant uses) or locks the device's screen, and the owner should not pass over it.
var boldCapabilities = []string{addonapi.CapScreenHold, addonapi.CapPanel, addonapi.CapVoiceTranscripts, addonapi.CapAnswerEntities, addonapi.CapAnswerControl, addonapi.CapMicListen, addonapi.CapWakeDetect, addonapi.CapHARead, addonapi.CapHACall,
	addonapi.CapLibraryRead, addonapi.CapAssistant}

// capabilityLine is a capability's line, for a version that lists commands and entities as given.
func capabilityLine(c string, v catalog.Version) string {
	key, ok := capabilityLines[c]
	if !ok {
		return ""
	}
	line := tr(key)
	switch c {
	case addonapi.CapCommands:
		return fmt.Sprintf(line, strings.ReplaceAll(strings.Join(v.Commands, ", "), "_", " "))
	case addonapi.CapAssistant:
		return fmt.Sprintf(line, strings.ReplaceAll(strings.Join(v.Assistant.Names(), ", "), "_", " "))
	case addonapi.CapEntities:
		return fmt.Sprintf(line, strings.Join(v.Entities, ", "))
	case addonapi.CapHARead:
		var words []string
		for _, r := range v.HARead {
			if entity, attribute, ok := strings.Cut(r, ":"); ok {
				r = entity + " (its " + attribute + ")"
			}
			words = append(words, r)
		}
		return fmt.Sprintf(line, strings.Join(words, ", "))
	case addonapi.CapHACall:
		return fmt.Sprintf(line, strings.Join(v.HACall, ", "))
	case addonapi.CapLibraryRead:
		var uses []string
		for _, u := range v.Libraries {
			uses = append(uses, addonapi.StripHidden(u.For))
		}
		return fmt.Sprintf(line, strings.Join(uses, "; "))
	}
	return line
}

// moreAsks are the words catalog.Asks.More starts each other thing it asks for with, in English, and
// the key of those words on the card, with what follows them (a port, a file's name, a command, an
// entity id) as its argument, never translated. Root has nothing after it.
var moreAsks = []struct{ prefix, key string }{
	{"port ", "web_addons_more_port_s"},
	{"the extra file ", "web_addons_more_extra_file_s"},
	{"a changed ", "web_addons_more_changed_file_s"},
	{"the command ", "web_addons_more_command_s"},
	{"the entity ", "web_addons_more_entity_s"},
	{"the Home Assistant action ", "web_addons_more_ha_action_s"},
	{"a library folder for ", "web_addons_more_library_s"},
	{"the assistant running ", "web_addons_more_assistant_s"},
	{"what it sends out: ", "web_addons_more_sends_s"},
}

// moreWords is what an update asks for beyond the version installed, as the card says it: a new
// capability of the add-on API as its consent line says it (the commands and entities it adds are
// named on their own), anything else as catalog.Asks.More words it, in the page's language when it
// is one of the things that says, and as it is when not.
func moreWords(more []string) []string {
	out := make([]string, 0, len(more))
	for _, m := range more {
		c, ok := strings.CutPrefix(m, "the ")
		c, isCap := strings.CutSuffix(c, " capability")
		key, known := capabilityLines[c]
		if !ok || !isCap || !known {
			out = append(out, moreAsk(m))
			continue
		}
		// Only a line that names a list (commands, entities, reads, actions) is cut at its colon, and
		// its full stop dropped: the transcripts' line has a colon that is part of what it says.
		line := tr(key)
		if strings.Contains(locale.Text("en", key), "%s") {
			if i := strings.IndexAny(line, ":："); i >= 0 {
				line = line[:i]
			}
		}
		out = append(out, strings.TrimRight(strings.TrimSpace(line), ".。"))
	}
	return out
}

// moreAsk is one thing catalog.Asks.More asks for that is not a capability, in the page's language.
func moreAsk(m string) string {
	if m == "to run as root" {
		return tr("web_addons_more_root")
	}
	if rest, ok := strings.CutPrefix(m, "reading "); ok {
		if what, ok := strings.CutSuffix(rest, " from Home Assistant"); ok && what != "" {
			return trf("web_addons_more_ha_read_s", what)
		}
	}
	for _, a := range moreAsks {
		if rest, ok := strings.CutPrefix(m, a.prefix); ok && rest != "" {
			return trf(a.key, rest)
		}
	}
	return m
}

// addonsCapabilities is a line for each capability of the add-on API the version uses, in the order
// pkg/addonapi lists them.
func addonsCapabilities(w http.ResponseWriter, v catalog.Version) {
	for _, c := range addonapi.Capabilities {
		if !slices.Contains(v.Capabilities, c) {
			continue
		}
		line := html.EscapeString(capabilityLine(c, v))
		if slices.Contains(boldCapabilities, c) {
			line = "<strong>" + line + "</strong>"
		}
		fmt.Fprintf(w, `<li>%s</li>`, line)
		// What the assistant's commands send out and to whom, as the author wrote it and the catalog's
		// review checked it.
		if c == addonapi.CapAssistant && v.Assistant != nil {
			fmt.Fprintf(w, `<li><strong>%s</strong></li>`, trf("web_addon_assistant_sends_s", html.EscapeString(addonapi.StripHidden(v.Assistant.Sends))))
		}
	}
}

// fileSize is a download's size as the card says it: in MB from one up, in kB below.
func fileSize(n int64) string {
	if n >= 1<<20 {
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%d kB", max((n+1023)>>10, 1))
}

var (
	addonsInstalledList = func(f *addons.Feature) []addons.Status { return f.Installed() }
	addonBanned         = func(id string) (time.Time, bool) { return addonhost.Get().Banned(id) }
)

// validAddonRowID keeps only an id that could name an add-on row on the Add-ons card; anything
// else becomes "" so query values are never trusted or echoed.
func validAddonRowID(id string) string {
	if catalog.ValidID(id) {
		return id
	}
	return ""
}

func addonsSection(w http.ResponseWriter, token string) {
	f := addons.Get()
	if !addons.Supported() {
		sectionOpen(w, "addons", tr("web_addons_title"), tr("web_addons_not_on_fire_os"))
		fmt.Fprintf(w, `<p class="note" style="margin:0">%s</p>`, tr("web_addons_fire_os_why"))
		sectionClose(w)
		return
	}
	installed := addonsInstalledList(f)
	available := f.Available()
	free := 0
	for _, l := range available {
		if !l.Installed && l.Runs {
			free++
		}
	}
	summary := []string{trf(plural(len(installed), "web_addons_d_installed", "web_addons_d_installed_many"), len(installed))}
	if free > 0 {
		summary = append(summary, trf(plural(free, "web_addons_d_more_available", "web_addons_d_more_available_many"), free))
	}
	sectionOpen(w, "addons", tr("web_addons_title"), summary...)
	fmt.Fprintf(w, `<p class="note" style="margin-top:0">%s</p>`, tr("web_addons_intro"))
	if note := addonsPanelNote(len(installed), free); note != "" {
		fmt.Fprintf(w, `<p class="note" style="margin-top:0">%s</p>`, note)
	}

	if j, on := f.Busy(); on {
		key := addonsBusyWords[j.What]
		if key == "" {
			key = "web_addons_busy_working_on_s"
		}
		fmt.Fprintf(w, `<div class="banner">%s`, trf(key, `<strong>`+html.EscapeString(j.ID)+` `+html.EscapeString(j.Version)+`</strong>`))
		if j.What == "downloading" {
			fmt.Fprintf(w, `: %d%%`, int(j.At*100))
		}
		if j.What == "trying" {
			fmt.Fprintf(w, `: %s`, tr("web_addons_busy_trying_why"))
		}
		fmt.Fprint(w, `.</div><script>setTimeout(()=>location.reload(),3000)</script>`)
	} else if p := f.LastProblem(); p != "" {
		fmt.Fprintf(w, `<div class="banner bad">%s</div>`, trf("web_addons_last_change_failed_s", html.EscapeString(strings.TrimPrefix(p, "addons: "))))
	}

	addonsInstalled(w, token, f, installed)
	addonsAvailable(w, token, available)
	addonsOwn(w, token, f)
	addonsFound(w, f)
	addonsCatalogLine(w, token, f)
	sectionClose(w)
}

// addonsBusyWords are the keys of what the banner says the add-ons are busy with, by what they are
// doing; the %s in each is the add-on and its version.
var addonsBusyWords = map[string]string{
	"checking":    "web_addons_busy_checking_s",
	"downloading": "web_addons_busy_downloading_s",
	"installing":  "web_addons_busy_installing_s",
	"switching":   "web_addons_busy_switching_s",
	"trying":      "web_addons_busy_trying_s",
	"removing":    "web_addons_busy_removing_s",
}

// addonStates are the keys of an installed add-on's state as the card says it, by feature/addons'
// state: a state with none is shown as it is.
var addonStates = map[string]string{
	addons.StateRunning:    "web_addons_state_running",
	addons.StateStarting:   "web_addons_state_starting",
	addons.StateRestarting: "web_addons_state_restarting",
	addons.StateStopped:    "web_addons_state_stopped",
	addons.StateGaveUp:     "web_addons_state_gave_up",
	addons.StateNoMemory:   "web_addons_state_no_memory",
	addons.StateFailed:     "web_addons_state_failed",
	addons.StateTooBig:     "web_addons_state_too_big",
}

// addonStateWord is the translated short word for an installed add-on's state.
func addonStateWord(state string) string {
	if key, ok := addonStates[state]; ok {
		return tr(key)
	}
	return capital(state)
}

// addonRowStatus picks the status dot class suffix ("bad", "upd", "ok", or "" for gray), the
// short word beside it, and the row's sort rank (0 red, 1 blue, 2 the rest).
// Red wins over blue, blue wins over green.
func addonRowStatus(s addons.Status, banned bool) (dot, word string, rank int) {
	switch s.State {
	case addons.StateGaveUp, addons.StateFailed, addons.StateNoMemory, addons.StateTooBig:
		return "bad", addonStateWord(s.State), 0
	}
	switch {
	case s.Withdrawn != "":
		return "bad", tr("web_addons_row_withdrawn"), 0
	case banned:
		return "bad", tr("web_addons_row_banned"), 0
	case s.Firewall != "":
		return "bad", tr("web_addons_row_firewall"), 0
	case s.Problem != "" && s.State == addons.StateRunning:
		return "bad", tr("web_addons_row_problem"), 0
	case s.Problem != "":
		word = addonStateWord(s.State)
		if word == "" {
			word = tr("web_addons_state_failed")
		}
		return "bad", word, 0
	case s.State == addons.StateRunning && s.WritesKnown && s.WritesMuch:
		// More than TECHO5 itself writes: it wears the storage (addonWrites).
		return "bad", tr("web_addons_row_writes"), 0
	case s.Update != nil:
		return "upd", trf("web_addons_row_update_s", s.Update.Version), 1
	case s.State == addons.StateRunning:
		return "ok", addonStateWord(addons.StateRunning), 2
	default:
		return "", addonStateWord(s.State), 2
	}
}

type installedAddonRow struct {
	status      addons.Status
	bannedUntil time.Time
	banned      bool
	dot         string
	word        string
	rank        int
}

// addonsInstalled is each installed add-on, drawn as a collapsed row with a status dot and short
// word; opening a row shows whether it runs, Start or Stop, its log, Update when the catalog has a
// newer version, settings, libraries, Remove, and its own page if it has one. Rows with a problem
// come first, then those with an update, then the rest in their existing order.
func addonsInstalled(w http.ResponseWriter, token string, f *addons.Feature, installed []addons.Status) {
	if len(installed) == 0 {
		return
	}
	rows := make([]installedAddonRow, len(installed))
	for i, s := range installed {
		until, banned := addonBanned(s.ID)
		dot, word, rank := addonRowStatus(s, banned)
		rows[i] = installedAddonRow{
			status:      s,
			bannedUntil: until,
			banned:      banned,
			dot:         dot,
			word:        word,
			rank:        rank,
		}
	}
	slices.SortStableFunc(rows, func(a, b installedAddonRow) int {
		return a.rank - b.rank
	})
	openID := openAddonOf(w)
	fmt.Fprintf(w, `<h3>%s</h3><div class="addons">`, tr("web_addons_installed"))
	for _, row := range rows {
		s := row.status
		verBy := trf("web_addons_version_by_s_s", html.EscapeString(s.Version), html.EscapeString(s.Author))
		dotCls := "dot"
		if row.dot != "" {
			dotCls += " " + row.dot
		}
		open := ""
		if openID != "" && s.ID == openID {
			open = " open"
		}
		wordEsc := html.EscapeString(row.word)
		fmt.Fprintf(w, `<details class="addon" name="addon" id="addon-%s"%s><summary><span class="%s" role="img" aria-label="%s" title="%s"></span><span class="ttl">%s</span><span class="sum">%s</span>%s<span class="ver">%s</span></summary><div class="in">`,
			html.EscapeString(s.ID), open, dotCls, wordEsc, wordEsc, html.EscapeString(s.Name), wordEsc,
			addonRowTags(s, addonhost.Get()), verBy)
		fmt.Fprintf(w, `<p class="note" style="margin:.2rem 0">%s</p>`, verBy)
		state := addonStateWord(s.State)
		if !s.Enabled && s.State == addons.StateStopped {
			state = tr("web_addons_state_stopped_until_start")
		}
		cls := ""
		switch s.State {
		case addons.StateRunning:
			cls = ` class="ok"`
		case addons.StateGaveUp, addons.StateFailed, addons.StateNoMemory, addons.StateTooBig:
			cls = ` class="bad"`
		}
		fmt.Fprintf(w, `<p style="margin:.2rem 0"><span%s>%s</span>`, cls, html.EscapeString(state))
		if s.Problem != "" {
			fmt.Fprintf(w, `: %s`, html.EscapeString(s.Problem))
		}
		fmt.Fprint(w, `.`)
		if s.AsRoot {
			fmt.Fprintf(w, ` <strong>%s</strong>`, tr("web_addons_runs_as_root_short"))
		}
		if page := s.Page; page != "" && s.State == addons.StateRunning {
			link := strings.ReplaceAll(page, "{device}", ownAddress())
			fmt.Fprintf(w, ` <a href="%s" data-addon-page="%s">%s</a>.`, html.EscapeString(link), html.EscapeString(page), tr("web_addons_its_page"))
		}
		fmt.Fprint(w, `</p>`)
		if s.State == addons.StateRunning && s.WritesKnown {
			addonWrites(w, s)
		}
		if s.Firewall != "" {
			fmt.Fprintf(w, `<p class="note bad">%s</p>`, trf("web_addons_firewall_s", html.EscapeString(s.Firewall)))
		}
		addonTranscribing(w, s.ID, addonhost.Get())
		addonHoldingNote(w, s.ID, addonhost.Get())
		addonOwnRow(w, token, s)
		if row.banned {
			fmt.Fprintf(w, `<p class="note bad">%s</p>`, trf("web_addons_banned_until_s", html.EscapeString(row.bannedUntil.Local().Format("15:04:05"))))
		}
		if s.Withdrawn != "" {
			fmt.Fprintf(w, `<div class="banner bad">%s</div>`, trf("web_addons_withdrawn_s", html.EscapeString(s.Withdrawn)))
		}
		if s.RolledBack != "" {
			fmt.Fprintf(w, `<p class="note">%s</p>`, trf("web_addons_rolled_back_s_s", html.EscapeString(s.RolledBack), html.EscapeString(s.Version)))
		}

		fmt.Fprint(w, `<div class="deckrow">`)
		do := "addon-stop"
		label := tr("web_stop")
		if !s.Enabled || s.State == addons.StateGaveUp || s.State == addons.StateNoMemory || s.State == addons.StateFailed || s.State == addons.StateTooBig {
			do, label = "addon-start", tr("web_addons_start")
		}
		fmt.Fprint(w, `<form method="post" action="/setup/save">`)
		hidden(w, token, do)
		fmt.Fprintf(w, `<input type="hidden" name="id" value="%s"><button type="submit" class="quiet">%s</button></form>`,
			html.EscapeString(s.ID), label)
		addonReleaseForm(w, token, s.ID, addonhost.Get())
		fmt.Fprint(w, `</div>`)

		if u := s.Update; u != nil {
			fmt.Fprintf(w, `<form method="post" action="/setup/save"%s>`, busy(busyInstall))
			hidden(w, token, "addon-update")
			fmt.Fprintf(w, `<input type="hidden" name="id" value="%s"><input type="hidden" name="shown" value="%s">`,
				html.EscapeString(s.ID), html.EscapeString(u.Shown))
			fmt.Fprintf(w, `<p style="margin:.6rem 0 .2rem">%s`, trf("web_addons_update_ready_s", html.EscapeString(u.Version)))
			switch {
			case u.Problem != "":
				fmt.Fprintf(w, ` %s</p></form>`, trf("web_addons_update_cannot_install_s", html.EscapeString(u.Problem)))
			case len(u.More) > 0:
				fmt.Fprintf(w, ` %s</p>`, trf("web_addons_update_asks_more_s", html.EscapeString(strings.Join(moreWords(u.More), "; "))))
				addonOwnUpdate(w, s)
				fmt.Fprint(w, `<div class="banner bad">`+addonWarningFor(s.Own)+addonsBox(s.Name, s.Author)+`</div>`)
				fmt.Fprintf(w, `<p><button type="submit">%s</button></p></form>`, tr("web_addons_update"))
			default:
				fmt.Fprintf(w, ` %s</p>`, tr("web_addons_update_asks_nothing_more"))
				addonOwnUpdate(w, s)
				fmt.Fprintf(w, `<p><button type="submit">%s</button></p></form>`, tr("web_addons_update"))
			}
		}

		addonSettings(w, token, s)
		addonSounds(w, token, s.ID)
		addonLibraries(w, token, s)

		if lines := f.Tail(s.ID, 20); len(lines) > 0 {
			r := diag.Redactor()
			fmt.Fprintf(w, `<details><summary class="note">%s</summary><pre style="white-space:pre-wrap;font-size:.8rem">`, tr("web_addons_its_log"))
			for _, l := range lines {
				fmt.Fprintln(w, html.EscapeString(r.Text(l)))
			}
			fmt.Fprint(w, `</pre></details>`)
		}

		fmt.Fprint(w, `<form method="post" action="/setup/save">`)
		hidden(w, token, "addon-remove")
		fmt.Fprintf(w, `<input type="hidden" name="id" value="%s">
		 <p><label><input type="checkbox" name="deletestate" value="yes"> %s</label></p>
		 <p class="btns"><button type="submit" class="danger">%s</button> %s</p></form></div></details>`, html.EscapeString(s.ID), tr("web_addons_delete_state"),
			trf("web_addons_remove_s", html.EscapeString(s.Name)), addonCloseButton())
	}
	fmt.Fprint(w, `</div>`)
}

// addonRowTags is what a closed row says besides its word about what the add-on may do: run as root,
// get the words said, hold the screen. None is a problem, so none colors the dot, but each was on the
// card at a glance before the rows were collapsed, and stays there.
func addonRowTags(s addons.Status, h interface {
	transcriber
	screenHolder
}) string {
	var tags []string
	// First, and on every row of one: an add-on of the owner's own is told from the catalog's at a glance.
	if s.Own {
		tags = append(tags, tr("web_addons_own_tag"))
	}
	if s.AsRoot {
		tags = append(tags, tr("web_addons_tag_root"))
	}
	if h.Transcribing(s.ID) {
		tags = append(tags, tr("web_addons_tag_words"))
	}
	if holdsScreenOrPanel(s.ID, h) {
		tags = append(tags, tr("web_addons_tag_screen"))
	}
	if len(tags) == 0 {
		return ""
	}
	// Outside the word's span, which cuts a long word short: the tags are never the part cut.
	var b strings.Builder
	b.WriteString(`<span class="tags">`)
	for _, t := range tags {
		fmt.Fprintf(&b, `<span class="tag">%s</span>`, html.EscapeString(t))
	}
	b.WriteString(`</span>`)
	return b.String()
}

// transcriber is the add-on API as an add-on's card asks it whether the add-on gets the words said
// (addonhost.Host).
type transcriber interface {
	Transcribing(id string) bool
	WordsSent() bool
}

// addonTranscribing says, in bold, that an add-on granted transcripts is connected and so gets the words
// said to the device, or, with Send voice text off, that it gets none now. Nothing for any other add-on.
func addonTranscribing(w http.ResponseWriter, id string, h transcriber) {
	if !h.Transcribing(id) {
		return
	}
	key := "web_addon_hears_words"
	if !h.WordsSent() {
		key = "web_addon_hears_no_words"
	}
	fmt.Fprintf(w, `<p class="note"><strong>%s</strong></p>`, html.EscapeString(tr(key)))
}

// screenHolder is the add-on API as an add-on's card asks it whether the add-on holds the screen
// (addonhost.Host).
type screenHolder interface {
	Holding() string
}

type panelHolder interface {
	PanelOwner() string
}

func holdsScreenOrPanel(id string, h screenHolder) bool {
	if h.Holding() == id {
		return true
	}
	if p, ok := h.(panelHolder); ok && p.PanelOwner() == id {
		return true
	}
	return false
}

// addonHoldingNote says, in bold, that an add-on is holding the screen on its page now.
func addonHoldingNote(w http.ResponseWriter, id string, h screenHolder) {
	if !holdsScreenOrPanel(id, h) {
		return
	}
	fmt.Fprintf(w, `<p class="note"><strong>%s</strong></p>`, html.EscapeString(tr("web_addon_holding_screen")))
}

// addonReleaseForm is the button on an installed add-on's card that ends its hold on the screen and
// puts its page away without stopping the add-on itself.
func addonReleaseForm(w http.ResponseWriter, token, id string, h screenHolder) {
	if !holdsScreenOrPanel(id, h) {
		return
	}
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "addon-release")
	fmt.Fprintf(w, `<input type="hidden" name="id" value="%s"><button type="submit" class="quiet">%s</button></form>`,
		html.EscapeString(id), tr("web_addon_release_screen"))
}

// addonWrites is how much a running add-on writes to the device's storage, a day (feature/addons,
// writes.go), and when that is more than TECHO5 itself writes, that it wears the storage: the owner is
// the one who can choose another add-on, or ask its author, and nothing else would tell them.
func addonWrites(w http.ResponseWriter, s addons.Status) {
	n := tr("web_addons_writes_under_1_mb")
	if mb := (s.WritesPerDay + 1<<19) >> 20; mb >= 1 {
		n = trf("web_addons_writes_about_d_mb", mb)
	}
	if s.WritesMuch {
		fmt.Fprintf(w, `<p class="note bad">%s</p>`, trf("web_addons_writes_much_s", n))
		return
	}
	fmt.Fprintf(w, `<p class="note" style="margin:.2rem 0">%s</p>`, trf("web_addons_writes_s", n))
}

// addonsAvailable is the catalog's add-ons not installed here, drawn as a collapsed list of rows so
// the catalog reads as a list rather than a wall of warnings. Opening a row shows what it asks for
// and its install form; with the page's script on, the warning and its box move into a modal dialog
// opened by Install, while without script they stay inline in the form and post the same way.
func addonsAvailable(w http.ResponseWriter, token string, available []addons.Listing) {
	var list []addons.Listing
	for _, l := range available {
		if !l.Installed {
			list = append(list, l)
		}
	}
	if len(list) == 0 {
		return
	}
	openID := openAddonOf(w)
	fmt.Fprintf(w, `<h3>%s</h3><div class="addons">`, tr("web_addons_available"))
	for _, l := range list {
		a, v := l.Addon, l.Version
		style := ""
		if !l.Runs || l.NeedsNewer {
			style = ` style="opacity:.6"`
		}
		open := ""
		if openID != "" && a.ID == openID {
			open = " open"
		}
		verBy := trf("web_addons_version_by_s_s", html.EscapeString(v.Version), html.EscapeString(a.Author))
		fmt.Fprintf(w, `<details class="addon" name="addon"%s%s><summary><span class="ttl">%s</span><span class="sum">%s</span><span class="ver">%s</span></summary><div class="in">`,
			style, open, html.EscapeString(a.Name), html.EscapeString(a.Summary), verBy)
		if a.Summary != "" {
			fmt.Fprintf(w, `<p style="margin:.2rem 0">%s</p>`, html.EscapeString(a.Summary))
		}
		fmt.Fprintf(w, `<p class="note" style="margin:.2rem 0">%s</p>`, verBy)
		page := a.Page
		if page == "" {
			page = a.Repo
		}
		if l.NeedsNewer {
			// Nothing of the version was read but its number, so there is nothing of what it asks to show:
			// only that a newer TECHO5 lists it in full.
			fmt.Fprintf(w, `<p class="note">%s <a href="%s">%s</a>.</p><p>%s</p></div></details>`,
				trf("web_addons_not_here_s", html.EscapeString(l.Why)), html.EscapeString(page), tr("web_addons_its_page"), addonCloseButton())
			continue
		}
		needs := []string{}
		for _, fam := range catalog.Families {
			if min, ok := v.MinTECHO5[fam]; ok {
				needs = append(needs, map[string]string{"show": "Echo Show", "spot": "Echo Spot", "dot": "Echo Dot"}[fam]+" "+min)
			}
		}
		fmt.Fprintf(w, `<p class="note" style="margin:.2rem 0">%s <a href="%s">%s</a>.</p>`,
			trf("web_addons_needs_s", html.EscapeString(strings.Join(needs, ", "))), html.EscapeString(page), tr("web_addons_its_page"))
		addonsAsk(w, v, l.Files, l.AsRoot)
		if !l.Runs {
			fmt.Fprintf(w, `<p class="note">%s</p><p>%s</p></div></details>`, trf("web_addons_not_here_s", html.EscapeString(l.Why)), addonCloseButton())
			continue
		}
		fmt.Fprintf(w, `<form method="post" action="/setup/save"%s>`, busy(busyInstall))
		hidden(w, token, "addon-install")
		// What the card showed goes back with the form, so the install is of what was read (catalog.Shown).
		fmt.Fprintf(w, `<input type="hidden" name="id" value="%s"><input type="hidden" name="version" value="%s"><input type="hidden" name="shown" value="%s">`,
			html.EscapeString(a.ID), html.EscapeString(v.Version), html.EscapeString(l.Shown))
		fmt.Fprintf(w, `<div class="banner bad addon-warn" data-cancel="%s">%s%s</div>`,
			trAttr("web_cancel"), addonWarning(), addonsBox(a.Name, a.Author))
		fmt.Fprintf(w, `<p class="btns"><button type="submit">%s</button> %s</p></form></div></details>`, trf("web_addons_install_s", html.EscapeString(a.Name)), addonCloseButton())
	}
	fmt.Fprint(w, `</div>`)
}

// addonCloseButton closes an opened add-on row, for someone who only wanted to read about the add-on:
// the row's title closes it too, but nothing on the row says so. It is drawn hidden and brought out by
// the page's script, which gives it its use, so there is no button that does nothing without script.
func addonCloseButton() string {
	return `<button type="button" class="quiet addon-close" hidden>` + html.EscapeString(tr("close")) + `</button>`
}

// addonsFound is what was put on the device by hand, with the warning and no box.
func addonsFound(w http.ResponseWriter, f *addons.Feature) {
	found := f.FindHandInstalled()
	if len(found) == 0 {
		return
	}
	fmt.Fprintf(w, `<h3>%s</h3><ul>`, tr("web_addons_found"))
	for _, x := range found {
		var how []string
		if x.RCLocal {
			how = append(how, tr("web_addons_found_rc_local"))
		}
		if x.Running {
			how = append(how, tr("web_addons_found_running"))
		}
		fmt.Fprintf(w, `<li><code>%s</code> <span class="note">(%s)</span></li>`, html.EscapeString(x.Path), strings.Join(how, ", "))
	}
	fmt.Fprintf(w, `</ul><p class="note">%s</p>`, tr("web_addons_found_note"))
	fmt.Fprint(w, `<div class="banner bad">`+addonWarning()+`</div>`)
}

// addonsCatalogLine says when the catalog was last fetched, with a button to fetch it now.
func addonsCatalogLine(w http.ResponseWriter, token string, f *addons.Feature) {
	at, problem, have, expires := f.CatalogState()
	fmt.Fprintf(w, `<form method="post" action="/setup/save"%s>`, busy(busyCheck))
	hidden(w, token, "addon-check")
	switch {
	case !at.IsZero():
		at := at.Local()
		fmt.Fprintf(w, `<p class="note">%s`, trf("web_addons_catalog_checked_s_s", at.Format("15:04"), locale.ShortMonthDay(at, pageLang())))
	case have:
		fmt.Fprintf(w, `<p class="note">%s`, tr("web_addons_catalog_last_fetched"))
	default:
		fmt.Fprintf(w, `<p class="note">%s`, tr("web_addons_catalog_not_fetched"))
	}
	if problem != "" {
		fmt.Fprintf(w, ` %s`, trf("web_addons_catalog_check_failed_s", html.EscapeString(strings.TrimPrefix(problem, "addons: "))))
	}
	// A catalog past its expiry is not installed from: the add-ons installed keep running, and the card
	// says why nothing is offered.
	if have && !time.Now().Before(expires) {
		fmt.Fprintf(w, ` %s`, tr("web_addons_catalog_out_of_date"))
	}
	fmt.Fprintf(w, `</p><p><button type="submit" class="quiet">%s</button></p></form>`, tr("web_addons_check_catalog_now"))
	// A page's link names the device as the browser reached it, which is not always the address the
	// device knows itself by (a name, or the tailnet).
	fmt.Fprint(w, `<script>document.querySelectorAll('a[data-addon-page]').forEach(function(a){
	 a.href=a.getAttribute('data-addon-page').split('{device}').join(location.hostname)})</script>`)
}

// ownAddress is the device's Wi-Fi address, for an add-on's page link before the page's script has put
// the address the browser used in its place.
func ownAddress() string {
	i, err := net.InterfaceByName("wlan0")
	if err == nil {
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
				return ipn.IP.String()
			}
		}
	}
	return "localhost"
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// addonID is the add-on a form names, when it is one an add-on could be.
func addonID(r *http.Request) (string, string) {
	id := r.PostFormValue("id")
	if !catalog.ValidID(id) {
		return "", tr("web_addons_not_an_addon")
	}
	return id, ""
}

func saveAddonInstall(r *http.Request) string {
	id, problem := addonID(r)
	if problem != "" {
		return problem
	}
	// The box is checked here, not only in the browser: a form sent without it installs nothing.
	if r.PostFormValue("understood") != "yes" {
		return tr("web_addons_tick_box_install")
	}
	version, shown := r.PostFormValue("version"), r.PostFormValue("shown")
	slog.Info("setup page: installing an add-on", "id", id, "version", version)
	safe.Go("add-on install", func() {
		if err := addons.Get().Install(context.Background(), id, version, shown, true); err != nil {
			slog.Warn("setup page: the add-on was not installed", "id", id, "err", err)
		}
	})
	return ""
}

func saveAddonUpdate(r *http.Request) string {
	id, problem := addonID(r)
	if problem != "" {
		return problem
	}
	agreed, shown := r.PostFormValue("understood") == "yes", r.PostFormValue("shown")
	for _, s := range addons.Get().Installed() {
		if s.ID == id && s.Update != nil && len(s.Update.More) > 0 && !agreed {
			return tr("web_addons_tick_box_update")
		}
	}
	slog.Info("setup page: updating an add-on", "id", id)
	safe.Go("add-on update", func() {
		if err := addons.Get().Update(context.Background(), id, shown, agreed, false); err != nil {
			slog.Warn("setup page: the add-on was not updated", "id", id, "err", err)
		}
	})
	return ""
}

func saveAddonStart(r *http.Request) string {
	id, problem := addonID(r)
	if problem != "" {
		return problem
	}
	return plainErr(addons.Get().Start(id))
}

func saveAddonStop(r *http.Request) string {
	id, problem := addonID(r)
	if problem != "" {
		return problem
	}
	return plainErr(addons.Get().Stop(id))
}

func saveAddonRelease(r *http.Request) string {
	id, problem := addonID(r)
	if problem != "" {
		return problem
	}
	if addonhost.Get().ReleaseScreen(id) != "" {
		slog.Info("setup page: ended an add-on's hold on the screen", "id", id)
	}
	return ""
}

func saveAddonRemove(r *http.Request) string {
	id, problem := addonID(r)
	if problem != "" {
		return problem
	}
	keep := r.PostFormValue("deletestate") != "yes"
	slog.Info("setup page: removing an add-on", "id", id, "keep_state", keep)
	return plainErr(addons.Get().Remove(id, keep))
}

func saveAddonCheck(r *http.Request) string {
	ctx, cancel := context.WithTimeout(r.Context(), catalogWait)
	defer cancel()
	err := addons.Get().Refresh(ctx)
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return plainErr(err)
	}
	return ""
}

// catalogWait is how long Check the catalog now waits for the catalog before the page comes back.
const catalogWait = 30 * time.Second

// plainErr is an error as the page says it: without the package's prefix.
func plainErr(err error) string {
	if err == nil {
		return ""
	}
	return strings.TrimPrefix(err.Error(), "addons: ")
}

// addonSettings is an add-on's own settings, drawn from the schema its addon.json declares, with Save
// and, when it declares one, Test. A secret is never put back in the page: its field is empty, says
// whether one is set, and is kept as it is when left empty; Clear takes it away.
func addonSettings(w http.ResponseWriter, token string, s addons.Status) {
	schema, values, ok := addonhost.Get().Settings(s.ID)
	if ok {
		addonSettingsForm(w, token, s.ID, schema, values)
	}
}

// addonSettingsForm is the form for an add-on's settings as saved.
func addonSettingsForm(w http.ResponseWriter, token, id string, schema *addonapi.Settings, values map[string]any) {
	fmt.Fprintf(w, `<details><summary>%s</summary><form method="post" action="/setup/save">`, tr("web_addons_its_settings"))
	hidden(w, token, "addon-settings")
	fmt.Fprintf(w, `<input type="hidden" name="id" value="%s">`, html.EscapeString(id))
	for _, f := range schema.Fields {
		label := html.EscapeString(f.Label)
		name := html.EscapeString(addonhost.FieldPrefix + f.Key)
		switch f.Type {
		case addonapi.TypeBool:
			checked := ""
			if values[f.Key] == true {
				checked = " checked"
			}
			fmt.Fprintf(w, `<p><label><input type="checkbox" name="%s" value="yes"%s> %s</label></p>`, name, checked, label)
		case addonapi.TypeSecret:
			set, _ := values[f.Key].(string)
			placeholder := trAttr("web_addons_secret_not_set")
			if set != "" {
				placeholder = trAttr("web_addons_secret_set")
			}
			fmt.Fprintf(w, `<p><label>%s <input type="password" name="%s" value="" autocomplete="off" placeholder="%s"%s></label>`,
				label, html.EscapeString(addonhost.SecretPrefix+f.Key), placeholder, maxLength(f))
			if set != "" {
				fmt.Fprintf(w, ` <label><input type="checkbox" name="%s" value="yes"> %s</label>`, html.EscapeString(addonhost.ClearPrefix+f.Key), tr("web_addons_secret_clear"))
			}
			fmt.Fprint(w, `</p>`)
		case addonapi.TypeNumber:
			v := ""
			if n, ok := values[f.Key].(float64); ok {
				v = strconv.FormatFloat(n, 'f', -1, 64)
			}
			step := "any"
			if f.Step > 0 {
				step = strconv.FormatFloat(f.Step, 'f', -1, 64)
			}
			fmt.Fprintf(w, `<p><label>%s <input type="number" name="%s" value="%s" min="%g" max="%g" step="%s"></label></p>`,
				label, name, html.EscapeString(v), f.Min, f.Max, step)
		case addonapi.TypeSelect:
			cur, _ := values[f.Key].(string)
			fmt.Fprintf(w, `<p><label>%s <select name="%s"><option value=""></option>`, label, name)
			for _, o := range f.Options {
				sel := ""
				if o == cur {
					sel = " selected"
				}
				fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, html.EscapeString(o), sel, html.EscapeString(o))
			}
			fmt.Fprint(w, `</select></label></p>`)
		default: // string, entity
			cur, _ := values[f.Key].(string)
			hint := ""
			if f.Type == addonapi.TypeEntity {
				hint = ` placeholder="` + html.EscapeString(f.Domains[0]) + `.…"`
			}
			fmt.Fprintf(w, `<p><label>%s <input type="text" name="%s" value="%s"%s%s></label></p>`,
				label, name, html.EscapeString(cur), maxLength(f), hint)
		}
	}
	fmt.Fprintf(w, `<p><button type="submit">%s</button>`, tr("web_save"))
	if schema.Test {
		fmt.Fprintf(w, ` <button type="submit" name="test" value="yes" class="quiet">%s</button>`, tr("web_addons_test"))
	}
	fmt.Fprintf(w, `</p><p class="note">%s</p></form></details>`, tr("web_addons_settings_note"))
}

func maxLength(f addonapi.Setting) string {
	if f.Max > 0 {
		return fmt.Sprintf(` maxlength="%d"`, int(f.Max))
	}
	return ""
}

// saveAddonSettings saves an add-on's settings, or with Test asks the add-on whether the ones in the
// form work and saves nothing.
func saveAddonSettings(r *http.Request) string {
	id, problem := addonID(r)
	if problem != "" {
		return problem
	}
	host := addonhost.Get()
	if r.PostFormValue("test") != "" {
		ok, why, err := host.TestSettings(r.Context(), id, r.PostFormValue)
		switch {
		case err != nil:
			return trf("web_addons_test_unreached_s_s", addonapi.CodeOf(err), plainAPIErr(err))
		case !ok:
			if why == "" {
				why = tr("web_addons_test_no_reason")
			}
			return trf("web_addons_test_failed_s", why)
		}
		return ""
	}
	if _, err := host.SaveSettings(id, r.PostFormValue); err != nil {
		return err.Error()
	}
	return ""
}

// plainAPIErr is an error from the add-on API as the page says it: its words, without the code.
func plainAPIErr(err error) string {
	var e *addonapi.Error
	if errors.As(err, &e) {
		return e.Message
	}
	return err.Error()
}

// openAddonOf is the add-on id the address asked to draw open, or "" when writing directly to a
// plain writer (for example in a unit test).
func openAddonOf(w io.Writer) string {
	if s, ok := w.(*sectionWriter); ok {
		return s.addon
	}
	return ""
}
