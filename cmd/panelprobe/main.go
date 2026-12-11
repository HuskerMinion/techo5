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
//	panelprobe preset hsd-c6|hsd-bb-c0
//	                           # writes the registers the HannStar panels set and the Innolux ones
//	                           # do not, in their ST7701S page, until the next boot
//	panelprobe dcs CC:P1,P2 ...
//	                           # sends DCS writes as given (hex), in order, until the next boot
//
// Panel Master answers only a 64-bit caller (the interface has no 32-bit ioctl entry), so this is
// built for arm64: GOARCH=arm64 go build ./cmd/panelprobe.
package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

const dev = "/sys/kernel/debug/fbconfig"

// debugfsDir is where debugfs is mounted when absent, with flags that keep it non-executable and
// without device nodes or setuid bits.
const (
	debugfsDir   = "/sys/kernel/debug"
	debugfsFlags = syscall.MS_NOSUID | syscall.MS_NODEV | syscall.MS_NOEXEC
)

// debugfsMagic is debugfs's statfs type, so it is mounted only when it is not there yet.
const debugfsMagic = 0x64626720

// compatiblePath is the device tree compatible property; a variable so tests can replace it.
var compatiblePath = "/proc/device-tree/compatible"

// mt8163Names are compatible strings of the MT8163 vendor kernels: some device trees name the SoC
// (checkers: "mediatek,mt8163"), others only the board (crown: "amzn,crown-pvt").
var mt8163Names = []string{"mediatek,mt8163", "amzn,checkers", "amzn,cronos", "amzn,crown", "amzn,rook"}

// mt8163 is whether one of the device tree's NUL-separated compatible strings names an MT8163 SoC
// or one of its boards.
func mt8163() bool {
	b, err := os.ReadFile(compatiblePath)
	if err != nil {
		return false
	}
	for _, s := range strings.Split(string(b), "\x00") {
		for _, n := range mt8163Names {
			if strings.HasPrefix(s, n) {
				return true
			}
		}
	}
	return false
}

// st7701s is whether the bootloader names an ST7701S panel on the kernel command line (lcm=...).
func st7701s() bool {
	b, err := os.ReadFile("/proc/cmdline")
	if err != nil {
		return false
	}
	for _, f := range strings.Fields(string(b)) {
		if strings.HasPrefix(f, "lcm=") && strings.Contains(f, "st7701s") {
			return true
		}
	}
	return false
}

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

	// DRIVER_IC_CONFIG queues one command record for the panel's driver chip and DRIVER_IC_CONFIG_DONE
	// (_IO('X', 0)) sends the queued records in order (Panel_Master_DDIC_config, dsi_set_cmdq).
	ddicConfig = ioc(iocRead, 47)
	ddicDone   = uintptr('X'<<8 | 0)
)

// record is the vendor kernel's struct CONFIG_RECORD: a type (0 = a DSI command), how many words of
// ins follow, and the command as the words dsi_set_cmdq sends.
type record struct {
	typ uint32
	n   int32
	ins [35]uint32
}

// packet packs one DCS write the way the MediaTek panel drivers do for dsi_set_cmdq: a short write
// (0x05, or 0x15 with one parameter) in one word, a long write (0x39) as a header word giving the byte
// count and then the command and its parameters packed little-endian, four to a word.
func packet(cmd byte, params []byte) ([]uint32, error) {
	switch len(params) {
	case 0:
		return []uint32{uint32(cmd)<<16 | 0x0500}, nil
	case 1:
		return []uint32{uint32(params[0])<<24 | uint32(cmd)<<16 | 0x1500}, nil
	}
	b := append([]byte{cmd}, params...)
	if len(b) > 4*34 {
		return nil, fmt.Errorf("command 0x%02X has too many parameters", cmd)
	}
	w := []uint32{uint32(len(b))<<16 | 0x3902}
	for i := 0; i < len(b); i += 4 {
		var v uint32
		for j := 0; j < 4 && i+j < len(b); j++ {
			v |= uint32(b[i+j]) << (8 * j)
		}
		w = append(w, v)
	}
	return w, nil
}

// presets are the experiments for #494: the registers the HannStar (st_kd_hsd) panels set and the
// Innolux ones do not, each wrapped in the ST7701S page select it belongs to and ending back on page 0.
var presets = map[string][]string{
	// Command2 BK0: the HSD table's 0xC6 = 0x21, absent from both Innolux tables.
	"hsd-c6": {"FF:77,01,00,00,10", "C6:21", "FF:77,01,00,00,00"},
	// Command2 BK1: the HSD table's 0xBB = 0x00 and 0xC0 = 0x09 (the Innolux tables set 0xC0 = 0x80).
	"hsd-bb-c0": {"FF:77,01,00,00,11", "BB:00", "C0:09", "FF:77,01,00,00,00"},
}

