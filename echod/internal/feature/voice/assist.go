package voice

import (
	"context"
	"strconv"
	"strings"

	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/go-esphome-device/api"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/lib/agc"
)

// Leveling what a turn sends to Home Assistant's speech-to-text, the way the pipeline asks for (#817).
//
// Home Assistant does not ask a satellite for auto gain. Its speech-to-text engine says what it prefers
// (prefers_auto_gain_enabled, prefers_noise_reduction_enabled), and Home Assistant answers that itself:
// with the auto gain and noise suppression the satellite asked it for (audioSettings), and, from
// 2026.6, by choosing between two channels a satellite sends. Channel 0 is processed audio, which it
// gives an engine that wants it processed, and channel 1 is the audio as heard, which it gives an
// engine that prefers neither (the cloud's newer speech-to-text, which finds the end of speech itself
// and works best on untouched audio).
//
// So a turn on Home Assistant sends both: on channel 1 the microphones exactly as they have always gone,
// and on channel 0 the same leveled again by package agc, toward the level the run's own auto gain
// aims for. Home Assistant takes channel 0 only for an engine that asked for auto gain, and channel 1
// otherwise. What the wake word, the history, recordings and calls hear is not touched, nor what the
// device's own end of speech measures.
//
// Only where the pipeline chooses: Home Assistant before 2026.6 reads channel 0 alone, whatever its
// engine prefers, and gets the one channel as before. The direct pipeline and realtime voice get it as
// before too, since nothing there says what it prefers.

// haClient is how Home Assistant's connection describes itself ("Home Assistant 2026.11.1"), empty with
// none; a test stands in for it.
var haClient = func(c *conversation) string {
	if conn := c.conn.Load(); conn != nil {
		return conn.ClientInfo()
	}
	return ""
}

// choosesChannel is whether a Home Assistant that says it is client picks the channel speech-to-text
// gets from what its engine prefers: 2026.6 and later (home-assistant/core#169875).
func choosesChannel(client string) bool {
	v, ok := strings.CutPrefix(client, "Home Assistant ")
	if !ok {
		return false
	}
	parts := strings.SplitN(v, ".", 3)
	if len(parts) < 2 {
		return false
	}
	year, err1 := strconv.Atoi(parts[0])
	month, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return false
	}
	return year > 2026 || (year == 2026 && month >= 6)
}

// assistLeveler is the leveling for a turn's processed channel, nil when the turn sends the one
// channel it always has: not on Home Assistant, a Home Assistant that would not choose between two, or
// a run that asks for no auto gain.
func (c *conversation) assistLeveler(be backend) *agc.AGC {
	if _, ok := be.(ha); !ok {
		return nil
	}
	target, ok := agc.TargetFor(int(audioSettings().GetAutoGain()))
	if !ok || !choosesChannel(haClient(c)) {
		return nil
	}
	var from agc.State
	if s := c.leveled.Load(); s != nil {
		from = *s
	}
	return agc.New(mic.Rate, target, from)
}

// sendChannels sends a frame to Home Assistant on the satellite's connection: on one channel through
// the satellite, as always, or on two (data2) where the run has them.
func (c *conversation) sendChannels(data, data2 []byte) error {
	if data2 == nil {
		return c.vs.SendAudio(data)
	}
	conn := c.conn.Load()
	if conn == nil {
		return esphome.ErrNoSubscriber
	}
	return conn.Send(&api.VoiceAssistantAudio{Data: data, Data2: data2})
}

// sendAudio2 is sendAudio for a frame on both channels: leveled is channel 0 and heard channel 1.
func (c *conversation) sendAudio2(h ha, leveled, heard []byte) {
	l, r := append([]byte(nil), leveled...), append([]byte(nil), heard...)
	select {
	case c.out <- func() error { return h.Audio2(l, r) }:
	default:
		c.audioDropped.Add(1)
	}
}

// sendHistory2 is sendHistory for a history on both channels, in the same pieces of each.
func (c *conversation) sendHistory2(ctx context.Context, h ha, leveled, heard []byte, wakeBytes int) bool {
	return c.sendPieces(ctx, len(heard), wakeBytes, func(from, to int) func() error {
		l, r := append([]byte(nil), leveled[from:to]...), append([]byte(nil), heard[from:to]...)
		return func() error { return h.Audio2(l, r) }
	})
}

// encode appends samples to buf as 16-bit little-endian.
func encode(buf []byte, samples []int16) []byte {
	for _, s := range samples {
		buf = append(buf, byte(s), byte(s>>8))
	}
	return buf
}

// samples is what encode was given.
func samples(pcm []byte) []int16 {
	out := make([]int16, len(pcm)/2)
	for i := range out {
		out[i] = int16(pcm[2*i]) | int16(pcm[2*i+1])<<8
	}
	return out
}
