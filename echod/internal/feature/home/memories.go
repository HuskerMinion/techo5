package home

import (
	"cmp"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// photoDate is a calendar date extracted from a photo's filename, folder path or Immich metadata
// without opening the image file. Day may be zero when only year and month are known.
type photoDate struct {
	Year  int
	Month int
	Day   int
}

// Valid reports whether d has at least a plausible year and month.
func (d photoDate) Valid() bool {
	return d.Year >= 1900 && d.Year <= 2100 && d.Month >= 1 && d.Month <= 12
}

// HasDay reports whether d has a full calendar date (year, month and day).
func (d photoDate) HasDay() bool {
	return d.Valid() && d.Day >= 1 && d.Day <= 31
}

// slideshowEntry pairs a gathered photo with its parent folder id and parsed taken date so hiding a
// folder and selecting "On this day" memories need no extra network calls.
type slideshowEntry struct {
	Media  hass.Media
	Folder string
	Date   photoDate
}

// memoryMatch is one photo chosen for today's "On this day" memories run.
type memoryMatch struct {
	Entry    slideshowEntry
	YearsAgo int
	Exact    bool
}

// memorySlide is one step in an active memories run: either a multi-photo collage page or a single
// memory photo shown on its own with a "N years ago" caption.
type memorySlide struct {
	Collage  bool
	Entries  []slideshowEntry
	Years    []int
	YearsAgo int
}

// memoryMinExact is the fewest exact-day memories before widening selection to this week (±3 days).
const memoryMinExact = 4

// memoryWindowDays is how many days either side of today the fallback week window reaches.
const memoryWindowDays = 3

// memoryMorningHour is the local hour after which the first slideshow look starts the day's
// memories run.
const memoryMorningHour = 5

// memoryRepeatEvery is how often memories reappear during the day after the morning run.
const memoryRepeatEvery = time.Hour

// validCalendarDate validates a Gregorian year, month and day, rejecting impossible dates such as
// February 30 or February 29 on a non-leap year.
func validCalendarDate(y, m, d int) (photoDate, bool) {
	if y < 1900 || y > 2100 || m < 1 || m > 12 || d < 1 || d > 31 {
		return photoDate{}, false
	}
	t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
	if t.Year() != y || int(t.Month()) != m || t.Day() != d {
		return photoDate{}, false
	}
	return photoDate{Year: y, Month: m, Day: d}, true
}

// validYearMonth validates a year and month when no day is known.
func validYearMonth(y, m int) (photoDate, bool) {
	if y < 1900 || y > 2100 || m < 1 || m > 12 {
		return photoDate{}, false
	}
	return photoDate{Year: y, Month: m}, true
}

// parseISODate parses the calendar date prefix of an ISO-8601 / RFC3339 string (as Immich returns
// in localDateTime, dateTimeOriginal and fileCreatedAt).
func parseISODate(s string) photoDate {
	s = strings.TrimSpace(s)
	if len(s) < 10 || (s[4] != '-' && s[4] != ':') || s[7] != s[4] {
		return photoDate{}
	}
	y, okY := parseDigits(s[0:4])
	m, okM := parseDigits(s[5:7])
	d, okD := parseDigits(s[8:10])
	if !okY || !okM || !okD {
		return photoDate{}
	}
	if pd, ok := validCalendarDate(y, m, d); ok {
		return pd
	}
	return photoDate{}
}

// parsePhotoDate extracts a photo's taken date without opening the image: first from its file name
// (title or id's last path segment), else from its folder path.
func parsePhotoDate(title, id, folder string) photoDate {
	if d := parseDateFromName(title); d.HasDay() {
		return d
	}
	if seg := MediaFolderSegment(id); seg != "" {
		if d := parseDateFromName(seg); d.HasDay() {
			return d
		}
	}
	if d := parseDateFromFolder(folder); d.Valid() {
		return d
	}
	if folder == "" {
		if d := parseDateFromFolder(parentMediaFolder(id)); d.Valid() {
			return d
		}
	}
	return photoDate{}
}

// parseDateFromName finds a full calendar date inside a photo filename or folder name:
// separated forms like 2018-05-12, 2018_05_12, 2018.05.12 and compact forms like IMG_20180512_...,
// PXL_20180512_..., 20180512_..., or a 14-digit YYYYMMDDHHMMSS timestamp.
func parseDateFromName(name string) photoDate {
	name = strings.TrimSpace(name)
	if name == "" {
		return photoDate{}
	}
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	// A real extension has a letter in it: ".12" is the day of a dotted date such as 2018.05.12.
	if ext := path.Ext(name); len(ext) > 1 && len(ext) <= 6 && strings.ContainsFunc(ext[1:], func(r rune) bool { return r < '0' || r > '9' }) {
		name = strings.TrimSuffix(name, ext)
	}
	// Try separated YYYY<sep>MM<sep>DD first so 2018-05-12 takes precedence over trailing digits.
	for i := 0; i+10 <= len(name); i++ {
		if i > 0 && isDigit(name[i-1]) {
			continue
		}
		sep := name[i+4]
		if (sep != '-' && sep != '_' && sep != '.') || name[i+7] != sep {
			continue
		}
		if i+10 < len(name) && isDigit(name[i+10]) {
			continue
		}
		y, okY := parseDigits(name[i : i+4])
		m, okM := parseDigits(name[i+5 : i+7])
		d, okD := parseDigits(name[i+8 : i+10])
		if okY && okM && okD {
			if pd, ok := validCalendarDate(y, m, d); ok {
				return pd
			}
		}
	}
	// Try compact YYYYMMDD (or YYYYMMDDHHMMSS when the extra six digits are a valid clock time).
	for i := 0; i+8 <= len(name); i++ {
		if i > 0 && isDigit(name[i-1]) {
			continue
		}
		if !allDigits(name[i : i+8]) {
			continue
		}
		end := i + 8
		for end < len(name) && isDigit(name[end]) {
			end++
		}
		run := end - i
		if run != 8 && run != 14 {
			i = end - 1
			continue
		}
		if run == 14 && !validCompactTime(name[i+8:i+14]) {
			i = end - 1
			continue
		}
		y, _ := parseDigits(name[i : i+4])
		m, _ := parseDigits(name[i+4 : i+6])
		d, _ := parseDigits(name[i+6 : i+8])
		if pd, ok := validCalendarDate(y, m, d); ok {
			return pd
		}
		i = end - 1
	}
	return photoDate{}
}

// parseDateFromFolder extracts a date from a folder path, checking deeper segments first.
// Full dates (.../2018/05/12/..., .../2018-05-12 Trip/...) beat month-only (.../2018/05/...,
// .../2018-05/...).
func parseDateFromFolder(folder string) photoDate {
	segs := mediaPathSegments(folder)
	if len(segs) == 0 {
		return photoDate{}
	}
	// Pass 1: full calendar date (single folder name or three segments YYYY/MM/DD).
	for i := len(segs) - 1; i >= 0; i-- {
		if d := parseDateFromName(segs[i]); d.HasDay() {
			return d
		}
		if i >= 2 {
			if pd, ok := parseSegYMD(segs[i-2], segs[i-1], segs[i]); ok {
				return pd
			}
		}
	}
	// Pass 2: month-only date (YYYY/MM or YYYY-MM), skipping pairs that were part of an invalid
	// YYYY/MM/DD (such as 2018/02/30).
	for i := len(segs) - 1; i >= 0; i-- {
		if i >= 1 {
			if pd, ok := parseSegYM(segs[i-1], segs[i]); ok {
				if i+1 < len(segs) && isShortNumber(segs[i+1]) {
					continue // followed by an invalid day segment like 2018/02/30
				}
				return pd
			}
		}
		if pd, ok := parseYearMonthInName(segs[i]); ok {
			return pd
		}
	}
	return photoDate{}
}

func parseSegYMD(ys, ms, ds string) (photoDate, bool) {
	if len(ys) != 4 || len(ms) < 1 || len(ms) > 2 || len(ds) < 1 || len(ds) > 2 {
		return photoDate{}, false
	}
	y, okY := parseDigits(ys)
	m, okM := parseDigits(ms)
	d, okD := parseDigits(ds)
	if !okY || !okM || !okD {
		return photoDate{}, false
	}
	return validCalendarDate(y, m, d)
}

func parseSegYM(ys, ms string) (photoDate, bool) {
	if len(ys) != 4 || len(ms) < 1 || len(ms) > 2 {
		return photoDate{}, false
	}
	y, okY := parseDigits(ys)
	m, okM := parseDigits(ms)
	if !okY || !okM {
		return photoDate{}, false
	}
	return validYearMonth(y, m)
}

// parseYearMonthInName finds YYYY-MM or YYYY_MM inside one folder name, rejecting strings where
// another separator and digits follow (such as an invalid 2018-05-32).
func parseYearMonthInName(seg string) (photoDate, bool) {
	for i := 0; i+7 <= len(seg); i++ {
		if i > 0 && isDigit(seg[i-1]) {
			continue
		}
		sep := seg[i+4]
		if sep != '-' && sep != '_' {
			continue
		}
		if i+7 < len(seg) && isDigit(seg[i+7]) {
			continue
		}
		if i+8 < len(seg) && seg[i+7] == sep && isDigit(seg[i+8]) {
			continue // part of a YYYY-MM-DD attempt whose day was invalid
		}
		y, okY := parseDigits(seg[i : i+4])
		m, okM := parseDigits(seg[i+5 : i+7])
		if okY && okM {
			if pd, ok := validYearMonth(y, m); ok {
				return pd, true
			}
		}
	}
	return photoDate{}, false
}

func mediaPathSegments(id string) []string {
	rest := strings.TrimPrefix(strings.TrimSpace(id), "media-source://")
	rest = strings.Trim(rest, "/")
	if rest == "" {
		return nil
	}
	raw := strings.Split(rest, "/")
	out := make([]string, 0, len(raw))
	for _, seg := range raw {
		if u, err := url.PathUnescape(seg); err == nil {
			seg = u
		}
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." || seg == "media_source" {
			continue
		}
		out = append(out, seg)
	}
	return out
}

