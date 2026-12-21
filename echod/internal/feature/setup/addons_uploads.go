//go:build !panel

package setup

import (
	"fmt"
	"html"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Sounds the owner uploads for an add-on granted sound.upload (upload1, #962): a list with Delete on
// its card, and an upload form, behind the page's let-in like every form here. An upload is its own
// request, as a sound of the device's is (sounds.go): the page's token first, then which add-on, then
// the file, read in that order and never past the most a sound may be. The file's name is made a
// sound's name (addonapi.UploadName), never a path. The device keeps it in the add-on's own folder
// (feature/addons, UploadsName), checked as a pinned sound is; nothing is written but at upload and
// delete.

func init() {
	routes["/setup/addonsound"] = (*Feature).addonSound
	saves["addon-sound-delete"] = saveAddonSoundDelete
}

// soundUploader is the add-on host's side of the card; a variable for tests.
type soundUploader interface {
	Uploads(id string) (addonapi.Uploads, bool)
	SaveUpload(id, name string, r io.Reader) error
	DeleteUpload(id, name string) error
}

var uploadsHost = func() soundUploader { return addonhost.Get() }

// addonSounds is the add-on's uploaded sounds on its card, when it is granted sound.upload.
func addonSounds(w http.ResponseWriter, token, id string) {
	u, ok := uploadsHost().Uploads(id)
	if ok {
		addonSoundsForm(w, token, id, u)
	}
}

// addonSoundsForm is the list with a Delete for each, how much of the quota they use, and the upload.
func addonSoundsForm(w http.ResponseWriter, token, id string, u addonapi.Uploads) {
	fmt.Fprintf(w, `<details><summary>%s</summary>`, tr("web_addons_its_sounds"))
	fmt.Fprintf(w, `<p class="note" style="margin:.4rem 0">%s</p>`,
		trf("web_addons_sounds_used_d_d_s_s", len(u.Uploads), u.Max, fileSize(u.Used), fileSize(u.Quota)))
	if len(u.Uploads) == 0 {
		fmt.Fprintf(w, `<p style="margin:.4rem 0">%s</p>`, tr("web_addons_sounds_none"))
	}
	for _, s := range u.Uploads {
		fmt.Fprint(w, `<form method="post" action="/setup/save" class="btns" style="margin:.3rem 0;align-items:center">`)
		hidden(w, token, "addon-sound-delete")
		fmt.Fprintf(w, `<input type="hidden" name="id" value="%s"><input type="hidden" name="name" value="%s">
		 <code style="flex:1">%s</code> <span class="note">%s</span> <button type="submit" class="quiet danger">%s</button></form>`,
			html.EscapeString(id), html.EscapeString(s.Name), html.EscapeString(s.Name), fileSize(s.Bytes), tr("web_delete"))
	}
	// The token comes first and the add-on next, ahead of the file: the order the fields are in is the
	// order the browser sends them, and the order the device reads them in.
	fmt.Fprintf(w, `<form method="post" action="/setup/addonsound" enctype="multipart/form-data"%s
	 style="margin:.6rem 0 0;display:flex;gap:.5rem;flex-wrap:wrap;align-items:center">
	 <input type="hidden" name="token" value="%s"><input type="hidden" name="id" value="%s">
	 <input type="file" name="file" accept=".wav,audio/wav" required style="width:auto;flex:1;min-width:12rem" aria-label="%s">
	 <button type="submit" class="quiet">%s</button></form>`,
		busy(busySound), html.EscapeString(token), html.EscapeString(id), trAttr("web_addons_sounds_file_aria"), tr("web_sounds_upload"))
	fmt.Fprintf(w, `<p class="note">%s</p></details>`,
		trf("web_addons_sounds_note_d_d", int(addonapi.MaxWAVLength.Seconds()), addonapi.MaxWAV>>10))
}

// addonSound takes one sound for an add-on: the token, then the add-on's id, then the file. The token is
// checked before anything else is read. The page comes back to the add-on's row, saying whether it was
// kept and if not why, as a save does.
func (f *Feature) addonSound(w http.ResponseWriter, r *http.Request) {
	token, in := f.session(r)
	if !in {
		notLetIn(w)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, tr("web_sounds_post_a_sound"), http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, addonapi.MaxWAV+64<<10)
	mr, err := r.MultipartReader()
	if err != nil {
		http.Error(w, tr("web_sounds_not_a_sound_from_page"), http.StatusBadRequest)
		return
	}
	// The form carries the session it came from, as every save does, so another site's page cannot
	// post a sound here with a browser's cookie.
	p, err := mr.NextPart()
	if err != nil || p.FormName() != "token" {
		http.Error(w, tr("web_sounds_not_from_page"), http.StatusForbidden)
		return
	}
	got, err := io.ReadAll(io.LimitReader(p, 256))
	if err != nil || !sameToken(string(got), token) {
		http.Error(w, tr("web_sounds_not_from_page"), http.StatusForbidden)
		return
	}
	id, problem := receiveAddonSound(mr)
	to := back("addon-sound", "saved", "1")
	if problem != "" {
		slog.Warn("setup page: a sound for an add-on was refused", "addon", id, "problem", problem)
		to = back("addon-sound", "problem", problem)
	} else {
		f.used()
	}
	http.Redirect(w, r, backAddon(to, id), http.StatusSeeOther)
}

// receiveAddonSound reads which add-on, then the file, and keeps it; the add-on's id when it is one, and
// what went wrong, or "".
func receiveAddonSound(mr *multipart.Reader) (string, string) {
	p, err := mr.NextPart()
	if err != nil || p.FormName() != "id" {
		return "", tr("web_addons_not_an_addon")
	}
	b, err := io.ReadAll(io.LimitReader(p, 64))
	id := string(b)
	if err != nil || !catalog.ValidID(id) {
		return "", tr("web_addons_not_an_addon")
	}
	p, err = mr.NextPart()
	if tooLarge(err) {
		return id, tooBigAddonSound()
	}
	if err != nil || p.FormName() != "file" {
		return id, tr("web_sounds_no_file")
	}
	name, err := addonapi.UploadName(p.FileName())
	if err != nil {
		return id, err.Error()
	}
	body := &readErr{r: p}
	if err := uploadsHost().SaveUpload(id, name, body); err != nil {
		if tooLarge(body.err) {
			return id, tooBigAddonSound()
		}
		return id, err.Error()
	}
	return id, ""
}

// tooBigAddonSound is what a sound over the most a request may be is told.
func tooBigAddonSound() string { return trf("web_addons_sounds_too_big_d", addonapi.MaxWAV>>10) }

// saveAddonSoundDelete deletes one sound uploaded for an add-on.
func saveAddonSoundDelete(r *http.Request) string {
	id, problem := addonID(r)
	if problem != "" {
		return problem
	}
	if err := uploadsHost().DeleteUpload(id, r.PostFormValue("name")); err != nil {
		return err.Error()
	}
	return ""
}
