package addonhost

import (
	"log/slog"
	"sync"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// Live voice ("talk1") on this device: feature/voice opens a turn for a person in the room and feeds it, and
// this hands it to the add-on's socket (pkg/addonapi/serve). While one is open the add-on is shown as
// listening, on the screen and in Home Assistant, as one with room audio is (mic.go).

// startTalk offers voice the add-ons that can answer a wake word, on devices with microphones.
func (h *Host) startTalk() {
	if layout.HasMicrophone() {
		voice.SetLiveHost(talkHost{h})
	}
}

type talkHost struct{ h *Host }

func (t talkHost) Ready(id string) (bool, string) { return t.h.srv.TalkReady(id) }

func (t talkHost) Open(id string, st addonapi.TalkStart, sink voice.LiveSink) (voice.LiveTurn, error) {
	st.Language = language()
	turn, err := t.h.srv.OpenTalk(id, st, sink)
	if err != nil {
		return nil, err
	}
	t.h.talkingIs(id)
	return &talkTurn{TalkTurn: turn, h: t.h}, nil
}

// talkTurn is a turn that is no longer shown once it has ended.
type talkTurn struct {
	*serve.TalkTurn
	h    *Host
	once sync.Once
}

func (t *talkTurn) End(reason string) {
	t.TalkTurn.End(reason)
	t.once.Do(func() { t.h.talkingIs("") })
}

// talkingIs has add-on id, or none, shown as hearing the room in a turn. It doesn't wait: voice calls it on
// the conversation's goroutine. What is shown is read when it is shown, so the order it is done in is no matter.
func (h *Host) talkingIs(id string) {
	h.mic.mu.Lock()
	h.mic.talking = id
	h.mic.mu.Unlock()
	safe.Go("add-on talking", func() {
		h.mic.updateMu.Lock()
		h.showListeningLocked()
		h.mic.updateMu.Unlock()
		MicListeningChanged.Emit(struct{}{})
	})
}

// talkForget gives the wake words an add-on answered back to the assistant.
func talkForget(id string) {
	if err := config.Set().ForgetTalk(id); err != nil {
		slog.Warn("addonhost: the wake words an add-on answered could not be given back", "addon", id, "err", err)
	}
}

// TalkReady is whether an add-on can take a turn now, and if not why, in its own words, for its card.
func (h *Host) TalkReady(id string) (bool, string) { return h.srv.TalkReady(id) }
