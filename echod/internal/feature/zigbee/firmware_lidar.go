//go:build dot && lidar

package zigbee

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"log/slog"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// The radio runs one firmware at a time, and both are loaded through its Gecko bootloader, which an
// upload leaves in place: holding SWCLK low over a reset always gets it back. Zigbee's is Amazon's own
// NCP, from the unit's Fire OS (boot.sh copies it); Thread's is an OpenThread radio co-processor built
// without the parts under Silicon Labs' own license (tools/linux/lidar-rcp in techo5-dot).
var (
	zigbeeImage = "/run/techo5/radio/zigbee.gbl"
	threadImage = "/usr/share/techo5/radio/thread.gbl"
)

const (
	firmwareUnknown = iota
	firmwareZigbee
	firmwareThread
)

const (
	sayNoZigbeeImage = "Amazon's Zigbee firmware was not found on this unit."
	sayNoThreadImage = "This software carries no Thread firmware."
	sayBadImage      = "The radio's firmware file is damaged."
	sayNoFirmware    = "The radio's firmware could not be loaded."
)

// uploadWithin is how long an upload may take in all. A firmware of 250 KB is about a minute's.
const uploadWithin = 5 * time.Minute

// useFirmware has the radio run the firmware asked for, loading it if the radio runs something else.
func useFirmware(ctx context.Context, thread bool) (problem string, err error) {
	want, image, missing := firmwareZigbee, zigbeeImage, sayNoZigbeeImage
	if thread {
		want, image, missing = firmwareThread, threadImage, sayNoThreadImage
	}
	f, problem, err := openSerial(serialPath)
	if err != nil {
		return problem, err
	}
	defer f.Close()
	port := uart{f}

	if port.running(ctx) == want {
		return "", nil
	}
	data, problem, err := readImage(image, missing)
	if err != nil {
		return problem, err
	}
	// Never leave Zigbee without the way back to it.
	if thread {
		if _, problem, err := readImage(zigbeeImage, sayNoZigbeeImage); err != nil {
			return problem, err
		}
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	slog.Info("zigbee: loading the radio's firmware", "thread", thread, "bytes", len(data))
	if err := port.upload(ctx, data); err != nil {
		return sayNoFirmware, err
	}
	if got := port.running(ctx); got != want {
		return sayNoFirmware, fmt.Errorf("the radio does not answer as expected after loading (%d)", got)
	}
	slog.Info("zigbee: the radio's firmware is loaded", "thread", thread)
	return "", nil
}

// readImage is a firmware file, checked whole: the bootloader writes over the application as it receives, so
// a file it would refuse half way must not be sent.
func readImage(path, missing string) (data []byte, problem string, err error) {
	if data, err = os.ReadFile(path); err != nil {
		return nil, missing, err
	}
	if err := checkGBL(data); err != nil {
		return nil, sayBadImage, fmt.Errorf("%s: %w", path, err)
	}
	return data, "", nil
}

const (
	gblHeader = 0x03A617EB
	gblEnd    = 0xFC0404FC
	gblMost   = 1 << 20 // the radio's whole flash
)

// checkGBL is whether data is a whole Gecko Bootloader file: tags of an id, a length and as many bytes, from
// the header to the end tag, which holds the CRC-32 of everything before it.
func checkGBL(data []byte) error {
	if len(data) > gblMost {
		return fmt.Errorf("%d bytes, more than the radio holds", len(data))
	}
	for at := 0; ; {
		if len(data)-at < 8 {
			return errors.New("the firmware file ends early")
		}
		id, size := binary.LittleEndian.Uint32(data[at:]), int64(binary.LittleEndian.Uint32(data[at+4:]))
		if at == 0 && id != gblHeader {
			return errors.New("not a firmware file for the radio's bootloader")
		}
		at += 8
		if size > int64(len(data)-at) {
			return errors.New("the firmware file ends early")
		}
		if id == gblEnd {
			if size != 4 || crc32.ChecksumIEEE(data[:at]) != binary.LittleEndian.Uint32(data[at:]) {
				return errors.New("the firmware file's checksum is wrong")
			}
			return nil
		}
		at += int(size)
	}
}

type uart struct{ f *os.File }

// look is how often a wait on the line looks at whether it is still wanted.
const look = 200 * time.Millisecond

// next reads what has arrived into buf, waiting until end at most. It answers 0 when nothing came, or the
// wait is not wanted any more.
func (u uart) next(ctx context.Context, end time.Time, buf []byte) int {
	defer u.f.SetReadDeadline(time.Time{})
	for ctx.Err() == nil {
		now := time.Now()
		if !now.Before(end) {
			return 0
		}
		slice := now.Add(look)
		if end.Before(slice) {
			slice = end
		}
		_ = u.f.SetReadDeadline(slice)
		n, err := u.f.Read(buf)
		if n > 0 {
			return n
		}
		if err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
			return 0
		}
	}
	return 0
}

