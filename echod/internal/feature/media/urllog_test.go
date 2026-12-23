package media

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// lockedLog is a log other goroutines write while the test reads it.
type lockedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func captureLog(t *testing.T) *lockedLog {
	t.Helper()
	logs := &lockedLog{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return logs
}

// logsSafely waits for the log line that says says and names the address (where), and checks that it says
// none of what the address carried.
func logsSafely(t *testing.T, logs *lockedLog, says, where string) {
	t.Helper()
	var line string
	waitUntil(t, "the log line "+says, func() bool {
		for l := range strings.Lines(logs.String()) {
			if strings.Contains(l, says) && (strings.Contains(l, where) || strings.Contains(l, "madeup")) {
				line = l
				return true
			}
		}
		return false
	})
	if strings.Contains(line, "madeup") {
		t.Errorf("the log says what the address carried:\n%s", line)
	}
}

// refused is an address whose server hangs up on every request, with a login and a token in it, and a quote
// mark in its path, where a pattern that looks for addresses in text stops. The server stays up for the
// test: a port let go can be taken by another test, which then answers.
func refused(t *testing.T) (url, where string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	}))
	t.Cleanup(srv.Close)
	host := srv.Listener.Addr().String()
	return "http://madeupuser:madeuppw@" + host + "/don't.mp3?authSig=madeupsig", "http://" + host + "/don't.mp3"
}

// An announcement that cannot be fetched is logged without its login and token: once as the address, once
// in the words of Go's error.
func TestAFailedAnnouncementIsLoggedSafely(t *testing.T) {
	p, _ := overFor(t)
	url, where := refused(t)
	logs := captureLog(t)
	p.command(esphome.MediaCommand{HasMediaURL: true, MediaURL: url, Announcement: true})
	logsSafely(t, logs, "playing the announcement failed", where)
}

// So is a sound over the music, whether it fails or was given up before its address came.
func TestASoundOverTheMusicIsLoggedSafely(t *testing.T) {
	p, _ := overFor(t)
	url, where := refused(t)
	logs := captureLog(t)
	p.OverNext()
	p.overURL(url)
	logsSafely(t, logs, "the sound over the music ended badly", where)

	p.ForgetOverNext(p.OverNext())
	p.overURL(url)
	logsSafely(t, logs, "let go before its stream arrived", where)
}

// So is a stream handed to the music library, and one it would not play.
func TestAHandOffIsLoggedSafely(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	lib, where := refused(t)
	lib, _, _ = strings.Cut(lib, "/don't")
	tok := "tok"
	if err := config.Set().MusicAssistant().Server(lib, &tok); err != nil {
		t.Fatal(err)
	}
	was := libraryPlayer
	libraryPlayer = func() ([]string, error) { return []string{"aa:bb:cc:dd:ee:ff"}, nil }
	defer func() { libraryPlayer = was }()

	logs := captureLog(t)
	(&Player{}).handOff("https://203.0.113.9/a.aac?token=madeuptok", func() bool { return true })
	logsSafely(t, logs, "handing a stream", "https://203.0.113.9/a.aac")
	logsSafely(t, logs, "the music library did not play it either", "https://203.0.113.9/a.aac")
	where, _, _ = strings.Cut(where, "/don't")
	logsSafely(t, logs, "the music library did not play it either", where)
}

// So is live radio that drops: each fetch again, and giving up, whether at once or after an hour of it.
func TestLiveRadioThatDropsIsLoggedSafely(t *testing.T) {
	shortWaits(t)
	url, where := refused(t)
	liveOnly(t, url)
	logs := captureLog(t)
	waitDone(t, liveStream(t).play(url, false, nil, false))
	logsSafely(t, logs, "the live stream dropped", where)
	logsSafely(t, logs, "the live stream would not come back", where)
	logsSafely(t, logs, "playing media failed", where)
	logsSafely(t, logs, "media finished", where) // the track's last line, so none comes late into another test

	r := resumes{url: url}
	for resume(context.Background(), true, errors.New(url+": 502 Bad Gateway"), time.Hour, &r) {
	}
	logsSafely(t, logs, "the live stream keeps ending", where)
}

// An address a redirect led to is not the one asked for, and is logged as safely.
func TestARedirectIsLoggedSafely(t *testing.T) {
	to, where := refused(t)
	srv := httptest.NewServer(http.RedirectHandler(to, http.StatusFound))
	defer srv.Close()
	logs := captureLog(t)
	waitDone(t, liveStream(t).play(srv.URL+"/a.mp3?authSig=madeupsig", false, nil, false))
	logsSafely(t, logs, "playing media failed", where)
	logsSafely(t, logs, "media finished", srv.URL+"/a.mp3")
}

// Nor does an address that does not parse give away its token, or a password with a / in it.
func TestAnAddressThatDoesNotParseIsLoggedSafely(t *testing.T) {
	for _, url := range []string{"http://ha.example/100% hits.mp3?authSig=madeupsig", "http://madeupuser:madeup/pw@ha.example/a.mp3"} {
		logs := captureLog(t)
		waitDone(t, liveStream(t).play(url, false, nil, false))
		for _, says := range []string{"playing media\"", "playing media failed", "media finished"} {
			logsSafely(t, logs, says, "does not parse")
		}
	}
}

// A live stream that ended cleanly has no error, and its line says so as it did.
func TestACleanEndIsLoggedAsOne(t *testing.T) {
	shortWaits(t)
	logs := captureLog(t)
	resume(context.Background(), true, nil, time.Hour, &resumes{})
	logsSafely(t, logs, "the live stream dropped", "err=<nil>")
}

// What the voice logs of a reply that could not be fetched (ShownErr).
func TestAReplyThatIsNotFetchedIsLoggedSafely(t *testing.T) {
	const url = "http://listener:made-up-password@127.0.0.1:1/reply.mp3?authSig=made-up-token"
	_, _, err := Fetch(t.Context(), url)
	if err == nil || !strings.Contains(err.Error(), "made-up-token") {
		t.Fatalf("the error does not name the address: %v", err)
	}
	if s := ShownErr(err, url); strings.Contains(s, "made-up") || strings.Contains(s, "listener") || !strings.Contains(s, "127.0.0.1:1/reply.mp3") {
		t.Errorf("logged as %q", s)
	}
}
