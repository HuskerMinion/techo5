//go:build linux

// Package ext4fs asks the kernel for the two things about a mounted ext4 that the Echo Plus 2nd gen needs
// and busybox cannot do.
//
//	echod ext4fs flush /bootpart/boot           write the journal back to where the files live
//	echod ext4fs grow /bootpart /dev/mmcblk0pN  let the file system fill its partition
//
// flush: U-Boot reads the kernel and root file system from ext4 without looking at the journal. sync(2)
// commits the journal and then writes the changed blocks out, but a block that another change has just
// taken into the next transaction stays behind, in the journal only. slotctl runs flush on a new slot
// before it tells U-Boot to start it.
//
// grow: the image a unit is installed with is smaller than system_b. The kernel does the work, as it does
// for resize2fs on a mounted file system.
package ext4fs

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"syscall"
	"unsafe"
)

// The ioctls of include/uapi/linux/ext4.h. EXT4_IOC_CHECKPOINT, _IOW('f', 43, __u32), is in Linux since
// 5.14; its argument is flags, none for the write back alone. EXT4_IOC_RESIZE_FS, _IOW('f', 16, __u64),
// takes the new size in blocks.
const (
	iocCheckpoint = 1<<30 | 4<<16 | 'f'<<8 | 43
	iocResize     = 1<<30 | 8<<16 | 'f'<<8 | 16
)

// Usage is the line printed for a command line it does not take.
const Usage = "usage: ext4fs flush <folder>, or ext4fs grow <mount point> <partition>"

// minGrow is the least a file system is grown by: the end of a partition too short for another block
// group is left alone, and must not be tried again at every start.
const minGrow = 32 << 20

// Main runs it (args without the program name) and returns the exit status: 0 done, 1 failed, 2 not a
// command line it takes. Messages go to stderr.
func Main(args []string, stderr io.Writer) int {
	var err error
	switch {
	case len(args) == 2 && args[0] == "flush" && args[1] != "":
		err = Flush(args[1])
	case len(args) == 3 && args[0] == "grow" && args[1] != "" && args[2] != "":
		var from, to int64
		if from, to, err = Grow(args[1], args[2]); err == nil && to > from {
			fmt.Fprintf(stderr, "ext4fs: %s grew from %d to %d MB\n", args[1], from>>20, to>>20)
		}
	default:
		fmt.Fprintln(stderr, Usage)
		return 2
	}
	if err != nil {
		fmt.Fprintf(stderr, "ext4fs: %s %s: %v\n", args[0], args[1], err)
		return 1
	}
	return 0
}

// Flush writes back the journal of the ext4 file system dir is on. Data still waiting in memory is not in
// the journal: sync first.
func Flush(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	var flags uint32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), iocCheckpoint, uintptr(unsafe.Pointer(&flags))); errno != 0 {
		return errno
	}
	return nil
}

// Grow makes the ext4 mounted at dir from partition dev as large as dev, and reports its size in bytes
// before and after. They are the same when it already is.
func Grow(dir, dev string) (from, to int64, err error) {
	d, err := os.Open(dev)
	if err != nil {
		return 0, 0, err
	}
	defer d.Close()
	size, err := d.Seek(0, io.SeekEnd)
	if err != nil {
		return 0, 0, err
	}
	sb := make([]byte, 1024)
	if _, err := d.ReadAt(sb, 1024); err != nil {
		return 0, 0, err
	}
	blocks, block, err := parseSuper(sb)
	if err != nil {
		return 0, 0, err
	}
	from = blocks * block
	if size-from < minGrow {
		return from, from, nil
	}
	f, err := os.Open(dir)
	if err != nil {
		return from, from, err
	}
	defer f.Close()
	want := uint64(size / block)
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), iocResize, uintptr(unsafe.Pointer(&want))); errno != 0 {
		return from, from, errno
	}
	return from, int64(want) * block, nil
}

// parseSuper is an ext4 superblock's size: s_blocks_count_lo and _hi and s_log_block_size.
func parseSuper(sb []byte) (blocks, block int64, err error) {
	le := binary.LittleEndian
	if le.Uint16(sb[0x38:]) != 0xEF53 {
		return 0, 0, fmt.Errorf("not an ext4 file system")
	}
	shift := le.Uint32(sb[0x18:])
	if shift > 6 {
		return 0, 0, fmt.Errorf("block size 1024<<%d", shift)
	}
	blocks = int64(le.Uint32(sb[0x4:]))
	if le.Uint32(sb[0x60:])&0x80 != 0 { // INCOMPAT_64BIT
		blocks |= int64(le.Uint32(sb[0x150:])) << 32
	}
	return blocks, 1024 << shift, nil
}
