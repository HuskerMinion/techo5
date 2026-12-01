package vapick

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// What one call to the server may take, and what a poster may cost. The search answers the action that
// asked for it, so it is kept short: a server that is down says so in a few seconds and the voice is
// told, rather than the caller waiting out a long timeout. Posters are pictures from a media server
// on the same network and may take longer; they fill the list in as they come and nothing waits on
// one.
const (
	searchWait = 15 * time.Second
	posterWait = 12 * time.Second
	playWait   = 12 * time.Second

	// maxPosterBytes bounds a poster's file. Plex's full posters are under a megabyte; eight is far
	// past anything a media server sends and short of what could hurt.
	maxPosterBytes = 8 << 20
)

// server is one Video Assistant server: its address, its token, and the player this device is there.
// It is built fresh from the config on every use, so a change on the setup page takes effect at once.
type server struct {
	url      string // trimmed, with no trailing slash
	token    string
	playerID int
}

// ok is whether the three settings are there in some usable form. Why they are not is said by the
// calls, so the action can say the same thing the setup page would.
func (s server) ok() bool {
	return s.url != "" && s.token != "" && s.playerID > 0
}

var (
	errNoServer = fmt.Errorf("vapick: Video Assistant is not set up on this device")
	errNotHTTP  = fmt.Errorf("vapick: the Video Assistant address is not an http or https address")
)

// client is the http client the calls share. The server is one the owner typed on the setup page, on
// their own network or wherever they put it: like the search server the assistant reads, it is asked
// directly, and only the address it says is ever connected to.
var client = &http.Client{Timeout: 20 * time.Second}

// rawItem is one search result as the server sends it: the media server's own record, with a few
// fields of its own added. Only what the list and the play call need are read; year is kept loose
// because a library that stores it as words and one that stores it as a number both answer the same
// search (seen on live servers), and an item with no ratingKey or library is something the server
// found but cannot play — an airing on live TV — and is dropped.
type rawItem struct {
	RatingKey       string          `json:"ratingKey"`
	Title           string          `json:"title"`
	Year            json.RawMessage `json:"year"`
	Kind            string          `json:"kind"`
	LibraryID       int             `json:"library_id"`
	Thumb           string          `json:"thumb"`
	GrandparentTtle string          `json:"grandparentTitle"`
	ParentTitle     string          `json:"parentTitle"`
	Index           int             `json:"index"`
	ParentIndex     int             `json:"parentIndex"`

	// The channel fields are for the TV list (/api/tv/channels): a channel is
	// played by its source and its id there, not by a ratingKey.
	Number    int `json:"number"`
	SrcID     int `json:"src_id"`
	ChannelID int `json:"channel_id"`
	LogoID    int `json:"logo_id"`
}

// Item is one result as the screen is told about it: enough to draw a row and to name the target back
// to the server when it is tapped.
type Item struct {
	Kind      string // movie, show, episode, or channel, as the server says it
	Title     string
	Year      string // as the library stored it, words or number; empty when it says none
	Show      string // the series' name, for an episode
	Season    int    // for an episode
	Episode   int    // for an episode
	LibraryID int
	RatingKey string

	// Start is where a continue-watching row was left off, in seconds; zero
	// for anything else, which starts from the beginning. Duration is how
	// long the whole thing is, so the row can show how far it got. Cont
	// marks the row as one of those, which changes what its lines say.
	Start    int
	Duration int
	Cont     bool

	// For a channel: its number on the remote, and where to ask for it. Now is
	// what the guide says is on at this moment, empty when the guide is quiet,
	// with the hours it runs beside it.
	Number    int
	SrcID     int
	ChannelID int
	LogoID    int
	Now       string
	NowSub    string
	NowStart  int64
	NowEnd    int64

	// Thumb is the poster's path on the server, empty for a result with no picture.
	Thumb string
	// Poster is the picture once it has been fetched and decoded, nil until then.
	Poster *image.RGBA
	// Logo is a channel's picture, fetched where a film's poster would be.
	Logo *image.RGBA
}

// playTarget is what a tap sends back: the server's kind of provider (everything it searches is a
// media library), the library and the record. A channel names its source and its id there instead.
type playTarget struct {
	Kind      string `json:"kind"`
	LibraryID int    `json:"lib_id,omitempty"`
	RatingKey string `json:"rating_key,omitempty"`
	SrcID     int    `json:"src_id,omitempty"`
	ChannelID int    `json:"channel_id,omitempty"`
}

func (it Item) target() playTarget {
	if it.Kind == "channel" {
		// The server's name for a live channel target is darr, after the
		// source it streams from; the row's kind is what the list calls it.
		return playTarget{Kind: "darr", SrcID: it.SrcID, ChannelID: it.ChannelID}
	}
	return playTarget{Kind: "plex", LibraryID: it.LibraryID, RatingKey: it.RatingKey}
}

