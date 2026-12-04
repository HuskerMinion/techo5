//go:build !panel

package setup

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/feature/libraries"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// The Libraries card (library1, docs/libraries-plan.md): network shares on the LAN that add-ons
// with library.read can read, shown only where add-ons run on a device with a screen (Shows and
// the Spot, matching addonhost's hasScreen rule). Share passwords stay on the device in
// libraries.json and are never written back into the page or kept in refused forms.

// libraryTestWait is how long adding or editing a library waits for the share test to answer.
const libraryTestWait = 20 * time.Second

// Variables for unit tests.
var (
	librariesHere    = func() bool { return addons.Supported() && addons.Family() != "dot" }
	librariesManager = libraries.Get
	dataFreeBytes    = freeDataBytes
	addonLibraryUses = func(id string) ([]addonapi.LibraryUse, bool) {
		g, ok := addons.Get().APIGrantOf(id)
		if !ok || !slices.Contains(g.Capabilities(), addonapi.CapLibraryRead) || len(g.Man.Libraries) == 0 {
			return nil, false
		}
		return g.Man.Libraries, true
	}
	addonDisplayNames = func() map[string]string {
		out := map[string]string{}
		for _, s := range addons.Get().Installed() {
			if s.Name != "" {
				out[s.ID] = s.Name
			}
		}
		return out
	}
)

func init() {
	findKeywords["libraries"] = []string{"library", "libraries", "smb", "samba", "nas", "share", "storage", "cache"}
	saves["library-add"] = saveLibraryAdd
	saves["library-edit"] = saveLibraryEdit
	saves["library-remove"] = saveLibraryRemove
	saves["library-clear"] = saveLibraryClear
	saves["library-limit"] = saveLibraryLimit
	saves["addon-library"] = saveAddonLibrary
}

// librariesSection draws the Libraries card on the System tab, with the configured shares, an add
// form, and the library cache storage block.
func librariesSection(w http.ResponseWriter, token string) {
	if !librariesHere() {
		return
	}
	mgr := librariesManager()
	views := mgr.Views()
	sectionOpen(w, "libraries", tr("web_libraries_title"), librariesSummary(views)...)
	fmt.Fprintf(w, `<p class="note" style="margin-top:0">%s</p>`, tr("web_libraries_intro"))

	if len(views) == 0 {
		fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_libraries_none_yet"))
	} else {
		names := addonDisplayNames()
		for _, v := range views {
			libraryItem(w, token, v, names)
		}
	}

	libraryAddForm(w, token)
	libraryStorageBlock(w, token, mgr)
	sectionClose(w)
}

// librariesSummary is the shut card's line: how many libraries are configured, and how many were
// unreachable at the last look.
func librariesSummary(views []libraries.View) []string {
	if len(views) == 0 {
		return []string{tr("web_libraries_none_added")}
	}
	var out []string
	if len(views) == 1 {
		out = append(out, tr("web_libraries_one"))
	} else {
		out = append(out, trf("web_libraries_d", len(views)))
	}
	unreachable := 0
	for _, v := range views {
		if v.State == addonapi.LibraryUnreachable {
			unreachable++
		}
	}
	if unreachable > 0 {
		out = append(out, trf("web_libraries_d_unreachable", unreachable))
	}
	return out
}

