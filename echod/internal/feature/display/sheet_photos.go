//go:build !dot

package display

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// The slideshow's photo folder, picked on the screen: a list of Home Assistant's media folders to
// tap through, a level at a time, with Use this folder at the top of each and Back to the one above.

// photosRoot is where the folder list starts: every media source Home Assistant has.
const photosRoot = "media-source://media_source"

// folderView is the folder open in the list, and how it was reached.
type folderView struct {
	id, title string
	stack     []string // the folders above, nearest last, for Back
	folders   []hass.Media
	photos    int
	loading   bool
	problem   string
}

// slideshowRows are the Display card's rows for where the photos come from, shown while the
// slideshow is on.
func slideshowRows(demo bool) []settingRow {
	source, shuffle, subfolders := home.Get().SlideshowSettings()
	folder := folderLabel(source)
	if demo && source != "" {
		folder = "Photos" // folder names are often people and places
	}
	art := settingRow{id: "weatherart", label: tr("ui_weather_art"), sub: tr("ui_a_landscape_for_the_weather_in_place_of_photos"), kind: ctlChoice, value: weatherArtLabels()[weatherArtIndex()]}
	if home.Get().SlideshowArtInstead() {
		return []settingRow{art} // the photos' own settings wait until weather art is not replacing them
	}
	rows := []settingRow{
		art,
		{id: "photofolder", label: tr("ui_photo_folder"), kind: ctlChoice, value: folder},
		{id: "photoevery", label: tr("time_per_photo"), kind: ctlChoice, value: everyLabel(home.Get().SlideshowEvery())},
		{id: "shuffle", label: tr("ui_shuffle_photos"), kind: ctlToggle, on: shuffle},
		{id: "subfolders", label: tr("ui_include_subfolders"), sub: tr("ui_every_folder_inside_the_one_chosen"), kind: ctlToggle, on: subfolders},
		{id: "wholephoto", label: tr("ui_show_whole_photo"), sub: tr("ui_all_of_it_with_blurred_sides_off_fills_the_screen"), kind: ctlToggle, on: home.Get().SlideshowWholePhoto()},
	}
	if home.PairsHere() {
		rows = append(rows, settingRow{id: "photopairs", label: tr("ui_photo_pairs"), sub: tr("ui_two_tall_photos_side_by_side"), kind: ctlToggle, on: home.Get().SlideshowPairs()})
	}
	// The day each photo was taken, from any source (#502): Immich says where too.
	rows = append(rows, settingRow{id: "photocaption", label: tr("ui_date_and_place"), sub: tr("ui_on_the_screensaver_under_each_photo"), kind: ctlToggle, on: home.Get().SlideshowCaption()})
	// Each photo's time going, along the foot or round the edge (#656).
	rows = append(rows, settingRow{id: "photocountdown", label: tr("ui_photo_countdown"), sub: tr("ui_photo_countdown_sub"), kind: ctlToggle, on: home.Get().SlideshowCountdown()})
	if home.IsImmich(source) {
		// Immich's own: its favorites. A person and the days to show are set on the setup page or in Home
		// Assistant, which have a keyboard.
		rows = append(rows,
			settingRow{id: "immichfav", label: tr("ui_favorites_only"), sub: tr("ui_the_photos_marked_as_favorites_in_immich"), kind: ctlToggle, on: home.Get().ImmichFavorites()},
		)
	}
	return rows
}

// weatherArtModes is the order the Weather art row offers, matching weatherArtLabels.
var weatherArtModes = []string{"", config.SlideshowArtInstead, config.SlideshowArtBetween}

func weatherArtIndex() int {
	switch home.Get().SlideshowArtMode() {
	case config.SlideshowArtInstead:
		return 1
	case config.SlideshowArtBetween:
		return 2
	}
	return 0
}

// The Time per photo row's choices. everyIndex is the one in force, -1 for a time set from Home
// Assistant, which takes any number of seconds, that is not one of them.
var (
	everyOptions   = []string{"15 seconds", "30 seconds", "1 minute", "2 minutes", "5 minutes", "15 minutes", "1 hour"}
	everyDurations = []time.Duration{15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour}
)

func everyIndex() int { return slices.Index(everyDurations, home.Get().SlideshowEvery()) }

// everyLabel is the time in force as the row says it: the choice it is, or the time itself (#1212), in
// whole minutes where it is that and in seconds where not.
func everyLabel(d time.Duration) string {
	if i := slices.Index(everyDurations, d); i >= 0 {
		return everyOptions[i]
	}
	if d%time.Minute == 0 {
		return fmt.Sprintf("%d minutes", d/time.Minute)
	}
	return fmt.Sprintf("%d seconds", d/time.Second)
}

// folderLabel is a media source id as the Photo folder row names it: its last folder.
func folderLabel(id string) string {
	if id == "" {
		return tr("ui_none_chosen")
	}
	if id == home.LocalPhotos {
		return tr("ui_on_this_device")
	}
	if home.IsImmich(id) {
		return home.ImmichSourceName(id)
	}
	if name := home.MediaFolderSegment(id); name != "" {
		return name
	}
	return tr("ui_all_photos")
}

