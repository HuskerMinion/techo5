package setup

import (
	"context"
	"errors"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

func TestPhotoSourceRendersAndBrowses(t *testing.T) {
	f, c := in(t)
	SetScreen(&ScreenChoices{
		Styles:  []string{"Classic"},
		Current: func() int { return 0 },
		Choose:  func(int) {},
	})
	t.Cleanup(func() { SetScreen(nil) })

	root := "media-source://media_source/photos/."
	tree := map[string]hass.Media{
		home.MediaRoot: {
			Title: "Media", ID: home.MediaRoot, CanExpand: true,
			Children: []hass.Media{
				{Title: "photos", ID: root, CanExpand: true},
			},
		},
		root: {
			Title: "photos", ID: root, CanExpand: true,
			Children: []hass.Media{
				{Title: "2024", ID: "media-source://media_source/photos/2024", CanExpand: true},
				{Title: "Private", ID: "media-source://media_source/photos/Private", CanExpand: true},
				{Title: "@eaDir", ID: "media-source://media_source/photos/@eaDir", CanExpand: true},
				{Title: "pic.jpg", ID: "media-source://media_source/photos/pic.jpg", Kind: "image/jpeg", CanPlay: true},
			},
		},
	}

	oldBrowse := browsePhotoFolder
	browsePhotoFolder = func(_ context.Context, id string) (hass.Media, error) {
		if m, ok := tree[id]; ok {
			return m, nil
		}
		return hass.Media{}, errors.New("not found")
	}
	photoFolders.forget()
	t.Cleanup(func() {
		browsePhotoFolder = oldBrowse
		photoFolders.forget()
	})

	if !hasScreen {
		w := httptest.NewRecorder()
		screenSection(w, "tok")
		if strings.Contains(w.Body.String(), "Photo source") {
			t.Error("a device without a screen rendered Photo source")
		}
		if p := savePhotoSource(form(url.Values{})); p == "" {
			t.Error("a device without a screen saved Photo source")
		}
		if p := savePhotoSourcePick(form(url.Values{"source": {root}})); p == "" {
			t.Error("a device without a screen picked a Photo source")
		}
		return
	}

	home.Get().SetSlideshowSource(root)
	home.Get().SetSlideshowSubfolders(true)
	home.Get().SetSlideshowExclude([]string{"Private", "2020/*_raw"})

	// Closed picker shows current source name ("photos", not "."), Browse link, textarea with custom
	// patterns, and top-level folder checkboxes (with Private ticked and @eaDir omitted).
	body := get(f, "/setup?tab=screen", c).Body.String()
	for _, want := range []string{
		"Photo source",
		"Current source: <strong>photos</strong>",
		"Browse folders",
		`name="what" value="photosource"`,
		`name="subfolders" value="yes" style="width:auto" checked`,
		`>2020/*_raw</textarea>`,
		`name="exclude_folder" value="Private" style="width:auto" checked`,
		`name="exclude_folder" value="2024" style="width:auto"> 2024`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("screen tab missing %q", want)
		}
	}
	if strings.Contains(body, "@eaDir") {
		t.Error("system folder @eaDir was listed in folder checkboxes")
	}

	// Opening the folder picker with ?folder= opens the Screen card and renders Use this folder, Up,
	// Close, and the child folder links.
	pickerBody := get(f, "/setup?tab=screen&folder="+url.QueryEscape(root), c).Body.String()
	for _, want := range []string{
		`<details class="card" id="sec-screen" open>`,
		`name="what" value="photosource-pick"`,
		`name="source" value="media-source://media_source/photos/."`,
		"Use this folder",
		">Up<",
		">Close<",
		">2024</a>",
		">Private</a>",
	} {
		if !strings.Contains(pickerBody, want) {
			t.Errorf("picker view missing %q", want)
		}
	}
	if strings.Contains(pickerBody, "@eaDir") {
		t.Error("picker listed NAS system folder @eaDir")
	}
}

