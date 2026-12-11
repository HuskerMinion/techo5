package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// micFrameEvery is the pacing of 20 ms room audio frames from the fake device; a variable for tests.
var micFrameEvery = 20 * time.Millisecond

// fakeMic feeds room audio frames into serve.Server while the add-on is listening (mic.start) and
// the fake device is not muted. When -mic file.wav is given, it loops that WAV's 16 kHz mono
// samples; otherwise it sends quiet frames so an add-on can still test mic.start, mic.stop,
// mic.status, mic.state and mute handling without a WAV file.
type fakeMic struct {
	d       *fake
	samples []int16

	mu        sync.Mutex
	stop      chan struct{}
	pos       int
	samplePos uint64
}

func newFakeMic(d *fake, samples []int16) *fakeMic {
	return &fakeMic{d: d, samples: samples}
}

func (m *fakeMic) Muted() bool {
	m.d.mu.Lock()
	defer m.d.mu.Unlock()
	return m.d.state.Muted
}

func (m *fakeMic) ActiveChanged(ids []string) {
	m.mu.Lock()
	if len(ids) > 0 {
		if m.stop == nil {
			stop := make(chan struct{})
			m.stop = stop
			go m.loop(stop)
		}
		m.mu.Unlock()
		m.d.say("mic listening: %s", strings.Join(ids, ", "))
		return
	}
	stop := m.stop
	m.stop = nil
	m.mu.Unlock()
	if stop != nil {
		close(stop)
	}
	m.d.say("mic listening stopped")
}

func (m *fakeMic) close() {
	m.mu.Lock()
	stop := m.stop
	m.stop = nil
	m.mu.Unlock()
	if stop != nil {
		close(stop)
	}
}

func (m *fakeMic) nextFrame(dst []int16) {
	if len(m.samples) == 0 {
		clear(dst)
		return
	}
	m.mu.Lock()
	for i := range dst {
		dst[i] = m.samples[m.pos]
		m.pos++
		if m.pos >= len(m.samples) {
			m.pos = 0
		}
	}
	m.mu.Unlock()
}

func (m *fakeMic) flags() uint16 {
	m.d.mu.Lock()
	defer m.d.mu.Unlock()
	var f uint16
	if m.d.media.State == addonapi.MediaPlaying {
		f |= addonapi.MicFlagSpeakerPlaying
	}
	if m.d.voice.State != "" && m.d.voice.State != addonapi.VoiceIdle {
		f |= addonapi.MicFlagVoiceTurn
	}
	return f
}

func (m *fakeMic) loop(stop <-chan struct{}) {
	frame := make([]int16, addonapi.MicFrameSamples)
	tick := time.NewTicker(micFrameEvery)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
			if m.Muted() {
				continue
			}
			m.nextFrame(frame)
			m.mu.Lock()
			samplePos := m.samplePos
			m.samplePos += addonapi.MicFrameSamples
			m.mu.Unlock()
			m.d.srv.PushMicFrameAt(frame, m.flags(), samplePos, time.Now())
		}
	}
}

// readMicWAV loads a mono 16-bit PCM WAVE file for -mic, walking its chunks rather than assuming
// a 44-byte header, and resamples linearly to 16 kHz if its sample rate differs from 16000 Hz.
func readMicWAV(path string) ([]int16, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(b) < 12 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return nil, fmt.Errorf("%s: not a WAVE file", path)
	}
	var format, channels, rate, bits int
	sawFmt := false
	for off := 12; off+8 <= len(b); {
		id := string(b[off : off+4])
		size := int(binary.LittleEndian.Uint32(b[off+4 : off+8]))
		off += 8
		end := len(b)
		if size >= 0 && size <= len(b)-off {
			end = off + size
		}
		switch id {
		case "fmt ":
			if end-off < 16 {
				return nil, fmt.Errorf("%s: fmt chunk is short", path)
			}
			format = int(binary.LittleEndian.Uint16(b[off:]))
			channels = int(binary.LittleEndian.Uint16(b[off+2:]))
			rate = int(binary.LittleEndian.Uint32(b[off+4:]))
			bits = int(binary.LittleEndian.Uint16(b[off+14:]))
			sawFmt = true
		case "data":
			switch {
			case !sawFmt:
				return nil, fmt.Errorf("%s: no fmt chunk before data", path)
			case format != 1:
				return nil, fmt.Errorf("%s: format %#x is not plain PCM", path, format)
			case channels != 1:
				return nil, fmt.Errorf("%s: %d channels; must be mono", path, channels)
			case bits != 16:
				return nil, fmt.Errorf("%s: %d-bit; must be 16-bit PCM", path, bits)
			case rate < 8000 || rate > 48000:
				return nil, fmt.Errorf("%s: sample rate %d Hz is outside 8000..48000 Hz", path, rate)
			}
			n := (end - off) / 2
			if n == 0 {
				return nil, fmt.Errorf("%s: data chunk is empty", path)
			}
			samples := make([]int16, n)
			for i := range n {
				samples[i] = int16(binary.LittleEndian.Uint16(b[off+2*i:]))
			}
			if rate != addonapi.MicSampleRate {
				samples = resampleMono(samples, rate, addonapi.MicSampleRate)
			}
			return samples, nil
		}
		off = end + (end-off)&1
		if end == len(b) {
			break
		}
	}
	return nil, errors.New(path + ": no data chunk")
}

// resampleMono linearly resamples mono int16 audio from inRate to outRate.
func resampleMono(in []int16, inRate, outRate int) []int16 {
	if len(in) == 0 || inRate == outRate {
		return in
	}
	outLen := int(int64(len(in)) * int64(outRate) / int64(inRate))
	if outLen <= 0 {
		outLen = 1
	}
	out := make([]int16, outLen)
	step := float64(inRate) / float64(outRate)
	for i := range outLen {
		pos := float64(i) * step
		idx := int(pos)
		if idx >= len(in)-1 {
			out[i] = in[len(in)-1]
			continue
		}
		frac := pos - float64(idx)
		out[i] = int16(float64(in[idx])*(1-frac) + float64(in[idx+1])*frac)
	}
	return out
}
