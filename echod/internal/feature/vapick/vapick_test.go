package vapick

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// useConfig points the daemon's settings at a file of the test's, as the other feature tests do.
func useConfig(t *testing.T) {
	t.Helper()
	config.Use(filepath.Join(t.TempDir(), "state.json"))
}

func setVA(t *testing.T, url string, player int) {
	t.Helper()
	if err := config.Set().Video().On(true); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().VideoPick().Set(true, url, "vat_test", player); err != nil {
		t.Fatal(err)
	}
}

// vaServer is a stand-in Video Assistant: it records what it was asked and answers what the test says.
type vaServer struct {
	*httptest.Server
	mu       sync.Mutex
	queries  []string
	plays    []map[string]any
	posters  int
	searchOK bool
}

func newVAServer(t *testing.T, items string) *vaServer {
	t.Helper()
	v := &vaServer{searchOK: true}
	v.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer vat_test" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/search":
			q := r.URL.Query().Get("q")
			v.mu.Lock()
			v.queries = append(v.queries, q)
			v.mu.Unlock()
			w.Write([]byte(`{"query":` + jsonOf(q) + `,"items":` + items + `}`))
		case "/api/play":
			body, _ := io.ReadAll(r.Body)
			var j map[string]any
			json.Unmarshal(body, &j)
			v.mu.Lock()
			v.plays = append(v.plays, j)
			v.mu.Unlock()
		case "/api/plex/image/2":
			v.mu.Lock()
			v.posters++
			v.mu.Unlock()
			w.Header().Set("Content-Type", "image/png")
			var b bytes.Buffer
			png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 40, 60)))
			w.Write(b.Bytes())
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(v.Server.Close)
	return v
}

func jsonOf(s string) string { b, _ := json.Marshal(s); return string(b) }

func (v *vaServer) played() []map[string]any {
	v.mu.Lock()
	defer v.mu.Unlock()
	return append([]map[string]any(nil), v.plays...)
}

const twoMovies = `[
 {"ratingKey":"37755","title":"Dune","year":2021,"kind":"movie","library_id":2,"thumb":"/library/metadata/37755/thumb/1"},
 {"ratingKey":"41267","title":"Dune: Parte dos","year":"2024","kind":"movie","library_id":2,"thumb":""},
 {"title":"Dune on TV","kind":"airing"}
]`

func TestShowSearchesAndShows(t *testing.T) {
	useConfig(t)
	v := newVAServer(t, twoMovies)
	setVA(t, v.URL, 3)
	f := &Feature{}

	n, err := f.Show("dune")
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("%d results, want 2 (the airing is not playable): %v", n, f.State().Items)
	}
	st := f.State()
	if !st.Showing || st.Query != "dune" {
		t.Fatalf("not showing: %+v", st)
	}
	if st.Items[0].Year != "2021" || st.Items[1].Year != "2024" {
		t.Errorf("years %q %q, want 2021 and 2024 (a library that stores words reads the same)",
			st.Items[0].Year, st.Items[1].Year)
	}
	if v.queries[0] != "dune" {
		t.Errorf("asked %q", v.queries[0])
	}
}

func TestShowOffOrUnset(t *testing.T) {
	useConfig(t)
	f := &Feature{}
	if _, err := f.Show("dune"); err == nil {
		t.Fatal("the picker is off and it showed")
	}
	config.Set().VideoPick().Set(true, "", "", 0)
	if _, err := f.Show("dune"); err != errNoServer {
		t.Fatalf("an unconfigured server: %v", err)
	}
}

func TestTapPlaysAndCloses(t *testing.T) {
	useConfig(t)
	v := newVAServer(t, twoMovies)
	setVA(t, v.URL, 7)
	f := &Feature{}
	if _, err := f.Show("dune"); err != nil {
		t.Fatal(err)
	}

	f.Tap(1)

	plays := v.played()
	if len(plays) != 1 {
		t.Fatalf("%d plays", len(plays))
	}
	body := plays[0]
	if body["player_id"] != float64(7) {
		t.Errorf("player_id %v, want this device's 7", body["player_id"])
	}
	target, _ := body["target"].(map[string]any)
	if target["kind"] != "plex" || target["lib_id"] != float64(2) || target["rating_key"] != "41267" {
		t.Errorf("target %v, want the second row's plex target", target)
	}
	if f.Showing() {
		t.Error("the list stayed up after a play was sent")
	}
}

