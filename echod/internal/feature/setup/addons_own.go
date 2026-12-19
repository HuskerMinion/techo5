//go:build !panel

package setup

import (
	"context"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// Install your own add-on (#966): the part of the Add-ons card for an add-on that is not in the
// catalog (feature/addons, own.go). The owner gives the address of its entry; the device fetches it and
// the card shows it as it shows a catalog add-on, with everything it asks for, the same warning and
// box, and above them that it is not from the catalog and was not looked over. Only then, with the box
// ticked, is anything installed.
//
// These forms are the only way such an add-on is installed, checked for an update or updated. They are
// forms of the page like any other: sent to /setup/save with the page's token, behind its let-in, and
// not among the cards whose settings travel to other devices (alsoon.go).

func init() {
	saves["addon-own-look"] = saveAddonOwnLook
	saves["addon-own-install"] = saveAddonOwnInstall
	saves["addon-own-forget"] = saveAddonOwnForget
	saves["addon-own-check"] = saveAddonOwnCheck
}

// addonOwnWarning is what the consent screen of an add-on of the owner's own says above the warning
// every install shows: plainly, that it is not from the catalog and has not been looked over.
func addonOwnWarning() string { return `<p>` + tr("web_addons_own_warning") + `</p>` }

// addonWarningFor is the warning above an add-on's box: every add-on's, and before it, for one of the
// owner's own, that nobody looked it over.
func addonWarningFor(own bool) string {
	if own {
		return addonOwnWarning() + addonWarning()
	}
	return addonWarning()
}

// addonsOwn is the card's Install your own add-on: the address field, or, once an entry has been
// fetched, the entry as it would be installed, with its warning, its box and its Install.
func addonsOwn(w http.ResponseWriter, token string, f *addons.Feature) {
	fmt.Fprintf(w, `<h3>%s</h3><p class="note">%s</p>`, tr("web_addons_own_title"), tr("web_addons_own_intro"))
	if seen, ok := f.OwnSeen(); ok {
		addonsOwnSeen(w, token, seen)
		return
	}
	fmt.Fprintf(w, `<form method="post" action="/setup/save"%s>`, busy(busyCheck))
	hidden(w, token, "addon-own-look")
	fmt.Fprintf(w, `<p><label>%s <input type="url" name="url" value="" maxlength="2048" autocomplete="off" spellcheck="false" placeholder="https://…/entry.json" required></label></p>
	 <p><button type="submit" class="quiet">%s</button></p></form>`, tr("web_addons_own_address"), tr("web_addons_own_look"))
}

// addonsOwnSeen is an entry the device fetched, shown before anything of it is installed: where it
// came from, what it is, what it asks for, and the form that installs it, whose warning says first that
// it is not from the catalog. Every word of the entry is escaped: nobody looked at it.
func addonsOwnSeen(w http.ResponseWriter, token string, seen addons.OwnListing) {
	a, v := seen.Addon, seen.Version
	fmt.Fprintf(w, `<div class="addons"><details class="addon" open><summary><span class="ttl">%s</span><span class="sum">%s</span><span class="tags"><span class="tag">%s</span></span><span class="ver">%s</span></summary><div class="in">`,
		html.EscapeString(a.Name), html.EscapeString(a.Summary), html.EscapeString(tr("web_addons_own_tag")),
		trf("web_addons_version_by_s_s", html.EscapeString(v.Version), html.EscapeString(a.Author)))
	fmt.Fprintf(w, `<p style="margin:.2rem 0">%s</p>`, html.EscapeString(a.Summary))
	fmt.Fprintf(w, `<p class="note" style="margin:.2rem 0">%s</p>`, trf("web_addons_own_from_s", `<code>`+html.EscapeString(seen.From)+`</code>`))
	var needs []string
	for _, fam := range catalog.Families {
		if min, ok := v.MinTECHO5[fam]; ok {
			needs = append(needs, map[string]string{"show": "Echo Show", "spot": "Echo Spot", "dot": "Echo Dot"}[fam]+" "+min)
		}
	}
	fmt.Fprintf(w, `<p class="note" style="margin:.2rem 0">%s</p>`, trf("web_addons_needs_s", html.EscapeString(strings.Join(needs, ", "))))
	// Never as root: an entry that asks is refused before it gets here (feature/addons).
	addonsAsk(w, v, seen.Files, false)
	fmt.Fprintf(w, `<form method="post" action="/setup/save"%s>`, busy(busyInstall))
	hidden(w, token, "addon-own-install")
	// What the card showed goes back with the form, so the install is of what was read (OwnListing.Shown).
	fmt.Fprintf(w, `<input type="hidden" name="shown" value="%s">`, html.EscapeString(seen.Shown))
	fmt.Fprintf(w, `<div class="banner bad addon-warn" data-cancel="%s">%s%s</div>`,
		trAttr("web_cancel"), addonWarningFor(true), addonsBox(a.Name, a.Author))
	fmt.Fprintf(w, `<p class="btns"><button type="submit">%s</button></p></form>`, trf("web_addons_install_s", html.EscapeString(a.Name)))
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "addon-own-forget")
	fmt.Fprintf(w, `<p><button type="submit" class="quiet">%s</button></p></form></div></details></div>`, tr("web_addons_own_forget"))
}

