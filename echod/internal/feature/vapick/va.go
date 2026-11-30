package vapick

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"io"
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
}

// Item is one result as the screen is told about it: enough to draw a row and to name the target back
// to the server when it is tapped.
type Item struct {
	Kind      string // movie, show or episode, as the server says it
	Title     string
	Year      string // as the library stored it, words or number; empty when it says none
	Show      string // the series' name, for an episode
	Season    int    // for an episode
	Episode   int    // for an episode
	LibraryID int
	RatingKey string

	// Thumb is the poster's path on the server, empty for a result with no picture.
	Thumb string
	// Poster is the picture once it has been fetched and decoded, nil until then.
	Poster *image.RGBA
}

// playTarget is what a tap sends back: the server's kind of provider (everything it searches is a
// media library), the library and the record.
type playTarget struct {
	Kind      string `json:"kind"`
	LibraryID int    `json:"lib_id"`
	RatingKey string `json:"rating_key"`
}

func (it Item) target() playTarget {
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

// play tells the server a row was tapped: it resolves the stream for this device and sends it to the
// ordinary play_video path, which is not this package's business.
func (s server) play(t playTarget) error {
	body, err := json.Marshal(map[string]any{"player_id": s.playerID, "target": t, "start": 0})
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
