package update

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

// The real system_b volume. Nothing here has run on a unit yet (INSTALLER-618 U26): the ioctl numbers are
// those of include/uapi/mtd/ubi-user.h, and the paths are variables so a test can stand elsewhere.

var (
	sysfsUBI  = "/sys/class/ubi"
	devDir    = "/dev"
	procMount = "/proc/mounts"
)

const (
	// ubiVolName is the name of the volume slot b lives in.
	ubiVolName = "system_b"

	ubiDataDtype    = 3 // UBI_UNKNOWN, the hint the LEB change takes
	lebChangeReqLen = 16
)

// ioctl numbers, built as _IOC does (include/uapi/asm-generic/ioctl.h): direction in bits 30-31, size in 16-29,
// type in 8-15, number in 0-7. The size of UBI_IOCEBCH is that of an __s32, not of the struct it points to.
func ioc(dir, typ, nr, size uintptr) uintptr { return dir<<30 | size<<16 | typ<<8 | nr }

const (
	iocNone  = 0
	iocWrite = 1
	ubiMagic = 'O'

	// ubiBlkCreateLen is sizeof(struct ubi_blkcreate_req): padding[128].
	ubiBlkCreateLen = 128
)

var (
	// UBI_IOCEBCH is _IOW('O', 2, __s32); its argument is a struct ubi_leb_change_req.
	ubiIocEBCH = ioc(iocWrite, ubiMagic, 2, 4)
	// UBI_IOCVOLCRBLK is _IOW('O', 7, struct ubi_blkcreate_req); UBI_IOCVOLRMBLK is _IO('O', 8).
	ubiIocVolCrBlk = ioc(iocWrite, ubiMagic, 7, ubiBlkCreateLen)
	ubiIocVolRmBlk = ioc(iocNone, ubiMagic, 8, 0)
)

// lebChangeReq is struct ubi_leb_change_req.
type lebChangeReq struct {
	lnum    int32
	bytes   int32
	dtype   int8
	padding [7]int8
}

type realVolume struct {
	name  string // ubi0_5
	index string // the sysfs directory
}

// findSystemB finds the system_b volume through sysfs.
func findSystemB() (ubiVolume, error) {
	dirs, _ := filepath.Glob(filepath.Join(sysfsUBI, "ubi[0-9]*_[0-9]*"))
	for _, d := range dirs {
		raw, err := os.ReadFile(filepath.Join(d, "name"))
		if err == nil && strings.TrimSpace(string(raw)) == ubiVolName {
			return &realVolume{name: filepath.Base(d), index: d}, nil
		}
	}
	return nil, errors.New("update: the system_b volume was not found")
}

// ubiOpen finds the volume the image is written to (a stand-in in tests).
var ubiOpen = findSystemB

func (v *realVolume) cdev() string { return filepath.Join(devDir, v.name) }

// blockName is the volume's ubiblock device: ubi0_5 is ubiblock0_5.
func (v *realVolume) blockName() string { return "ubiblock" + strings.TrimPrefix(v.name, "ubi") }

func (v *realVolume) sysInt(file string) (int, error) {
	raw, err := os.ReadFile(filepath.Join(v.index, file))
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(raw)))
}

func (v *realVolume) Geometry() (int, int, error) {
	typ, err := os.ReadFile(filepath.Join(v.index, "type"))
	if err != nil || strings.TrimSpace(string(typ)) != "dynamic" {
		return 0, 0, fmt.Errorf("update: %s is not a dynamic volume (%v)", ubiVolName, err)
	}
	leb, err := v.sysInt("usable_eb_size")
	if err != nil {
		return 0, 0, err
	}
	n, err := v.sysInt("reserved_ebs")
	if err != nil {
		return 0, 0, err
	}
	return leb, n, nil
}

// mountsOf is the mount points whose source is the ubiblock device.
func (v *realVolume) mountsOf() []string {
	f, err := os.Open(procMount)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fl := strings.Fields(sc.Text())
		if len(fl) >= 2 && filepath.Base(fl[0]) == v.blockName() {
			out = append(out, fl[1])
		}
	}
	return out
}

func (v *realVolume) blockPresent() bool {
	_, err := os.Stat(filepath.Join(devDir, v.blockName()))
	return err == nil
}

func (v *realVolume) ioctlBlk(req uintptr) error {
	var arg [ubiBlkCreateLen]byte // zeroed; only UBI_IOCVOLCRBLK reads it
	f, err := os.OpenFile(v.cdev(), os.O_RDWR, 0)
	if err != nil {
		return busy(err)
	}
	defer f.Close()
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), req, uintptr(unsafe.Pointer(&arg[0]))); e != 0 {
		return busy(e)
	}
	return nil
}

// busy turns EBUSY into ErrImageBusy and leaves other errors as they are.
func busy(err error) error {
	if errors.Is(err, syscall.EBUSY) {
		return ErrImageBusy
	}
	return err
}

// Quiesce: unmount every mount of the ubiblock, then remove it. UBI_IOCVOLRMBLK fails EBUSY while the block
// device is open (drivers/mtd/ubi/block.c:470-480), which is reported and leaves everything as it was.
func (v *realVolume) Quiesce() error {
	for _, m := range v.mountsOf() {
		if err := syscall.Unmount(m, 0); err != nil {
			return fmt.Errorf("update: unmounting %s (system_b): %w", m, busy(err))
		}
	}
	if !v.blockPresent() {
		return nil
	}
	if err := v.ioctlBlk(ubiIocVolRmBlk); err != nil {
		return fmt.Errorf("update: removing the ubiblock of system_b: %w", err)
	}
	return nil
}

func (v *realVolume) Idle() error {
	if v.blockPresent() {
		return errors.New("a ubiblock device exists for system_b")
	}
	if len(v.mountsOf()) > 0 {
		return errors.New("system_b is mounted")
	}
	return nil
}

func (v *realVolume) ChangeLEB(lnum int, data []byte) error {
	// Opened for this one change and closed after it: the ioctl takes the volume exclusively itself, and our
	// own descriptor is the one user it allows.
	f, err := os.OpenFile(v.cdev(), os.O_RDWR, 0)
	if err != nil {
		return busy(err)
	}
	defer f.Close()
	req := lebChangeReq{lnum: int32(lnum), bytes: int32(len(data)), dtype: ubiDataDtype}
	if unsafe.Sizeof(req) != lebChangeReqLen {
		return errors.New("update: ubi_leb_change_req has an unexpected size")
	}
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), ubiIocEBCH, uintptr(unsafe.Pointer(&req))); e != 0 {
		return busy(e)
	}
	if n, err := f.Write(data); err != nil || n != len(data) {
		if err == nil {
			err = errors.New("short write")
		}
		return busy(err)
	}
	return f.Sync()
}

func (v *realVolume) ReadLEB(lnum, n int) ([]byte, error) {
	leb, _, err := v.Geometry()
	if err != nil {
		return nil, err
	}
	f, err := os.Open(v.cdev())
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, n)
	got, err := f.ReadAt(buf, int64(lnum)*int64(leb))
	if got == n {
		return buf, nil
	}
	return buf[:got], err
}

func (v *realVolume) Restore() error { return v.ioctlBlk(ubiIocVolCrBlk) }
