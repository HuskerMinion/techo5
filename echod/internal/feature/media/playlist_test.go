package media

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPlaylistEntry(t *testing.T) {
	const base = "http://radio.example/listen/station.pls"
	for _, c := range []struct {
		name, body, ct, want string
	}{
		{"pls", "[playlist]\nNumberOfEntries=2\nFile1=https://a.example/live.mp3\nFile2=https://b.example/live.mp3\n", "audio/x-scpls", "https://a.example/live.mp3"},
		{"pls named as text", "\ufeff[Playlist]\r\nfile1 = http://a.example:8000/\r\n", "text/plain", "http://a.example:8000/"},
		{"pls without a type", "[playlist]\nTitle1=Station\nFile1=http://a.example/x\n", "", "http://a.example/x"},
		{"m3u", "#EXTM3U\n#EXTINF:-1,Station\nhttp://a.example/stream\n", "audio/x-mpegurl", "http://a.example/stream"},
		{"m3u relative", "#EXTM3U\nlive.mp3\n", "audio/x-mpegurl", "http://radio.example/listen/live.mp3"},
		{"bare m3u", "http://a.example/stream\r\n", "audio/mpegurl", "http://a.example/stream"},
		{"hls", "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:10\nseg1.ts\n", "application/vnd.apple.mpegurl", ""},
		{"no stream in it", "[playlist]\nNumberOfEntries=0\n", "audio/x-scpls", ""},
		{"not http", "#EXTM3U\nfile:///etc/passwd\nrtsp://a.example/x\n", "audio/x-mpegurl", ""},
		{"a web page", "<!DOCTYPE html><html>http://a.example/</html>", "text/html", ""},
		{"an address sent as audio", "http://a.example/stream\n", "audio/mpeg", ""},
		{"mp3", "ID3\x03\x00\x00\x00\x00\x00\x00", "audio/mpeg", ""},
	} {
		got, ok := playlistEntry(bufio.NewReader(strings.NewReader(c.body)), c.ct, base)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("%s: %q %v, want %q", c.name, got, ok, c.want)
		}
	}
}

// Audio is looked at no further than a glance: a station's first bytes are not held up for 16 KiB.
func TestAudioIsNotReadAheadForAPlaylist(t *testing.T) {
	r := &countingReader{r: strings.NewReader(strings.Repeat("\xff\xfb\x90\x00", 10000))}
	if _, ok := playlistEntry(bufio.NewReaderSize(r, 64), "audio/mpeg", "http://a.example/"); ok {
		t.Fatal("MP3 was taken for a playlist")
	}
	if r.n > 64 {
		t.Errorf("%d bytes were read to tell audio from a playlist", r.n)
	}
}

type countingReader struct {
	r interface{ Read([]byte) (int, error) }
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

// A playlist reached through a redirect names its stream relative to where it was redirected to.
func TestAPlaylistsEntriesAreTakenFromWhereItWasRedirected(t *testing.T) {
	audio := toneMP3(t)
	var streamed atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/station":
			http.Redirect(w, r, "/dir/station.m3u", http.StatusFound)
		case "/dir/station.m3u":
			w.Header().Set("Content-Type", "audio/x-mpegurl")
			io.WriteString(w, "#EXTM3U\nlive.mp3\n")
		case "/dir/live.mp3":
			streamed.Add(1)
			w.Header().Set("Content-Type", "audio/mpeg")
			w.Write(audio)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	liveOnly(t)
	s := liveStream(t)
	tr := s.play(srv.URL+"/station", false, nil, false)
	waitDone(t, tr)
	if tr.failed != nil {
		t.Fatalf("the playlist's stream failed: %v", tr.failed)
	}
	if n := streamed.Load(); n != 1 {
		t.Errorf("the stream next to the playlist was fetched %d times, want 1", n)
	}
}

// A station on the internet may not lead the device into the home through its playlists either: each
// one's entry is a request of its own, and it and its redirects go by where the station was.
func TestAPlaylistOnTheInternetMayNotNameAnAddressAtHome(t *testing.T) {
	out := withStation(context.Background(), "203.0.113.7")
	if err := hopAllowed(out, &track{}, "http://192.168.1.1/reboot"); err == nil || !strings.Contains(err.Error(), "home network") {
		t.Errorf("a public station's playlist naming the home gave %v", err)
	}
	if err := hopAllowed(out, &track{}, "http://198.51.100.9/live"); err != nil {
		t.Errorf("a public station's playlist naming another public address: %v", err)
	}
	home := withStation(context.Background(), "192.168.1.20")
	if err := hopAllowed(home, &track{}, "http://192.168.1.21/live"); err != nil {
		t.Errorf("a station at home naming the home: %v", err)
	}
	if err := hopAllowed(out, &track{guarded: true}, "http://192.168.1.1/x"); err != nil {
		t.Errorf("an add-on's stream (guarded where it connects): %v", err)
	}
	// The playlist's own request redirected into the home: refused by where the station was.
	via, _ := http.NewRequest(http.MethodGet, "http://198.51.100.9/list.m3u", nil)
	to, _ := http.NewRequestWithContext(out, http.MethodGet, "http://192.168.1.1/reboot", nil)
	if err := streamClient.CheckRedirect(to, []*http.Request{via}); err == nil {
		t.Error("a redirect of a public station's playlist into the home was allowed")
	}
	// A station at home whose playlist is on the internet may come back home.
	back, _ := http.NewRequestWithContext(home, http.MethodGet, "http://192.168.1.21/live", nil)
	if err := streamClient.CheckRedirect(back, []*http.Request{via}); err != nil {
		t.Errorf("a station at home, through a public playlist, back home: %v", err)
	}
	// The first address is the station's: a playlist's own does not replace it.
	if h := stationHost(withStation(out, "192.168.1.20"), ""); h != "203.0.113.7" {
		t.Errorf("the station's host became %q", h)
	}
}