// read returns what arrives within d, or as soon as it holds one of until.
func (u uart) read(ctx context.Context, d time.Duration, until ...string) []byte {
	var out []byte
	buf := make([]byte, 512)
	end := time.Now().Add(d)
	for len(out) <= 8192 {
		n := u.next(ctx, end, buf)
		if n == 0 {
			return out
		}
		out = append(out, buf[:n]...)
		for _, s := range until {
			if bytes.Contains(out, []byte(s)) {
				return out
			}
		}
	}
	return out
}

// flush drops what is waiting on the line. Not through Fd, which would take the file out of
// non-blocking mode and its read deadlines with it.
func (u uart) flush() {
	if c, err := u.f.SyscallConn(); err == nil {
		_ = c.Control(func(fd uintptr) { _ = unix.IoctlSetInt(int(fd), unix.TCFLSH, unix.TCIOFLUSH) })
	}
}

// running asks what is on the radio: an EZSP NCP answers ASH's reset, and an OpenThread radio a Spinel
// question for its version.
func (u uart) running(ctx context.Context) int {
	u.flush()
	if _, err := u.f.Write([]byte{0x1A, 0xC0, 0x38, 0xBC, 0x7E}); err != nil {
		return firmwareUnknown
	}
	if bytes.Contains(u.read(ctx, 2*time.Second, "\xC1\x02"), []byte{0xC1, 0x02}) {
		return firmwareZigbee
	}
	u.flush()
	// PROP_VALUE_GET NCP_VERSION, in an HDLC frame; a newline first ends whatever the line held.
	if _, err := u.f.Write(append([]byte{0x7E}, hdlc([]byte{0x81, 0x02, 0x02})...)); err != nil {
		return firmwareUnknown
	}
	if bytes.Contains(u.read(ctx, time.Second, "OPENTHREAD"), []byte("OPENTHREAD")) {
		return firmwareThread
	}
	return firmwareUnknown
}

// hdlc frames a Spinel packet: FCS-16 (as PPP's), escaped, between flags.
func hdlc(p []byte) []byte {
	fcs := uint16(0xFFFF)
	for _, b := range p {
		fcs ^= uint16(b)
		for range 8 {
			if fcs&1 != 0 {
				fcs = fcs>>1 ^ 0x8408
			} else {
				fcs >>= 1
			}
		}
	}
	fcs ^= 0xFFFF
	out := []byte{0x7E}
	for _, b := range append(append([]byte{}, p...), byte(fcs), byte(fcs>>8)) {
		switch b {
		case 0x7E, 0x7D, 0x11, 0x13, 0xF8:
			out = append(out, 0x7D, b^0x20)
		default:
			out = append(out, b)
		}
	}
	return append(out, 0x7E)
}

// upload sends a GBL file to the bootloader (XMODEM-CRC) and starts it. Cut short, it leaves the radio with
// its bootloader alone, and the next start loads a firmware again.
func (u uart) upload(ctx context.Context, data []byte) (err error) {
	ctx, cancel := context.WithTimeout(ctx, uploadWithin)
	defer cancel()
	// Whatever happens, the lines go back to starting the application.
	defer func() {
		if e := resetRadio(true); err == nil {
			err = e
		}
		u.read(ctx, time.Second)
	}()
	if err := resetRadio(false); err != nil {
		return err
	}
	return u.load(ctx, data)
}

