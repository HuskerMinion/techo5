package lavalink

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSearch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "right" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		// YouTube Music has nothing; plain YouTube has a live stream, an id that is not one, and a song.
		if strings.HasPrefix(r.URL.Query().Get("identifier"), "ytmsearch:") {
			_, _ = w.Write([]byte(`{"loadType":"empty","data":{}}`))
			return
		}
		_, _ = w.Write([]byte(`{"loadType":"search","data":[
			{"info":{"identifier":"live","isStream":true,"sourceName":"youtube"}},
			{"info":{"identifier":"../v4/info","sourceName":"youtube"}},
			{"info":{"identifier":"abc_-123","title":"Song","author":"Band - Topic","length":61000,
				"sourceName":"youtube","artworkUrl":"https://i.ytimg.com/vi_webp/abc/maxresdefault.webp"}}]}`))
	}))
	defer srv.Close()

	found, err := Client{URL: srv.URL + "/", Password: "right"}.Search(context.Background(), "chill & calm")
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 {
		t.Fatalf("found %+v, want the one song", found)
	}
	got := found[0]
	if got.ID != "abc_-123" || got.Author != "Band" || got.Length.Seconds() != 61 || !strings.HasSuffix(got.Artwork, "/abc_-123/mqdefault.jpg") {
		t.Errorf("track = %+v", got)
	}

	if _, err := (Client{URL: srv.URL, Password: "wrong"}).Search(context.Background(), "x"); !errors.Is(err, ErrPassword) {
		t.Errorf("wrong password: %v", err)
	}
}

// A 403 is a wrong password on the API, but a closed route on the stream.
func TestForbidden(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	c := Client{URL: srv.URL, Password: "any"}

	if _, err := c.Search(context.Background(), "x"); !errors.Is(err, ErrPassword) {
		t.Errorf("search: %v", err)
	}
	if _, err := c.Audio(context.Background(), Track{ID: "abc"}); !errors.Is(err, ErrStream) {
		t.Errorf("stream: %v", err)
	}
}
