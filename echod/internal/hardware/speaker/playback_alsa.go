//go:build !panel

package speaker

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"syscall"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
)

// openDevice takes the mixer, the DRAM hold where the board needs one, the routes the card needs
// before it opens (f.open), and the playback stream in f, the card's own rate and sample width.
// openDevice also says whether it found the 2nd gen Show 5's mainline card (mt8163cronos), whose
// playback front end is found by name and needs no DRAM hold. The Echo Spot's 6.18 card (mt8163rook)
// and those of the 1st gen Show 5 and Show 8 (mt8163checkers, mt8163crown) are found the same way and need no hold either, but their
// codecs are set up as on 4.9, so they are not reported as that card.
func openDevice(f cardFormat) (playback, *alsa.Mixer, *os.File, bool, error) {
	card, device, holdPath := Card, PlaybackDevice, DRAMHold
	mainline := false
	if id, onMainline := namedPlaybackCard(layout.Board, layout.CronosMainline(), layout.CheckersMainline(), layout.SpotMainline(), layout.CrownMainline()); id != "" {
		c, d, found, err := alsa.FindPCM(id, "MultiMedia1_Playback", false)
		switch pick := namedPlayback(onMainline, found, err); pick {
		case playNone:
			return nil, nil, nil, false, ErrNoPlayback
		case playError:
			return nil, nil, nil, false, fmt.Errorf("speaker: selecting playback: %w", err)
		case playFound:
			card, device, holdPath, mainline = c, d, "", id == cronosCardID
		}
	}
	m, err := alsa.OpenMixer(card)
	if err != nil {
		return nil, nil, nil, false, fmt.Errorf("speaker: opening mixer: %w", err)
	}

	// Before the playback device, so its driver sees the AFE in use and takes the DRAM ring.
	var hold *os.File
	if holdPath != "" {
		hold, err = os.OpenFile(holdPath, os.O_RDWR|syscall.O_NONBLOCK, 0)
		if err != nil {
			_ = m.Close()
			return nil, nil, nil, false, fmt.Errorf("speaker: holding %s: %w", holdPath, err)
		}
	}

	opened.card, opened.device = card, device
	pb, err := openStream(m, f)
	if err != nil {
		_ = m.Close()
		if hold != nil {
			_ = hold.Close()
		}
		return nil, nil, nil, false, fmt.Errorf("speaker: opening playback: %w", err)
	}
	if startFull && !pb.StartsFull() {
		slog.Warn("the kernel would not hold playback until its ring is full; it starts on the first period")
	}
	return pb, m, hold, mainline, nil
}

// opened is the card and device openDevice found, which reopenPlayback opens again.
var opened struct{ card, device int }

// openStream writes the routes the card needs before its front end will open (a card whose front end
// reaches the codec only through mixer routes refuses it before they are on) and opens the stream. The
// ring is the same length of time at whatever rate the card runs, in samples as wide as the card is
// sent (32 is S24_LE, 24 bits in a 32-bit container, see widenS16).
func openStream(m *alsa.Mixer, f cardFormat) (*alsa.Playback, error) {
	applyTo(m, f.open)
	format := alsa.FormatS16_LE
	if f.bits == 32 {
		format = alsa.FormatS24_LE
	}
	cfg := alsa.Config{
		Channels:   f.chans(),
		Rate:       f.rate,
		Format:     format,
		Bits:       f.bits,
		PeriodSize: hwPeriod(period * f.rate / Rate),
		Periods:    max(periods, minPeriods),
		StartFull:  startFull,
	}
	pb, err := alsa.OpenPlayback(opened.card, opened.device, cfg)
	if err != nil && ringFallback.periods > 0 {
		slog.Warn("the card will not take the ring, asking for the one it ran before", "err", err)
		cfg.PeriodSize, cfg.Periods = hwPeriod(ringFallback.period*f.rate/Rate), ringFallback.periods
		pb, err = alsa.OpenPlayback(opened.card, opened.device, cfg)
	}
	return pb, err
}

// ringFallback, where a board sets it, is a ring to ask for when the card refuses period and periods:
// its period at Rate and how many. The write loop keeps writing its own periods into it. The ring's
// length has to be period*periods, as the board's own is: the latencies (DefaultLatency, OutputLatency)
// are worked out from that, while the ring the card is given follows PeriodSize and Periods.
var ringFallback struct{ period, periods int }

// periodStep, where a board sets it, is what its card takes periods in multiples of: the ring's period
// is the player's rounded up to it. Zero on every Echo, whose cards take the player's own.
var periodStep int

// minPeriods, where a board of this build sets it, is the fewest periods the playback ring may have.
var minPeriods int

// hwPeriod is the period the card is asked for: n, or n rounded up to the board's periodStep.
func hwPeriod(n int) int {
	if periodStep <= 0 {
		return n
	}
	return (n + periodStep - 1) / periodStep * periodStep
}

// reopenPlayback opens the stream again in f, on the card openDevice found, once the old one is closed.
func reopenPlayback(m *alsa.Mixer, f cardFormat) (playback, error) {
	pb, err := openStream(m, f)
	if err != nil {
		return nil, err // not a nil *alsa.Playback in a non-nil interface
	}
	return pb, nil
}

// openAuxPlayback routes and opens a secondary jack PCM stream on the card openDevice found.
func openAuxPlayback(m *alsa.Mixer, j *jackStream) (playback, error) {
	if m == nil {
		return nil, errors.New("speaker: the mixer is not held")
	}
	if !applyTo(m, j.open) {
		return nil, fmt.Errorf("speaker: routing aux playback device %d failed", j.device)
	}
	format := alsa.FormatS16_LE
	if j.bits == 32 {
		format = alsa.FormatS24_LE
	}
	cfg := alsa.Config{
		Channels:   Channels,
		Rate:       j.rate,
		Format:     format,
		Bits:       j.bits,
		PeriodSize: hwPeriod(period * j.rate / Rate),
		Periods:    max(periods, minPeriods),
		StartFull:  true,
	}
	pb, err := alsa.OpenPlayback(opened.card, j.device, cfg)
	if err != nil {
		_ = applyTo(m, j.close)
		return nil, err
	}
	return pb, nil
}

// volumeChanged has nothing to tell on an Echo: the step is applied here, in software.
func volumeChanged(int) {}

// followRing has nothing to move on an Echo: a ring's level is worked out in software, in fill.
func (p *Player) followRing(bool, int) {}