func TestTapRefusedKeepsTheList(t *testing.T) {
	useConfig(t)
	v := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/search" {
			w.Write([]byte(`{"items":[` + strings.TrimPrefix(strings.TrimSuffix(twoMovies, "]"), "[") + `]}`))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"detail":"no stream for this device"}`))
	}))
	defer v.Close()
	setVA(t, v.URL, 3)
	f := &Feature{}
	if _, err := f.Show("dune"); err != nil {
		t.Fatal(err)
	}

	f.Tap(0)

	if !f.Showing() {
		t.Fatal("the list went away when the server said no: another row can still be chosen")
	}
	if got := f.State().Note; got != NoteCantStart {
		t.Errorf("note %q, want the reason to show", got)
	}
}

func TestNobodyTappingClosesIt(t *testing.T) {
	useConfig(t)
	old := pickShown
	pickShown = 30 * time.Millisecond
	t.Cleanup(func() { pickShown = old })

	v := newVAServer(t, twoMovies)
	setVA(t, v.URL, 3)
	f := &Feature{}
	if _, err := f.Show("dune"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for f.Showing() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if f.Showing() {
		t.Fatal("nobody tapped and the list stayed up")
	}
}

func TestPostersFillIn(t *testing.T) {
	useConfig(t)
	v := newVAServer(t, twoMovies)
	setVA(t, v.URL, 3)
	f := &Feature{}
	if _, err := f.Show("dune"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if f.State().Items[0].Poster != nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	st := f.State()
	if st.Items[0].Poster == nil {
		t.Fatal("the poster never came")
	}
	if st.Items[1].Poster != nil {
		t.Error("a row with no thumb drew a poster anyway")
	}
	if v.posters != 1 {
		t.Errorf("%d poster calls, want 1", v.posters)
	}
}

func TestTapAnswerForAGoneListClosesNothing(t *testing.T) {
	// A tap whose play is still on its way when a new search goes up: the answer belongs to a list
	// nobody is looking at, so it must not take the new one down.
	useConfig(t)
	v := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/search":
			w.Write([]byte(`{"items":` + twoMovies + `}`))
		case "/api/play":
			time.Sleep(150 * time.Millisecond)
		}
	}))
	defer v.Close()
	setVA(t, v.URL, 3)
	f := &Feature{}
	if _, err := f.Show("dune"); err != nil {
		t.Fatal(err)
	}
	go f.Tap(0)
	time.Sleep(30 * time.Millisecond) // the play is on its way
	if _, err := f.Show("dune partes"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond) // the old play lands
	if !f.Showing() {
		t.Fatal("the answer to a tap on the old list took the new one away")
	}
}

func TestCloseTakesItAway(t *testing.T) {
	useConfig(t)
	v := newVAServer(t, twoMovies)
	setVA(t, v.URL, 3)
	f := &Feature{}
	if _, err := f.Show("dune"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if f.Showing() {
		t.Fatal("the × was pressed and the list stayed")
	}
}

func TestYearText(t *testing.T) {
	for _, c := range []struct{ raw, want string }{
		{`2021`, "2021"}, {`"2008"`, "2008"}, {`null`, ""}, {"", ""}, {`[1]`, ""},
	} {
		if got := yearText(json.RawMessage(c.raw)); got != c.want {
			t.Errorf("%s: %q, want %q", c.raw, got, c.want)
		}
	}
}

func TestTheSameFilmInTwoLibrariesIsOneRow(t *testing.T) {
	// A live server showed Dune twice: the same ratingKey in two libraries of one Plex. The
	// picker asks what to watch, and the same film twice is not two choices.
	useConfig(t)
	v := newVAServer(t, `[
	 {"ratingKey":"37755","title":"Dune","year":2021,"kind":"movie","library_id":2,"thumb":""},
	 {"ratingKey":"99","title":"Dune: Parte dos","year":2024,"kind":"movie","library_id":2,"thumb":""},
	 {"ratingKey":"37755","title":"Dune","year":2021,"kind":"movie","library_id":5,"thumb":""}
	]`)
	setVA(t, v.URL, 3)
	f := &Feature{}
	n, err := f.Show("dune")
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("%d rows, want 2: %+v", n, f.State().Items)
	}
	if f.State().Items[0].LibraryID != 2 {
		t.Error("the row kept is not the one the server ranked first")
	}
}
