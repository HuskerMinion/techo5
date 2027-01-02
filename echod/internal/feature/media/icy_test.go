package media

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
)

// icyBlock is one metadata block naming title, padded to whole 16 bytes, length byte first.
func icyBlock(title string) []byte {
	if title == "" {
		return []byte{0}
	}
	meta := []byte("StreamTitle='" + title + "';")
	n := (len(meta) + 15) / 16
	out := append([]byte{byte(n)}, meta...)
	return append(out, make([]byte, n*16-len(meta))...)
}

// withBlocks is audio as an ICY server sends it: a block after every every bytes, titles naming them in
// turn, an empty one once they run out.
func withBlocks(audio []byte, every int, titles ...string) []byte {
	var out []byte
	for i := 0; len(audio) > 0; i++ {
		n := min(every, len(audio))
		out = append(out, audio[:n]...)
		audio = audio[n:]
		if n == every {
			title := ""
			if i < len(titles) {
				title = titles[i]
			}
			out = append(out, icyBlock(title)...)
		}
	}
	return out
}

// The metadata is taken out of the audio whole, and each title told as it comes.
func TestICYBlocksAreTakenOutAndTheirTitlesTold(t *testing.T) {
	audio := toneMP3(t)
	var titles []string
	r := withICY(bytes.NewReader(withBlocks(audio, 1000, "Artist - First", "", "Ártist - Second")), "1000",
		func(s string) { titles = append(titles, s) })
	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, audio) {
		t.Fatalf("%d bytes of audio came out of %d, not the same", len(got), len(audio))
	}
	want := []string{"Artist - First", "Ártist - Second"}
	if len(titles) != len(want) || titles[0] != want[0] || titles[1] != want[1] {
		t.Fatalf("titles told %q, want %q", titles, want)
	}
}

// A server that puts nothing in the stream has its body read as it is.
func TestAStreamWithoutICYIsReadAsItIs(t *testing.T) {
	body := bytes.NewReader([]byte("audio"))
	for _, h := range []string{"", "0", "-5", "nonsense", strconv.Itoa(icyMostEvery + 1)} {
		if r := withICY(body, h, nil); r != io.Reader(body) {
			t.Errorf("icy-metaint %q wrapped the body", h)
		}
	}
}

// A StreamTitle that is not UTF-8 is Latin-1, the format's own; one with a quote in it is kept whole.
func TestStreamTitleEncodings(t *testing.T) {
	for _, c := range []struct {
		block []byte
		want  string
		ok    bool
	}{
		{[]byte("StreamTitle='Zespół - Piosenka';StreamUrl='';\x00\x00"), "Zespół - Piosenka", true},
		{[]byte("StreamTitle='Caf\xe9 - Ol\xe9';"), "Café - Olé", true},
		{[]byte("StreamTitle='Guns N' Roses - Patience';"), "Guns N' Roses - Patience", true},
		{[]byte(`StreamTitle='ESKA Warszawa: B.O.B \u0026 Hayley Wiliams - Airplanes';`), "ESKA Warszawa: B.O.B & Hayley Wiliams - Airplanes", true},
		{[]byte(`StreamTitle='Ofenbach - Set Me Free (Hangin\u0027 On)';`), "Ofenbach - Set Me Free (Hangin' On)", true},
		{[]byte(`StreamTitle='Artist - Song \ud83c\udfb5 \uzzzz \u12';`), "Artist - Song 🎵 \\uzzzz \\u12", true},
		{[]byte("StreamTitle='Artist\x00 - Song\tlive\r\n';"), "Artist - Song live  ", true},
		{[]byte(`StreamTitle='Artist\u0000\u001b - Song\u0085';`), "Artist - Song", true},
		{[]byte("StreamTitle='Caf\xe9\x85 - Ol\xe9';"), "Café - Olé", true},
		{[]byte(`StreamTitle='\ud800\u0041 - \udc00B \ud83c';`), "A - B ", true},
		{[]byte("StreamTitle='';"), "", true},
		{[]byte("StreamUrl='http://x';"), "", false},
	} {
		got, ok := streamTitle(c.block)
		if got != c.want || ok != c.ok {
			t.Errorf("%q: %q %v, want %q %v", c.block, got, ok, c.want, c.ok)
		}
	}
}

// A station's stream with ICY metadata plays, as MP3, and its song is kept for the track and told.
func TestAStationsSongIsKeptAndToldAsItPlays(t *testing.T) {
	audio := toneMP3(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Icy-MetaData") != "1" {
			w.Header().Set("Content-Type", "audio/mpeg")
			w.Write(audio)
			return
		}
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Header().Set("icy-metaint", "2000")
		w.Write(withBlocks(audio, 2000, "Artist - Song"))
	}))
	t.Cleanup(srv.Close)
	liveOnly(t)
	s := liveStream(t)
	var mu sync.Mutex
	var told []string
	s.sung = func(song string) {
		mu.Lock()
		told = append(told, song)
		mu.Unlock()
	}
	tr := s.play(srv.URL, false, nil, false)
	waitUntil(t, "the song was told", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(told) == 1 && told[0] == "Artist - Song"
	})
	if got := s.Song(); got != "Artist - Song" {
		t.Errorf("Song is %q while the track plays", got)
	}
	s.drop(tr)
	waitDone(t, tr)
	if got := s.Song(); got != "" {
		t.Errorf("Song is %q once the track is gone", got)
	}
}

// A station's address that is its .pls plays the stream the playlist names, on the device.
func TestAPlaylistAddressPlaysItsStream(t *testing.T) {
	audio := toneMP3(t)
	var streamed atomic.Int32
	stream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		streamed.Add(1)
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Write(audio)
	}))
	t.Cleanup(stream.Close)
	pls := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "audio/x-scpls")
		io.WriteString(w, "[playlist]\nNumberOfEntries=1\nFile1="+stream.URL+"/live\nTitle1=Station\nVersion=2\n")
	}))
	t.Cleanup(pls.Close)
	liveOnly(t)
	s := liveStream(t)
	tr := s.play(pls.URL+"/station.pls", false, nil, false)
	waitDone(t, tr)
	if tr.failed != nil {
		t.Fatalf("the playlist's stream failed: %v", tr.failed)
	}
	if n := streamed.Load(); n != 1 {
		t.Errorf("the stream the playlist names was fetched %d times, want 1", n)
	}
}
