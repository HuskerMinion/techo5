//go:build linux

// panelprobe reads, and on request changes, how an MT8163 Show's display controller drives its panel,
// through the vendor kernel's Panel Master interface (/sys/kernel/debug/fbconfig). It exists to find
// out what makes some Echo Show 5 1st gen panels (Innolux glass, st_inx and st_kd_inx) show a torn
// frame once a second (#494): try one setting at a time on a unit that shows it, and see whether the
// tear stops. Nothing it changes is saved: the bootloader sets the panel up again at the next boot.
//
//	panelprobe show            # read-only: the DSI settings in force now
//	panelprobe show diff-hsd   # read-only: the same, beside the HannStar (st_kd_hsd) panel's values,
//	                           # marking the ones that differ and naming the command that tries each
//	panelprobe clock continuous|lp
//	                           # the clock lane stays in high speed (continuous) or drops to low
//	                           # power between transfers (lp), live, until the next boot
//	panelprobe porch VFP VBP   # the vertical front and back porch in lines, live, until the next
//	                           # boot: porch 16 20 is what the HannStar panels run
//	panelprobe hporch HFP HBP  # the horizontal front and back porch in pixels, the same way, on the
//	                           # Show 5 1st gen: hporch 52 30 is what the HannStar panels run
//	panelprobe preset hsd-c6|hsd-bb-c0
//	                           # writes the registers the HannStar panels set and the Innolux ones
//	                           # do not, in their ST7701S page, until the next boot, reading them
//	                           # before and after to say whether each write took
//	panelprobe dcs CC:P1,P2 ...
//	                           # sends DCS writes as given (hex), in order, until the next boot
//	panelprobe watch [SECONDS [INTERVAL_MS]]
//	                           # read-only: reads the panel's DSI error count every INTERVAL_MS
//	                           # (default 5000, at least 1000) for SECONDS (default 60), and its power,
//	                           # address, display and signal mode and self-diagnostic at the start and
//	                           # end, printing each change; every read shows as a short flash
//
// Each porch value must lie in the range this controller's panels run. The vertical pair must add up
// to what it adds up to now, so the frame keeps its number of lines. The horizontal pair changes the
// length of a line (the HannStar panels run a longer one than the Innolux ones), so it is held to the
// refresh rate it works out to: between 60 Hz and 66 Hz, the span between what the two panels run.
// Panel Master has no way to set the sync widths (its VPW is the number of active lines, and its HPW
// write does not match its read in burst mode), so those are left alone.
//
// Panel Master answers only a 64-bit caller (the interface has no 32-bit ioctl entry), so this is
// built for arm64: GOARCH=arm64 go build ./cmd/panelprobe.
package main

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"runtime"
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

// cmdlinePath is the kernel command line; a variable so tests can replace it.
var cmdlinePath = "/proc/cmdline"

// lcmNames is whether the panel driver the bootloader names on the kernel command line (lcm=...)
// has s in its name.
func lcmNames(s string) bool {
	b, err := os.ReadFile(cmdlinePath)
	if err != nil {
		return false
	}
	for _, f := range strings.Fields(string(b)) {
		if strings.HasPrefix(f, "lcm=") && strings.Contains(f, s) {
			return true
		}
	}
	return false
}

// st7701s is whether the panel is an ST7701S.
func st7701s() bool { return lcmNames("st7701s") }

// checkersPanel is whether the panel is one of the Show 5 1st gen's (st7701s_wsvga_dsi_vdo_checkers_*),
// whose size and sync widths hporch's refresh rate is worked out from.
func checkersPanel() bool { return lcmNames("st7701s_wsvga_dsi_vdo_checkers") }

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
	setTime   = ioc(iocWrite, 53) // MIPI_SET_TIMING: one timing value, by type, written to the controller at once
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

	// LCM_GET_ESD (_IOWR('X', 46, unsigned int)) reads a register of the panel's driver chip: the kernel
	// stops the video stream, sends the read in command mode and starts the stream again
	// (fbconfig_get_esd_check_test). It fails with EFAULT when the panel sends nothing back.
	getESD = ioc(iocRead|iocWrite, 46)
)

