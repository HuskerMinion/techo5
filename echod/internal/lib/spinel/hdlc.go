package spinel

const (
	flag   = 0x7e
	escape = 0x7d

	// frameMost is the most a frame may hold, more than OpenThread's programs take (1300 bytes). What is longer
	// goes by unread, but for one that has to be looked at: that is dropped.
	frameMost = 2048
)

// lane is one direction of the stream. It follows the framing as OpenThread's own decoder does (hdlc.cpp), so
// that what is a frame here is one there.
type lane struct {
	raw []byte // the frame being read, as it came: held back until it is known what becomes of it
	dec []byte // the same, decoded

	synced  bool // a flag has been seen, and no frame has been too long since
	escaped bool // the last byte was an escape
	passing bool // the frame being read goes on as it comes
	settled bool // whether to hold the frame being read is known
	dropped bool // the frame being read is one that has to be looked at and is too long to be: none of it goes on
}

// inside is whether part of a frame has gone on and the rest is still to come.
func (l *lane) inside() bool { return l.passing }

func (l *lane) wipe() {
	clear(l.raw[:cap(l.raw)])
	clear(l.dec[:cap(l.dec)])
	*l = lane{}
}

// feed takes the next bytes and answers with what goes on now. hold says whether a frame has to be seen whole
// first; whole is shown each good frame.
func (l *lane) feed(p []byte, hold func([]byte) (hold, known bool), whole func([]byte) verdict) (out []byte) {
	if l.raw == nil { // once and whole: growing would leave copies behind, with a key in them maybe
		l.raw, l.dec = make([]byte, 0, 2*frameMost+2), make([]byte, 0, frameMost)
	}
	out = make([]byte, 0, len(p)+len(l.raw)+64)
	pass := func() {
		out = append(out, l.raw...)
		clear(l.raw)
		l.raw = l.raw[:0]
	}
	for _, c := range p {
		if c != flag || l.escaped {
			l.raw = append(l.raw, c)
			switch {
			case !l.synced:
				l.passing = true
			case c == escape && !l.escaped:
				l.escaped = true
			case len(l.dec) == frameMost:
				l.dropped = l.settled && !l.passing
				l.synced, l.escaped, l.passing = false, false, true
			default:
				if l.escaped {
					c ^= 0x20
					l.escaped = false
				}
				l.dec = append(l.dec, c)
				if !l.settled {
					var held bool
					held, l.settled = hold(l.dec)
					l.passing = l.settled && !held
				}
			}
			if l.dropped {
				clear(l.raw)
				l.raw = l.raw[:0]
			} else if l.passing {
				pass()
			}
			continue
		}
		// The end of a frame, and the start of the next.
		var v verdict
		if l.synced && len(l.dec) > 2 && goodFCS(l.dec) {
			v = whole(l.dec[:len(l.dec)-2])
		}
		if l.passing {
			v = verdict{} // it has gone
		}
		switch {
		case v.drop:
		case v.replace != nil:
			out = append(out, encode(v.replace)[1:]...)
			clear(v.replace)
		default:
			pass()
			out = append(out, flag)
		}
		clear(l.raw)
		clear(l.dec)
		l.raw, l.dec = l.raw[:0], l.dec[:0]
		l.synced, l.passing, l.settled, l.dropped = true, false, false, false
	}
	return out
}

var fcsTable = func() (t [256]uint16) {
	for i := range t {
		c := uint16(i)
		for range 8 {
			if c&1 != 0 {
				c = c>>1 ^ 0x8408
			} else {
				c >>= 1
			}
		}
		t[i] = c
	}
	return t
}()

func fcs(p []byte) uint16 {
	c := uint16(0xffff)
	for _, b := range p {
		c = c>>8 ^ fcsTable[byte(c)^b]
	}
	return c
}

// goodFCS is whether p ends in its own check.
func goodFCS(p []byte) bool { return fcs(p) == 0xf0b8 }

// encode is a frame ready to send, a flag on either side.
func encode(f []byte) []byte {
	c := ^fcs(f)
	out := make([]byte, 0, 2*len(f)+6)
	out = append(out, flag)
	put := func(b byte) {
		switch b {
		case flag, escape, 0x11, 0x13, 0xf8:
			out = append(out, escape, b^0x20)
		default:
			out = append(out, b)
		}
	}
	for _, b := range f {
		put(b)
	}
	put(byte(c))
	put(byte(c >> 8))
	return append(out, flag)
}

// uint7Most is the longest a packed number may be.
const uint7Most = 5

// uint7 reads a packed number, seven bits a byte, and how long it was: 0 for one that is too long or not all
// there. As OpenThread's (spinel_packed_uint_decode), it takes needless bytes, and loses what is past 32 bits.
func uint7(p []byte) (v uint32, n int) {
	for i, b := range p {
		if i == uint7Most {
			return 0, 0
		}
		v |= uint32(b&0x7f) << (7 * i)
		if b < 0x80 {
			return v, i + 1
		}
	}
	return 0, 0
}

func putUint7(v uint32) (p []byte) {
	for v > 0x7f {
		p = append(p, byte(v)|0x80)
		v >>= 7
	}
	return append(p, byte(v))
}
