package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// fakeAudioDelay is the delay_ms audio.state tells, as -audio-delay sets it (0 leaves it out, as a device
// that cannot say does); a variable for tests.
var fakeAudioDelay = 100 * time.Millisecond

// fakeAudio is the fake's side of audio.play (serve.Server.Audio): it reads audio.sock at playing speed and
// throws it away, and tells audio.state, with held from the keyboard and delay_ms from -audio-delay.
type fakeAudio struct {
	d    *fake
	held func(bool) // the latest stream's way of telling audio.state; nil while there is none
	gen  uint64     // which stream held is; an older stream ending leaves a newer one's alone
}

// stream is serve.Server.Audio.
func (f *fakeAudio) stream(ctx context.Context, _ string, r io.Reader, held func(bool)) {
	f.d.mu.Lock()
	f.gen++
	gen := f.gen
	f.held = held
	f.d.mu.Unlock()
	defer func() {
		f.d.mu.Lock()
		if f.gen == gen {
			f.held = nil
		}
		f.d.mu.Unlock()
	}()
	// 20 ms of 48 kHz S16_LE stereo, a held stream's too: it is read at playing speed and thrown away.
	buf := make([]byte, addonapi.PanelAudioRate/50*addonapi.PanelAudioChannels*2)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := io.ReadFull(r, buf); err != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// keys is "audio hold" and "audio release": something else takes the speaker, and gives it back.
func (f *fakeAudio) keys(rest string) {
	hold := strings.TrimSpace(rest) == "hold"
	if !hold && strings.TrimSpace(rest) != "release" {
		f.d.say("audio takes hold or release")
		return
	}
	f.d.mu.Lock()
	held := f.held
	f.d.mu.Unlock()
	if held == nil {
		f.d.say("no audio.play stream is open on audio.sock: send some PCM first")
		return
	}
	held(hold)
	f.d.say("audio.state held %v, delay_ms %s", hold, map[bool]string{true: fmt.Sprint(fakeAudioDelay.Milliseconds()), false: "left out"}[fakeAudioDelay > 0])
}
