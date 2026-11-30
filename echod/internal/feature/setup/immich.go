package setup

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

// Photos from an Immich server, read by the device itself (feature/home/immich.go): the server's
// address and an API key, then an album or the whole library as the slideshow's photos. The key is a
// secret - it opens the owner's whole library - so the page only ever says one is kept, as it does for
// a calendar's address.

// immichAsk is how long saving a server waits for Immich to answer with its albums.
const immichAsk = 8 * time.Second

// immichListAsk is the most asking Immich for its album list for the page may take. The page itself
// waits less (lookup.go).
const immichListAsk = 5 * time.Second

// immichAnswer is Immich's album list, or why there is none.
type immichAnswer struct {
	albums []home.ImmichAlbum
	err    error
}

// immichLookup keeps Immich's answer, so a draw of the tab does not wait for it each time.
var immichLookup = &lookup[immichAnswer]{ask: immichListAsk}

func immichSection(w http.ResponseWriter, token string) {
	srv := config.Get().Home.Immich
	source, _, _ := home.Get().SlideshowSettings()
	sectionOpen(w, "immich", tr("web_immich_title"), immichSummary(srv, source)...)
	// Saving waits for Immich to list the albums (immichAsk).
	fmt.Fprintf(w, `<p style="margin:0">%s</p>
	 <form method="post" action="/setup/save"%s>`, tr("web_immich_intro"), busy(busyImmich))
	hidden(w, token, "immich")
	keyNote := tr("web_immich_key_where")
	if srv.Key != "" {
		keyNote = tr("web_immich_key_replace")
	}
	fmt.Fprintf(w, `<label for="immichsrv">%s</label>
	 <input id="immichsrv" name="server" value="%s" placeholder="http://192.168.1.20:2283" autocomplete="off">
	 %s
	 <p class="note">%s %s</p>
	 <p><button type="submit">%s</button></p></form>`,
		tr("web_immich_server_address"), html.EscapeString(srv.Server),
		secretField("immichkey", tr("web_immich_api_key"), "key", srv.Key != "", ""), keyNote, tr("web_immich_key_stays"), tr("web_save"))
	if srv.Set() {
		immichAlbumForm(w, token, srv)
		immichShowForm(w, token)
		fmt.Fprint(w, `<form method="post" action="/setup/save">`)
		hidden(w, token, "immich-forget")
		fmt.Fprintf(w, `<p><button type="submit" class="danger">%s</button></p></form>`, tr("web_immich_forget_server"))
	}
	sectionClose(w)
}

// immichSummary is the line on the shut card: whether a server is set, and what of it the slideshow
// shows. The key is never said.
func immichSummary(srv config.Immich, source string) []string {
	switch {
	case srv.Server == "":
		return []string{tr("web_immich_not_set_up")}
	case !srv.Set():
		return []string{tr("web_immich_no_api_key_yet")}
	case source == home.ImmichAll:
		return []string{tr("web_immich_set_up"), tr("web_immich_sum_whole_library")}
	case strings.HasPrefix(source, home.ImmichAlbumPrefix):
		return []string{tr("web_immich_set_up"), tr("web_immich_sum_an_album")}
	}
	return []string{tr("web_immich_set_up"), tr("web_immich_sum_not_in_slideshow")}
}

// immichAlbumForm offers the whole library and each album as the slideshow's photos, with the one
// showing now chosen.
func immichAlbumForm(w http.ResponseWriter, token string, srv config.Immich) {
	// Asked through a lookup (lookup.go): an Immich that is down does not hold the page up.
	a, ok := immichLookup.get(waitFor(context.Background(), w), lookupKey(srv.Server, srv.Key), func(ctx context.Context) immichAnswer {
		albums, err := home.ImmichAlbums(ctx, srv)
		return immichAnswer{albums, err}
	})
	if !ok {
		fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_immich_asking_albums"))
		return
	}
	albums, err := a.albums, a.err
	if err != nil {
		fmt.Fprintf(w, `<p class="note">%s</p>`, trf("web_immich_albums_not_listed_s", html.EscapeString(err.Error())))
		return
	}
	source, _, _ := home.Get().SlideshowSettings()
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "immich-album")
	fmt.Fprintf(w, `<label for="immichalbum">%s</label><select id="immichalbum" name="source">`, tr("web_immich_photos_to_show"))
	option := func(value, label string) {
		sel := ""
		if value == source {
			sel = " selected"
		}
		fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, html.EscapeString(value), sel, html.EscapeString(label))
	}
	option(home.ImmichAll, tr("web_immich_whole_library"))
	for _, a := range albums {
		option(home.ImmichAlbumPrefix+a.ID, trf("web_immich_album_s_d_photos", a.Name, a.Photos))
	}
	fmt.Fprintf(w, `</select>
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`, tr("web_immich_album_note"), tr("web_immich_show_these"))
}

