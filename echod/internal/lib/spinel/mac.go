package spinel

import (
	"crypto/cipher"
	"encoding/binary"
)

// security is where an 802.15.4 frame's parts are, for a frame that is to be secured.
type security struct {
	control int // the security control byte; the frame counter follows, then the key index
	payload int // where what is encrypted starts
	mic     int // where the MIC goes, up to the two bytes of the frame's own check
	level   byte
}

func (s security) counter(f []byte) []byte { return f[s.control+1 : s.control+5] }
func (s security) keyIndex(f []byte) *byte { return &f[s.control+5] }

type found int

const (
	notOurs found = iota // not a frame the radio secures: nothing to do
	ours                 // one to secure
	broken               // one to secure, but it can't be made out
)

const (
	fcfSecurity      = 1 << 3
	fcfPanCompressed = 1 << 6
	fcfNoSequence    = 1 << 8
	fcfHeaderIEs     = 1 << 9

	typeCommand      = 3
	typeMultipurpose = 5
)

// findSecurity takes a frame's header apart, by the tables of 802.15.4-2015 and with OpenThread's reading of
// them (mac_frame.cpp). A radio secures frames of key id mode 1 alone, the network's own key; the host does the
// others.
func findSecurity(f []byte) (s security, is found) {
	if len(f) < 2+2 || len(f) > 127 {
		return s, notOurs // the radio refuses it by itself
	}
	fcf := binary.LittleEndian.Uint16(f)
	kind := fcf & 7
	if kind == typeMultipurpose || fcf&fcfSecurity == 0 {
		return s, notOurs // the one has a header of its own, and OpenThread's host secures it
	}
	version := fcf >> 12 & 3
	if kind > typeCommand || version == 0 || version == 3 {
		return s, broken // 802.15.4-2003 has another security header, and there is no version 3
	}
	newer := version == 2 // 802.15.4-2015
	dst, src := fcf>>10&3, fcf>>14&3
	compressed := fcf&fcfPanCompressed != 0
	if dst == 1 || src == 1 {
		return s, broken
	}
	size := [4]int{0, 0, 2, 8}
	dstPan, srcPan := dst != 0, src != 0 && !compressed
	if newer {
		switch {
		case dst == 3 && src == 3:
			dstPan, srcPan = !compressed, false
		case dst != 0 && src != 0:
			dstPan = true
		case dst != 0:
			dstPan = !compressed
		case src != 0:
			dstPan = false
		default:
			dstPan = compressed
		}
	}
	i := 2 + size[dst] + size[src]
	if fcf&fcfNoSequence == 0 {
		i++
	}
	if dstPan {
		i += 2
	}
	if srcPan {
		i += 2
	}

	if i >= len(f) {
		return s, broken
	}
	s.control = i
	if f[i]>>3&3 != 1 {
		return s, notOurs
	}
	s.level = f[i] & 7
	if s.level == 0 || f[i]&0x60 != 0 { // in 2015 the two bits are: no counter in the frame, another nonce
		return s, broken
	}
	mic := [4]int{0, 4, 8, 16}[s.level&3]
	s.mic = len(f) - 2 - mic
	i += 1 + 4 + 1
	if i > s.mic {
		return s, broken
	}
	if fcf&fcfHeaderIEs != 0 {
		for {
			if i+2 > s.mic {
				return s, broken
			}
			ie := binary.LittleEndian.Uint16(f[i:])
			if ie&0x8000 != 0 {
				return s, broken // a payload IE, where there can be none
			}
			i += 2 + int(ie&0x7f)
			if i > s.mic {
				return s, broken
			}
			// The end of the header IEs, with payload IEs after it (0x7e) or without (0x7f), or of the frame.
			// Payload IEs are encrypted, as the payload is.
			if id := ie >> 7 & 0xff; id == 0x7e || id == 0x7f || i == s.mic {
				break
			}
		}
	}
	if !newer && kind == typeCommand {
		i++ // which command it is stays in the clear
	}
	if i > s.mic {
		return s, broken
	}
	s.payload = i
	return s, ours
}

// seal encrypts and signs the frame in place: AES-CCM* with a 13-byte nonce, as 802.15.4 has it.
func (s security) seal(block cipher.Block, address [8]byte, f []byte) {
	var nonce [13]byte
	copy(nonce[:], address[:])
	binary.BigEndian.PutUint32(nonce[8:], binary.LittleEndian.Uint32(s.counter(f)))
	nonce[12] = s.level
	end := len(f) - 2
	if s.level&4 != 0 {
		ccm(block, nonce, f[:s.payload], f[s.payload:s.mic], f[s.mic:end])
	} else {
		ccm(block, nonce, f[:s.mic], nil, f[s.mic:end])
	}
}

// ccm is AES-CCM* (RFC 3610, and without a MIC as 802.15.4 allows): it encrypts text in place and fills mic,
// whose length is 0, 4, 8 or 16. head and text are at most a frame long.
func ccm(block cipher.Block, nonce [13]byte, head, text, mic []byte) {
	const size = 16
	var x, a, s [size]byte
	mix := func(p []byte) {
		for len(p) > 0 {
			n := min(size, len(p))
			for i, b := range p[:n] {
				x[i] ^= b
			}
			block.Encrypt(x[:], x[:])
			p = p[n:]
		}
	}
	if len(mic) > 0 {
		x[0] = 1 // two bytes of length
		if len(head) > 0 {
			x[0] |= 0x40
		}
		x[0] |= byte((len(mic) - 2) / 2 << 3)
		copy(x[1:], nonce[:])
		binary.BigEndian.PutUint16(x[14:], uint16(len(text)))
		block.Encrypt(x[:], x[:])
		if len(head) > 0 {
			first := min(size-2, len(head))
			x[0] ^= byte(len(head) >> 8)
			x[1] ^= byte(len(head))
			for i, b := range head[:first] {
				x[2+i] ^= b
			}
			block.Encrypt(x[:], x[:])
			mix(head[first:])
		}
		mix(text)
	}
	a[0] = 1
	copy(a[1:], nonce[:])
	block.Encrypt(s[:], a[:])
	for i := range mic {
		mic[i] = x[i] ^ s[i]
	}
	for n := uint16(1); len(text) > 0; n++ {
		binary.BigEndian.PutUint16(a[14:], n)
		block.Encrypt(s[:], a[:])
		k := min(size, len(text))
		for i := range text[:k] {
			text[i] ^= s[i]
		}
		text = text[k:]
	}
}
