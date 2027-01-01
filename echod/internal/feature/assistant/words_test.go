package assistant

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/llm"
)

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &logs
}

// With Send voice text off, what a tool was asked and what it answered stay out of the log, which goes into
// the diagnostics; the tool's name stays. With it on, they are logged.
func TestToolWordsFollowSendVoiceText(t *testing.T) {
	for _, c := range []struct {
		name string
		kept bool
	}{{"on", false}, {"off", true}} {
		t.Run(c.name, func(t *testing.T) {
			s := &scripted{replies: []llm.Message{calls("read_page https://example.com/porch-lights")}}
			s.serve(t)
			fakeTools(t)
			if err := config.Set().Security().WordsKept(c.kept); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = config.Set().Security().WordsKept(false) })
			logs := captureLog(t)

			if _, err := (&Assistant{}).Think(context.Background(), "read me the page on porch lights"); err != nil {
				t.Fatal(err)
			}
			got := logs.String()
			if !strings.Contains(got, "name=read_page") {
				t.Errorf("the tool's name was not logged:\n%s", got)
			}
			for what, words := range map[string]string{"arguments": "porch-lights", "answer": "Kickoff 3 PM"} {
				if strings.Contains(got, words) == c.kept {
					t.Errorf("the tool's %s logged: %v, want %v:\n%s", what, c.kept, !c.kept, got)
				}
			}
		})
	}
}

// The page reader failing names the page's host, which came from what the tool was asked.
func TestAFailedReaderFollowsSendVoiceText(t *testing.T) {
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	t.Cleanup(page.Close)
	reader := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(reader.Close)
	useReader(t, reader.URL)
	openPageGuard(t)
	host := page.Listener.Addr().String()
	for _, kept := range []bool{true, false} {
		if err := config.Set().Security().WordsKept(kept); err != nil {
			t.Fatal(err)
		}
		logs := captureLog(t)
		_, _ = readPage(page.URL, "hours")
		got := logs.String()
		if !strings.Contains(got, "the page reader could not read it") {
			t.Fatalf("the failure was not logged:\n%s", got)
		}
		if strings.Contains(got, host) == kept {
			t.Errorf("words kept %v: the host logged: %v, want %v:\n%s", kept, kept, !kept, got)
		}
	}
}
