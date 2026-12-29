//go:build dot && lidar

package zigbee

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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
	sayNoFirmware    = "The radio's firmware could not be loaded."
)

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

	if port.running() == want {
		return "", nil
	}
	data, err := os.ReadFile(image)
	if err != nil {
		return missing, err
	}
	// Never leave Zigbee without the way back to it.
	if thread {
		if _, err := os.Stat(zigbeeImage); err != nil {
			return sayNoZigbeeImage, err
		}
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	slog.Info("zigbee: loading the radio's firmware", "thread", thread, "bytes", len(data))
	if err := port.upload(data); err != nil {
		return sayNoFirmware, err
	}
	if got := port.running(); got != want {
		return sayNoFirmware, fmt.Errorf("the radio does not answer as expected after loading (%d)", got)
	}
	slog.Info("zigbee: the radio's firmware is loaded", "thread", thread)
	return "", nil
}

type uart struct{ f *os.File }

// read returns what arrives within d, or as soon as it holds until (when until is not empty).
func (u uart) read(d time.Duration, until []byte) []byte {
	var out []byte
	buf := make([]byte, 512)
	_ = u.f.SetReadDeadline(time.Now().Add(d))
	defer u.f.SetReadDeadline(time.Time{})
	for {
		n, err := u.f.Read(buf)
		out = append(out, buf[:n]...)
		if err != nil || (len(until) > 0 && bytes.Contains(out, until)) || len(out) > 8192 {
			return out
		}
	}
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
func (u uart) running() int {
	u.flush()
	if _, err := u.f.Write([]byte{0x1A, 0xC0, 0x38, 0xBC, 0x7E}); err != nil {
		return firmwareUnknown
	}
	if bytes.Contains(u.read(2*time.Second, []byte{0xC1, 0x02}), []byte{0xC1, 0x02}) {
		return firmwareZigbee
	}
	u.flush()
	// PROP_VALUE_GET NCP_VERSION, in an HDLC frame; a newline first ends whatever the line held.
	if _, err := u.f.Write(append([]byte{0x7E}, hdlc([]byte{0x81, 0x02, 0x02})...)); err != nil {
		return firmwareUnknown
	}
	if bytes.Contains(u.read(time.Second, []byte("OPENTHREAD")), []byte("OPENTHREAD")) {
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

// upload sends a GBL file to the bootloader (XMODEM-CRC) and starts it.
func (u uart) upload(data []byte) (err error) {
	// Whatever happens, the lines go back to starting the application.
	defer func() {
		if e := resetRadio(true); err == nil {
			err = e
		}
		u.read(time.Second, nil)
	}()
	if err := resetRadio(false); err != nil {
		return err
	}
	u.flush()
	if _, err := u.f.Write([]byte("\r")); err != nil {
		return err
	}
	if got := u.read(2*time.Second, []byte("BL >")); !bytes.Contains(got, []byte("BL >")) {
		return errors.New("the radio's bootloader does not answer")
	}
	if _, err := u.f.Write([]byte("1")); err != nil {
		return err
	}
	return xmodem(u, data)
}

const (
	soh = 0x01
	eot = 0x04
	ack = 0x06
	nak = 0x15
	can = 0x18
)

type xmodemLine interface {
	answer(d time.Duration) (byte, bool)
	send(b []byte) error
}

func (u uart) send(b []byte) error { _, err := u.f.Write(b); return err }

// answer is the next control byte the bootloader sends; its text is passed over.
func (u uart) answer(d time.Duration) (byte, bool) {
	var b [1]byte
	_ = u.f.SetReadDeadline(time.Now().Add(d))
	defer u.f.SetReadDeadline(time.Time{})
	for {
		if _, err := u.f.Read(b[:]); err != nil {
			return 0, false
		}
		switch b[0] {
		case ack, nak, can, 'C':
			return b[0], true
		}
	}
}

func xmodem(line xmodemLine, data []byte) error {
	// The receiver says it is ready with 'C'.
	for {
		c, ok := line.answer(5 * time.Second)
		if !ok {
			return errors.New("the bootloader did not ask for the file")
		}
		if c == 'C' {
			break
		}
	}
	for i, n := 0, byte(1); i < len(data); i, n = i+128, n+1 {
		packet := make([]byte, 133)
		packet[0], packet[1], packet[2] = soh, n, ^n
		block := packet[3:131]
		for j := copy(block, data[i:]); j < 128; j++ {
			block[j] = 0x1A
		}
		crc := crc16(block)
		packet[131], packet[132] = byte(crc>>8), byte(crc)
		if err := sendAcked(line, packet, n == 1 && i == 0); err != nil {
			return fmt.Errorf("block %d: %w", i/128+1, err)
		}
	}
	return sendAcked(line, []byte{eot}, false)
}

// sendAcked sends a packet until it is acknowledged. 'C' again before the first block means the
// receiver has not seen it yet.
func sendAcked(line xmodemLine, packet []byte, first bool) error {
	for range 10 {
		if err := line.send(packet); err != nil {
			return err
		}
		for {
			c, ok := line.answer(10 * time.Second)
			switch {
			case !ok:
				return errors.New("no answer")
			case c == ack:
				return nil
			case c == can:
				return errors.New("the radio canceled the upload")
			case c == 'C' && !first:
				continue
			}
			break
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
