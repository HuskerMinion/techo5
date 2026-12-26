package main

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// TestFakeAudioState: an audio.play add-on is told audio.state after hello, and on the keyboard's hold and
// release; delay_ms is -audio-delay's, and left out at 0.
func TestFakeAudioState(t *testing.T) {
	for _, tc := range []struct {
		delay time.Duration
		want  string // after "held":false/true,
	}{{100 * time.Millisecond, `,"delay_ms":100}`}, {0, `}`}} {
		t.Run(tc.delay.String(), func(t *testing.T) {
			old := fakeAudioDelay
			fakeAudioDelay = tc.delay
			t.Cleanup(func() { fakeAudioDelay = old })
			dir := t.TempDir()
			man := filepath.Join(dir, "addon.json")
			if err := os.WriteFile(man, []byte(`{"id":"player","version":"0.1.0","command":["player"],"ports":[],"root":false,
	 "memory_mb":40,"api":1,"capabilities":["audio.play"]}`), 0o644); err != nil {
				t.Fatal(err)
			}
			in, keys := io.Pipe()
			out := &syncBuffer{}
			done := make(chan error, 1)
			go func() { done <- run(man, "", filepath.Join(dir, "run"), "dot", nil, in, out, drawing{}) }()
			waitFor(t, out, "export TECHO5_ADDON_API=")
			apiPath := regexp.MustCompile(`TECHO5_ADDON_API=(\S+)`).FindStringSubmatch(out.String())[1]
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			c, err := addonapi.Dial(ctx, apiPath)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			state := func(what, data string) {
				t.Helper()
				select {
				case ev := <-c.Events():
					if ev.Event != addonapi.EventAudioState || string(ev.Data) != data {
						t.Fatalf("%s: %s %s, want audio.state %s", what, ev.Event, ev.Data, data)
					}
				case <-ctx.Done():
					t.Fatalf("%s: no audio.state, want %s", what, data)
				}
			}
			state("after hello", `{"held":false`+tc.want)
			// Holding needs a stream: audio.sock takes PCM.
			_, _ = io.WriteString(keys, "audio hold\n")
			waitFor(t, out, "no audio.play stream is open")
			nc, err := net.Dial("unix", filepath.Join(filepath.Dir(apiPath), "audio.sock"))
			if err != nil {
				t.Fatal(err)
			}
			defer nc.Close()
			if _, err := nc.Write(make([]byte, 3840)); err != nil {
				t.Fatal(err)
			}
			// A stream is open once it is read: ask until the keyboard finds it.
			for i := 0; ; i++ {
				_, _ = io.WriteString(keys, "audio hold\n")
				select {
				case ev := <-c.Events():
					if string(ev.Data) != `{"held":true`+tc.want {
						t.Fatalf("held: %s %s", ev.Event, ev.Data)
					}
				case <-time.After(100 * time.Millisecond):
					if i > 30 {
						t.Fatal("no audio.state after audio hold")
					}
					continue
				}
				break
			}
			_, _ = io.WriteString(keys, "audio release\n")
			state("released", `{"held":false`+tc.want)
			_, _ = io.WriteString(keys, "audio delay 213\n")
			state("a new delay", `{"held":false,"delay_ms":213}`)
			_, _ = io.WriteString(keys, "quit\n")
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

// An older audio.play stream that ends after a newer one started leaves the newer one's audio.state alone.
func TestFakeAudioOlderStreamLeavesTheNewerOne(t *testing.T) {
	f := &fakeAudio{d: &fake{out: io.Discard}}
	ctxA, stopA := context.WithCancel(context.Background())
	ra, wa := io.Pipe()
	doneA := make(chan struct{})
	go func() { f.stream(ctxA, "a", ra, func(bool) {}); close(doneA) }()
	time.Sleep(20 * time.Millisecond)
	var heldB []bool
	rb, wb := io.Pipe()
	defer wb.Close()
	go f.stream(context.Background(), "b", rb, func(h bool) { heldB = append(heldB, h) })
	time.Sleep(20 * time.Millisecond)
	stopA()
	wa.Close()
	<-doneA
	f.keys("hold")
	f.d.mu.Lock()
	defer f.d.mu.Unlock()
	if len(heldB) != 1 || !heldB[0] {
		t.Fatalf("the newer stream was told %v after the older one ended, want [true]", heldB)
	}
}

// A stream that ends while held is told held: false, as a device tells it; one not held is told nothing.
func TestFakeAudioStreamEndingWhileHeldIsReleased(t *testing.T) {
	f := &fakeAudio{d: &fake{out: io.Discard}}
	var mu sync.Mutex
	var told []bool
	r, w := io.Pipe()
	done := make(chan struct{})
	go func() {
		f.stream(context.Background(), "a", r, func(h bool) { mu.Lock(); told = append(told, h); mu.Unlock() })
		close(done)
	}()
	time.Sleep(20 * time.Millisecond)
	f.keys("hold")
	w.Close()
	<-done
	mu.Lock()
	defer mu.Unlock()
	if len(told) != 2 || !told[0] || told[1] {
		t.Fatalf("told %v, want [true false]", told)
	}
}