// esdPara is the vendor kernel's struct ESD_PARA as a 64-bit caller lays it out: the register, a type
// the kernel ignores, how many bytes to copy back, and where to (24 bytes, the pointer at offset 16).
type esdPara struct {
	addr int32
	typ  int32
	n    int32
	buf  *byte
}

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

// regWrite is one one-byte register write.
type regWrite struct{ reg, val byte }

// preset is a set of one-byte register writes in one ST7701S Command2 page (0x10 is BK0, 0x11 BK1).
type preset struct {
	page   byte
	writes []regWrite
}

// presets are the experiments for #494: the registers the HannStar (st_kd_hsd) panels set and the
// Innolux ones do not, each sent in the ST7701S page it belongs to and ending back on page 0.
var presets = map[string]preset{
	// Command2 BK0: the HSD table's 0xC6 = 0x21, absent from both Innolux tables.
	"hsd-c6": {0x10, []regWrite{{0xC6, 0x21}}},
	// Command2 BK1: the HSD table's 0xBB = 0x00 and 0xC0 = 0x09 (the Innolux tables set 0xC0 = 0x80).
	"hsd-bb-c0": {0x11, []regWrite{{0xBB, 0x00}, {0xC0, 0x09}}},
}

// pageCmd selects an ST7701S command page; 0 is the normal one.
func pageCmd(page byte) string { return fmt.Sprintf("FF:77,01,00,00,%02X", page) }

// writeCmds are the preset's register writes alone, for a panel already on its page.
func (p preset) writeCmds() []string {
	var c []string
	for _, w := range p.writes {
		c = append(c, fmt.Sprintf("%02X:%02X", w.reg, w.val))
	}
	return c
}

// cmds is the whole preset as one batch: its page, the writes, and back to page 0.
func (p preset) cmds() []string {
	return append(append([]string{pageCmd(p.page)}, p.writeCmds()...), pageCmd(0))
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

// sendBatch sends the commands in order through Panel Master, as one batch. Everything is parsed and
// packed before anything is queued: the kernel keeps its queue between runs and empties it only when
// the batch is sent, so a half-queued batch would go out first the next time. If queueing fails partway,
// a return to page 0 is queued and the batch is sent, so nothing is left behind. Sending takes about
// three seconds: the kernel waits 2.5 s, stops the video stream, sends, and starts it again.
func sendBatch(fd uintptr, cmds []string, say bool) error {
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
		if say {
			fmt.Printf("queued %s\n", cmds[i])
		}
	}
	if err := ioctl(fd, ddicDone, nil); err != nil && qerr == nil {
		qerr = fmt.Errorf("sending: %w", err)
	}
	return qerr
}

// dcs sends the commands as one batch and says so.
func dcs(fd uintptr, cmds []string) error {
	if err := sendBatch(fd, cmds, true); err != nil {
		return err
	}
	fmt.Println("sent; the panel keeps it until the next boot")
	return nil
}

// readOnce sends one register read and returns the byte the kernel hands back. On this controller that
// byte is the panel's answer to the read before it, not to this one: a read of 0x0A after a read of 0x0F
// returns 0x0F's value, and a second read of 0x0A returns 0x0A's (measured on a checkers Show, #494).
func readOnce(fd uintptr, reg byte) (byte, error) {
	var b [4]byte
	p := esdPara{addr: int32(reg), n: 1, buf: &b[0]}
	err := ioctl(fd, getESD, unsafe.Pointer(&p))
	runtime.KeepAlive(&b)
	if err != nil {
		return 0, err
	}
	return b[0], nil
}

// readRegs reads the first byte of each register of the panel's driver chip, in the page the chip is
// on. The answers come one read late, so the reads are sent in order with the last one sent again at
// the end, and each register's value is what the read after it returned. A read that fails leaves its
// own register and the one before it unanswered.
func readRegs(fd uintptr, regs []byte) ([]byte, []error) {
	vals := make([]byte, len(regs))
	errs := make([]error, len(regs))
	if len(regs) == 0 {
		return vals, errs
	}
	seq := append(append([]byte{}, regs...), regs[len(regs)-1])
	var prevErr error
	for i, r := range seq {
		v, err := readOnce(fd, r)
		if i > 0 {
			switch {
			case prevErr != nil:
				errs[i-1] = prevErr
			case err != nil:
				errs[i-1] = err
			default:
				vals[i-1] = v
			}
		}
		prevErr = err
	}
	return vals, errs
}

