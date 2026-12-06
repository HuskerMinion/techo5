package voice

import (
	"bytes"
	"context"
	"math"
	"path/filepath"
	"sync"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/lib/agc"
)

func TestChoosesChannel(t *testing.T) {
	for client, want := range map[string]bool{
		"Home Assistant 2026.11.1":     true,
		"Home Assistant 2026.6.0":      true,
		"Home Assistant 2026.6.0.dev0": true,
		"Home Assistant 2027.1.0":      true,
		"Home Assistant 2026.5.3":      false,
		"Home Assistant 2025.12.4":     false,
		"Home Assistant":               false,
		"aioesphomeapi":                false,
		"":                             false,
	} {
		if got := choosesChannel(client); got != want {
			t.Errorf("%q: %v, want %v", client, got, want)
		}
	}
}

// channels is a Home Assistant backend that keeps what each channel was sent.
type channels struct {
	mu          sync.Mutex
	data, data2 []byte
	twice       int
}

func (ch *channels) backend() ha {
	return ha{send: func(d, d2 []byte) error {
		ch.mu.Lock()
		defer ch.mu.Unlock()
		ch.data = append(ch.data, d...)
		ch.data2 = append(ch.data2, d2...)
		if d2 != nil {
			ch.twice++
		}
		return nil
	}}
}

// voiced is seconds of a voice at levelDBFS RMS, in syllables, cut into 20 ms frames.
func voiced(seconds, levelDBFS float64) (all []int16, frames [][]int16) {
	amp := math.Pow(10, levelDBFS/20) * 32768 * math.Sqrt2
	n := int(seconds * mic.Rate)
	all = make([]int16, n)
	for i := range all {
		t := float64(i) / mic.Rate
		if math.Mod(t, 0.35) < 0.3 {
			all[i] = int16(amp * math.Sin(2*math.Pi*200*t))
		} else {
			all[i] = int16(3 * math.Sin(2*math.Pi*50*t))
		}
	}
	for i := 0; i+mic.FrameSamples <= n; i += mic.FrameSamples {
		frames = append(frames, all[i:i+mic.FrameSamples])
	}
	return all, frames
}

// turnTo pumps a turn with history pre and frames to Home Assistant, as a Home Assistant that says it
// is client.
func turnTo(t *testing.T, client string, pre []int16, frames [][]int16) *channels {
	t.Helper()
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Wake(0).Tone(config.ToneNone); err != nil {
		t.Fatal(err)
	}
	was := haClient
	haClient = func(*conversation) string { return client }
	t.Cleanup(func() { haClient = was })

	c := &conversation{source: mic.New(), out: make(chan func() error, 4096), events: make(chan event, 64)}
	ch := &channels{}
	in := make(chan []int16, len(frames))
	for _, f := range frames {
		in <- f
	}
	close(in)
	c.pump(context.Background(), ch.backend(), 0, false, false, false, "turn", -1, 0, pre, in)
	for len(c.out) > 0 {
		_ = (<-c.out)()
	}
	return ch
}

func pcm(s []int16) []byte { return encode(nil, s) }

func dbfsOf(b []byte) float64 {
	var sum float64
	for i := 0; i+1 < len(b); i += 2 {
		v := float64(int16(uint16(b[i]) | uint16(b[i+1])<<8))
		sum += v * v
	}
	return 20 * math.Log10(math.Sqrt(sum/float64(len(b)/2))/32768)
}