func TestPhotoSourcePostsSaveAndPick(t *testing.T) {
	if !hasScreen {
		t.Skip("Show and Spot only")
	}
	f, c := in(t)
	SetScreen(&ScreenChoices{
		Styles:  []string{"Classic"},
		Current: func() int { return 0 },
		Choose:  func(int) {},
	})
	t.Cleanup(func() {
		SetScreen(nil)
		photoFolders.forget()
	})

	// Pick a folder with "Use this folder".
	chosen := "media-source://media_source/photos/2024"
	to := post(t, f, c, url.Values{"what": {"photosource-pick"}, "source": {chosen}})
	if to.Query().Get("tab") != "screen" || to.Query().Get("saved") != "1" || to.Query().Get("at") != "screen" || to.Fragment != "sec-screen" {
		t.Fatalf("photosource-pick redirected to %s", to)
	}
	if got := config.Get().Home.Slideshow.Source; got != chosen {
		t.Errorf("saved source = %q, want %q", got, chosen)
	}

	// Save subfolders + textarea + ticked folder checkboxes together.
	v := url.Values{
		"what":           {"photosource"},
		"subfolders":     {"yes"},
		"exclude":        {"2020/*_raw\n /tmp/ "},
		"exclude_folder": {"Private", "Receipts"},
	}
	to = post(t, f, c, v)
	if to.Query().Get("tab") != "screen" || to.Query().Get("saved") != "1" || to.Query().Get("at") != "screen" || to.Fragment != "sec-screen" {
		t.Fatalf("photosource redirected to %s", to)
	}
	s := config.Get().Home.Slideshow
	if s.TopOnly {
		t.Error("subfolders=yes saved TopOnly=true")
	}
	wantEx := []string{"2020/*_raw", "tmp", "Private", "Receipts"}
	if !slices.Equal(s.Exclude, wantEx) {
		t.Errorf("saved Exclude = %q, want %q", s.Exclude, wantEx)
	}

	// Unticking subfolders and clearing excludes saves both.
	to = post(t, f, c, url.Values{"what": {"photosource"}, "exclude": {""}})
	if to.Query().Get("problem") != "" {
		t.Fatalf("clearing excludes failed: %s", to)
	}
	s = config.Get().Home.Slideshow
	if !s.TopOnly {
		t.Error("omitting subfolders did not set TopOnly=true")
	}
	if len(s.Exclude) != 0 {
		t.Errorf("clearing excludes left %q", s.Exclude)
	}
}

func TestPhotoParentIDAndScanLine(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	for _, tc := range []struct {
		id, want string
	}{
		{"", ""},
		{home.MediaRoot, ""},
		{"media-source://media_source/photos/.", home.MediaRoot},
		{"media-source://media_source/photos/2024", "media-source://media_source/photos/."},
		{"media-source://media_source/photos/2024/Trip", "media-source://media_source/photos/2024"},
		{"media-source://immich/album-1", "media-source://immich"},
		{"media-source://immich", home.MediaRoot},
		{home.ImmichAll, home.MediaRoot},
		{home.ImmichAlbumPrefix + "abc", home.ImmichAll},
	} {
		if got := photoParentID(tc.id); got != tc.want {
			t.Errorf("photoParentID(%q) = %q, want %q", tc.id, got, tc.want)
		}
	}

	at := time.Date(2026, 6, 1, 14, 5, 0, 0, time.Local)
	if got := photoScanLine(home.SlideshowScan{}); got != "" {
		t.Errorf("empty scan line = %q, want empty", got)
	}
	if got := photoScanLine(home.SlideshowScan{Photos: 8412, Folders: 212, LeftOut: 3, At: at}); got != "8,412 photos in 212 folders, 3 folders left out, scanned 14:05" {
		t.Errorf("full scan line = %q", got)
	}
	if got := photoScanLine(home.SlideshowScan{Photos: 1, Folders: 1, LeftOut: 1, At: at}); got != "1 photo in 1 folder, 1 folder left out, scanned 14:05" {
		t.Errorf("singular scan line = %q", got)
	}
	if got := photoScanLine(home.SlideshowScan{Photos: 42, Folders: 5, LeftOut: 0, At: at}); got != "42 photos in 5 folders, scanned 14:05" {
		t.Errorf("no-leftout scan line = %q", got)
	}
}