// readReg reads one register, through readRegs.
func readReg(fd uintptr, reg byte) (byte, error) {
	v, e := readRegs(fd, []byte{reg})
	return v[0], e[0]
}

// powerMode is the standard DCS "get power mode" register, which every panel answers: the test read
// that tells whether this unit's panel can be read at all.
const powerMode = 0x0A

// verdict says, for one register write, whether it took, from the readings before and after it. Only
// a reading that changed to the written value proves a write; one that stayed elsewhere may also be a
// register the chip does not give back, which a unit cannot tell apart.
func verdict(w regWrite, before byte, berr error, after byte, aerr error) string {
	switch {
	case aerr != nil:
		return fmt.Sprintf("0x%02X: sent, NOT verified: the panel did not answer a read of it (%v)", w.reg, aerr)
	case after != w.val:
		return fmt.Sprintf("0x%02X: did NOT read back: wrote 0x%02X, reads 0x%02X (the write did not take, or this register does not give back what it holds)", w.reg, w.val, after)
	case berr != nil:
		return fmt.Sprintf("0x%02X: reads 0x%02X after the write (it could not be read before it)", w.reg, after)
	case before == w.val:
		return fmt.Sprintf("0x%02X: already read 0x%02X before the write, so the write changed nothing", w.reg, after)
	}
	return fmt.Sprintf("0x%02X: took: read 0x%02X before, 0x%02X now", w.reg, before, after)
}

// runPreset sends a preset and reads its registers back. With the panel answering reads, it goes to
// the preset's page, reads the registers, writes them, reads them again and returns to page 0, which
// it does whatever fails on the way. When the panel answers no read at all, it says read-back is not
// possible and sends the preset as one unverified batch. With the screen off it sends nothing.
func runPreset(fd uintptr, p preset) error {
	pm, err := readReg(fd, powerMode)
	if err != nil {
		fmt.Printf("read-back is not possible on this unit: the panel did not answer a test read of its power mode (%v), even with the video stream stopped for it; sending the writes unverified\n", err)
		return dcs(fd, p.cmds())
	}
	if pm == 0 {
		// A sleeping display is not read at all: the kernel returns its zeroed buffer as an answer
		// (fbconfig_get_esd_check_test skips the read when the path is slept), and it does not send
		// writes then either. A panel that is on has display-on and sleep-out set in its power mode.
		return errors.New("the panel's power mode reads 0x00, as it does while the screen is off: nothing was sent; turn the screen on and run it again")
	}
	fmt.Printf("the panel answers reads (power mode 0x%02X); reading each register before and after its write\n", pm)
	if err := sendBatch(fd, []string{pageCmd(p.page)}, false); err != nil {
		return err
	}
	type got struct {
		v   byte
		err error
	}
	read := func() []got {
		g := make([]got, len(p.writes))
		for i, w := range p.writes {
			g[i].v, g[i].err = readReg(fd, w.reg)
		}
		return g
	}
	before := read()
	werr := sendBatch(fd, p.writeCmds(), true)
	var after []got
	if werr == nil {
		after = read()
	}
	// Back to page 0 in every case; a failed write batch has already queued and sent that itself.
	zerr := sendBatch(fd, []string{pageCmd(0)}, false)
	if werr != nil {
		return werr
	}
	for i, w := range p.writes {
		fmt.Println(verdict(w, before[i].v, before[i].err, after[i].v, after[i].err))
	}
	if zerr != nil {
		return fmt.Errorf("returning to page 0: %w", zerr)
	}
	fmt.Println("sent; the panel keeps it until the next boot")
	return nil
}

// The MIPI_SETTING_TYPE values of the video timing, in the vendor kernel's numbering. Its "VPW" (16)
// is not a sync width: both the read and the write go to DSI_VACT_NL, the number of active lines, so
// it is shown under that name and never written.
const (
	tHPW  = 13
	tHFP  = 14
	tHBP  = 15
	tVACT = 16
	tVFP  = 17
	tVBP  = 18
)