// parseCmd reads "CC:P1,P2,..." (hex bytes, each with or without 0x) into a command and its parameters.
func parseCmd(s string) (byte, []byte, error) {
	head, tail, hasTail := strings.Cut(s, ":")
	cmd, err := hexByte(head)
	if err != nil {
		return 0, nil, fmt.Errorf("bad command in %q: %w", s, err)
	}
	if hasTail && strings.TrimSpace(tail) == "" {
		return 0, nil, fmt.Errorf("%q has ':' but no parameters", s)
	}
	var params []byte
	if hasTail {
		for _, p := range strings.Split(tail, ",") {
			v, err := hexByte(p)
			if err != nil {
				return 0, nil, fmt.Errorf("bad parameter in %q: %w", s, err)
			}
			params = append(params, v)
		}
	}
	return cmd, params, nil
}

// hexByte reads one byte in hex, with or without a 0x prefix, and nothing else.
func hexByte(t string) (byte, error) {
	t = strings.TrimSpace(t)
	t = strings.TrimPrefix(strings.TrimPrefix(t, "0x"), "0X")
	v, err := strconv.ParseUint(t, 16, 8)
	if err != nil {
		return 0, fmt.Errorf("%q is not a hex byte", t)
	}
	return byte(v), nil
}

// pageZero returns the ST7701S to its normal command page.
var pageZero = []uint32{0x00063902, 0x000177FF, 0x00000000}

// dcs sends the commands in order through Panel Master, as one batch. Everything is parsed and packed
// before anything is queued: the kernel keeps its queue between runs and empties it only when the batch
// is sent, so a half-queued batch would go out first the next time. If queueing fails partway, a return
// to page 0 is queued and the batch is sent, so nothing is left behind.
func dcs(fd uintptr, cmds []string) error {
	var batch []record
	for _, c := range cmds {
		cmd, params, err := parseCmd(c)
		if err != nil {
			return err
		}
		words, err := packet(cmd, params)
		if err != nil {
			return err
		}
		var r record
		r.n = int32(len(words))
		copy(r.ins[:], words)
		batch = append(batch, r)
	}
	var qerr error
	for i := range batch {
		if err := ioctl(fd, ddicConfig, unsafe.Pointer(&batch[i])); err != nil {
			qerr = fmt.Errorf("queueing %s: %w", cmds[i], err)
			var z record
			z.n = int32(len(pageZero))
			copy(z.ins[:], pageZero)
			_ = ioctl(fd, ddicConfig, unsafe.Pointer(&z))
			break
		}
		fmt.Printf("queued %s\n", cmds[i])
	}
	if err := ioctl(fd, ddicDone, nil); err != nil && qerr == nil {
		qerr = fmt.Errorf("sending: %w", err)
	}
	if qerr != nil {
		return qerr
	}
	fmt.Println("sent; the panel keeps it until the next boot")
	return nil
}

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
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: panelprobe show | clock continuous|lp | preset hsd-c6|hsd-bb-c0 | dcs CC:P1,P2 ...")
		return 2
	}
	switch args[0] {
	case "show", "clock", "preset", "dcs":
		// Panel Master ioctl numbers are specific to the vendor MT8163 kernel.
		if !mt8163() {
			fmt.Fprintln(os.Stderr, "panelprobe: this device is not an MT8163 board (/proc/device-tree/compatible names none); refusing to issue ioctls")
			return 1
		}
		if args[0] == "preset" || args[0] == "dcs" {
			// The presets and raw writes are ST7701S registers: refuse them on any other panel.
			if !st7701s() {
				fmt.Fprintln(os.Stderr, "panelprobe: this unit's panel is not an ST7701S (lcm= in /proc/cmdline); preset and dcs are only for it")
				return 1
			}
		}
	default:
		fmt.Fprintf(os.Stderr, "panelprobe: unknown command %q\n", args[0])
		return 2
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(debugfsDir, &st); err != nil || st.Type != debugfsMagic {
		// debugfs is not always mounted on TECHO5; mounting it changes nothing on the panel.
		if err := syscall.Mount("debugfs", debugfsDir, "debugfs", debugfsFlags, ""); err == nil {
			defer func() { _ = syscall.Unmount(debugfsDir, 0) }()
		}
	}
	f, err := os.Open(dev)
	if err != nil {
		fmt.Fprintf(os.Stderr, "panelprobe: %v (this kernel has no Panel Master)\n", err)
		return 1
	}
	defer f.Close()
	fd := f.Fd()
	switch args[0] {
	case "show":
		err = show(fd)
	case "clock":
		if len(args) != 2 {
			err = errors.New("clock takes continuous or lp")
		} else {
			err = setClock(fd, args[1])
		}
	case "preset":
		cmds, ok := presets[strings.Join(args[1:], "")]
		if len(args) != 2 || !ok {
			err = errors.New("preset takes hsd-c6 or hsd-bb-c0")
		} else {
			err = dcs(fd, cmds)
		}
	case "dcs":
		if len(args) < 2 {
			err = errors.New("dcs takes one or more CC:P1,P2 commands")
		} else {
			err = dcs(fd, args[1:])
		}
	default:
		err = fmt.Errorf("unknown command %q", args[0])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "panelprobe:", err)
		return 1
	}
	return 0
}
