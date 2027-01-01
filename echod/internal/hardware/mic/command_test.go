//go:build dot && cannoli && !brownie && !churro

package mic

import (
	"bytes"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
)

// beamSource is a source with the beam as its mix.
func beamSource(t *testing.T) *Source {
	t.Helper()
	s := New()
	s.SetMixing("superdirective")
	if _, ok := s.mixer.(*steered); !ok {
		t.Fatalf("the mix is %T, not the beam", s.mixer)
	}
	return s
}

// tonesFrame is one interleaved frame with a different tone on each microphone, and one on the loopback while
// playing.
func tonesFrame(f int, playing bool) []byte {
	raw := make([]byte, FrameSamples*Channels*Bits/8)
	put := func(at, ch int, v float64) {
		x := int32(v * (1 << 23))
		o := (at*Channels + ch) * 3
		raw[o], raw[o+1], raw[o+2] = byte(x), byte(x>>8), byte(x>>16)
	}
	for i := range FrameSamples {
		w := 2 * math.Pi * float64(f*FrameSamples+i) / Rate
		for m := range Mics {
			put(i, m, 0.02*math.Sin(w*float64(300+170*m)))
		}
		if playing {
			for r := range Refs {
				put(i, RefFirst+r, 0.1*math.Sin(w*440))
			}
		}
	}
	return raw
}

// The main stream, wake words' and everything else's, is the same bytes with the second stream as without
// it, and a turn does not get it.
func TestCommandStreamLeavesTheMainStreamAlone(t *testing.T) {
	off, on := beamSource(t), beamSource(t)
	off.command = nil // as on a board without one
	a, stopA := off.Listen("a")
	defer stopA()
	b, stopB := on.Listen("b")
	defer stopB()
	c, _, stopC := on.ListenCommandHistory("turn", 0)
	defer stopC()
	differs := false
	for f := range 200 {
		off.broadcastWithCut(tonesFrame(f, f > 50), false)
		on.broadcastWithCut(tonesFrame(f, f > 50), false)
		x, y, z := <-a, <-b, <-c
		if !slices.Equal(x, y) {
			t.Fatalf("frame %d: the main stream changed", f)
		}
		differs = differs || !slices.Equal(y, z)
	}
	if !differs {
		t.Fatal("the command stream is the main one")
	}
}

// A board without the second stream gives a turn the main one.
func TestNoCommandStream(t *testing.T) {
	s := beamSource(t)
	s.command = nil
	frames, _, stop := s.ListenCommandHistory("turn", time.Second)
	defer stop()
	s.broadcastWithCut(tonesFrame(0, false), false)
	if len(<-frames) != FrameSamples || len(s.listeners) != 1 {
		t.Fatal("a turn did not get the main stream")
	}
}

// What a turn gets is the replay's: the center microphone through a canceller and leveler of its own.
func TestCommandStreamIsTheCenterMicrophones(t *testing.T) {
	s := beamSource(t)
	s.SetDenoising(false)
	s.SetLeveling(true)
	s.SetCanceling(true)
	var raw []byte
	for f := range 150 {
		b := tonesFrame(f, f > 50)
		raw = append(raw, b...)
		s.broadcastWithCut(b, false)
	}
	want := heard(raw, Center{})
	_, pre, start, end, stop := s.ListenCommandFromSample("turn", 0)
	defer stop()
	if start != 0 || end != s.TotalSamples() || int(end) != len(want) {
		t.Fatalf("from %d to %d of %d, main at %d", start, end, len(want), s.TotalSamples())
	}
	// The daemon holds the gain while it cancels, which the replay does not: compare up to the playback.
	if n := 50 * FrameSamples; !slices.Equal(pre[:n], want[:n]) {
		t.Fatal("not the center microphone's stream")
	}
}

func TestCommandStreamIsCutWithTheMicrophones(t *testing.T) {
	for _, denoising := range []bool{false, true} {
		commandStreamIsCut(t, denoising)
	}
}

func commandStreamIsCut(t *testing.T, denoising bool) {
	t.Helper()
	s := beamSource(t)
	s.SetDenoising(denoising)
	for f := range 60 {
		s.broadcastWithCut(tonesFrame(f, true), false)
	}
	frames, _, stop := s.ListenCommandHistory("turn", 0)
	defer stop()
	for f := range 100 {
		s.broadcastWithCut(tonesFrame(f, true), true)
		if y := <-frames; slices.ContainsFunc(y, func(v int16) bool { return v != 0 }) {
			t.Fatalf("noise reduction %v, frame %d: sound from a muted microphone", denoising, f)
		}
	}
}

// A listener of the second stream that falls behind is said out loud, once for each frame it lost.
func TestCommandStreamReportsItsDrops(t *testing.T) {
	s := beamSource(t)
	_, _, stop := s.ListenCommandHistory("turn", 0)

	var out bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	defer slog.SetDefault(was)
	said := func(when string, frames int) {
		t.Helper()
		if n := strings.Count(out.String(), fmt.Sprintf("who=turn stream=command frames=%d ", frames)); n != 1 {
			t.Errorf("%s: %d lines with %d frames in:\n%s", when, n, frames, out.String())
		}
		out.Reset()
	}
	for f := range 11 { // the channel holds 8
		s.broadcastWithCut(tonesFrame(f, false), false)
	}
	if n := s.DroppedBy("turn"); n != 3 {
		t.Errorf("a turn lost %d frames, want 3", n)
	}
	s.reportDrops()
	said("report", 3)
	s.reportDrops()
	if strings.Contains(out.String(), "listener behind") {
		t.Errorf("said again with nothing lost since:\n%s", out.String())
	}
	out.Reset()
	for f := range 2 {
		s.broadcastWithCut(tonesFrame(f, false), false)
	}
	stop()
	said("unlisten", 2)
}

