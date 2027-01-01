package media

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"testing"

	flacpcm "github.com/tphakala/go-flac/pcm"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// encodeFLAC makes a FLAC stream of n frames per channel: a left and right ramp at the given rate and depth.
func encodeFLAC(t *testing.T, rate uint32, bits uint8, channels, n int) []byte {
	t.Helper()
	bytesPS := (int(bits) + 7) / 8
	raw := make([]byte, n*channels*bytesPS)
	shift := int(bits) - 16
	off := 0
	for i := range n {
		for ch := range channels {
			v := int32(i % 100)
			switch {
			case ch == 1:
				v = -v
			case ch > 1:
				v = 50
			}
			s := v
			if shift > 0 {
				s <<= shift
			} else if shift < 0 {
				s >>= -shift
			}
			for b := range bytesPS {
				raw[off+b] = byte(s >> (8 * b))
			}
			off += bytesPS
		}
	}
	var buf bytes.Buffer
	err := flacpcm.EncodeInterleaved(&buf, flacpcm.Config{
		SampleRate: int(rate),
		BitDepth:   int(bits),
		Channels:   channels,
	}, raw)
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A FLAC stream is told by its first bytes and comes out as the speaker's own samples: 24-bit brought to
// 16, both sides kept apart, and a mono one on both.
func TestAFLACStreamIsDecoded(t *testing.T) {
	for _, c := range []struct {
		name     string
		bits     uint8
		channels int
	}{{"24-bit stereo", 24, 2}, {"16-bit mono", 16, 1}} {
		t.Run(c.name, func(t *testing.T) {
			data := encodeFLAC(t, uint32(speaker.Rate), c.bits, c.channels, 4096)
			src, err := DecodeStream(bufio.NewReader(bytes.NewReader(data)), "")
			if err != nil {
				t.Fatal(err)
			}
			pcm, err := io.ReadAll(src)
			if err != nil && err != io.EOF {
				t.Fatal(err)
			}
			if len(pcm) != 4096*4 {
				t.Fatalf("got %d bytes, want %d", len(pcm), 4096*4)
			}
			for _, i := range []int{1, 57, 4000} {
				l := int16(binary.LittleEndian.Uint16(pcm[i*4:]))
				r := int16(binary.LittleEndian.Uint16(pcm[i*4+2:]))
				want := int16(i % 100)
				wantR := -want
				if c.channels == 1 {
					wantR = want
				}
				if l != want || r != wantR {
					t.Errorf("frame %d = %d,%d, want %d,%d", i, l, r, want, wantR)
				}
			}
		})
	}
}

// A FLAC stream at 44.1 kHz comes out at the speaker's rate.
func TestAFLACStreamIsBroughtToTheSpeakersRate(t *testing.T) {
	data := encodeFLAC(t, 44100, 16, 2, 44100)
	src, err := DecodeStream(bufio.NewReader(bytes.NewReader(data)), "audio/flac")
	if err != nil {
		t.Fatal(err)
	}
	pcm, _ := io.ReadAll(src)
	frames := len(pcm) / 4
	if frames < speaker.Rate-200 || frames > speaker.Rate+200 {
		t.Errorf("one second came out as %d frames, want about %d", frames, speaker.Rate)
	}
}

// Multi-channel FLAC keeps the first two channels and survives small unaligned Reads.
func TestAFLACStreamMultiChannelAndSmallReads(t *testing.T) {
	data := encodeFLAC(t, uint32(speaker.Rate), 16, 4, 2048)
	src, err := DecodeStream(bufio.NewReader(bytes.NewReader(data)), "audio/flac")
	if err != nil {
		t.Fatal(err)
	}
	var pcm []byte
	buf := make([]byte, 13) // deliberately not aligned to a 4-byte stereo frame
	for {
		n, err := src.Read(buf)
		if n > 0 {
			pcm = append(pcm, buf[:n]...)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(pcm) != 2048*4 {
		t.Fatalf("got %d bytes, want %d", len(pcm), 2048*4)
	}
	for _, i := range []int{1, 57, 2000} {
		l := int16(binary.LittleEndian.Uint16(pcm[i*4:]))
		r := int16(binary.LittleEndian.Uint16(pcm[i*4+2:]))
		want := int16(i % 100)
		if l != want || r != -want {
			t.Errorf("frame %d = %d,%d, want %d,%d", i, l, r, want, -want)
		}
	}
}

// A song whose header claims more samples than come ends as one that says it right does, so what is queued
// next plays; one cut off inside a frame is still an error.
func TestAFLACShorterThanItsHeaderEnds(t *testing.T) {
	song := encodeFLAC(t, 48000, 16, 2, 8192)
	whole, err := newFLACSamples(bytes.NewReader(song))
	if err != nil {
		t.Fatal(err)
	}
	want, err := io.ReadAll(whole)
	if err != nil || len(want) == 0 {
		t.Fatalf("%d bytes, %v", len(want), err)
	}

	claims := bytes.Clone(song)
	// STREAMINFO follows "fLaC" and its 4-byte block header; the low byte of its sample count is its 18th.
	claims[4+4+17]++
	longer, err := newFLACSamples(bytes.NewReader(claims))
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(longer)
	if err != nil {
		t.Errorf("a song one sample short of its header: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%d bytes came, want %d", len(got), len(want))
	}

	cut, err := newFLACSamples(bytes.NewReader(song[:len(song)-20]))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(cut); err == nil {
		t.Error("a song cut off inside a frame ended well")
	}
}
