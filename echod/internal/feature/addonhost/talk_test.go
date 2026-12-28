package addonhost

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

type quietSink struct{ done chan string }

func (quietSink) Play(context.Context, []int16, int, bool) error { return nil }
func (quietSink) Flush() (a, b time.Duration)                    { return }
func (quietSink) Status() (a, b time.Duration)                   { return }
func (quietSink) State(string)                                   {}
func (s quietSink) Done(reason string)                           { s.done <- reason }

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal(what)
		}
	}
}

// An add-on with talk takes a turn, is shown as listening while it has it, hears what was said before it had
// connected, and hears nothing after a mute.
func TestAnAddonsTurn(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	r := newHostRig(t)
	caps := []string{addonapi.CapTalk}
	r.g = addons.APIGrant{ID: "talker", Name: "Talker", UID: uint32(os.Getuid()),
		Man:    catalog.Manifest{ID: "talker", Version: "0.1.0", Command: []string{"talker"}, MemoryMB: 40, API: 1, Capabilities: caps, Talk: &addonapi.TalkTerms{Sends: "Nowhere"}},
		Agreed: catalog.Asks{Capabilities: caps, TalkSends: "Nowhere"}, Requires: []string{addonapi.LevelAPI1, addonapi.LevelTalk1},
		BinDir: filepath.Join(r.root, "meals", "bin")}
	r.h.names = func() map[string]string { return map[string]string{"talker": "Talker"} }
	var mute func(bool)
	r.h.startMicWith(micDevice{muted: func() bool { return false }, watchMuted: func(fn func(bool)) { mute = fn }})
	t.Cleanup(func() { r.h.Close("talker") })
	api, err := r.h.Open(r.g)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := addonapi.Dial(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	host := talkHost{r.h}
	sink := quietSink{make(chan string, 1)}
	if turn, err := host.Open("talker", addonapi.TalkStart{Seconds: 60}, sink); err == nil || turn != nil {
		t.Fatalf("a turn for an add-on that is not ready: %v, %v", turn, err)
	}
	if err := c.TalkReady(ctx, true, ""); err != nil {
		t.Fatal(err)
	}
	if ok, why := host.Ready("talker"); !ok {
		t.Fatalf("not ready: %s", why)
	}
	turn, err := host.Open("talker", addonapi.TalkStart{Seconds: 60}, sink)
	if err != nil {
		t.Fatal(err)
	}
	if !r.h.MicListening() {
		t.Error("the screen does not show it as listening")
	}
	eventually(t, "Home Assistant is not told who listens", func() bool {
		return r.h.mic.listeningSensor.Get() && r.h.mic.namesSensor.Get() == "Talker"
	})

	// Two seconds were said before the add-on connects.
	const early = 100
	for i := range early {
		turn.Hear(micTestFrame(int16(i)), 0)
	}
	var st addonapi.TalkStart
	for ok := false; !ok; {
		select {
		case e := <-c.Events():
			st, ok = addonapi.TalkStartOf(e)
		case <-ctx.Done():
			t.Fatal("no talk.start")
		}
	}
	if st.Language != language() || st.Seconds != 60 {
		t.Errorf("start %+v", st)
	}
	tk, err := c.DialTalk(ctx, st, filepath.Dir(api))
	if err != nil {
		t.Fatal(err)
	}
	defer tk.Close()
	for i := range early {
		if f, err := tk.Hear(nil); err != nil || f.Samples[0] != int16(i) {
			t.Fatalf("frame %d: %v, %v", i, f.Samples[:1], err)
		}
	}

	mute(true)
	turn.Hear(micTestFrame(7), 0)
	turn.End(addonapi.TalkEndMuted)
	if f, err := tk.Hear(nil); err != io.EOF {
		t.Errorf("after the mute: %v, %v", f.Seq, err)
	}
	if r.h.MicListening() {
		t.Error("still shown as listening")
	}
	eventually(t, "Home Assistant is not told it is over", func() bool {
		return !r.h.mic.listeningSensor.Get() && r.h.mic.namesSensor.Get() == ""
	})
}

func TestARemovedAddonAnswersNoWakeWord(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Wake(0).Talk("talker"); err != nil {
		t.Fatal(err)
	}
	r := newHostRig(t)
	r.h.Removed("other")
	if got := config.Get().Wake.Words[0].Talk; got != "talker" {
		t.Fatalf("another add-on's removal: %q", got)
	}
	r.h.Removed("talker")
	if got := config.Get().Wake.Words[0].Talk; got != "" {
		t.Errorf("still %q's", got)
	}
}

var _ voice.LiveHost = talkHost{}