// addonOwnUpdate is the line under an update offered for an add-on of the owner's own: the address its
// entry came from, without its query, and the start of the hash that entry pins the new program by, so
// the owner sees what the one press would put on the device and from where. Nothing for a catalog
// add-on, whose versions the catalog pins and somebody looked over.
func addonOwnUpdate(w http.ResponseWriter, s addons.Status) {
	if !s.Own || s.Update == nil {
		return
	}
	sum := s.Update.SHA256
	if len(sum) > 12 {
		sum = sum[:12]
	}
	fmt.Fprintf(w, `<p class="note" style="margin:.2rem 0">%s</p>`, trf("web_addons_own_update_s_s",
		`<code>`+html.EscapeString(s.OwnURL)+`</code>`, `<code>`+html.EscapeString(sum)+`</code>`))
}

// addonOwnRow is what an installed add-on's opened row says when it is the owner's own: that it is,
// where its entry is, that the catalog has come to list its id when it has, and the button that checks
// its entry for an update, with what the last check found. Nothing for a catalog add-on.
func addonOwnRow(w http.ResponseWriter, token string, s addons.Status) {
	if !s.Own {
		return
	}
	fmt.Fprintf(w, `<p class="note"><strong>%s</strong> %s</p>`, html.EscapeString(tr("web_addons_own_tag")),
		trf("web_addons_own_note_s", `<code>`+html.EscapeString(s.OwnURL)+`</code>`))
	if s.InCatalog {
		fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_addons_own_in_catalog"))
	}
	switch {
	case s.OwnProblem != "":
		fmt.Fprintf(w, `<p class="note bad">%s</p>`, trf("web_addons_own_check_failed_s", html.EscapeString(strings.TrimPrefix(s.OwnProblem, "addons: "))))
	case !s.OwnChecked.IsZero() && s.Update == nil:
		fmt.Fprintf(w, `<p class="note">%s</p>`, trf("web_addons_own_checked_s", s.OwnChecked.Local().Format("15:04")))
	}
	fmt.Fprintf(w, `<form method="post" action="/setup/save"%s>`, busy(busyCheck))
	hidden(w, token, "addon-own-check")
	fmt.Fprintf(w, `<input type="hidden" name="id" value="%s"><p><button type="submit" class="quiet">%s</button></p></form>`,
		html.EscapeString(s.ID), tr("web_addons_own_check"))
}

// saveAddonOwnLook fetches the entry at the address typed, for the card to show. It installs nothing.
func saveAddonOwnLook(r *http.Request) string {
	ctx, cancel := context.WithTimeout(r.Context(), addons.OwnWait)
	defer cancel()
	return plainErr(addons.Get().LookOwn(ctx, r.PostFormValue("url")))
}

// saveAddonOwnInstall installs the entry the card is showing, with its box ticked.
func saveAddonOwnInstall(r *http.Request) string {
	// The box is checked here, not only in the browser: a form sent without it installs nothing.
	if r.PostFormValue("understood") != "yes" {
		return tr("web_addons_tick_box_install")
	}
	shown := r.PostFormValue("shown")
	seen, ok := addons.Get().OwnSeen()
	if !ok || shown == "" || shown != seen.Shown {
		return plainErr(addons.ErrOwnNotSeen)
	}
	slog.Info("setup page: installing an add-on of the owner's own", "id", seen.Addon.ID, "version", seen.Version.Version)
	safe.Go("own add-on install", func() {
		if err := addons.Get().InstallOwn(context.Background(), shown, true); err != nil {
			slog.Warn("setup page: the add-on of the owner's own was not installed", "id", seen.Addon.ID, "err", err)
		}
	})
	return ""
}

// saveAddonOwnForget puts the entry the card is showing away.
func saveAddonOwnForget(*http.Request) string {
	addons.Get().ForgetOwn()
	return ""
}

// saveAddonOwnCheck fetches an installed add-on of the owner's own's entry again, for an update to
// offer on its row.
func saveAddonOwnCheck(r *http.Request) string {
	id, problem := addonID(r)
	if problem != "" {
		return problem
	}
	ctx, cancel := context.WithTimeout(r.Context(), addons.OwnWait)
	defer cancel()
	// What went wrong is kept with the add-on and said on its row, in the page's own words around it.
	if err := addons.Get().CheckOwn(ctx, id); err != nil {
		slog.Warn("setup page: checking the entry of an add-on of the owner's own", "id", id, "err", err)
	}
	return ""
}
