package setup

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/extractproto"
)

// A browser that stops sending mid-upload is cut off at the stream's idle timeout, and one that keeps
// dripping is cut off at the copy's own end: the connection's read deadline reaches the socket through
// http.MaxBytesReader ([review] P2).
func TestDeadlineBodyStall(t *testing.T) {
	oldIdle := browserWordsReadTimeout
	t.Cleanup(func() { browserWordsReadTimeout = oldIdle })
	browserWordsReadTimeout = 300 * time.Millisecond

	for name, tc := range map[string]struct {
		idle, copyEnd time.Duration
		drip          bool
	}{
		"stalled":  {300 * time.Millisecond, 10 * time.Second, false},
		"dripping": {2 * time.Second, 700 * time.Millisecond, true},
	} {
		t.Run(name, func(t *testing.T) {
			done := make(chan error, 1)
			var timedOut bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ctx, cancel := context.WithTimeout(r.Context(), tc.copyEnd)
				defer cancel()
				body := newDeadlineBody(ctx, http.NewResponseController(w), http.MaxBytesReader(w, r.Body, 1<<20))
				defer body.stop()
				_, err := extractproto.ReceiveAndStageWithTimeouts(body, filepath.Join(t.TempDir(), "s"), nil, tc.idle, time.Second)
				timedOut = body.timedOut() || errors.Is(err, context.DeadlineExceeded)
				done <- err
				w.WriteHeader(http.StatusBadRequest)
			}))
			defer srv.Close()

			conn, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			// A real stream, sent in part: the record framing is good, the rest never comes (or comes a
			// byte at a time).
			stream := browserStream(t, "biscuit", true, streamFile{"local/models/keyword/en-US/COMPUTER/pryon.manifest", strings.Repeat("x", 50000)})
			io.WriteString(conn, "POST / HTTP/1.1\r\nHost: x\r\nContent-Length: "+strconv.Itoa(len(stream))+"\r\n\r\n")
			conn.Write(stream[:len(stream)/2])
			next := len(stream) / 2
			stopDrip := make(chan struct{})
			defer close(stopDrip)
			if tc.drip {
				go func() {
					for {
						select {
						case <-stopDrip:
							return
						case <-time.After(100 * time.Millisecond):
							if next < len(stream) {
								conn.Write(stream[next : next+1])
								next++
							}
						}
					}
				}()
			}
			start := time.Now()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("a stalled upload was taken")
				}
				if !timedOut {
					t.Fatalf("ended, but not by its deadline: %v", err)
				}
				if took := time.Since(start); took > 3*time.Second {
					t.Fatalf("ended after %v", took)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("a stalled upload held the copy")
			}
		})
	}
}

// A copy that ends just as its own end fires leaves no deadline behind: stop waits for the waking
// callback, so the body can still be read and the next request on the connection is served ([review] P2).
func TestDeadlineBodyStopWaits(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithCancel(r.Context())
		body := newDeadlineBody(ctx, http.NewResponseController(w), r.Body)
		cancel()
		body.stop()
		if _, err := io.ReadAll(r.Body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		io.WriteString(w, "ok")
	}))
	defer srv.Close()
	client := srv.Client()
	for i := 0; i < 300; i++ {
		resp, err := client.Post(srv.URL, "application/octet-stream", strings.NewReader(strings.Repeat("x", 4096)))
		if err != nil {
			t.Fatalf("try %d: %v", i, err)
		}
		got, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || string(got) != "ok" {
			t.Fatalf("try %d: %d %q", i, resp.StatusCode, got)
		}
	}
}
