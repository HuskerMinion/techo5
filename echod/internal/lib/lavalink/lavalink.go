// Package lavalink is as much of a Lavalink v4 server as this device uses: searching YouTube Music
// through it, and fetching a track's audio from the youtube-source plugin's stream route. Lavalink
// itself only sends audio to Discord, so without that plugin there is nothing here to play.
package lavalink

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Client asks one server.
type Client struct {
	URL      string
	Password string
}

// Track is one song the server found. ID is YouTube's video id.
type Track struct {
	ID      string
	Title   string
	Author  string
	Artwork string // a JPEG's address
	Length  time.Duration
}

// ErrPassword is a server that refused the password.
var ErrPassword = errors.New("the Lavalink server refused the password")

// ErrStream is a server, or a proxy before it, that will not hand over a track's audio. Some public
// servers search for anybody and block the stream route.
var ErrStream = errors.New("the Lavalink server does not allow the audio stream, another server is needed")

// errForbidden is a 403: what it means depends on what was asked, so the caller says.
var errForbidden = errors.New("the Lavalink server forbade the request")

// mostAnswer bounds a JSON answer: a search is a few tens of kilobytes.
const mostAnswer = 4 << 20

// searches are tried in order: YouTube Music finds songs, plain YouTube anything else.
var searches = []string{"ytmsearch:", "ytsearch:"}

func (c Client) get(ctx context.Context, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.URL, "/")+path, nil)
	if err != nil {
		return nil, errors.New("the Lavalink address is not usable")
	}
	req.Header.Set("Authorization", c.Password)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("the Lavalink server did not answer: %w", err)
	}
	if resp.StatusCode == http.StatusOK {
		return resp, nil
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return nil, ErrPassword
	case http.StatusForbidden:
		return nil, errForbidden
	}
	return nil, fmt.Errorf("the Lavalink server answered %s", resp.Status)
}

func (c Client) getJSON(ctx context.Context, path string, into any) error {
	resp, err := c.get(ctx, path)
	// Lavalink answers a wrong password with 403.
	if errors.Is(err, errForbidden) {
		return ErrPassword
	}
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(io.LimitReader(resp.Body, mostAnswer)).Decode(into); err != nil {
		return errors.New("the Lavalink server's answer could not be read")
	}
	return nil
}

// Check says whether the server answers, takes the password, and has the plugin the audio comes from.
func (c Client) Check(ctx context.Context) error {
	var info struct {
		Plugins []struct {
			Name string `json:"name"`
		} `json:"plugins"`
	}
	if err := c.getJSON(ctx, "/v4/info", &info); err != nil {
		return err
	}
	for _, p := range info.Plugins {
		if p.Name == "youtube-plugin" {
			return nil
		}
	}
	return errors.New("the Lavalink server has no youtube-source plugin")
}

// Search is the songs found for query, best first; none, and no error, when nothing matches.
func (c Client) Search(ctx context.Context, query string) ([]Track, error) {
	var failed error
	for _, prefix := range searches {
		found, err := c.load(ctx, prefix+query)
		if len(found) > 0 {
			return found, nil
		}
		if errors.Is(err, ErrPassword) || ctx.Err() != nil {
			return nil, err
		}
		if err != nil {
			failed = err
		}
	}
	return nil, failed
}

func (c Client) load(ctx context.Context, identifier string) ([]Track, error) {
	var answer struct {
		LoadType string          `json:"loadType"`
		Data     json.RawMessage `json:"data"`
	}
	if err := c.getJSON(ctx, "/v4/loadtracks?identifier="+url.QueryEscape(identifier), &answer); err != nil {
		return nil, err
	}
	switch answer.LoadType {
	case "search":
	case "empty":
		return nil, nil
	default:
		return nil, errors.New("the Lavalink server could not search")
	}
	var raw []struct {
		Info struct {
			Identifier string `json:"identifier"`
			Title      string `json:"title"`
			Author     string `json:"author"`
			Length     int64  `json:"length"` // milliseconds
			IsStream   bool   `json:"isStream"`
			ArtworkURL string `json:"artworkUrl"`
			SourceName string `json:"sourceName"`
		} `json:"info"`
	}
	if err := json.Unmarshal(answer.Data, &raw); err != nil {
		return nil, errors.New("the Lavalink server's answer could not be read")
	}
	var out []Track
	for _, r := range raw {
		i := r.Info
		// A live stream has no end to buffer to and the stream route does not serve one; another
		// source's id means nothing to the YouTube route.
		if i.IsStream || i.SourceName != "youtube" || !videoID(i.Identifier) {
			continue
		}
		out = append(out, Track{
			ID:      i.Identifier,
			Title:   i.Title,
			Author:  strings.TrimSuffix(i.Author, " - Topic"),
			Artwork: artwork(i.Identifier, i.ArtworkURL),
			Length:  time.Duration(i.Length) * time.Millisecond,
		})
	}
	return out, nil
}

// videoID is whether id is one that can be put in a path: YouTube's letters, digits, - and _.
func videoID(id string) bool {
	return id != "" && len(id) <= 32 && !slices.ContainsFunc([]rune(id), func(r rune) bool {
		return !(r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
	})
}

// artwork is the track's picture as a JPEG: the screen does not read the WebP YouTube sometimes names.
func artwork(id, given string) string {
	if given == "" || strings.Contains(given, ".webp") {
		return "https://i.ytimg.com/vi/" + id + "/mqdefault.jpg"
	}
	return given
}

// Audio is the track's sound as YouTube has it (WebM with Opus, or MP4 with AAC), through the server.
// It lasts as long as ctx does; the caller closes it.
func (c Client) Audio(ctx context.Context, t Track) (io.ReadCloser, error) {
	if !videoID(t.ID) {
		return nil, errors.New("that track has no usable id")
	}
	resp, err := c.get(ctx, "/youtube/stream/"+t.ID)
	// The search before this took the password, so a 403 here is the route being closed.
	if errors.Is(err, errForbidden) {
		return nil, ErrStream
	}
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}
