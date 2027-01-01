//go:build dot && iris

package mic

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/audio"
)

// The two microphones are kept, the card's two empty channels are silence, and a sample too loud for 24 bits
// is held to them.
func TestIrisRepackKeepsTheMicrophones(t *testing.T) {
	setIrisGain(config.DefaultMicGain - irisGainDB) // as captured
	t.Cleanup(func() { setIrisGain(config.DefaultMicGain) })
	if got := repackOne(0x01020300); got != 0x010203 {
		t.Errorf("as captured: got %#x, want the upper 24 of the 32 bits", got)
	}
	setIrisGain(config.DefaultMicGain)
	var in []byte
	for _, v := range []int32{0, -256, 1 << 30, 1 << 30, math.MaxInt32, math.MinInt32, 5, 5} {
		in = binary.LittleEndian.AppendUint32(in, uint32(v))
	}
	out := bytes.Repeat([]byte{0xaa}, 2*Channels*3)
	n := irisRepack(out, in)
	want := []byte{
		0, 0, 0, 0xfc, 0xff, 0xff, 0, 0, 0, 0, 0, 0,
		0xff, 0xff, 0x7f, 0x00, 0x00, 0x80, 0, 0, 0, 0, 0, 0,
	}
	if n != len(want) || !bytes.Equal(out, want) {
		t.Errorf("repacked %d bytes % x, want % x", n, out, want)
	}
}

// What was measured on the clock: a quiet room at -79 dBFS. Speech 40 dB over that must not be cut off. The microphone gain moves both.
func TestIrisLevels(t *testing.T) {
	t.Cleanup(func() { setIrisGain(config.DefaultMicGain) })
	for _, c := range []struct {
		gain     int
		in, want float64 // dBFS
	}{
		{config.DefaultMicGain, -79, -67},
		{config.DefaultMicGain, -39, -27},
		{config.DefaultMicGain + 10, -79, -57},
		{0, -39, -47},
		{59, -10, 0}, // held at full scale
	} {
		if !setBoardGain(nil, c.gain) {
			t.Fatal("the board does not set its gain")
		}
		got := repackOne(int32(math.Pow(10, c.in/20) * math.MaxInt32))
		if db := 20 * math.Log10(float64(got)/(1<<23)); math.Abs(db-c.want) > 0.05 {
			t.Errorf("gain %d: %v dBFS came out at %.2f, want %v", c.gain, c.in, db, c.want)
		}
	}
}

// repackOne is what the first microphone's sample v comes out as.
func repackOne(v int32) int32 {
	in := make([]byte, irisCaptureChannels*4)
	binary.LittleEndian.PutUint32(in, uint32(v))
	out := make([]byte, Channels*3)
	irisRepack(out, in)
	return audio.DecodeS24LE3(out[:3])
}