// A Home Assistant that chooses the channel by what its speech-to-text prefers gets the turn on both:
// channel 1 exactly what a turn has always sent, channel 0 the same brought up to the run's auto gain
// target, already from the history on.
func TestATurnSendsALeveledChannelWhereHomeAssistantChooses(t *testing.T) {
	pre, _ := voiced(0.5, -36)
	all, frames := voiced(2, -36)
	ch := turnTo(t, "Home Assistant 2026.11.1", pre, frames)

	heard := append(pcm(pre), pcm(all[:len(frames)*mic.FrameSamples])...)
	if !bytes.Equal(ch.data2, heard) {
		t.Fatalf("channel 1 is not the turn as heard: %d bytes, want %d", len(ch.data2), len(heard))
	}
	if len(ch.data) != len(ch.data2) {
		t.Fatalf("channel 0 has %d bytes, channel 1 %d", len(ch.data), len(ch.data2))
	}
	target, _ := agc.TargetFor(int(audioSettings().GetAutoGain()))
	if got := dbfsOf(ch.data[:len(pcm(pre))]); math.Abs(got-target) > 3 {
		t.Errorf("the history went at %.1f dBFS on channel 0, want near the target %.1f", got, target)
	}
	if got := dbfsOf(ch.data[len(ch.data)-mic.Rate:]); math.Abs(got-target) > 2 {
		t.Errorf("the request went at %.1f dBFS on channel 0, want %.1f within 2 dB", got, target)
	}
}

// Where Home Assistant would not choose, before 2026.6 or with nobody connected, a turn sends the one
// channel it always has, byte for byte.
func TestATurnIsUnchangedWhereHomeAssistantDoesNotChoose(t *testing.T) {
	pre, _ := voiced(0.5, -36)
	all, frames := voiced(1, -42)
	heard := append(pcm(pre), pcm(all[:len(frames)*mic.FrameSamples])...)
	for _, client := range []string{"Home Assistant 2026.5.2", ""} {
		ch := turnTo(t, client, pre, frames)
		if ch.twice != 0 || len(ch.data2) != 0 {
			t.Errorf("%q: %d messages on two channels, want none", client, ch.twice)
		}
		if !bytes.Equal(ch.data, heard) {
			t.Errorf("%q: the turn was not sent as heard", client)
		}
	}
}

// What one turn's leveling learned is where the next starts, so a turn with no history to set it from
// (a wake sound waited out) does not start over at unity.
func TestTheNextTurnStartsWhereTheLastLeft(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	was := haClient
	haClient = func(*conversation) string { return "Home Assistant 2026.11.1" }
	t.Cleanup(func() { haClient = was })

	c := &conversation{source: mic.New(), out: make(chan func() error, 4096), events: make(chan event, 64)}
	if lv := c.assistLeveler(c.ha); lv == nil || lv.GainDB() != 0 {
		t.Fatal("a first turn's leveling does not start at unity")
	}
	c.leveled.Store(&agc.State{Gain: 4, Floor: 10})
	if lv := c.assistLeveler(c.ha); lv == nil || math.Abs(lv.GainDB()-20*math.Log10(4)) > 1e-6 {
		t.Error("a turn did not start from the last one's gain")
	}
	if c.assistLeveler(&sink{}) != nil {
		t.Error("a turn not on Home Assistant was leveled")
	}
}

// A turn asks Home Assistant for noise suppression unless the Microphone device's switch is off, and for
// the same auto gain either way.
func TestNoiseSuppressionFollowsTheSetting(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if got := audioSettings(); got.GetNoiseSuppressionLevel() != 2 || got.GetAutoGain() != 31 {
		t.Fatalf("by default: suppression %d, auto gain %d; want 2 and 31", got.GetNoiseSuppressionLevel(), got.GetAutoGain())
	}
	if err := config.Set().Microphone().Suppression(false); err != nil {
		t.Fatal(err)
	}
	if got := audioSettings(); got.GetNoiseSuppressionLevel() != 0 || got.GetAutoGain() != 31 {
		t.Fatalf("switched off: suppression %d, auto gain %d; want 0 and 31", got.GetNoiseSuppressionLevel(), got.GetAutoGain())
	}
	if err := config.Set().Microphone().Suppression(true); err != nil {
		t.Fatal(err)
	}
	if got := audioSettings().GetNoiseSuppressionLevel(); got != 2 {
		t.Fatalf("switched back on: suppression %d, want 2", got)
	}
}