// load is the talk with the bootloader, from its menu to its word that the file is in.
func (u uart) load(ctx context.Context, data []byte) error {
	u.flush()
	if err := u.send([]byte("\r")); err != nil {
		return err
	}
	if got := u.read(ctx, 2*time.Second, "BL >"); !bytes.Contains(got, []byte("BL >")) {
		return errors.New("the radio's bootloader does not answer")
	}
	if err := u.send([]byte("1")); err != nil {
		return err
	}
	// Its words go by first, so that no letter of them is taken for the 'C' it asks for the file with.
	u.read(ctx, 2*time.Second, "begin upload")
	if err := xmodem(ctx, u, data); err != nil {
		_ = u.send([]byte{can, can, can}) // it goes back to its menu
		return err
	}
	// The last page may still be on its way to the flash: a reset now would cut it off.
	got := bytes.ToLower(u.read(ctx, 10*time.Second, "complete", "abort", "error", "BL >"))
	if bytes.Contains(got, []byte("abort")) || bytes.Contains(got, []byte("error")) {
		return errors.New("the bootloader refused the file")
	}
	return ctx.Err()
}

const (
	soh = 0x01
	eot = 0x04
	ack = 0x06
	nak = 0x15
	can = 0x18
)

type xmodemLine interface {
	answer(ctx context.Context, end time.Time) (byte, bool)
	send(b []byte) error
	flush()
}

func (u uart) send(b []byte) error { _, err := u.f.Write(b); return err }

// answer is the next control byte the bootloader sends; its text is passed over.
func (u uart) answer(ctx context.Context, end time.Time) (byte, bool) {
	var b [1]byte
	for {
		if u.next(ctx, end, b[:]) == 0 {
			return 0, false
		}
		switch b[0] {
		case ack, nak, can, 'C':
			return b[0], true
		}
	}
}

// How long XMODEM waits: for the receiver to ask for the file, for its answer to a packet, and how many
// packets are sent again. Variables, for the tests.
var (
	askedWithin    = 10 * time.Second
	answeredWithin = 5 * time.Second
)

const (
	packetTries = 10
	silentTries = 3
)

func xmodem(ctx context.Context, line xmodemLine, data []byte) error {
	// The receiver says it is ready with 'C'.
	for end := time.Now().Add(askedWithin); ; {
		c, ok := line.answer(ctx, end)
		if !ok {
			return errors.Join(errors.New("the bootloader did not ask for the file"), ctx.Err())
		}
		if c == 'C' {
			break
		}
	}
	// It may have asked more than once by now.
	line.flush()
	for i, n := 0, byte(1); i < len(data); i, n = i+128, n+1 {
		packet := make([]byte, 133)
		packet[0], packet[1], packet[2] = soh, n, ^n
		block := packet[3:131]
		for j := copy(block, data[i:]); j < 128; j++ {
			block[j] = 0x1A
		}
		crc := crc16(block)
		packet[131], packet[132] = byte(crc>>8), byte(crc)
		if err := sendAcked(ctx, line, packet); err != nil {
			return fmt.Errorf("block %d: %w", i/128+1, err)
		}
	}
	return sendAcked(ctx, line, []byte{eot})
}

// sendAcked sends a packet until it is acknowledged. A 'C' is the receiver still asking for the file. It does
// not have the packet sent again at once, since it may have crossed it, and a packet that arrives twice is
// acknowledged twice; a receiver that did miss it goes on asking, and gets it after answeredWithin.
func sendAcked(ctx context.Context, line xmodemLine, packet []byte) error {
	silent := 0
	for range packetTries {
		if err := line.send(packet); err != nil {
			return err
		}
		c, ok := byte('C'), true
		for end := time.Now().Add(answeredWithin); ok && c == 'C'; {
			c, ok = line.answer(ctx, end)
		}
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case !ok:
			if silent++; silent == silentTries {
				return errors.New("no answer")
			}
		case c == ack:
			return nil
		case c == can:
			return errors.New("the radio canceled the upload")
		}
	}
	return errors.New("not acknowledged")
}

// crc16 is XMODEM's CRC: polynomial 0x1021, starting at zero.
func crc16(b []byte) uint16 {
	var c uint16
	for _, x := range b {
		c ^= uint16(x) << 8
		for range 8 {
			if c&0x8000 != 0 {
				c = c<<1 ^ 0x1021
			} else {
				c <<= 1
			}
		}
	}
	return c
}
