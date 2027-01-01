//go:build dot

package portal

import (
	"embed"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/ring"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/privacy"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/g711"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// The sign-in on a Dot (device.go): its clips on the speaker, its pulse on the ring and its action button.
//
// The clips (tools/make-dot-prompts.py) are 8-bit mu-law at 16 kHz, half the size of Improv's raw ones.
// Every Dot carries the notice (sayFiles); those that open the hotspot carry its own too (hotspotFiles,
// clips_hotspot.go).
//
//go:embed say/*.ulaw
var sayFiles embed.FS

const sayRate = 16000

// hotspotColor is the ring's pulse while the hotspot is up: a violet nothing else here uses.
var hotspotColor = led.Color{R: 0x7A, G: 0x3C, B: 0xE6}

// The pauses between clips.
const (
	pauseShortMs = 300
	pauseLongMs  = 800
)

// sinkEvery is how often a password being said looks for a Bluetooth speaker that came on.
const sinkEvery = 200 * time.Millisecond

func init() {
	p := Get()
	ringLight := led.Get().Claim(led.PriorityBusy)
	// One goroutine does what the button, the state and the clock ask for, in order: the buttons'
	// reader hands it work and goes back to the buttons at once.
	work := make(chan func(), 8)
	a := &aloud{
		p: p,
		say: func(clips []string) time.Duration {
			notes := notesFor(clips)
			speaker.Sound().Chime(notes)
			ms := 0
			for _, n := range notes {
				ms += n.Ms
			}
			return time.Duration(ms) * time.Millisecond
		},
		tone: func(on bool) {
			if on {
				speaker.Sound().Chime(speaker.TonePairing)
			} else {
				speaker.Sound().Chime(speaker.TonePairingOff)
			}
		},
		ring: func(on bool) {
			if on {
				ringLight.Play(led.EffectPulse, hotspotColor)
			} else {
				ringLight.Clear()
			}
		},
		quiet:     config.Quiet,
		now:       time.Now,
		sinking:   func() bool { return speaker.Get().Sinking() != "" },
		guardSink: guardSink,
		hush:      privacy.Hush,
		after:     func(d time.Duration, f func()) { time.AfterFunc(d, f) },
		stopRing:  func() bool { return ring.IsSounding() && ring.End() },
		async: func(f func()) {
			select {
			case work <- f:
			default: // a burst of presses: what the work cannot keep up with is dropped
			}
		},
	}
	spoken.Store(a)
	buttons.Claim(takesButton)
	Stopped.Listen(a.stopped)
	buttons.Get().Events.Listen(a.button)
	// A look at the state off the goroutine that changed it, and once a minute for a notice that waited
	// out quiet hours.
	kick := make(chan struct{}, 1)
	Changed.Listen(func(struct{}) {
		select {
		case kick <- struct{}{}:
		default:
		}
	})
	safe.Go("portal aloud", func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case f := <-work:
				f()
				continue
			case <-kick:
			case <-t.C:
			}
			a.changed()
		}
	})
}

// guardSink watches, for the d a password is being said, for a Bluetooth speaker coming on, which would
// carry the rest of it to wherever that speaker is: the speaker is stopped at once, the password with it.
func guardSink(d time.Duration) {
	safe.Go("portal password guard", func() {
		t := time.NewTicker(sinkEvery)
		defer t.Stop()
		end := time.After(d)
		for {
			select {
			case <-end:
				return
			case <-t.C:
				if speaker.Get().Sinking() != "" {
					speaker.Sound().Silence()
					slog.Info("portal: a Bluetooth speaker came on while the password was being said; it was cut short")
					return
				}
			}
		}
	})
}

// notesFor is clips as notes to play back to back: each clip raised to the speaker's rate, and the
// pauses as rests. A clip not there is left out.
func notesFor(clips []string) []speaker.Note {
	var out []speaker.Note
	for _, c := range clips {
		switch c {
		case pauseShort:
			out = append(out, speaker.Note{Ms: pauseShortMs})
		case pauseLong:
			out = append(out, speaker.Note{Ms: pauseLongMs})
		default:
			if n, ok := clipNote(c); ok {
				out = append(out, n)
			}
		}
	}
	return out
}

// decoded are the clips decoded from mu-law, at 16 kHz, each the first time it is said (never on the
// buttons' reader, which only hands the work on), and kept.
var decoded sync.Map // name -> []int16

// clipNote is the clip named name as a note.
func clipNote(name string) (speaker.Note, bool) {
	in, ok := clipSamples(name)
	if !ok {
		return speaker.Note{}, false
	}
	// Up to the speaker's rate by straight lines between samples, as Improv's prompts are: speech at
	// 16 kHz has nothing above 8 kHz to spoil.
	k := speaker.Rate / sayRate
	out := make([]int16, 0, len(in)*k)
	for i, s := range in {
		next := s
		if i+1 < len(in) {
			next = in[i+1]
		}
		for j := 0; j < k; j++ {
			out = append(out, int16(int(s)+(int(next)-int(s))*j/k))
		}
	}
	return speaker.Synth(out), true
}

// clipSamples is the clip named name at 16 kHz: the hotspot's own, or the notice every Dot has.
func clipSamples(name string) ([]int16, bool) {
	if v, ok := decoded.Load(name); ok {
		return v.([]int16), true
	}
	b, err := hotspotFiles.ReadFile("say/hotspot/" + name + ".ulaw")
	if err != nil {
		b, err = sayFiles.ReadFile("say/" + name + ".ulaw")
	}
	if err != nil || len(b) < 2 {
		return nil, false
	}
	pcm := make([]int16, len(b))
	for i, c := range b {
		pcm[i] = g711.ULawDecode(c)
	}
	decoded.Store(name, pcm)
	return pcm, true
}

// spoken is the device's aloud, on a Dot, where the sign-in is spoken.
var spoken atomic.Pointer[aloud]

// takesButton is whether the sign-in takes this event of the buttons, so nothing else acts on it: the
// voice assistant, the setup page, the radio (buttons.Claim). Always false on a device with a screen.
func takesButton(e buttons.Event) bool {
	a := spoken.Load()
	return a != nil && a.owns(e)
}