// The hourly line about the room's floor is the main stream's alone.
func TestCommandStreamLeavesTheHourlyLineAlone(t *testing.T) {
	s := beamSource(t)
	s.SetLeveling(true)
	s.leveler.unclampedFrames, s.command.leveler.unclampedFrames = unclampedEvery-1, unclampedEvery-1
	var out bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	defer slog.SetDefault(was)
	s.broadcastWithCut(tonesFrame(0, false), false)
	if n := strings.Count(out.String(), "room floor, unclamped"); n != 1 {
		t.Errorf("%d lines, want 1:\n%s", n, out.String())
	}
}

// Another mix is what a turn hears too, at the same positions, and the beam brings the second stream back.
func TestCommandStreamFollowsAnotherMix(t *testing.T) {
	s := beamSource(t)
	s.SetCanceling(true)
	wake, stop := s.Listen("wake")
	defer stop()
	turn, _, stopTurn := s.ListenCommandHistory("turn", 0)
	defer stopTurn()
	at := 0
	same := func(frames int) bool {
		t.Helper()
		all := true
		for range frames {
			s.broadcastWithCut(tonesFrame(at, true), false)
			at++
			all = slices.Equal(<-wake, <-turn) && all
		}
		if s.command.history.totalSamples() != s.TotalSamples() {
			t.Fatal("the two histories are out of step")
		}
		return all
	}
	if same(50) || !s.command.cancel.active.Load() {
		t.Fatal("no second stream with the beam")
	}
	s.SetMixing("all")
	if _, ok := s.mixer.(Average); !ok {
		t.Fatalf("no such mix: %T", s.mixer)
	}
	if !same(50) || s.command.cancel.active.Load() {
		t.Fatal("a turn hears another mix than the one chosen, or the second canceller still counts as running")
	}
	s.SetMixing("superdirective")
	if same(50) || !s.command.cancel.active.Load() {
		t.Fatal("the second stream did not come back with the beam")
	}
}

// The wake word a turn sends along is the main stream's, and the rest of its history the command
// microphone's, whichever way it is asked for.
func TestWakeHistoryIsWhatTheWakeWordWasHeardIn(t *testing.T) {
	s := beamSource(t)
	for f := range 200 {
		s.broadcastWithCut(tonesFrame(f, f > 50), false)
	}
	const d = 2600 * time.Millisecond
	n := int(d/time.Millisecond) * Rate / 1000
	main, command := s.Recent(d), s.command.history.recent(d)
	end := s.TotalSamples()
	for _, after := range []int{0, 5, 100, 1000} { // ms of the history that are the command's
		wake := n - after*Rate/1000
		frames, pre, stop := s.ListenWakeHistory("turn", d, time.Duration(after)*time.Millisecond)
		_, same, start, e, stop2 := s.ListenWakeFromSample("add-on turn", end-uint64(n), end-uint64(n-wake))
		stop2()
		if len(pre) != n || start != end-uint64(n) || e != end || !slices.Equal(pre, same) {
			t.Fatalf("%d ms: %d samples from %d to %d, by position the same: %v", after, len(pre), start, e, slices.Equal(pre, same))
		}
		if !slices.Equal(pre[:wake], main[:wake]) {
			t.Errorf("%d ms: the wake word is not the main stream's", after)
		}
		over := after*Rate/1000 < FrameSamples // goes over in the live frames
		if over && !slices.Equal(pre, main) || !over && !slices.Equal(pre[wake+FrameSamples:], command[wake+FrameSamples:]) {
			t.Errorf("%d ms: what follows the wake word is not as it should be", after)
		}
		for f := range 2 {
			s.broadcastWithCut(tonesFrame(200+f, true), false)
			got, m, c := <-frames, s.Recent(20*time.Millisecond), s.command.history.recent(20*time.Millisecond)
			if want := over && f == 0; want && !slices.Equal(got, crossed(m, c)) || !want && !slices.Equal(got, c) {
				t.Errorf("%d ms, live frame %d: wrong stream", after, f)
			}
		}
		stop()
		main, command, end = s.Recent(d), s.command.history.recent(d), s.TotalSamples()
	}
}

// A wake word that ended before the history begins leaves all of it to the command microphone.
func TestWakeHistoryWithNoWakeWordInIt(t *testing.T) {
	s := beamSource(t)
	for f := range 100 {
		s.broadcastWithCut(tonesFrame(f, false), false)
	}
	_, pre, _, _, stop := s.ListenWakeFromSample("turn", 16000, 15000)
	defer stop()
	if want := s.command.history.recent(time.Second); !slices.Equal(pre, want) {
		t.Fatal("not the command microphone's")
	}
}

func TestCrossedStartsAtOneAndEndsAtTheOther(t *testing.T) {
	a, b := slices.Repeat([]int16{-32768}, 320), slices.Repeat([]int16{32767}, 320)
	x := crossed(a, b)
	if x[0] != a[0] || x[319] < 32500 || !slices.IsSorted(x) {
		t.Fatalf("from %d to %d", x[0], x[319])
	}
}

// heard is raw through mixer, a canceller and a leveler of its own, as a listener gets it.
func heard(raw []byte, mixer Mixer) []int16 {
	c, l := newCanceller(), newLeveler()
	period := FrameSamples * Channels * Bits / 8
	var out []int16
	for off := 0; off+period <= len(raw); off += period {
		block := raw[off : off+period]
		mics := Decode(block)
		frame := mixFrame(mixer, block, mics)
		if canceled := c.apply(block, cancelInput(mixer, mics, frame)); canceled != nil {
			frame = canceled
		}
		frame = append([]int16(nil), frame...)
		l.apply(frame)
		out = append(out, frame...)
	}
	return out
}
