//go:build dot && iris

package mic

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// The two microphones are kept, the card's two empty channels are silence, and a sample past 24 bits is held to
// them.
func TestIrisRepackKeepsTheMicrophones(t *testing.T) {
	var in []byte
	for _, v := range []int32{0x010203, -2, 1 << 30, 1 << 30, 1 << 24, -1 << 24, 5, 5} {
		in = binary.LittleEndian.AppendUint32(in, uint32(v))
	}
	out := bytes.Repeat([]byte{0xaa}, 2*Channels*3)
	n := irisRepack(out, in)
	want := []byte{
		0x03, 0x02, 0x01, 0xfe, 0xff, 0xff, 0, 0, 0, 0, 0, 0,
		0xff, 0xff, 0x7f, 0x00, 0x00, 0x80, 0, 0, 0, 0, 0, 0,
	}
	if n != len(want) || !bytes.Equal(out, want) {
		t.Errorf("repacked %d bytes % x, want % x", n, out, want)
	}
}
