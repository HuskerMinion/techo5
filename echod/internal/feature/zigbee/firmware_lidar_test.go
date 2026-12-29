//go:build dot && lidar

package zigbee

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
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

// gbl is a sound firmware file with a program of n bytes in it.
func gbl(n int) []byte {
	tag := func(id uint32, body []byte) []byte {
		b := binary.LittleEndian.AppendUint32(nil, id)
		b = binary.LittleEndian.AppendUint32(b, uint32(len(body)))
		return append(b, body...)
	}
	body := make([]byte, n)
	for i := range body {
		body[i] = byte(i * 7)
	}
	b := append(tag(gblHeader, []byte{0, 0, 0, 3, 0, 0, 0, 0}), tag(0xFE0101FE, body)...)
	b = binary.LittleEndian.AppendUint32(b, gblEnd)
	b = binary.LittleEndian.AppendUint32(b, 4)
	return binary.LittleEndian.AppendUint32(b, crc32.ChecksumIEEE(b))
}

func TestOnlyAWholeFirmwareFileIsSent(t *testing.T) {
	good := gbl(1000)
	if err := checkGBL(good); err != nil {
		t.Fatalf("a sound file: %v", err)
	}
	if err := checkGBL(append(bytes.Clone(good), 0xFF, 0xFF)); err != nil {
		t.Errorf("padded after its end: %v", err)
	}
	flipped := bytes.Clone(good)
	flipped[200] ^= 1
	huge := bytes.Clone(good)
	binary.LittleEndian.PutUint32(huge[20:], 0xFFFFFFFF)
	for name, bad := range map[string][]byte{
		"empty": nil, "cut": good[:len(good)-1], "cut in the program": good[:600], "no end tag": good[:len(good)-12],
		"another file": bytes.Repeat([]byte("ELF?"), 100), "a changed byte": flipped, "a length past the end": huge,
		"too big": gbl(gblMost),
	} {
		if checkGBL(bad) == nil {
			t.Errorf("%s: taken", name)
		}
	}

	path := filepath.Join(t.TempDir(), "x.gbl")
	if _, problem, err := readImage(path, sayNoZigbeeImage); problem != sayNoZigbeeImage || err == nil {
		t.Errorf("no file: %q, %v", problem, err)
	}
	if err := os.WriteFile(path, flipped, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, problem, err := readImage(path, sayNoZigbeeImage); problem != sayBadImage || err == nil {
		t.Errorf("a damaged file: %q, %v", problem, err)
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
	asks    bool // it never does anything but ask for the file
	deaf    int  // how many packets it misses first, asking again
	sent    int
}

func (r *receiver) answer(_ context.Context, end time.Time) (byte, bool) {
	if r.asks {
		time.Sleep(time.Millisecond)
		return 'C', time.Now().Before(end)
	}
	if len(r.said) == 0 {
		return 0, false
	}
	c := r.said[0]
	r.said = r.said[1:]
	return c, true
}

func (r *receiver) flush() { r.said = nil }

func (r *receiver) send(p []byte) error {
	r.sent++
	switch {
	case r.asks:
	case r.sent <= r.deaf:
		r.said = append(r.said, 'C')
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
	// It asked three times before the first packet, which it takes once all the same; the second receiver
	// misses that packet and asks again.
	for _, r := range []*receiver{{said: []byte("CCC")}, {said: []byte("C"), deaf: 1}} {
		r.t, r.next = t, 1
		if err := xmodem(context.Background(), r, data); err != nil {
			t.Fatal(err)
		}
		if !r.ended || !r.refused || !bytes.Equal(r.got[:len(data)], data) || len(r.got)%128 != 0 {
			t.Fatalf("ended=%v refused=%v got=%d", r.ended, r.refused, len(r.got))
		}
	}
}

// A receiver that does nothing but ask, or says nothing, is given up on.
func TestXmodemEnds(t *testing.T) {
	asked, answered := askedWithin, answeredWithin
	askedWithin, answeredWithin = 20*time.Millisecond, 20*time.Millisecond
	defer func() { askedWithin, answeredWithin = asked, answered }()
	for name, r := range map[string]*receiver{
		"only asks":       {t: t, asks: true},
		"says nothing":    {t: t},
		"hears no packet": {t: t, said: []byte("C"), deaf: 1000},
	} {
		if err := xmodem(context.Background(), r, make([]byte, 1000)); err == nil {
			t.Errorf("%s: no error", name)
		}
		if r.sent > packetTries {
			t.Errorf("%s: %d packets sent", name, r.sent)
		}
	}
}

// line is a uart and the radio's end of it.
func line(t *testing.T) (uart, *os.File) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	ours, radio := os.NewFile(uintptr(fds[0]), "ours"), os.NewFile(uintptr(fds[1]), "radio")
	t.Cleanup(func() { ours.Close(); radio.Close() })
	return uart{ours}, radio
}

// bootloader takes one file over f as Silicon Labs' does, ends with last, and answers how many packets came.
func bootloader(f *os.File, last string) <-chan int {
	done := make(chan int, 1)
	go func() {
		packets := 0
		defer func() { done <- packets }()
		one := make([]byte, 1)
		_, _ = io.ReadFull(f, one)
		_, _ = io.WriteString(f, "\r\nGecko Bootloader v1.C.3\r\n1. upload gbl\r\n2. run\r\n3. ebl info\r\nBL > ")
		_, _ = io.ReadFull(f, one)
		_, _ = io.WriteString(f, "\r\nbegin upload COM\r\n")
		time.Sleep(50 * time.Millisecond) // the letters above are not its asking
		_, _ = io.WriteString(f, "C")
		for {
			if _, err := io.ReadFull(f, one); err != nil {
				return
			}
			if one[0] == eot {
				_, _ = f.Write([]byte{ack})
				time.Sleep(50 * time.Millisecond)
				_, _ = io.WriteString(f, last)
				return
			}
			if one[0] != soh {
				return
			}
			if _, err := io.ReadFull(f, make([]byte, 132)); err != nil {
				return
			}
			packets++
			_, _ = f.Write([]byte{ack})
		}
	}()
	return done
}

func TestLoadWaitsForTheBootloadersWord(t *testing.T) {
	data := gbl(1000)
	for last, good := range map[string]bool{
		"\r\nSerial upload complete\r\n\r\nBL > ":                   true,
		"\r\nSerial upload aborted\r\nfile error 0x43\r\n\r\nBL > ": false,
	} {
		u, radio := line(t)
		done := bootloader(radio, last)
		if err := u.load(context.Background(), data); (err == nil) != good {
			t.Errorf("%q: %v", last, err)
		}
		if got := <-done; got != (len(data)+127)/128 {
			t.Errorf("%d packets", got)
		}
	}
}

// Turning the radio off, or the daemon stopping, ends an upload soon, and the bootloader is told.
func TestLoadEndsWithItsContext(t *testing.T) {
	u, radio := line(t)
	ctx, cancel := context.WithCancel(context.Background())
	told := make(chan bool, 1)
	go func() {
		one := make([]byte, 1)
		_, _ = io.ReadFull(radio, one)
		_, _ = io.WriteString(radio, "BL > ")
		_, _ = io.ReadFull(radio, one)
		_, _ = io.WriteString(radio, "begin upload\r\n")
		time.Sleep(50 * time.Millisecond)
		_, _ = io.WriteString(radio, "C")
		_, _ = io.ReadFull(radio, make([]byte, 133)) // and no word on it
		cancel()
		rest := make([]byte, 3)
		_, err := io.ReadFull(radio, rest)
		told <- err == nil && strings.Count(string(rest), "\x18") == 3
	}()
	start := time.Now()
	if err := u.load(ctx, gbl(1000)); !errors.Is(err, context.Canceled) {
		t.Errorf("load: %v", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("it took %v", took)
	}
	if !<-told {
		t.Error("the bootloader was not told that the upload is over")
	}
}