// immichShowForm is which of Immich's photos to show, and how: its favorites only, the days they were
// taken, a person; two tall ones side by side; the day and place under each.
func immichShowForm(w http.ResponseWriter, token string) {
	favorites, from, to, person := home.Get().ImmichFilters()
	checked := func(on bool) string {
		if on {
			return " checked"
		}
		return ""
	}
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "immich-show")
	fmt.Fprintf(w, `<p><label><input type="checkbox" name="favorites" value="yes" style="width:auto"%s> %s</label></p>
	 <label for="immichfrom">%s</label><input id="immichfrom" name="from" type="date" value="%s">
	 <label for="immichto">%s</label><input id="immichto" name="to" type="date" value="%s">
	 <label for="immichperson">%s</label><input id="immichperson" name="person" value="%s" maxlength="100" autocomplete="off" placeholder="%s">
	 <p class="note">%s</p>`,
		checked(favorites), tr("web_immich_favorites_only"), tr("web_immich_taken_from"), html.EscapeString(from),
		tr("web_immich_taken_through"), html.EscapeString(to), tr("web_immich_of_this_person"), html.EscapeString(person),
		trAttr("web_immich_person_placeholder"), tr("web_immich_leave_empty"))
	if home.PairsHere() {
		fmt.Fprintf(w, `<p><label><input type="checkbox" name="pairs" value="yes" style="width:auto"%s> %s</label></p>`,
			checked(home.Get().SlideshowPairs()), tr("web_immich_photo_pairs"))
	}
	fmt.Fprintf(w, `<p><label><input type="checkbox" name="caption" value="yes" style="width:auto"%s> %s</label></p>
	 <p><button type="submit">%s</button></p></form>`, checked(home.Get().SlideshowCaption()), tr("web_immich_caption"), tr("web_save"))
}

// saveImmichShow keeps which of Immich's photos to show, and how.
func saveImmichShow(r *http.Request) string {
	if !config.Get().Home.Immich.Set() {
		return tr("web_immich_save_server_first")
	}
	if err := home.Get().SetImmichDays(r.PostFormValue("from"), r.PostFormValue("to")); err != nil {
		return err.Error()
	}
	h := home.Get()
	h.SetImmichFavorites(r.PostFormValue("favorites") == "yes")
	h.SetImmichPerson(r.PostFormValue("person"))
	if home.PairsHere() {
		h.SetSlideshowPairs(r.PostFormValue("pairs") == "yes")
	}
	h.SetSlideshowCaption(r.PostFormValue("caption") == "yes")
	slog.Info("setup page: which Immich photos to show was set")
	return ""
}

// saveImmich keeps a server and key, once Immich has answered with them.
func saveImmich(r *http.Request) string {
	cur := config.Get().Home.Immich
	server, err := home.CheckImmichServer(r.PostFormValue("server"))
	if err != nil {
		return err.Error()
	}
	key := strings.TrimSpace(r.PostFormValue("key"))
	if strings.ContainsAny(key, " \r\n\t") {
		return tr("web_immich_key_one_word")
	}
	if key == "" {
		if cur.Key == "" || server != cur.Server {
			// A kept key goes only to the server it was given for.
			return tr("web_immich_paste_key")
		}
		key = cur.Key
	}
	next := config.Immich{Server: server, Key: key}
	if server == cur.Server {
		next.Album, next.AlbumID = cur.Album, cur.AlbumID
	}
	ctx, cancel := context.WithTimeout(context.Background(), immichAsk)
	defer cancel()
	albums, err := home.ImmichAlbums(ctx, next)
	if err != nil {
		if errors.Is(err, home.ErrImmichKey) {
			return tr("web_immich_refused_key")
		}
		return trf("web_immich_could_not_reach_s", err.Error())
	}
	if err := config.Set().Home().Immich(next); err != nil {
		return trf("web_immich_could_not_keep_s", err.Error())
	}
	immichLookup.forget() // the albums are asked for again, of the server as it is now saved
	if cur.Server != "" && server != cur.Server {
		home.Get().ResetImmich() // the photos listed, and an album chosen, were the other server's
	}
	host := ""
	if u, err := url.Parse(server); err == nil {
		host = u.Host
	}
	slog.Info("setup page: an Immich server was set", "host", host, "albums", len(albums))
	return ""
}

// chooseImmichAlbum makes the whole library or an album the slideshow's photos.
func chooseImmichAlbum(r *http.Request) string {
	if !config.Get().Home.Immich.Set() {
		return tr("web_immich_save_server_first")
	}
	source := r.PostFormValue("source")
	if !home.ImmichSourceOK(source) {
		return tr("web_immich_not_an_album")
	}
	_, album := strings.CutPrefix(source, home.ImmichAlbumPrefix)
	home.Get().SetSlideshowSource(source)
	slog.Info("setup page: the slideshow shows Immich's photos", "album", album)
	return ""
}

// forgetImmich drops the server and its key, and the slideshow's photos with them if they were
// Immich's.
func forgetImmich() string {
	if source, _, _ := home.Get().SlideshowSettings(); home.IsImmich(source) {
		home.Get().SetSlideshowSource("")
	}
	if err := config.Set().Home().Immich(config.Immich{}); err != nil {
		return trf("web_immich_could_not_forget_s", err.Error())
	}
	immichLookup.forget()
	slog.Info("setup page: the Immich server was forgotten")
	return ""
}