func validCompactTime(s string) bool {
	if len(s) != 6 || !allDigits(s) {
		return false
	}
	hh, _ := parseDigits(s[0:2])
	mm, _ := parseDigits(s[2:4])
	ss, _ := parseDigits(s[4:6])
	return hh <= 23 && mm <= 59 && ss <= 59
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isDigit(s[i]) {
			return false
		}
	}
	return true
}

func isShortNumber(s string) bool {
	return len(s) >= 1 && len(s) <= 2 && allDigits(s)
}

func parseDigits(s string) (int, bool) {
	if !allDigits(s) {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}

// selectMemories picks photos from earlier years matching today's month and day; if fewer than
// memoryMinExact (4) match, it widens to today ± memoryWindowDays (±3 days), handling year-end
// wraps (December/January) cleanly so photos from a few days ago are never treated as memories.
func selectMemories(entries []slideshowEntry, today time.Time) []memoryMatch {
	tm, td, ty := int(today.Month()), today.Day(), today.Year()
	// A leap day's photos count as Feb 28's in years that have no Feb 29.
	leap := time.Date(ty, time.February, 29, 12, 0, 0, 0, time.UTC).Day() == 29
	dayOf := func(d photoDate) (int, int) {
		if d.Month == 2 && d.Day == 29 && !leap {
			return 2, 28
		}
		return d.Month, d.Day
	}
	var exact []memoryMatch
	for _, e := range entries {
		if !e.Date.HasDay() || e.Date.Year >= ty {
			continue
		}
		if m, d := dayOf(e.Date); m == tm && d == td {
			exact = append(exact, memoryMatch{
				Entry:    e,
				YearsAgo: ty - e.Date.Year,
				Exact:    true,
			})
		}
	}
	if len(exact) >= memoryMinExact {
		sortMemories(exact)
		return exact
	}
	type monthDay struct{ m, d int }
	window := make(map[monthDay]int, 2*memoryWindowDays+1)
	base := time.Date(ty, today.Month(), td, 12, 0, 0, 0, time.UTC)
	for delta := -memoryWindowDays; delta <= memoryWindowDays; delta++ {
		t := base.AddDate(0, 0, delta)
		window[monthDay{int(t.Month()), t.Day()}] = t.Year()
	}
	var out []memoryMatch
	for _, e := range entries {
		if !e.Date.HasDay() {
			continue
		}
		m, d := dayOf(e.Date)
		targetYear, ok := window[monthDay{m, d}]
		if !ok {
			continue
		}
		yearsAgo := targetYear - e.Date.Year
		if yearsAgo < 1 {
			continue
		}
		out = append(out, memoryMatch{
			Entry:    e,
			YearsAgo: yearsAgo,
			Exact:    m == tm && d == td,
		})
	}
	sortMemories(out)
	return out
}

func sortMemories(m []memoryMatch) {
	slices.SortFunc(m, func(a, b memoryMatch) int {
		// Exact-day matches ahead of nearby ±3-day backfill, newest year first within each group.
		if a.Exact != b.Exact {
			if a.Exact {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(b.Entry.Date.Year, a.Entry.Date.Year); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Entry.Date.Month, b.Entry.Date.Month); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Entry.Date.Day, b.Entry.Date.Day); c != 0 {
			return c
		}
		return cmp.Compare(a.Entry.Media.ID, b.Entry.Media.ID)
	})
}

// collageBatches splits n memories into collage pages of at most maxPer photos each, avoiding a
// trailing single-photo collage whenever n >= 2 so every memory appears in a collage. Each appears
// exactly once, except with pages of two (Spot) and an odd n, where the last page takes the photo
// before the leftover again.
func collageBatches(n, maxPer int) [][2]int {
	if n < 2 || maxPer < 2 {
		return nil
	}
	var out [][2]int
	for i := 0; i < n; {
		rem := n - i
		take := maxPer
		if rem <= maxPer {
			take = rem
		} else if rem-maxPer == 1 && maxPer > 2 {
			take = maxPer - 1
		}
		if take == 1 {
			out = append(out, [2]int{i - 1, i + 1})
			break
		}
		out = append(out, [2]int{i, i + take})
		i += take
	}
	return out
}

// buildMemoryQueue turns selected memories into a full run: collages first (paging through all
// memories so each appears once in a collage), followed by every memory photo alone.
func buildMemoryQueue(matches []memoryMatch, round bool) []memorySlide {
	if len(matches) == 0 {
		return nil
	}
	maxPer := 6
	if round {
		maxPer = 2
	}
	var queue []memorySlide
	for _, r := range collageBatches(len(matches), maxPer) {
		batch := matches[r[0]:r[1]]
		entries := make([]slideshowEntry, len(batch))
		for i, m := range batch {
			entries[i] = m.Entry
		}
		queue = append(queue, memorySlide{
			Collage: true,
			Entries: entries,
			Years:   distinctYearsDesc(entries),
		})
	}
	for _, m := range matches {
		queue = append(queue, memorySlide{
			Collage:  false,
			Entries:  []slideshowEntry{m.Entry},
			YearsAgo: m.YearsAgo,
		})
	}
	return queue
}

// distinctYearsDesc returns the distinct years in entries, sorted newest first.
func distinctYearsDesc(entries []slideshowEntry) []int {
	var years []int
	for _, e := range entries {
		if e.Date.Year > 0 && !slices.Contains(years, e.Date.Year) {
			years = append(years, e.Date.Year)
		}
	}
	slices.SortFunc(years, func(a, b int) int { return cmp.Compare(b, a) })
	return years
}

// memoriesDue reports whether it is time to start a fresh memories run: the first slideshow look
// after memoryMorningHour (05:00 local) each day, or about once an hour after the last run.
func memoriesDue(now time.Time, lastDay string, morningDone bool, lastRun time.Time) bool {
	today := now.Format("2006-01-02")
	if today != lastDay {
		morningDone = false
	}
	if now.Hour() >= memoryMorningHour && !morningDone {
		return true
	}
	return !lastRun.IsZero() && now.Sub(lastRun) >= memoryRepeatEvery
}
