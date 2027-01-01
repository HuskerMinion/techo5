package setup

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

// Photos for the slideshow, kept on the device (feature/home/photos.go). The browser shrinks each
// picture to the screen before it is sent - a phone's photo is megabytes and twelve million pixels,
// which this device takes seconds and a good share of its memory to decode - and sends them one at a
// time, so a hundred photos is a hundred small requests rather than one the device has to hold.

// maxPhoto is one upload, after the browser has shrunk it.
const maxPhoto = 8 << 20

func photosSection(w http.ResponseWriter, token string) {
	n := home.LocalPhotoCount()
	sectionOpen(w, "photos", tr("web_photos_title"), photosSummary(n)...)
	fmt.Fprintf(w, `<p style="margin:0">%s</p>
	 <label for="pics">%s</label>
	 <input id="pics" type="file" accept="image/*" multiple>
	 <p id="picsays" class="note">%s</p>
	 <script>
	 document.getElementById('pics').addEventListener('change', async (ev) => {
	   const say = document.getElementById('picsays');
	   const files = [...ev.target.files];
	   let done = 0, failed = 0;
	   for (const f of files) {
	     say.textContent = %s.replace('%%d', done + failed + 1).replace('%%d', files.length);
	     try {
	       const bmp = await createImageBitmap(f, {imageOrientation: 'from-image'});
	       const scale = Math.min(1, 1600 / Math.max(bmp.width, bmp.height));
	       const c = document.createElement('canvas');
	       c.width = Math.round(bmp.width * scale); c.height = Math.round(bmp.height * scale);
	       c.getContext('2d').drawImage(bmp, 0, 0, c.width, c.height);
	       const blob = await new Promise(r => c.toBlob(r, 'image/jpeg', 0.85));
	       const fd = new FormData(); fd.append('token', %q); fd.append('photo', blob, 'photo.jpg');
	       const r = await fetch('/setup/photo', {method: 'POST', body: fd});
	       if (r.ok) { done++; } else { failed++; say.textContent = await r.text(); }
	     } catch (e) { failed++; }
	   }
	   say.textContent = failed ? %s.replace('%%d', done).replace('%%d', failed) : %s.replace('%%d', done);
	   setTimeout(() => location.reload(), 1500);
	 });
	 </script>`, trf("web_photos_kept_d_of_d", n, home.MaxLocalPhotos), tr("web_photos_add_photos"), tr("web_photos_made_screen_sized"),
		trJS("web_photos_js_sending_d_of_d"), token, trJS("web_photos_js_d_added_d_failed"), trJS("web_photos_js_d_added"))
	if n > 0 {
		fmt.Fprint(w, `<form method="post" action="/setup/save">`)
		hidden(w, token, "photos-remove")
		fmt.Fprintf(w, `<p><label><input type="checkbox" name="sure" value="yes" style="width:auto"> %s</label></p>
		 <p><button type="submit" class="danger">%s</button></p></form>`, tr("web_photos_yes_remove_all"), tr("web_photos_remove_all"))
	}
	sectionClose(w)
}

// photosSummary is the line on the shut card: how many photos are kept.
func photosSummary(n int) []string {
	if n == 0 {
		return []string{tr("web_photos_none_kept")}
	}
	return []string{count(n, tr("web_photos_photo"), tr("web_photos_photos"))}
}

// photo takes one picture from the page's script.
func (f *Feature) photo(w http.ResponseWriter, r *http.Request) {
	token, in := f.session(r)
	if !in {
		http.Error(w, tr("web_photos_not_let_in"), http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, tr("web_photos_post_a_photo"), http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxPhoto+64<<10)
	if err := r.ParseMultipartForm(maxPhoto); err != nil {
		http.Error(w, tr("web_photos_too_big"), http.StatusBadRequest)
		return
	}
	// The form carries the session it came from, as every save does, so another site's page cannot
	// post a picture here with a browser's cookie.
	if !sameToken(r.FormValue("token"), token) {
		http.Error(w, tr("web_photos_not_from_page"), http.StatusForbidden)
		return
	}
	file, _, err := r.FormFile("photo")
	if err != nil {
		http.Error(w, tr("web_photos_no_photo_sent"), http.StatusBadRequest)
		return
	}
	defer file.Close()
	b, err := io.ReadAll(io.LimitReader(file, maxPhoto))
	if err != nil {
		http.Error(w, tr("web_photos_not_whole"), http.StatusBadRequest)
		return
	}
	if err := home.AddLocalPhoto(b); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.used()
	w.WriteHeader(http.StatusNoContent)
}

func removePhotos(r *http.Request) string {
	if r.PostFormValue("sure") != "yes" {
		return tr("web_photos_tick_the_box")
	}
	if err := home.RemoveLocalPhotos(); err != nil {
		return trf("web_photos_could_not_remove_s", err.Error())
	}
	slog.Info("setup page: the device's photos were removed")
	return ""
}