// timings are the MIPI_SETTING_TYPE values worth showing. HPW reads 3 in burst and sync-event mode,
// where the controller's sync width register is 0 and the sync is counted into HBP.
var timings = []struct {
	name string
	typ  uint32
}{
	{"HS_PRPR", 0}, {"HS_ZERO", 1}, {"HS_TRAIL", 2}, {"CLK_ZERO", 7}, {"CLK_TRAIL", 8},
	{"CLK_HS_PRPR", 10}, {"CLK_HS_POST", 11}, {"CLK_HS_EXIT", 12}, {"LPX", 19},
	{"HPW", tHPW}, {"HFP", tHFP}, {"HBP", tHBP}, {"active lines", tVACT}, {"VFP", tVFP}, {"VBP", tVBP},
}

// hsd is what a HannStar (st_kd_hsd) Show 5 1st gen runs, as panelprobe show read it on one
// (2026-12-11, v1.6.73). The vendor kernel's table for the panel (lcm_get_st_kd_hsd_params in
// st7701s_wsvga_dsi_vdo_checkers.c) agrees except on HFP: it says horizontal porches 20 and 30, and
// the unit reads 52 and 30, because the kernel rewrites HFP for panels with clk_lp_per_line_enable
// (see perLineHFP).
var hsd = map[string]uint64{
	"clock lane": 0, "DSI clock MHz": 212, "lanes": 2, "TE": 1, "spread spectrum": 0,
	"HS_PRPR": 4, "HS_ZERO": 8, "HS_TRAIL": 4, "CLK_ZERO": 21, "CLK_TRAIL": 6,
	"CLK_HS_PRPR": 3, "CLK_HS_POST": 23, "CLK_HS_EXIT": 8, "LPX": 4,
	"HPW": 3, "HFP": 52, "HBP": 30, "active lines": 960, "VFP": 16, "VBP": 20,
}

// hsdTry names, for a value that differs from the HannStar panel's, the command that tries its value;
// hsdOrder is the order to try them in.
var hsdTry = map[string]string{
	"clock lane": "panelprobe clock continuous",
	"VFP":        "panelprobe porch 16 20", "VBP": "panelprobe porch 16 20",
	"HFP": "panelprobe hporch 52 30", "HBP": "panelprobe hporch 52 30",
}

var hsdOrder = []string{"panelprobe clock continuous", "panelprobe porch 16 20", "panelprobe hporch 52 30"}

// The Show 5 1st gen panels' width and the sync widths their tables give the controller, which Panel
// Master does not report (st7701s_wsvga_dsi_vdo_checkers.c: FRAME_WIDTH 480, FRAME_HEIGHT 960,
// horizontal_sync_active and vertical_sync_active 6 for st_inx and st_kd_hsd).
const (
	panelWidth  = 480
	panelHeight = 960
	hSync       = 6
	vSync       = 6
)

func align4(v uint64) uint64 { return (v + 3) &^ 3 }

// refresh works out the refresh rate in Hz the way the controller times a frame in burst mode: a line
// is the back porch (with the sync counted in), the front porch and the pixels as byte counts, plus 32
// bytes of packet overhead (DSI_Config_VDO_Timing and the burst-mode total in
// DSI_PHY_CLK_LP_PerLine_config, ddp_dsi.c), sent at twice the DSI clock on each lane. It gives 65.3 Hz
// for the Innolux settings and 61.6 Hz for the HannStar ones. 0 means it cannot be worked out.
func refresh(mhz, lanes, vfp, vbp, hfp, hbp uint64) float64 {
	if hfp < 4 || mhz == 0 || lanes == 0 {
		return 0
	}
	line := align4((hbp+hSync)*3-10) + align4(hfp*3-12) + panelWidth*3 + 32
	lines := vSync + vbp + panelHeight + vfp
	return float64(mhz) * 2e6 * float64(lanes) / 8 / float64(line*lines)
}

