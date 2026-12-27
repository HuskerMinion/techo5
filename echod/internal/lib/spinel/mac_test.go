package spinel

import (
	"bytes"
	"crypto/aes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"slices"
	"testing"
)

func unhex(t testing.TB, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// IEEE 802.15.4-2006, annex C.2. The first and last are in OpenThread's test_aes.cpp too.
func TestAnnexC(t *testing.T) {
	block, _ := aes.NewCipher(unhex(t, "c0c1c2c3c4c5c6c7c8c9cacbcccdcecf"))
	for _, v := range []struct {
		name, nonce, head, text, textOut, mic string
	}{
		{"C.2.1 beacon", "acde4800000000010000000502",
			"08d0842143010000000048deac020500000055cf000051525354", "", "", "223bc1ec841ab553"},
		{"C.2.2 data", "acde4800000000010000000504",
			"69dc842143020000000048deac010000000048deac0405000000", "61626364", "d43e022b", ""},
		{"C.2.3 command", "acde4800000000010000000506",
			"2bdc842143020000000048deacffff010000000048deac060500000001", "ce", "d8", "4fde529061f9c6f1"},
	} {
		text, mic := unhex(t, v.text), make([]byte, len(v.mic)/2)
		ccm(block, [13]byte(unhex(t, v.nonce)), unhex(t, v.head), text, mic)
		if hex.EncodeToString(text) != v.textOut || hex.EncodeToString(mic) != v.mic {
			t.Errorf("%s: %x %x, want %s %s", v.name, text, mic, v.textOut, v.mic)
		}
	}
}

// Whole frames of the kinds a Thread border router sends. What they come to was worked out with another
// implementation (Python's cryptography).
func TestSeal(t *testing.T) {
	block, _ := aes.NewCipher(unhex(t, "c0c1c2c3c4c5c6c7c8c9cacbcccdcecf"))
	address := [8]byte(unhex(t, "0123456789abcdef"))
	for _, v := range []struct {
		name, plain, sealed string
		counter             uint32
		index               byte
	}{
		{"2006 data",
			"699821cefa010002000d00000000007f3b01f04d4c4d4c00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff00000000abcd",
			"699821cefa010002000d0403020103132b5db59c086ea88a2997a3c9b410cf2ee9823b31887ec1d62432e93e9b23670d82c130f38499421d1f81c8c1b907cf8ad5b7fc263f4f9f9d5e4140abcd",
			0x01020304, 3},
		{"2006 data request",
			"6b9822cefa010002000d00000000000400000000abcd",
			"6b9822cefa010002000d070000000304d7e0cae1abcd", 7, 3},
		{"2015, extended addresses and header IEs",
			"29ee23cefa112233445566778888776655443322110d0000000000040d210c350c803fa1a2a300000000abcd",
			"29ee23cefa112233445566778888776655443322110dfeffffff80040d210c350c803f049ec80cb70c79abcd", 0xfffffffe, 128},
		{"2015, no sequence number, a MIC alone",
			"49a9cefa010002000a0000000000c0ffee0000000000000000abcd",
			"49a9cefa010002000a0900000003c0ffeee6934982b16629e7abcd", 9, 3},
	} {
		f := unhex(t, v.plain)
		at, is := findSecurity(f)
		if is != ours {
			t.Errorf("%s: found %v", v.name, is)
			continue
		}
		binary.LittleEndian.PutUint32(at.counter(f), v.counter)
		*at.keyIndex(f) = v.index
		at.seal(block, address, f)
		if hex.EncodeToString(f) != v.sealed {
			t.Errorf("%s:\n%x, want\n%s", v.name, f, v.sealed)
		}
	}
}

// The header lengths of OpenThread's test_mac_frame.cpp (TestMacHeader), with the six bytes of the security
// header on those it has without.
func TestHeaderLengths(t *testing.T) {
	const none, short, ext = 0, 2, 3
	for _, v := range []struct {
		version, src, dst int
		compressed, noSeq bool
		length            int
	}{
		{1, none, none, false, false, 3}, {1, short, none, false, false, 7}, {1, ext, none, false, false, 13},
		{1, none, short, false, false, 7}, {1, none, ext, false, false, 13},
		{1, short, short, false, false, 11}, {1, short, ext, false, false, 17}, {1, ext, short, false, false, 17},
		{1, ext, ext, false, false, 23}, {1, short, short, true, false, 9}, {1, short, ext, true, false, 15},
		{1, ext, short, true, false, 15}, {1, ext, ext, true, false, 21},
		{2, none, none, false, false, 3}, {2, short, none, false, false, 7}, {2, ext, none, false, false, 13},
		{2, none, short, false, false, 7}, {2, none, ext, false, false, 13},
		{2, short, short, false, false, 11}, {2, short, ext, false, false, 17}, {2, ext, short, false, false, 17},
		{2, short, short, true, false, 9}, {2, short, ext, true, false, 15}, {2, ext, short, true, false, 15},
		{2, ext, ext, false, false, 21}, {2, none, short, true, false, 5}, {2, none, none, true, false, 5},
		{2, none, ext, true, false, 11}, {2, short, none, true, false, 5}, {2, ext, none, true, false, 11},
		{2, ext, ext, true, false, 19}, {2, ext, ext, true, true, 18},
	} {
		fcf := 1 | fcfSecurity | v.version<<12 | v.src<<14 | v.dst<<10
		if v.compressed {
			fcf |= fcfPanCompressed
		}
		if v.noSeq {
			fcf |= fcfNoSequence
		}
		f := make([]byte, 60)
		binary.LittleEndian.PutUint16(f, uint16(fcf))
		f[v.length] = 1<<3 | 5
		at, is := findSecurity(f)
		if is != ours || at.control != v.length || at.payload != v.length+6 || at.mic != 60-6 {
			t.Errorf("%+v: %v %+v", v, is, at)
		}
	}
}

func TestFramesThatAreNotForThis(t *testing.T) {
	good := unhex(t, "699821cefa010002000d0000000000a1a200000000abcd")
	change := func(at int, to byte) []byte { f := bytes.Clone(good); f[at] = to; return f }
	for what, f := range map[string][]byte{
		"nothing":                 nil,
		"no security":             change(0, 0x61),
		"the network's own key 2": change(9, 0x15),
		"a multipurpose frame":    change(0, 0x6d),
		"too long for the air":    make([]byte, 128),
	} {
		if _, is := findSecurity(f); is != notOurs {
			t.Errorf("%s: %v", what, is)
		}
	}
	for what, f := range map[string][]byte{
		"an address of a kind there is none":              change(1, 0x94),
		"no frame counter in it":                          change(9, 0x2d),
		"a nonce of another kind":                         change(9, 0x4d),
		"version 2003, which has no such security header": change(1, 0x88),
		"version 3, which there is not":                   change(1, 0xb8),
		"type 4, whose header is not known":               change(0, 0x6c),
		"a payload IE among the header IEs":               append(append([]byte{0x69, 0xaa, 0}, good[3:15]...), 0x01, 0x80, 1, 0, 0, 0, 0, 0, 0),
		"level 0":                                         change(9, 0x08),
		"a header IE past the end":                        append(append([]byte{0x69, 0x9a}, good[2:15]...), 0x7f, 0, 0, 0, 0, 0, 0, 0),
		"cut in the counter":                              good[:13],
		"cut in the MIC":                                  good[:19],
		"cut in the addresses":                            good[:6],
	} {
		if _, is := findSecurity(f); is != broken {
			t.Errorf("%s: %v", what, is)
		}
	}
	for n := range len(good) {
		_, _ = findSecurity(good[:n])
	}
}

func BenchmarkSecure(b *testing.B) {
	for _, n := range []int{40, 127} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			s := newSession(b, NewCounters())
			s.keys(1)
			f := s.txFrame(n, 0)
			raw := encode(f)
			b.ReportAllocs()
			for b.Loop() {
				_, _ = s.FromHost().Write(raw)
				s.radioGot.Reset()
			}
		})
	}
}

// Both terminations end the header IEs: after the first (0x7e) are payload IEs, and those are encrypted.
func TestTheEndOfTheHeaderIEs(t *testing.T) {
	head := unhex(t, "49aa21cefa010002000d0000000000")
	for name, ies := range map[string]string{"HT1": "003f", "HT2": "803f", "one before HT1": "040d210c350c003f"} {
		f := slices.Concat(head, unhex(t, ies), []byte{0xff, 0xff, 0xff}, make([]byte, 6))
		if at, is := findSecurity(f); is != ours || at.payload != len(head)+len(ies)/2 {
			t.Errorf("%s: %v, payload at %d, want %d", name, is, at.payload, len(head)+len(ies)/2)
		}
	}
}
