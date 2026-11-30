//go:build dot

package portal

import (
	"embed"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/g711"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// The sign-in on a Dot (device.go): its clips on the speaker, its pulse on the ring and its action button.
//
// The clips (tools/make-dot-prompts.py) are 8-bit mu-law at 16 kHz, half the size of Improv's raw ones:
// about 40 seconds of speech in all.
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

func init() {
	p := Get()
	ring := led.Get().Claim(led.PriorityBusy)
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
				ring.Play(led.EffectPulse, hotspotColor)
			} else {
				ring.Clear()
			}
		},
		quiet: config.Quiet,
		now:   time.Now,
	}
	spoken.Store(a)
	buttons.Claim(takesButton)
	Stopped.Listen(a.stopped)
	buttons.Get().Events.Listen(a.button)
	// A look at the state off the goroutine that changed it (the button's, on a cancel), and once a
	// minute for a notice that waited out quiet hours.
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
			case <-kick:
			case <-t.C:
			}
			a.changed()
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

// clipNote is the clip named name as a note.
func clipNote(name string) (speaker.Note, bool) {
	b, err := sayFiles.ReadFile("say/" + name + ".ulaw")
	if err != nil || len(b) < 2 {
		return speaker.Note{}, false
	}
	// Up to the speaker's rate by straight lines between samples, as Improv's prompts are: speech at
	// 16 kHz has nothing above 8 kHz to spoil.
	k := speaker.Rate / sayRate
	out := make([]int16, 0, len(b)*k)
	for i := range b {
		s := int(g711.ULawDecode(b[i]))
		next := s
		if i+1 < len(b) {
			next = int(g711.ULawDecode(b[i+1]))
		}
		for j := 0; j < k; j++ {
			out = append(out, int16(s+(next-s)*j/k))
		}
	}
	return speaker.Synth(out), true
}