func TestPhotoSourceMultiSourceMemoriesAndHiddenPosts(t *testing.T) {
	if !hasScreen {
		t.Skip("Show and Spot only")
	}
	f, c := in(t)
	SetScreen(&ScreenChoices{
		Styles:  []string{"Classic"},
		Current: func() int { return 0 },
		Choose:  func(int) {},
	})
	t.Cleanup(func() {
		SetScreen(nil)
		photoFolders.forget()
	})

	primary := "media-source://media_source/photos/."
	extra := "media-source://media_source/trips/."
	tree := map[string]hass.Media{
		primary: {Title: "photos", ID: primary, CanExpand: true},
		extra:   {Title: "trips", ID: extra, CanExpand: true},
	}
	oldBrowse := browsePhotoFolder
	browsePhotoFolder = func(_ context.Context, id string) (hass.Media, error) {
		if m, ok := tree[id]; ok {
			return m, nil
		}
		return hass.Media{}, errors.New("not found")
	}
	t.Cleanup(func() { browsePhotoFolder = oldBrowse })

	home.Get().SetSlideshowSource(primary)

	// Picker on another folder shows "Add this folder too" beside "Use this folder".
	pickerBody := get(f, "/setup?tab=screen&folder="+url.QueryEscape(extra), c).Body.String()
	for _, want := range []string{
		`name="what" value="photosource-pick"`,
		`name="what" value="photosource-add"`,
		"Use this folder",
		"Add this folder too",
	} {
		if !strings.Contains(pickerBody, want) {
			t.Errorf("picker missing %q", want)
		}
	}

	// Add extra source via photosource-add.
	to := post(t, f, c, url.Values{"what": {"photosource-add"}, "source": {extra}})
	if to.Query().Get("tab") != "screen" || to.Query().Get("saved") != "1" {
		t.Fatalf("photosource-add redirected to %s", to)
	}
	if got := config.Get().Home.Slideshow.Sources; !slices.Equal(got, []string{extra}) {
		t.Fatalf("Sources = %q, want [%s]", got, extra)
	}

	// Turn on memories via photosource post.
	to = post(t, f, c, url.Values{"what": {"photosource"}, "subfolders": {"yes"}, "memories": {"yes"}})
	if to.Query().Get("saved") != "1" {
		t.Fatalf("photosource memories save redirected to %s", to)
	}
	if !config.Get().Home.Slideshow.Memories {
		t.Error("memories=yes did not save Memories=true")
	}

	// Seed hidden items and verify setup page renders the sources list, memories checkbox, and hidden list.
	h1 := "media-source://media_source/photos/Vacation/bad.jpg"
	h2 := "media-source://media_source/photos/Private"
	sh := config.Get().Home.Slideshow
	sh.Hidden = []string{h1, h2}
	if err := config.Set().Home().Slideshow(sh); err != nil {
		t.Fatal(err)
	}

	body := get(f, "/setup?tab=screen", c).Body.String()
	for _, want := range []string{
		"Sources",
		`<span class="chip">primary</span>`,
		`name="what" value="photosource-remove"`,
		`name="memories" value="yes" style="width:auto" checked`,
		"Hidden photos and folders",
		"<strong>bad.jpg</strong>",
		"in photos/Vacation",
		"<strong>Private</strong>",
		`name="what" value="photosource-unhide"`,
		`name="what" value="photosource-unhide-all"`,
		"Unhide all",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("screen tab missing %q", want)
		}
	}

	// Unhide one item, then unhide all.
	to = post(t, f, c, url.Values{"what": {"photosource-unhide"}, "id": {h1}})
	if to.Query().Get("saved") != "1" {
		t.Fatalf("photosource-unhide redirected to %s", to)
	}
	if got := config.Get().Home.Slideshow.Hidden; !slices.Equal(got, []string{h2}) {
		t.Errorf("Hidden after unhide one = %q, want [%s]", got, h2)
	}

	to = post(t, f, c, url.Values{"what": {"photosource-unhide-all"}})
	if to.Query().Get("saved") != "1" {
		t.Fatalf("photosource-unhide-all redirected to %s", to)
	}
	if got := config.Get().Home.Slideshow.Hidden; len(got) != 0 {
		t.Errorf("Hidden after unhide all = %q, want empty", got)
	}

	// Remove extra source.
	to = post(t, f, c, url.Values{"what": {"photosource-remove"}, "source": {extra}})
	if to.Query().Get("saved") != "1" {
		t.Fatalf("photosource-remove redirected to %s", to)
	}
	if got := config.Get().Home.Slideshow.Sources; len(got) != 0 {
		t.Errorf("Sources after remove = %q, want empty", got)
	}
}