// search asks the server for q and returns what can be played, in the order it answers.
func (s server) search(q string) ([]Item, error) {
	u := s.url + "/api/search?q=" + url.QueryEscape(q)
	body, err := s.fetch(u, searchWait, "search")
	if err != nil {
		return nil, err
	}
	var reply struct {
		Items []rawItem `json:"items"`
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return nil, fmt.Errorf("vapick: the search answer is not what it should be: %w", err)
	}
	var out []Item
	seen := map[string]bool{}
	for _, r := range reply.Items {
		if r.RatingKey == "" || r.LibraryID == 0 || r.Title == "" {
			continue // the server found it but cannot play it: an airing, a placeholder
		}
		if seen[r.RatingKey] {
			// The same thing in two libraries of one server is not two choices: a ratingKey is
			// unique to the server, and the first answer is the one the server ranked higher.
			continue
		}
		seen[r.RatingKey] = true
		out = append(out, Item{
			Kind: r.Kind, Title: r.Title, Year: yearText(r.Year), Show: r.GrandparentTtle,
			Season: r.ParentIndex, Episode: r.Index, LibraryID: r.LibraryID, RatingKey: r.RatingKey,
			Thumb: r.Thumb,
		})
	}
	return out, nil
}

// tvPrefix on a search word is the TV list: not a media search at all, but
// the channel list with what the guide says is on. «tv:» alone is every
// channel; «tv:antena» is the ones that match. tvNowPrefix is the same list
// asked as «what's on»: the screen draws it as a table, logo left, program
// and its hours right.
const (
	tvPrefix    = "tv:"
	tvNowPrefix = "tvnow:"
	// contPrefix is the continue-watching row: everything left half watched,
	// newest first, each row carrying where it was left.
	contPrefix = "cont:"
)

// searchTV asks the server for the channel list and folds in the guide's
// «now» for each channel, so a row can say what it is giving right now. The
// guide is one cheap call per source (the server keeps it in its own DB);
// when it does not answer the list still goes up, just without the line.
func (s server) searchTV(q string) ([]Item, error) {
	u := s.url + "/api/tv/channels?q=" + url.QueryEscape(q)
	body, err := s.fetch(u, searchWait, "channels")
	if err != nil {
		return nil, err
	}
	var reply struct {
		Items []rawItem `json:"items"`
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return nil, fmt.Errorf("vapick: the channel answer is not what it should be: %w", err)
	}

	type prog struct {
		Title    string `json:"title"`
		SubTitle string `json:"sub_title"`
		Start    string `json:"start"`
		End      string `json:"end"`
	}
	type slot struct {
		Now *prog `json:"now"`
	}
	now := map[[2]int]prog{}
	asked := map[int]bool{}
	for _, r := range reply.Items {
		if r.SrcID != 0 && r.ChannelID != 0 && !asked[r.SrcID] {
			asked[r.SrcID] = true
			guide, err := s.fetch(fmt.Sprintf("%s/api/darr/%d/epg", s.url, r.SrcID), searchWait, "guide")
			if err != nil {
				slog.Debug("vapick: the guide is quiet", "src", r.SrcID, "err", err)
				continue
			}
			var g struct {
				Channels map[string]slot `json:"channels"`
			}
			if json.Unmarshal(guide, &g) != nil {
				continue
			}
			for cid, sl := range g.Channels {
				id, e := strconv.Atoi(cid)
				if e == nil && sl.Now != nil && sl.Now.Title != "" {
					now[[2]int{r.SrcID, id}] = *sl.Now
				}
			}
		}
	}

	var out []Item
	seen := map[[2]int]bool{}
	for _, r := range reply.Items {
		if r.Title == "" || r.SrcID == 0 || r.ChannelID == 0 {
			continue
		}
		k := [2]int{r.SrcID, r.ChannelID}
		if seen[k] {
			continue // one channel, one row, however the server listed it
		}
		seen[k] = true
		out = append(out, Item{Kind: "channel", Title: r.Title, Number: r.Number,
			SrcID: r.SrcID, ChannelID: r.ChannelID, LogoID: r.LogoID,
			Now: now[k].Title, NowSub: now[k].SubTitle,
			NowStart: epoch(now[k].Start), NowEnd: epoch(now[k].End)})
	}
	return out, nil
}