// The refresh rates hporch stays between: the panel's nominal 60 Hz, and just above the 65.3 Hz the
// Innolux panels run, the fastest any of them is driven.
const (
	minHz = 60.0
	maxHz = 66.0
)

// perLineHFP is the HFP the vendor kernel sets for a panel whose table has clk_lp_per_line_enable (the
// HannStar ones), in place of the table's own: room for the clock lane to drop to low power and come
// back on every line, (CLK_HS_EXIT + LPX + CLK_HS_PRPR + CLK_ZERO + CLK_HS_POST + CLK_TRAIL) x lanes
// + 16 bytes (DSI_PHY_CLK_LP_PerLine_config, called once from ddp_dsi_config), given here in pixels as
// Panel Master reads it back. It is set when the display is configured, not by the clock mode:
// MIPI_SET_CC (clock continuous|lp) flips one bit and leaves HFP alone.
func perLineHFP(v map[string]uint64) uint64 {
	b := (v["CLK_HS_EXIT"]+v["LPX"]+v["CLK_HS_PRPR"]+v["CLK_ZERO"]+v["CLK_HS_POST"]+v["CLK_TRAIL"])*v["lanes"] + 16
	return (b + 12) / 3
}

// ioctl is the system call; a variable so tests can stand in for the kernel.
var ioctl = func(fd uintptr, req uintptr, arg unsafe.Pointer) error {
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

// setTiming writes one MIPI timing value to the controller. The kernel refuses with EFAULT while the
// screen is off.
func setTiming(fd uintptr, typ, v uint32) error {
	t := [2]uint32{typ, v}
	return ioctl(fd, setTime, unsafe.Pointer(&t[0]))
}

// reading is one value Panel Master gave, or why it did not.
type reading struct {
	name string
	val  uint64
	err  error
}

// text is the value as shown: the clock lane in words (short for the comparison), the rest as numbers.
func (r reading) text(short bool) string {
	if r.err != nil {
		return r.err.Error()
	}
	if r.name != "clock lane" {
		return strconv.FormatUint(r.val, 10)
	}
	switch {
	case r.val != 0 && short:
		return "low power"
	case r.val != 0:
		return "low power between transfers (not continuous)"
	case short:
		return "continuous"
	}
	return "continuous (stays in high speed)"
}

// readAll reads everything Panel Master tells, in the order shown.
func readAll(fd uintptr) ([]reading, error) {
	cklp, err := word(fd, getCC)
	if err != nil {
		return nil, fmt.Errorf("reading the clock mode: %w", err)
	}
	rs := []reading{{name: "clock lane", val: cklp}}
	for _, q := range []struct {
		name string
		req  uintptr
	}{{"DSI clock MHz", getClk}, {"lanes", getLanes}, {"TE", getTE}, {"spread spectrum", getSSC}} {
		v, err := word(fd, q.req)
		rs = append(rs, reading{q.name, v, err})
	}
	for _, t := range timings {
		v, err := timing(fd, t.typ)
		rs = append(rs, reading{t.name, uint64(v), err})
	}
	return rs, nil
}

func show(fd uintptr) error {
	rs, err := readAll(fd)
	if err != nil {
		return err
	}
	for _, r := range rs {
		fmt.Printf("%s: %s\n", r.name, r.text(false))
	}
	return nil
}

// rateOf is the refresh rate a set of values works out to.
func rateOf(v map[string]uint64) float64 {
	if v["active lines"] != panelHeight {
		return 0
	}
	return refresh(v["DSI clock MHz"], v["lanes"], v["VFP"], v["VBP"], v["HFP"], v["HBP"])
}

// showDiff prints every value beside the HannStar panel's, marks the ones that differ, and names the
// commands that try the HannStar value of each, in the order to try them, one at a time.
func showDiff(fd uintptr) error {
	rs, err := readAll(fd)
	if err != nil {
		return err
	}
	fmt.Printf("%-16s %-12s %s\n", "value", "this unit", "HannStar (st_kd_hsd)")
	var differ, fixed []string
	try := map[string]bool{}
	mine := map[string]uint64{}
	complete := true
	for _, r := range rs {
		mine[r.name] = r.val
		complete = complete && r.err == nil
		ref, mark := "-", ""
		if want, ok := hsd[r.name]; ok {
			ref = reading{name: r.name, val: want}.text(true)
			if r.err == nil && r.val != want {
				mark = "   differs"
				differ = append(differ, r.name)
				if c, ok := hsdTry[r.name]; ok {
					try[c] = true
				} else {
					fixed = append(fixed, r.name)
				}
			}
		}
		fmt.Printf("%-16s %-12s %s%s\n", r.name, r.text(true), ref, mark)
	}
	fmt.Println("HannStar values are as panelprobe show read them on a HannStar unit")
	if hz := rateOf(mine); complete && hz > 0 {
		fmt.Printf("refresh rate these work out to: %.1f Hz here, %.1f Hz on the HannStar unit\n", hz, rateOf(hsd))
	}
	if len(differ) == 0 {
		fmt.Println("nothing differs from the HannStar panel's values")
		return nil
	}
	fmt.Printf("differs from the HannStar panel's: %s\n", strings.Join(differ, ", "))
	for _, c := range hsdOrder {
		if try[c] {
			fmt.Printf("to try the HannStar value: %s\n", c)
		}
	}
	if len(fixed) > 0 {
		fmt.Printf("no command changes: %s\n", strings.Join(fixed, ", "))
	}
	if complete && mine["HFP"] != hsd["HFP"] {
		fmt.Printf("about HFP: the HannStar's %d is not its table's 20. The kernel sets it for panels that drop the clock lane to low power on every line, from the lane timings; with this unit's it comes to %d. clock continuous does not change HFP; only hporch does\n",
			hsd["HFP"], perLineHFP(mine))
	}
	return nil
}

// porchKind is a pair of porches that share a frame dimension: the vertical ones in lines or the
// horizontal ones in pixels. min and max bound each value: the vertical tables for this controller
// use 6 to 20 (st7701s_wsvga_dsi_vdo_checkers.c), widened to what a sum of 36 allows; the horizontal
// ones use 12 to 50, and a HannStar unit runs an HFP of 52.
type porchKind struct {
	cmd, front, back string
	tFront, tBack    uint32
	min, max         int
	// horizontal: the pair sets the length of a line, so it is held to a refresh rate and not to a
	// fixed sum; and the controller counts it in 4-byte steps, where an odd back porch can read back
	// one pixel larger than written, so both values must be even.
	horizontal bool
}

var (
	vertical   = porchKind{"porch", "VFP", "VBP", tVFP, tVBP, 6, 30, false}
	horizontal = porchKind{"hporch", "HFP", "HBP", tHFP, tHBP, 12, 52, true}
)

// parsePorch reads the two porch values: plain decimal numbers, nothing else.
func parsePorch(k porchKind, args []string) (front, back int, err error) {
	if len(args) != 2 {
		return 0, 0, fmt.Errorf("%s takes two numbers: %s %s", k.cmd, k.front, k.back)
	}
	var v [2]int
	for i, a := range args {
		if a == "" || len(a) > 4 || strings.Trim(a, "0123456789") != "" {
			return 0, 0, fmt.Errorf("%q is not a plain number", a)
		}
		v[i], _ = strconv.Atoi(a)
	}
	return v[0], v[1], nil
}

// checkRange refuses values outside the pair's range, and odd horizontal ones.
func checkRange(k porchKind, front, back int) error {
	for _, v := range []int{front, back} {
		if v < k.min || v > k.max {
			return fmt.Errorf("%d is outside %d to %d, the range allowed for %s and %s", v, k.min, k.max, k.front, k.back)
		}
		if k.horizontal && v%2 != 0 {
			return fmt.Errorf("%d is odd: %s and %s take even numbers", v, k.front, k.back)
		}
	}
	return nil
}

// checkSum refuses a vertical pair that would change the number of lines in a frame: the two must add
// up to what they add up to now, so only the picture's place in the frame moves.
func checkSum(k porchKind, front, back, curFront, curBack int) error {
	if front+back != curFront+curBack {
		return fmt.Errorf("%s + %s must stay %d as it is now (%d + %d), so the refresh rate does not change; %d + %d is %d",
			k.front, k.back, curFront+curBack, curFront, curBack, front, back, front+back)
	}
	return nil
}

// checkRate refuses a horizontal pair whose line length would take the refresh rate outside minHz to
// maxHz, working the rate out from what the controller runs now. It returns the rate as it is with
// the pair from before and as it will be.
func checkRate(fd uintptr, k porchKind, front, back int, curFront, curBack uint32) (was, hz float64, err error) {
	v := map[string]uint64{"HFP": uint64(curFront), "HBP": uint64(curBack)}
	for name, req := range map[string]uintptr{"DSI clock MHz": getClk, "lanes": getLanes} {
		w, err := word(fd, req)
		if err != nil {
			return 0, 0, fmt.Errorf("reading %s: %w", name, err)
		}
		v[name] = w
	}
	for name, typ := range map[string]uint32{"active lines": tVACT, "VFP": tVFP, "VBP": tVBP} {
		w, err := timing(fd, typ)
		if err != nil {
			return 0, 0, fmt.Errorf("reading %s: %w", name, err)
		}
		v[name] = uint64(w)
	}
	if v["active lines"] != panelHeight {
		return 0, 0, fmt.Errorf("this panel has %d lines, not the %d of the Show 5 1st gen panels the refresh rate is worked out for", v["active lines"], panelHeight)
	}
	was = rateOf(v)
	v["HFP"], v["HBP"] = uint64(front), uint64(back)
	hz = rateOf(v)
	if hz < minHz || hz > maxHz {
		return was, hz, fmt.Errorf("%s %d and %s %d work out to a refresh rate of about %.1f Hz (it is about %.1f Hz now), outside %.0f to %.0f Hz", k.front, front, k.back, back, hz, was, minHz, maxHz)
	}
	return was, hz, nil
}

// setPorch sets a pair of porches live and reads them back. If either write fails or does not read
// back as written, the values from before are written again, and the error says whether that worked.
func setPorch(fd uintptr, k porchKind, args []string) error {
	front, back, err := parsePorch(k, args)
	if err != nil {
		return err
	}
	curF, err := timing(fd, k.tFront)
	if err != nil {
		return fmt.Errorf("reading %s: %w", k.front, err)
	}
	curB, err := timing(fd, k.tBack)
	if err != nil {
		return fmt.Errorf("reading %s: %w", k.back, err)
	}
	if err := checkRange(k, front, back); err != nil {
		return err
	}
	note := ""
	if k.horizontal {
		was, hz, err := checkRate(fd, k, front, back, curF, curB)
		if err != nil {
			return err
		}
		note = fmt.Sprintf("; the refresh rate works out to about %.1f Hz, from about %.1f Hz", hz, was)
	} else if err := checkSum(k, front, back, int(curF), int(curB)); err != nil {
		return err
	}
	if uint32(front) == curF && uint32(back) == curB {
		fmt.Printf("%s %d and %s %d are what the panel runs already; nothing changed\n", k.front, front, k.back, back)
		return show(fd)
	}
	// restore puts the pair from before back if it is not there, and says, from a fresh read, how
	// that went: a write can fail here too (the kernel refuses them while the screen is off).
	restore := func() string {
		asBefore := func() (f, b uint32, ok bool) {
			f, e1 := timing(fd, k.tFront)
			b, e2 := timing(fd, k.tBack)
			return f, b, e1 == nil && e2 == nil && f == curF && b == curB
		}
		if _, _, ok := asBefore(); ok {
			return "nothing changed"
		}
		e1 := setTiming(fd, k.tFront, curF)
		e2 := setTiming(fd, k.tBack, curB)
		f, b, ok := asBefore()
		if ok && e1 == nil && e2 == nil {
			return fmt.Sprintf("%s %d and %s %d were written back", k.front, curF, k.back, curB)
		}
		return fmt.Sprintf("NOT restored: %s reads %d and %s reads %d, where they were %d and %d; a reboot puts the boot values back",
			k.front, f, k.back, b, curF, curB)
	}
	for _, w := range []struct {
		name string
		typ  uint32
		v    int
	}{{k.front, k.tFront, front}, {k.back, k.tBack, back}} {
		if err := setTiming(fd, w.typ, uint32(w.v)); err != nil {
			if errors.Is(err, syscall.EFAULT) {
				return fmt.Errorf("setting %s: the kernel refused it, as it does while the screen is off; %s", w.name, restore())
			}
			return fmt.Errorf("setting %s: %w; %s", w.name, err, restore())
		}
	}
	gotF, errF := timing(fd, k.tFront)
	gotB, errB := timing(fd, k.tBack)
	if errF != nil || errB != nil || gotF != uint32(front) || gotB != uint32(back) {
		return fmt.Errorf("did not take: %s reads %d and %s reads %d after writing %d and %d; %s",
			k.front, gotF, k.back, gotB, front, back, restore())
	}
	fmt.Printf("%s %d -> %d and %s %d -> %d, read back from the controller%s; kept until the next boot\n",
		k.front, curF, front, k.back, curB, back, note)
	return show(fd)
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

// ignoreSignals keeps a change from ending between its writes, or between a page select and the
// return to page 0: Ctrl-C and a closed terminal are ignored, and so is a closed output (run over ssh
// without a terminal, a dropped connection makes the next line printed raise SIGPIPE, which ends a Go
// program writing to its standard output). With it ignored the lines are lost and the run completes.
func ignoreSignals() {
	signal.Ignore(syscall.SIGINT, syscall.SIGHUP, syscall.SIGPIPE)
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: panelprobe show [diff-hsd] | clock continuous|lp | porch VFP VBP | hporch HFP HBP | preset hsd-c6|hsd-bb-c0 | dcs CC:P1,P2 ... | watch [SECONDS [INTERVAL_MS]]")
		return 2
	}
	switch args[0] {
	case "show", "clock", "porch", "hporch", "preset", "dcs", "watch":
		// Panel Master ioctl numbers are specific to the vendor MT8163 kernel.
		if !mt8163() {
			fmt.Fprintln(os.Stderr, "panelprobe: this device is not an MT8163 board (/proc/device-tree/compatible names none); refusing to issue ioctls")
			return 1
		}
		if args[0] != "show" && args[0] != "clock" && args[0] != "watch" {
			// The presets and raw writes are ST7701S registers, and the porch ranges come from its
			// panel tables: refuse them on any other panel.
			if !st7701s() {
				fmt.Fprintln(os.Stderr, "panelprobe: this unit's panel is not an ST7701S (lcm= in /proc/cmdline); porch, hporch, preset and dcs are only for it")
				return 1
			}
		}
		if args[0] == "hporch" && !checkersPanel() {
			fmt.Fprintln(os.Stderr, "panelprobe: hporch is only for the Echo Show 5 1st gen's panels (lcm= in /proc/cmdline)")
			return 1
		}
		// Refuse what can be refused before the kernel is asked anything.
		if args[0] == "show" && (len(args) > 2 || len(args) == 2 && args[1] != "diff-hsd") {
			fmt.Fprintln(os.Stderr, "panelprobe: show takes nothing or diff-hsd")
			return 2
		}
		if args[0] == "watch" {
			if _, _, err := parseWatch(args[1:]); err != nil {
				fmt.Fprintln(os.Stderr, "panelprobe:", err)
				return 2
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
	if args[0] != "show" && args[0] != "watch" {
		ignoreSignals()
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
		if len(args) == 2 {
			err = showDiff(fd)
		} else {
			err = show(fd)
		}
	case "porch":
		err = setPorch(fd, vertical, args[1:])
	case "hporch":
		err = setPorch(fd, horizontal, args[1:])
	case "clock":
		if len(args) != 2 {
			err = errors.New("clock takes continuous or lp")
		} else {
			err = setClock(fd, args[1])
		}
	case "preset":
		p, ok := presets[strings.Join(args[1:], "")]
		if len(args) != 2 || !ok {
			err = errors.New("preset takes hsd-c6 or hsd-bb-c0")
		} else {
			err = runPreset(fd, p)
		}
	case "watch":
		secs, ms, _ := parseWatch(args[1:])
		err = watch(fd, secs, ms)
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
