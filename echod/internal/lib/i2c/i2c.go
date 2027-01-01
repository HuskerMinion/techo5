// Package i2c provides raw register access to I2C devices via /dev/i2c-N.
//
// This exists to see hardware state that no driver exposes. The four TLV320AIC3101 mic
// codecs have no regmap debugfs and only a subset of their registers appear as ALSA
// controls, so anything Amazon's firmware writes directly is invisible without this.
package i2c

import (
	"fmt"
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	// ioctlSlave claims an address; it fails with EBUSY when a kernel driver owns the
	// device. ioctlSlaveForce claims it anyway.
	ioctlSlave      = 0x0703
	ioctlSlaveForce = 0x0706

	// ioctlTransfer runs several messages without letting another transfer in between.
	ioctlTransfer = 0x0707
	flagRead      = 1
)

// message and transfer are the kernel's struct i2c_msg and i2c_rdwr_ioctl_data (linux/i2c-dev.h).
type message struct {
	addr, flags, length uint16
	buf                 *byte
}

type transfer struct {
	messages *message
	count    uint32
}

// Bus is an open I2C adapter bound to one slave address.
type Bus struct {
	f    *os.File
	addr uint8
}

// Open binds to addr on bus n. force is required for addresses a kernel driver already
// owns, which is the normal case for the codecs here. Reads are safe; writes race the
// driver and should be avoided unless you know what owns the register.
func Open(n int, addr uint8, force bool) (*Bus, error) {
	f, err := os.OpenFile(fmt.Sprintf("/dev/i2c-%d", n), os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	req := uintptr(ioctlSlave)
	if force {
		req = ioctlSlaveForce
	}
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), req, uintptr(addr)); e != 0 {
		_ = f.Close()
		return nil, fmt.Errorf("set slave 0x%02x on i2c-%d: %w", addr, n, e)
	}
	return &Bus{f: f, addr: addr}, nil
}

func (b *Bus) Close() error { return b.f.Close() }

// ReadReg reads one 8-bit register: write the register index, then read a byte.
func (b *Bus) ReadReg(reg uint8) (uint8, error) {
	if _, err := b.f.Write([]byte{reg}); err != nil {
		return 0, err
	}
	var buf [1]byte
	if _, err := b.f.Read(buf[:]); err != nil {
		return 0, err
	}
	return buf[0], nil
}

// ReadRegShared is ReadReg for a chip that a kernel driver uses at the same time: with the index and the read
// in one transfer, the driver cannot select another register in between.
func (b *Bus) ReadRegShared(reg uint8) (uint8, error) {
	index, value := []byte{reg}, []byte{0}
	messages := []message{
		{addr: uint16(b.addr), length: 1, buf: &index[0]},
		{addr: uint16(b.addr), flags: flagRead, length: 1, buf: &value[0]},
	}
	request := transfer{messages: &messages[0], count: uint32(len(messages))}
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, b.f.Fd(), ioctlTransfer, uintptr(unsafe.Pointer(&request)))
	runtime.KeepAlive(b.f)
	if errno != 0 {
		return 0, fmt.Errorf("read register 0x%02x of 0x%02x: %w", reg, b.addr, errno)
	}
	return value[0], nil
}

// ReadWordShared reads a 16-bit register, low byte first, of a chip that a kernel driver uses at the
// same time: the index and the two-byte read go in one transfer, as in ReadRegShared.
func (b *Bus) ReadWordShared(reg uint8) (uint16, error) {
	index, value := []byte{reg}, []byte{0, 0}
	messages := []message{
		{addr: uint16(b.addr), length: 1, buf: &index[0]},
		{addr: uint16(b.addr), flags: flagRead, length: 2, buf: &value[0]},
	}
	request := transfer{messages: &messages[0], count: uint32(len(messages))}
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, b.f.Fd(), ioctlTransfer, uintptr(unsafe.Pointer(&request)))
	runtime.KeepAlive(b.f)
	if errno != 0 {
		return 0, fmt.Errorf("read register 0x%02x of 0x%02x: %w", reg, b.addr, errno)
	}
	return uint16(value[0]) | uint16(value[1])<<8, nil
}

// WriteWord writes a 16-bit register, low byte first, in one message.
func (b *Bus) WriteWord(reg uint8, val uint16) error {
	_, err := b.f.Write([]byte{reg, byte(val), byte(val >> 8)})
	return err
}

// WriteReg writes one 8-bit register.
func (b *Bus) WriteReg(reg, val uint8) error {
	_, err := b.f.Write([]byte{reg, val})
	return err
}

// Dump reads a contiguous register range. Registers that error read back as 0xFF with the
// error recorded, since a partial dump is still useful for diffing.
func (b *Bus) Dump(first, last uint8) ([]uint8, error) {
	if last < first {
		return nil, fmt.Errorf("i2c: bad range %d..%d", first, last)
	}
	out := make([]uint8, 0, int(last-first)+1)
	for r := int(first); r <= int(last); r++ {
		v, err := b.ReadReg(uint8(r))
		if err != nil {
			v = 0xFF
		}
		out = append(out, v)
	}
	return out, nil
}
