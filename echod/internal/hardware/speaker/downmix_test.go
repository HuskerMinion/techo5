package speaker

import (
	"encoding/binary"
	"testing"
)

// period16 packs frames of per-slot samples into a little-endian S16 period.
func period16(frames [][]int16) []byte {
	var b []byte
	for _, f := range frames {
		for _, v := range f {
			b = binary.LittleEndian.AppendUint16(b, uint16(v))
		}
	}
	return b
}

func TestDownmixRef(t *testing.T) {
	spread := period16([][]int16{
		{600, 60, -120, 300, 0, 0},
		{-32768, -32768, -32768, -32768, -32768, -32768},
	})
	cases := []struct {
		name  string
		signs []int32
		want  []int16
	}{
		// The average of the six slots, in both channels.
		{"plain", nil, []int16{140, -32768}},
		// The mids (slots 2 to 4) taken the other way round.
		{"mids flipped", []int32{1, 1, -1, -1, -1, 1}, []int16{80, 0}},
	}
	for _, c := range cases {
		out := downmixRef(spread, 6, c.signs, nil)
		if len(out) != 2*2*len(c.want) {
			t.Fatalf("%s: %d bytes, want %d", c.name, len(out), 2*2*len(c.want))
		}
		for i, w := range c.want {
			l := int16(binary.LittleEndian.Uint16(out[i*4:]))
			r := int16(binary.LittleEndian.Uint16(out[i*4+2:]))
			if l != w || r != w {
				t.Errorf("%s frame %d: got %d/%d, want %d in both", c.name, i, l, r, w)
			}
		}
	}
}
