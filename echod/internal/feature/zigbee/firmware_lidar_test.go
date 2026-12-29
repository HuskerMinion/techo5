//go:build dot && lidar

package zigbee

import (
	"bytes"
	"testing"
	"time"
)

func TestChecksums(t *testing.T) {
	if got := crc16([]byte("123456789")); got != 0x31C3 {
		t.Errorf("crc16 = %#04x", got)
	}
	// X.25's check value, 0x906E, sent low byte first.
	want := append(append([]byte{0x7E}, "123456789"...), 0x6E, 0x90, 0x7E)
	if got := hdlc([]byte("123456789")); !bytes.Equal(got, want) {
		t.Errorf("hdlc = % x", got)
	}
}

// receiver is a bootloader's side of XMODEM-CRC, refusing one packet once.
type receiver struct {
	t       *testing.T
	said    []byte
	got     []byte
	next    byte
	refused bool
	ended   bool
}

func (r *receiver) answer(time.Duration) (byte, bool) {
	if len(r.said) == 0 {
		return 0, false
	}
	c := r.said[0]
	r.said = r.said[1:]
	return c, true
}

func (r *receiver) send(p []byte) error {
	switch {
	case len(p) == 1 && p[0] == eot:
		r.ended = true
		r.said = append(r.said, ack)
	case !r.refused && p[1] == 2:
		r.refused = true
		r.said = append(r.said, nak)
	default:
		if len(p) != 133 || p[0] != soh || p[1] != r.next || p[2] != ^r.next ||
			crc16(p[3:131]) != uint16(p[131])<<8|uint16(p[132]) {
			r.t.Fatalf("bad packet %d", r.next)
		}
		r.got = append(r.got, p[3:131]...)
		r.next++
		r.said = append(r.said, ack)
	}
	return nil
}

func TestXmodem(t *testing.T) {
	data := make([]byte, 128*300+5) // past the block number's wrap
	for i := range data {
		data[i] = byte(i * 7)
	}
	r := &receiver{t: t, said: []byte{'C'}, next: 1}
	if err := xmodem(r, data); err != nil {
		t.Fatal(err)
	}
	if !r.ended || !r.refused || !bytes.Equal(r.got[:len(data)], data) || len(r.got)%128 != 0 {
		t.Fatalf("ended=%v refused=%v got=%d", r.ended, r.refused, len(r.got))
	}
}