// folderPicker is the folder list as a list of choices: Use this folder, Back when there is a folder
// above, then the folders inside.
func folderPicker(f folderView, demo bool) pickerView {
	title := f.title
	if demo {
		title = "Photos"
	}
	switch {
	case f.loading:
		return pickerView{title: title, opts: []string{tr("ui_photo_picker_opening")}, cur: -1}
	case f.problem != "":
		return pickerView{title: title, opts: []string{tr("ui_photo_picker_open_failed"), f.problem, "‹ " + tr("back")}, cur: -1}
	}
	use := tr("ui_photo_picker_use_folder")
	switch {
	case f.photos > 0 && len(f.folders) > 0:
		use += " · " + photosText(f.photos) +
			" + " + foldersText(len(f.folders))
	case f.photos > 0:
		use += " · " + photosText(f.photos)
	case len(f.folders) > 0:
		use += " · " + foldersText(len(f.folders))
	}
	p := pickerView{title: title, opts: []string{use}, cur: 0}
	if len(f.stack) > 0 {
		p.opts = append(p.opts, "‹ "+tr("back"))
	}
	for i, c := range f.folders {
		name := c.Title
		if demo {
			name = fmt.Sprintf("Folder %d", i+1)
		}
		p.opts = append(p.opts, name+"  ›")
	}
	return p
}

// photosText and foldersText are "1 photo" or "3 photos", "1 folder" or "3 folders", in the screen's language.
func photosText(n int) string {
	if n == 1 {
		return fmt.Sprintf(tr("ui_photo_picker_photo_one"), n)
	}
	return fmt.Sprintf(tr("ui_photo_picker_photos"), n)
}

func foldersText(n int) string {
	if n == 1 {
		return fmt.Sprintf(tr("ui_photo_picker_folder_one"), n)
	}
	return fmt.Sprintf(tr("ui_photo_picker_folders"), n)
}

// openFolder shows a folder in the list, asking Home Assistant for what is in it.
func (d *Display) openFolder(id string, stack []string) {
	d.mu.Lock()
	d.folder = folderView{id: id, title: folderLabel(id), stack: stack, loading: true}
	d.picker, d.pickScroll = "folder", 0
	d.mu.Unlock()
	d.wake()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		m, err := home.Get().BrowseFolder(ctx, id)
		d.mu.Lock()
		if d.folder.id != id || !d.folder.loading {
			d.mu.Unlock()
			return // moved on meanwhile
		}
		d.folder.loading = false
		switch {
		case err != nil && home.IsImmich(id):
			d.folder.problem = err.Error() // Immich's own, not Home Assistant's
		case err != nil:
			d.folder.problem = folderProblem(err)
		default:
			if m.Title != "" && id != photosRoot {
				d.folder.title = m.Title
			}
			for _, c := range m.Children {
				switch {
				case c.CanExpand:
					d.folder.folders = append(d.folder.folders, c)
				case home.SlideshowPhoto(c):
					d.folder.photos++
				}
			}
		}
		d.mu.Unlock()
		d.wake()
	}()
}

// folderProblem is the line under Couldn't open this folder: why, in words, for the reasons a folder
// list most often fails - no Home Assistant access given yet, an address the device can't look up or
// reach, a token Home Assistant turned down - and Home Assistant's own words for any other.
func folderProblem(err error) string {
	s := err.Error()
	var dns *net.DNSError
	var nerr net.Error
	switch {
	case strings.Contains(s, "no access configured"):
		return tr("ui_home_assistant_isn_t_set_up_here")
	case errors.As(err, &dns):
		return tr("ui_address_not_found_use_its_ip")
	case strings.Contains(s, "auth_invalid") || refusedStatus.MatchString(s):
		return tr("ui_home_assistant_refused_the_token")
	case errors.As(err, &nerr):
		return tr("ui_can_t_reach_home_assistant")
	}
	return s
}

// refusedStatus is an HTTP status of 401 or 403 in an error, as "GET /api/...: 401 Unauthorized" has
// it: a number standing alone, so a port like :8403 in an address is not taken for one.
var refusedStatus = regexp.MustCompile(`(^|\s)40[13](\s|$)`)

// folderChoice is a tap on the folder list's i'th line.
func (d *Display) folderChoice(i int) {
	d.mu.Lock()
	f := d.folder
	d.mu.Unlock()
	up := func() {
		if n := len(f.stack); n > 0 {
			d.openFolder(f.stack[n-1], f.stack[:n-1])
		}
	}
	switch {
	case f.loading:
		d.reopen("folder")
	case f.problem != "":
		if i == 2 {
			up()
			return
		}
		d.reopen("folder")
	case i == 0:
		home.Get().SetSlideshowSource(f.id)
	case len(f.stack) > 0 && i == 1:
		up()
	default:
		k := i - 1
		if len(f.stack) > 0 {
			k--
		}
		if k >= 0 && k < len(f.folders) {
			d.openFolder(f.folders[k].ID, append(append([]string{}, f.stack...), f.id))
		}
	}
}

// reopen puts a list back up that a tap took down.
func (d *Display) reopen(id string) {
	d.mu.Lock()
	d.picker = id
	d.mu.Unlock()
}
