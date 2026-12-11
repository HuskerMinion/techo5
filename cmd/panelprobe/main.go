//go:build linux

// panelprobe reads, and on request changes, how an MT8163 Show's display controller drives its panel,
// through the vendor kernel's Panel Master interface (/sys/kernel/debug/fbconfig). It exists to find
// out what makes some Echo Show 5 1st gen panels (Innolux glass, st_inx and st_kd_inx) show a torn
// frame once a second (#494): try one setting at a time on a unit that shows it, and see whether the
// tear stops. Nothing it changes is saved: the bootloader sets the panel up again at the next boot.
//
//	panelprobe show            # read-only: the DSI settings in force now
//	panelprobe clock continuous|lp
//	                           # the clock lane stays in high speed (continuous) or drops to low
//	                           # power between transfers (lp), live, until the next boot
//
// Panel Master answers only a 64-bit caller (the interface has no 32-bit ioctl entry), so this is
// built for arm64: GOARCH=arm64 go build ./cmd/panelprobe.
package main

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

const dev = "/sys/kernel/debug/fbconfig"

// The Panel Master ioctl numbers, _IOR/_IOW('X', n, unsigned int), as the vendor kernel defines them
// (fbconfig_kdebug_platform.c). Each carries a 4-byte size in its number; the read-backs that use
// put_user on an unsigned long write 8 bytes, so every buffer here is 8 bytes long.
func ioc(dir, nr uintptr) uintptr { return dir<<30 | 4<<16 | 'X'<<8 | nr }

const (
	iocWrite = 1
	iocRead  = 2
)

var (
	setCC     = ioc(iocWrite, 55) // MIPI_SET_CC: the clock lane's low-power-between-transfers bit
	getCC     = ioc(iocRead, 71)  // LCM_GET_DSI_CONTINU: that bit as it is now
	getClk    = ioc(iocRead, 72)  // LCM_GET_DSI_CLK: the DSI PLL clock in MHz
	getTiming = ioc(iocRead, 73)  // LCM_GET_DSI_TIMING: one timing value, by type
	getLanes  = ioc(iocRead, 74)  // LCM_GET_DSI_LANE_NUM
	getTE     = ioc(iocRead, 75)  // LCM_GET_DSI_TE: tearing-effect signal on or off
	getSSC    = ioc(iocRead, 76)  // LCM_GET_DSI_SSC: spread spectrum range, 0 when off
)

// timings are the MIPI_SETTING_TYPE values worth showing, in the vendor kernel's numbering.
var timings = []struct {
	name string
	typ  uint32
}{
	{"HS_PRPR", 0}, {"HS_ZERO", 1}, {"HS_TRAIL", 2}, {"CLK_ZERO", 7}, {"CLK_TRAIL", 8},
	{"CLK_HS_PRPR", 10}, {"CLK_HS_POST", 11}, {"CLK_HS_EXIT", 12}, {"LPX", 19},
	{"HPW", 13}, {"HFP", 14}, {"HBP", 15}, {"VPW", 16}, {"VFP", 17}, {"VBP", 18},
}

func ioctl(fd uintptr, req uintptr, arg unsafe.Pointer) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg)); e != 0 {
		return e
	}
	return nil
}

// word reads one of Panel Master's single-value answers.
func word(fd uintptr, req uintptr) (uint64, error) {
	var v [8]byte
	if err := ioctl(fd, req, unsafe.Pointer(&v[0])); err != nil {
		return 0, err
	}
	return uint64(*(*uint32)(unsafe.Pointer(&v[0]))), nil
}

// timing reads one MIPI timing value (struct MIPI_TIMING: the type, then the value).
func timing(fd uintptr, typ uint32) (uint32, error) {
	var t [2]uint32
	t[0] = typ
	if err := ioctl(fd, getTiming, unsafe.Pointer(&t[0])); err != nil {
		return 0, err
	}
	return t[1], nil
}

func show(fd uintptr) error {
	cklp, err := word(fd, getCC)
	if err != nil {
		return fmt.Errorf("reading the clock mode: %w", err)
	}
	mode := "continuous (stays in high speed)"
	if cklp != 0 {
		mode = "low power between transfers (not continuous)"
	}
	fmt.Printf("clock lane: %s\n", mode)
	for _, q := range []struct {
		name string
		req  uintptr
	}{{"DSI clock MHz", getClk}, {"lanes", getLanes}, {"TE", getTE}, {"spread spectrum", getSSC}} {
		v, err := word(fd, q.req)
		if err != nil {
			fmt.Printf("%s: %v\n", q.name, err)
			continue
		}
		fmt.Printf("%s: %d\n", q.name, v)
	}
	for _, t := range timings {
		v, err := timing(fd, t.typ)
		if err != nil {
			fmt.Printf("%s: %v\n", t.name, err)
			continue
		}
		fmt.Printf("%s: %d\n", t.name, v)
	}
	return nil
}

func setClock(fd uintptr, how string) error {
	var cklp uint32
	switch how {
	case "continuous":
		cklp = 0
	case "lp":
		cklp = 1
	default:
		return errors.New("clock takes continuous or lp")
	}
	v := [2]uint32{cklp}
	if err := ioctl(fd, setCC, unsafe.Pointer(&v[0])); err != nil {
		return fmt.Errorf("setting the clock mode: %w", err)
	}
	fmt.Printf("clock lane set to %s until the next boot\n", how)
	return show(fd)
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: panelprobe show | clock continuous|lp")
		os.Exit(2)
	}
	if _, err := os.Stat(dev); err != nil {
		// debugfs is not always mounted on TECHO5; mounting it changes nothing on the panel.
		_ = syscall.Mount("debugfs", "/sys/kernel/debug", "debugfs", 0, "")
	}
	f, err := os.Open(dev)
	if err != nil {
		fmt.Fprintf(os.Stderr, "panelprobe: %v (this kernel has no Panel Master)\n", err)
		os.Exit(1)
	}
	defer f.Close()
	fd := f.Fd()
	switch os.Args[1] {
	case "show":
		err = show(fd)
	case "clock":
		if len(os.Args) != 3 {
			err = errors.New("clock takes continuous or lp")
		} else {
			err = setClock(fd, os.Args[2])
		}
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "panelprobe:", err)
		os.Exit(1)
	}
}
