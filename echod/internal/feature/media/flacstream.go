package media

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	flac "github.com/tphakala/go-flac"
	flacpcm "github.com/tphakala/go-flac/pcm"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// FLAC, as a music server on the home network sends a song over DLNA (feature/dlna): decoded frame by
// frame as it arrives, any bit depth brought to 16 bits, mono spread to both sides and more than two
// channels folded into the first two, then brought to the speaker's rate.

// mostFLACChannels and the rate bounds keep a stream that claims something absurd from being taken on.
const (
	mostFLACChannels = 8
	leastFLACRate    = 8000
	mostFLACRate     = 192000
	flacReadFrames   = 1024
)

type flacSamples struct {
	d       *flacpcm.Decoder
	ch      int
	rs      resampler
	raw     []byte
	carry   int
	samples []int16
	outBuf  []byte
	out     []byte
	err     error
}

func newFLACSamples(r io.Reader) (_ *flacSamples, err error) {
	// The decoder panics on some lying streams (feature/sendspin's FLAC says the same); a stream from
	// the network is just a stream that cannot be played.
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("flac: %v", p)
		}
	}()
	d, err := flacpcm.NewDecoder(r, flacpcm.SkipMD5Verification(), flacpcm.WithConvertTo(16))
	if err != nil {
		return nil, fmt.Errorf("flac: %w", err)
	}
	info := d.Info()
	if info.Channels < 1 || info.Channels > mostFLACChannels ||
		info.SampleRate < leastFLACRate || info.SampleRate > mostFLACRate || info.BitDepth < 4 || info.BitDepth > 32 {
		return nil, errors.New("flac: a stream this device cannot play")
	}
	frameBytes := info.Channels * 2
	return &flacSamples{
		d:   d,
		ch:  info.Channels,
		rs:  resampler{from: info.SampleRate, to: speaker.Rate},
		raw: make([]byte, flacReadFrames*frameBytes),
	}, nil
}

func (f *flacSamples) Read(p []byte) (n int, err error) {
	defer func() {
		if r := recover(); r != nil {
			f.err = fmt.Errorf("flac: %v", r)
			n, err = 0, f.err
		}
	}()
	frameBytes := f.ch * 2
	for len(f.out) == 0 {
		if f.err != nil {
			return 0, f.err
		}
		got, err := f.d.Read(f.raw[f.carry:])
		total := f.carry + got
		// A song that ends between two frames, short of the length its header claims, has ended all the same.
		// Compared as it is: one cut inside a frame wraps this, and is a stream that broke off.
		if err == flac.ErrTruncatedStream {
			err = io.EOF
		}
		if err != nil {
			f.err = err
		}
		frames := total / frameBytes
		rem := total - frames*frameBytes
		if frames == 0 {
			f.carry = rem
			continue
		}
		if cap(f.samples) < 2*frames {
			f.samples = make([]int16, 2*frames)
		} else {
			f.samples = f.samples[:2*frames]
		}
		if f.ch == 1 {
			for i := range frames {
				l := int16(binary.LittleEndian.Uint16(f.raw[i*2:]))
				f.samples[i*2] = l
				f.samples[i*2+1] = l
			}
		} else {
			for i := range frames {
				off := i * frameBytes
				f.samples[i*2] = int16(binary.LittleEndian.Uint16(f.raw[off:]))
				f.samples[i*2+1] = int16(binary.LittleEndian.Uint16(f.raw[off+2:]))
			}
		}
		if rem > 0 {
			copy(f.raw, f.raw[frames*frameBytes:total])
		}
		f.carry = rem
		resampled := f.rs.run(f.samples)
		need := len(resampled) * 2
		if cap(f.outBuf) < need {
			f.outBuf = make([]byte, need)
		}
		f.out = f.outBuf[:need]
		for i, s := range resampled {
			binary.LittleEndian.PutUint16(f.out[i*2:], uint16(s))
		}
	}
	n = copy(p, f.out)
	f.out = f.out[n:]
	return n, nil
}
