package main

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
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
	on   bool       // whether the current stream was last told held: true
	tell sync.Mutex // one audio.state at a time, so a stream's last false never passes a keyboard change
}

// stream is serve.Server.Audio.
func (f *fakeAudio) stream(ctx context.Context, _ string, r io.Reader, held func(bool)) {
	f.d.mu.Lock()
	f.gen++
	gen := f.gen
	f.held = held
	f.d.mu.Unlock()
	defer func() {
		// A stream that ends while held is told it is no longer held, as a device does.
		f.tell.Lock()
		defer f.tell.Unlock()
		f.d.mu.Lock()
		was := f.gen == gen && f.on
		if f.gen == gen {
			f.held, f.on = nil, false
		}
		f.d.mu.Unlock()
		if was {
			held(false)
		}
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

// delay is serve.Server.AudioDelay.
func (f *fakeAudio) delay() time.Duration {
	f.d.mu.Lock()
	defer f.d.mu.Unlock()
	return fakeAudioDelay
}

// keys is "audio hold" and "audio release": something else takes the speaker, and gives it back; and
// "audio delay MS": the output's delay changes.
func (f *fakeAudio) keys(rest string) {
	if ms, ok := strings.CutPrefix(strings.TrimSpace(rest), "delay "); ok {
		n, err := strconv.Atoi(strings.TrimSpace(ms))
		if err != nil || n < 0 {
			f.d.say("audio delay takes milliseconds, 0 to leave it out")
			return
		}
		f.d.mu.Lock()
		fakeAudioDelay = time.Duration(n) * time.Millisecond
		f.d.mu.Unlock()
		f.d.srv.AudioDelayChanged()
		f.d.say("the output's delay is %d ms", n)
		return
	}
	hold := strings.TrimSpace(rest) == "hold"
	if !hold && strings.TrimSpace(rest) != "release" {
		f.d.say("audio takes hold, release or delay MS")
		return
	}
	f.tell.Lock()
	f.d.mu.Lock()
	held := f.held
	if held != nil {
		f.on = hold
	}
	f.d.mu.Unlock()
	if held == nil {
		f.tell.Unlock()
		f.d.say("no audio.play stream is open on audio.sock: send some PCM first")
		return
	}
	held(hold)
	f.tell.Unlock()
	f.d.say("audio.state held %v, delay_ms %s", hold, map[bool]string{true: fmt.Sprint(f.delay().Milliseconds()), false: "left out"}[f.delay() > 0])
}