// searchContinue asks the server for its «continue watching» row: everything
// left half watched, newest first. Each row plays on from where it was left,
// which is why the position travels with it.
func (s server) searchContinue() ([]Item, error) {
	body, err := s.fetch(s.url+"/api/watch/resume", searchWait, "continue")
	if err != nil {
		return nil, err
	}
	var reply struct {
		Items []struct {
			Kind      string `json:"kind"`
			Title     string `json:"title"`
			Year      string `json:"year"`
			Show      string `json:"show"`
			Season    *int   `json:"season"`
			Ep        *int   `json:"ep"`
			LibID     *int   `json:"lib_id"`
			RatingKey string `json:"rating_key"`
			Thumb     string `json:"thumb"`
			Position  int    `json:"position"`
			Duration  int    `json:"duration"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return nil, fmt.Errorf("vapick: the continue answer is not what it should be: %w", err)
	}
	var out []Item
	for _, r := range reply.Items {
		if r.RatingKey == "" || r.LibID == nil || r.Title == "" {
			continue // the server remembers it but this screen cannot play it
		}
		it := Item{Kind: r.Kind, Title: r.Title, Year: r.Year, Show: r.Show,
			LibraryID: *r.LibID, RatingKey: r.RatingKey, Thumb: r.Thumb,
			Start: r.Position, Duration: r.Duration, Cont: true}
		if r.Season != nil {
			it.Season = *r.Season
		}
		if r.Ep != nil {
			it.Episode = *r.Ep
		}
		out = append(out, it)
	}
	return out, nil
}

// Progress is how far the row has run: where a continue-watching row was
// left, or where an airing program stands between its hours on the guide.
// false when the row has no clock to run against — a fresh search result,
// a channel without EPG.
func (it Item) Progress() (float64, bool) {
	var frac float64
	switch {
	case it.Cont && it.Duration > 0:
		frac = float64(it.Start) / float64(it.Duration)
	case it.NowStart > 0 && it.NowEnd > it.NowStart:
		frac = float64(time.Now().Unix()-it.NowStart) / float64(it.NowEnd-it.NowStart)
	default:
		return 0, false
	}
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	return frac, true
}

// epoch reads one of the guide's ISO instants; zero when it says nothing.
func epoch(iso string) int64 {
	t, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		return 0
	}
	return t.Unix()
}

// yearText is a year as the library stored it: a number in some, words in others, and nothing in
// most episodes.
func yearText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var n float64
	if json.Unmarshal(raw, &n) == nil {
		return strconv.Itoa(int(n))
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	return ""
}

// poster fetches one picture through the server's proxy, which holds the media server's own secret:
// the token here is the only thing that leaves the device.
func (s server) poster(libraryID int, path string) ([]byte, error) {
	u := fmt.Sprintf("%s/api/plex/image/%d?path=%s", s.url, libraryID, url.QueryEscape(path))
	return s.fetch(u, posterWait, "poster")
}

// logo fetches a channel's picture through the server's Dispatcharr proxy.
func (s server) logo(srcID, logoID int) ([]byte, error) {
	u := fmt.Sprintf("%s/api/darr/%d/logo/%d", s.url, srcID, logoID)
	return s.fetch(u, posterWait, "logo")
}

// play tells the server a row was tapped: it resolves the stream for this device and sends it to the
// ordinary play_video path, which is not this package's business. Start is where to begin playing —
// zero for a fresh pick, the saved position for a continue-watching row.
func (s server) play(t playTarget, start int) error {
	body, err := json.Marshal(map[string]any{"player_id": s.playerID, "target": t, "start": start})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), playWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url+"/api/play", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("vapick: the server could not be reached: %w", err)
	}
	defer resp.Body.Close()
	reply, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted && resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("vapick: the server said no to playing it: %s", reason(reply, resp.Status))
	}
	return nil
}

// fetch gets one address with the bearer on it, bounded by wait and by size. The server answers the
// owner's own token, so its replies are trusted as far as bytes go: the bounds are about memory, not
// about whom to trust.
func (s server) fetch(u string, wait time.Duration, what string) ([]byte, error) {
	if !strings.HasPrefix(s.url, "http://") && !strings.HasPrefix(s.url, "https://") {
		return nil, errNotHTTP
	}
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("vapick: the server could not be reached: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPosterBytes))
	if err != nil {
		return nil, fmt.Errorf("vapick: the %s answer came apart: %w", what, err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("vapick: the server said %s to the %s", reason(body, resp.Status), what)
	}
	return body, nil
}

// reason is what an error answer says: its own words when it has any, the status when it does not.
func reason(body []byte, status string) string {
	var j struct {
		Detail string `json:"detail"`
		Error  string `json:"error"`
	}
	if json.Unmarshal(body, &j) == nil {
		if j.Detail != "" {
			return clip(j.Detail, 120)
		}
		if j.Error != "" {
			return clip(j.Error, 120)
		}
	}
	return status
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
