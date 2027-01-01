package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// The keyboard's talk opens a turn with the add-on, which hears -mic's sound and speaks back.
func TestTheFakeOpensALiveVoiceTurn(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	was := micFrameEvery
	micFrameEvery = 5 * time.Millisecond
	t.Cleanup(func() { micFrameEvery = was })
	dir, err := os.MkdirTemp("", "afaketalk")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	room := make([]int16, addonapi.MicFrameSamples)
	for i := range room {
		room[i] = int16(500 + i)
	}
	wav := filepath.Join(dir, "room.wav")
	writeMonoWAV(t, wav, addonapi.MicSampleRate, room)
	man := filepath.Join(dir, "addon.json")
	if err := os.WriteFile(man, []byte(`{"id":"chat","version":"0.1.0","command":["chat"],"ports":[],"root":false,
	 "memory_mb":40,"api":1,"capabilities":["talk"],"talk":{"sends":"Nowhere"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	in, keys := io.Pipe()
	out := &syncBuffer{}
	done := make(chan error, 1)
	go func() {
		done <- runFake(man, "", filepath.Join(dir, "run"), "dot", nil, in, out, drawing{}, nil, wav)
	}()
	key := func(s string) { _, _ = io.WriteString(keys, s+"\n") }
	waitFor(t, out, "export TECHO5_ADDON_API=")
	api := regexp.MustCompile(`TECHO5_ADDON_API=(\S+)`).FindStringSubmatch(out.String())[1]
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := addonapi.Dial(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	if err := c.TalkReady(ctx, false, "Not signed in"); err != nil {
		t.Fatal(err)
	}
	key("talk")
	waitFor(t, out, "Not signed in")
	if err := c.TalkReady(ctx, true, ""); err != nil {
		t.Fatal(err)
	}
	open := func() *addonapi.Talk {
		t.Helper()
		key("talk 30")
		for {
			select {
			case e := <-c.Events():
				if st, ok := addonapi.TalkStartOf(e); ok {
					tk, err := c.DialTalk(ctx, st, filepath.Dir(api))
					if err != nil {
						t.Fatal(err)
					}
					return tk
				}
			case <-ctx.Done():
				t.Fatal("no turn")
			}
		}
	}
	tk := open()
	if f, err := tk.Hear(nil); err != nil || f.Samples[1] != 501 {
		t.Fatalf("heard %v, %v", f.Samples[:2], err)
	}
	if err := tk.Say(make([]int16, 24000), 24000, true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, out, "the answer is 1.0 seconds long")
	if f, err := tk.Flush(ctx); err != nil || f.PlayedMS+f.DroppedMS < 998 || f.PlayedMS+f.DroppedMS > 1000 || f.DroppedMS == 0 {
		t.Errorf("flushed %+v, %v", f, err)
	}
	if err := tk.End(ctx, "bye"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, out, "turn is over: done")
	tk.Close()

	tk = open()
	defer tk.Close()
	key("state muted on")
	waitFor(t, out, "turn is over: muted")
	key("talk stop")
	waitFor(t, out, "no live voice turn is open")
	key("quit")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
