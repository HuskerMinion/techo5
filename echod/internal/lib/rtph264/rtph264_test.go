package rtph264

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
)

var (
	sps = []byte{0x67, 0x42, 0xc0, 0x1f, 0xda, 0x01, 0x40}
	pps = []byte{0x68, 0xce, 0x3c, 0x80}
)

func annexB(nals ...[]byte) []byte {
	var b []byte
	for i, n := range nals {
		if i%2 == 0 {
			b = append(b, 0, 0, 0, 1)
		} else {
			b = append(b, 0, 0, 1)
		}
		b = append(b, n...)
	}
	return b
}

func TestParseSplitsAndFindsTheKeyframe(t *testing.T) {
	idr := append([]byte{0x65}, bytes.Repeat([]byte{7}, 50)...)
	f, err := Parse(annexB(sps, pps, idr))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.NALs) != 3 || !f.Key || !bytes.Equal(f.NALs[2], idr) {
		t.Fatalf("%d units, key %v", len(f.NALs), f.Key)
	}
	s, p := f.ParamSets()
	if !bytes.Equal(s, sps) || !bytes.Equal(p, pps) {
		t.Fatal("parameter sets not found")
	}
	if f, _ := Parse(annexB([]byte{0x41, 1, 2})); f.Key {
		t.Fatal("a P slice taken for a keyframe")
	}
	if _, err := Parse([]byte{1, 2, 3}); err == nil {
		t.Fatal("no NAL units, no error")
	}
}

func TestFMTP(t *testing.T) {
	got := FMTP(sps, pps)
	if !strings.Contains(got, "packetization-mode=1") || !strings.Contains(got, "profile-level-id=42c01f") ||
		!strings.Contains(got, "sprop-parameter-sets=Z0LAH9oBQA==,aM48gA==") {
		t.Fatal(got)
	}
	if FMTP(nil, nil) != "packetization-mode=1" {
		t.Fatal(FMTP(nil, nil))
	}
}

// A unit bigger than a packet goes as FU-A pieces that put it back together; small ones go whole; the
// marker is on the last packet only; the numbers run on.
func TestPacketsFragmentAndReassemble(t *testing.T) {
	big := append([]byte{0x65}, make([]byte, 5000)...)
	for i := range big[1:] {
		big[1+i] = byte(i)
	}
	f := Frame{NALs: [][]byte{sps, pps, big}, Key: true}
	seq := uint16(65534)
	ps := f.Packets(&seq, 1234, 0xdeadbeef, 1400)
	if seq != uint16(65534+len(ps)) {
		t.Fatalf("seq %d after %d packets", seq, len(ps))
	}
	var got [][]byte
	var cur []byte
	for i, p := range ps {
		if len(p) > 1400 {
			t.Fatalf("packet %d is %d bytes", i, len(p))
		}
		if p[1]&0x7f != PayloadType || binary.BigEndian.Uint32(p[4:]) != 1234 || binary.BigEndian.Uint32(p[8:]) != 0xdeadbeef {
			t.Fatalf("header %x", p[:12])
		}
		if want := i == len(ps)-1; (p[1]&0x80 != 0) != want {
			t.Fatalf("packet %d marker %v", i, !want)
		}
		pl := p[12:]
		if pl[0]&0x1f != typeFUA {
			got = append(got, pl)
			continue
		}
		if pl[1]&0x80 != 0 {
			cur = []byte{pl[0]&0xe0 | pl[1]&0x1f}
		}
		cur = append(cur, pl[2:]...)
		if pl[1]&0x40 != 0 {
			got = append(got, cur)
		}
	}
	if len(got) != 3 || !bytes.Equal(got[0], sps) || !bytes.Equal(got[1], pps) || !bytes.Equal(got[2], big) {
		t.Fatalf("reassembled %d units", len(got))
	}
}