// libraryWhere formats a library's location as \\host\share or \\host\share\folder.
func libraryWhere(v libraries.View) string {
	where := `\\` + v.Host + `\` + v.Share
	if v.Folder != "" {
		where += `\` + strings.ReplaceAll(v.Folder, "/", `\`)
	}
	return where
}

// libraryShareInput formats a library's share without its folder, for the Edit form's Share box.
func libraryShareInput(v libraries.View) string {
	return `\\` + v.Host + `\` + v.Share
}

// libraryUsedNames resolves add-on IDs to their display names when installed, keeping the ID
// otherwise so a test or removed add-on is still named.
func libraryUsedNames(ids []string, names map[string]string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if n := names[id]; n != "" {
			out = append(out, n)
		} else {
			out = append(out, id)
		}
	}
	return out
}

// libraryItem draws one configured library with its location, reachability, users, Edit drawer,
// and Remove confirmation drawer.
func libraryItem(w http.ResponseWriter, token string, v libraries.View, names map[string]string) {
	fmt.Fprintf(w, `<h4>%s</h4>`, html.EscapeString(v.Name))
	cls, state := "ok", tr("web_libraries_state_ok")
	if v.State == addonapi.LibraryUnreachable {
		cls, state = "bad", tr("web_libraries_state_unreachable")
	}
	fmt.Fprintf(w, `<p style="margin:.2rem 0"><code>%s</code> · <span class="%s">%s</span></p>`,
		html.EscapeString(libraryWhere(v)), cls, html.EscapeString(state))
	used := libraryUsedNames(v.Addons, names)
	if len(used) == 0 {
		fmt.Fprintf(w, `<p class="note" style="margin:.2rem 0 .5rem">%s</p>`, tr("web_libraries_used_by_none"))
	} else {
		fmt.Fprintf(w, `<p class="note" style="margin:.2rem 0 .5rem">%s</p>`,
			trf("web_libraries_used_by_s", html.EscapeString(strings.Join(used, ", "))))
	}
	libraryEditForm(w, token, v)
	libraryRemoveForm(w, token, v, used)
}

// libraryEditForm draws the Edit drawer for one library; leaving Password empty keeps the saved
// password, which is never echoed into the page.
func libraryEditForm(w http.ResponseWriter, token string, v libraries.View) {
	id := html.EscapeString(v.ID)
	fmt.Fprintf(w, `<details><summary>%s</summary><div class="body"><form method="post" action="/setup/save"%s>`,
		tr("web_libraries_edit"), busy(busyLibrary))
	hidden(w, token, "library-edit")
	fmt.Fprintf(w, `<input type="hidden" name="id" value="%s">`, id)
	fmt.Fprintf(w, `<label for="libname-%s">%s</label>
	 <input id="libname-%s" name="name" value="%s" maxlength="80" autocomplete="off" required>
	 <label for="libshare-%s">%s</label>
	 <input id="libshare-%s" name="share" value="%s" autocomplete="off" required placeholder="\\nas\media">
	 <p class="note">%s</p>
	 <label for="libfolder-%s">%s</label>
	 <input id="libfolder-%s" name="folder" value="%s" autocomplete="off" placeholder="roms">
	 <label for="libuser-%s">%s</label>
	 <input id="libuser-%s" name="user" value="%s" autocomplete="off">
	 %s
	 <p><button type="submit">%s</button></p></form></div></details>`,
		id, tr("web_libraries_name"), id, html.EscapeString(v.Name),
		id, tr("web_libraries_share"), id, html.EscapeString(libraryShareInput(v)), tr("web_libraries_share_note"),
		id, tr("web_libraries_folder"), id, html.EscapeString(v.Folder),
		id, tr("web_libraries_user"), id, html.EscapeString(v.User),
		secretField("libpass-"+v.ID, tr("web_libraries_password"), "password", v.HasPassword, ""),
		tr("web_save"))
}

// libraryRemoveForm draws the Remove confirmation drawer for one library, naming any add-ons that
// will lose access to it.
func libraryRemoveForm(w http.ResponseWriter, token string, v libraries.View, used []string) {
	fmt.Fprintf(w, `<details><summary>%s</summary><div class="body"><form method="post" action="/setup/save">`,
		tr("web_remove"))
	hidden(w, token, "library-remove")
	fmt.Fprintf(w, `<input type="hidden" name="id" value="%s">`, html.EscapeString(v.ID))
	if len(used) > 0 {
		fmt.Fprintf(w, `<p class="bad">%s</p>`,
			trf("web_libraries_remove_loses_s", html.EscapeString(strings.Join(used, ", "))))
	}
	fmt.Fprintf(w, `<p><label><input type="checkbox" name="understood" value="yes" required> %s</label></p>
	 <p><button type="submit" class="danger">%s</button></p></form></div></details>`,
		trf("web_libraries_remove_confirm_s", html.EscapeString(v.Name)),
		trf("web_libraries_remove_button_s", html.EscapeString(v.Name)))
}

// libraryAddForm draws the Add a library form.
func libraryAddForm(w http.ResponseWriter, token string) {
	fmt.Fprintf(w, `<h3>%s</h3><form method="post" action="/setup/save"%s>`,
		tr("web_libraries_add_title"), busy(busyLibrary))
	hidden(w, token, "library-add")
	fmt.Fprintf(w, `<label for="libadd-name">%s</label>
	 <input id="libadd-name" name="name" maxlength="80" autocomplete="off" placeholder="%s" required>
	 <label for="libadd-share">%s</label>
	 <input id="libadd-share" name="share" autocomplete="off" placeholder="\\nas\media" required>
	 <p class="note">%s</p>
	 <label for="libadd-folder">%s</label>
	 <input id="libadd-folder" name="folder" autocomplete="off" placeholder="roms">
	 <label for="libadd-user">%s</label>
	 <input id="libadd-user" name="user" autocomplete="off">
	 %s
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`,
		tr("web_libraries_name"), trAttr("web_libraries_name_placeholder"),
		tr("web_libraries_share"), tr("web_libraries_share_note"),
		tr("web_libraries_folder"),
		tr("web_libraries_user"),
		onceField("libadd-pass", tr("web_libraries_password"), "password", ""),
		tr("web_libraries_guest_note"),
		tr("web_libraries_add_button"))
}

// libraryStorageBlock draws the Storage subsection inside the Libraries card: free space on /data,
// cache size and daily writes, and the Free up space confirmation form.
func libraryStorageBlock(w http.ResponseWriter, token string, mgr *libraries.Manager) {
	stats := mgr.CacheStats()
	fmt.Fprintf(w, `<h3>%s</h3>`, tr("web_libraries_storage_title"))
	if free, err := dataFreeBytes(); err == nil {
		fmt.Fprintf(w, `<p style="margin:.2rem 0">%s</p>`, trf("web_libraries_storage_free_s", formatBytes(free)))
	}
	if stats.Limit > 0 {
		fmt.Fprintf(w, `<p style="margin:.2rem 0">%s</p>`,
			trf("web_libraries_storage_cache_s_s", formatBytes(stats.BytesUsed), formatBytes(stats.Limit)))
	} else {
		fmt.Fprintf(w, `<p style="margin:.2rem 0">%s</p>`,
			trf("web_libraries_storage_cache_s", formatBytes(stats.BytesUsed)))
	}
	fmt.Fprintf(w, `<p class="note" style="margin:.2rem 0 .6rem">%s</p>`,
		trf("web_libraries_storage_written_s", formatBytes(stats.BytesWrittenToday)))
	libraryLimitForm(w, token, mgr)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "library-clear")
	fmt.Fprintf(w, `<p><label><input type="checkbox" name="understood" value="yes" required> %s</label></p>
	 <p><button type="submit" class="quiet">%s</button></p></form>`,
		tr("web_libraries_clear_confirm"), tr("web_libraries_clear_button"))
}

// addonLibraries draws the library folder assignments on an installed add-on's card when this
// device supports libraries and the add-on's grant includes library.read.
func addonLibraries(w http.ResponseWriter, token string, s addons.Status) {
	if !librariesHere() {
		return
	}
	uses, ok := addonLibraryUses(s.ID)
	if !ok || len(uses) == 0 {
		return
	}
	mgr := librariesManager()
	views := mgr.Views()
	assigns := mgr.Assignments(s.ID)
	fmt.Fprintf(w, `<details><summary>%s</summary><div class="body">`, tr("web_libraries_title"))
	if len(views) == 0 {
		fmt.Fprintf(w, `<p class="note">%s</p></div></details>`,
			trf("web_addons_libraries_none_s", "/setup?tab=system&amp;open=libraries#sec-libraries"))
		return
	}
	for _, u := range uses {
		cur := assigns[u.ID]
		fieldID := html.EscapeString(s.ID + "-" + u.ID)
		fmt.Fprint(w, `<form method="post" action="/setup/save">`)
		hidden(w, token, "addon-library")
		fmt.Fprintf(w, `<input type="hidden" name="id" value="%s"><input type="hidden" name="use" value="%s">`,
			html.EscapeString(s.ID), html.EscapeString(u.ID))
		fmt.Fprintf(w, `<p style="margin:.4rem 0 .2rem"><strong>%s</strong></p>`,
			html.EscapeString(addonapi.StripHidden(u.For)))
		fmt.Fprintf(w, `<div class="row"><div><label for="al-%s">%s</label><select id="al-%s" name="library">`,
			fieldID, tr("web_addons_library_label"), fieldID)
		fmt.Fprintf(w, `<option value=""%s>%s</option>`, selected(cur.LibraryID == ""), tr("web_addons_library_none"))
		for _, v := range views {
			fmt.Fprintf(w, `<option value="%s"%s>%s</option>`,
				html.EscapeString(v.ID), selected(v.ID == cur.LibraryID), html.EscapeString(v.Name))
		}
		fmt.Fprintf(w, `</select></div><div><label for="af-%s">%s</label><input id="af-%s" name="folder" value="%s" autocomplete="off"></div></div>`,
			fieldID, tr("web_addons_library_folder"), fieldID, html.EscapeString(cur.Folder))
		fmt.Fprintf(w, `<p><button type="submit">%s</button></p></form>`, tr("web_save"))
	}
	fmt.Fprint(w, `</div></details>`)
}

// parseLibraryForm parses the shared fields of the Add and Edit library forms.
func parseLibraryForm(r *http.Request) (libraries.Library, string) {
	host, share, shareFolder, err := libraries.ParseShare(r.PostFormValue("share"))
	if err != nil {
		return libraries.Library{}, err.Error()
	}
	folder := strings.TrimSpace(r.PostFormValue("folder"))
	if shareFolder != "" {
		if folder == "" {
			folder = shareFolder
		} else {
			folder = shareFolder + "/" + folder
		}
	}
	return libraries.Library{
		Name:     strings.TrimSpace(r.PostFormValue("name")),
		Host:     host,
		Share:    share,
		Folder:   folder,
		User:     strings.TrimSpace(r.PostFormValue("user")),
		Password: r.PostFormValue("password"),
	}, ""
}

func saveLibraryAdd(r *http.Request) string {
	if !librariesHere() {
		return tr("web_libraries_not_here")
	}
	lib, problem := parseLibraryForm(r)
	if problem != "" {
		return problem
	}
	ctx, cancel := context.WithTimeout(r.Context(), libraryTestWait)
	defer cancel()
	if _, err := librariesManager().Add(ctx, lib); err != nil {
		return plainLibraryErr(err)
	}
	return ""
}

func saveLibraryEdit(r *http.Request) string {
	if !librariesHere() {
		return tr("web_libraries_not_here")
	}
	id := strings.TrimSpace(r.PostFormValue("id"))
	if id == "" {
		return tr("web_libraries_missing_id")
	}
	lib, problem := parseLibraryForm(r)
	if problem != "" {
		return problem
	}
	lib.ID = id
	ctx, cancel := context.WithTimeout(r.Context(), libraryTestWait)
	defer cancel()
	if _, err := librariesManager().Edit(ctx, lib); err != nil {
		return plainLibraryErr(err)
	}
	return ""
}

func saveLibraryRemove(r *http.Request) string {
	if !librariesHere() {
		return tr("web_libraries_not_here")
	}
	id := strings.TrimSpace(r.PostFormValue("id"))
	if id == "" {
		return tr("web_libraries_missing_id")
	}
	if r.PostFormValue("understood") != "yes" {
		return tr("web_libraries_remove_tick_box")
	}
	if err := librariesManager().Remove(id); err != nil {
		return plainLibraryErr(err)
	}
	return ""
}

func saveLibraryClear(r *http.Request) string {
	if !librariesHere() {
		return tr("web_libraries_not_here")
	}
	if r.PostFormValue("understood") != "yes" {
		return tr("web_libraries_clear_tick_box")
	}
	if err := librariesManager().Clear(); err != nil {
		return plainLibraryErr(err)
	}
	return ""
}

func saveAddonLibrary(r *http.Request) string {
	if !librariesHere() {
		return tr("web_libraries_not_here")
	}
	id, problem := addonID(r)
	if problem != "" {
		return problem
	}
	uses, ok := addonLibraryUses(id)
	use := r.PostFormValue("use")
	if !ok || !slices.ContainsFunc(uses, func(u addonapi.LibraryUse) bool { return u.ID == use }) {
		return tr("web_addons_library_unknown_use")
	}
	libID := strings.TrimSpace(r.PostFormValue("library"))
	if libID == "" {
		if err := librariesManager().Unassign(id, use); err != nil {
			return plainLibraryErr(err)
		}
		return ""
	}
	folder := strings.TrimSpace(r.PostFormValue("folder"))
	if err := addonapi.ValidLibraryPath(folder); err != nil {
		return plainAPIErr(err)
	}
	if err := librariesManager().Assign(id, use, libID, folder); err != nil {
		return plainLibraryErr(err)
	}
	return ""
}

// plainLibraryErr strips the libraries package prefix for display on the page.
func plainLibraryErr(err error) string {
	if err == nil {
		return ""
	}
	return strings.TrimPrefix(err.Error(), "libraries: ")
}

// formatBytes formats a byte count in B, kB, MB or GB for the Storage view.
func formatBytes(n int64) string {
	switch {
	case n <= 0:
		return "0 B"
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d kB", (n+512)>>10)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// libraryLimitForm draws the daily limit for keeping files: a choice of the offered limits, with what
// they cost the flash said beside it.
func libraryLimitForm(w http.ResponseWriter, token string, mgr *libraries.Manager) {
	cur := mgr.DailyLimitMB()
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "library-limit")
	fmt.Fprintf(w, `<div class="row"><div><label for="liblimit">%s</label><select id="liblimit" name="limit">`,
		tr("web_libraries_limit_label"))
	for _, mb := range libraries.DailyLimitChoicesMB {
		label := limitLabel(mb)
		if mb == libraries.DefaultDailyLimitMB {
			label = trf("web_libraries_limit_default_s", label)
		}
		sel := ""
		if mb == cur {
			sel = " selected"
		}
		fmt.Fprintf(w, `<option value="%d"%s>%s</option>`, mb, sel, html.EscapeString(label))
	}
	fmt.Fprintf(w, `</select></div></div><p class="note" style="margin:.2rem 0">%s</p>`, tr("web_libraries_limit_note"))
	if cur > libraries.DefaultDailyLimitMB {
		fmt.Fprintf(w, `<p class="note warn" style="margin:.2rem 0">%s</p>`, tr("web_libraries_limit_warning"))
	}
	fmt.Fprintf(w, `<p><button type="submit" class="quiet">%s</button></p></form>`, tr("web_libraries_limit_save"))
}

// limitLabel is a daily limit as the choice shows it: MB below a GB, GB from there.
func limitLabel(mb int) string {
	if mb >= 1024 && mb%1024 == 0 {
		return fmt.Sprintf("%d GB", mb/1024)
	}
	return fmt.Sprintf("%d MB", mb)
}

func saveLibraryLimit(r *http.Request) string {
	if !librariesHere() {
		return tr("web_libraries_not_here")
	}
	mb, err := strconv.Atoi(r.PostFormValue("limit"))
	if err != nil || !slices.Contains(libraries.DailyLimitChoicesMB, mb) {
		return tr("web_libraries_limit_bad")
	}
	if err := librariesManager().SetDailyLimitMB(mb); err != nil {
		return plainLibraryErr(err)
	}
	return ""
}
