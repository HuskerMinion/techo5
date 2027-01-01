//go:build linux

package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unsafe"
)

// fakeKernel stands in for the vendor kernel's Panel Master: it keeps the controller's timing
// registers the way PanelMaster_DSI_set_timing and PanelMaster_get_dsi_timing do in burst mode with a
// sync width of 6 (the horizontal porches as byte counts in 4-byte steps), queues driver chip records
// until DONE, and keeps the ST7701S's registers by page.
type fakeKernel struct {
	t          *testing.T
	cklp       uint32
	vfp, vbp   uint32
	hfpWC      uint32
	hbpWC      uint32
	screenOff  bool            // MIPI_SET_TIMING answers EFAULT
	offAfter   int             // the screen goes off after this many timing writes (0 = stays on)
	asleep     bool            // the display path is slept: reads answer nothing but zeros, without an error
	stuck      map[uint32]bool // timing types whose writes do nothing
	mute       bool            // the panel answers no read
	muteAbove  byte            // or none of a register at or above this (0 = answers all)
	answer     byte            // the panel's answer to the last read, which the next read returns
	deaf       map[byte]bool   // registers whose writes do nothing
	page       byte
	regs       map[[2]byte]byte
	queue      []record
	sets       [][2]uint32 // every MIPI_SET_TIMING, in order
	sent       [][]string  // every batch sent, as page:reg=value steps
	readsOn    []byte      // the page each register read was made on
	failQueue  int         // the n-th DRIVER_IC_CONFIG fails (1-based; 0 = none)
	queueCalls int
}

// innolux is a fake of an Innolux unit as its show read in #494: VFP 20, VBP 16, HFP 30, HBP 20.
func innolux(t *testing.T) *fakeKernel {
	k := &fakeKernel{t: t, cklp: 1, vfp: 20, vbp: 16, regs: map[[2]byte]byte{{0x11, 0xC0}: 0x80}}
	k.hfpWC, k.hbpWC = a4(30*3-12), a4((20+6)*3-10)
	orig := ioctl
	ioctl = k.ioctl
	t.Cleanup(func() { ioctl = orig })
	return k
}

func a4(v uint32) uint32 { return uint32(align4(uint64(v))) }

// laneTimings are the lane timings both the Innolux and the HannStar unit read (#494), by type.
var laneTimings = map[uint32]uint32{0: 4, 1: 8, 2: 4, 7: 21, 8: 6, 10: 3, 11: 23, 12: 8, 19: 4}

func (k *fakeKernel) get(typ uint32) uint32 {
	switch typ {
	case tHPW:
		return (0 + 10) / 3
	case tHFP:
		return (k.hfpWC + 12) / 3
	case tHBP:
		return (k.hbpWC+10)/3 - 6
	case tVACT:
		return 960
	case tVFP:
		return k.vfp
	case tVBP:
		return k.vbp
	}
	v, ok := laneTimings[typ]
	if !ok {
		k.t.Errorf("read of timing type %d", typ)
	}
	return v
}

func (k *fakeKernel) ioctl(_ uintptr, req uintptr, arg unsafe.Pointer) error {
	switch req {
	case getCC:
		*(*uint64)(arg) = uint64(k.cklp)
	case getClk:
		*(*uint64)(arg) = 212
	case getLanes:
		*(*uint64)(arg) = 2
	case getTE:
		*(*uint64)(arg) = 1
	case getSSC:
		*(*uint64)(arg) = 0
	case setCC:
		k.cklp = *(*uint32)(arg)
	case getTiming:
		v := (*[2]uint32)(arg)
		v[1] = k.get(v[0])
	case setTime:
		v := *(*[2]uint32)(arg)
		if k.screenOff {
			return syscall.EFAULT
		}
		k.sets = append(k.sets, v)
		if len(k.sets) == k.offAfter {
			k.screenOff = true
		}
		if k.stuck[v[0]] {
			return nil
		}
		switch v[0] {
		case tVFP:
			k.vfp = v[1]
		case tVBP:
			k.vbp = v[1]
		case tHFP:
			k.hfpWC = a4(v[1]*3 - 12)
		case tHBP:
			k.hbpWC = a4((v[1]+6)*3 - 10)
		default:
			k.t.Errorf("MIPI_SET_TIMING of type %d: only the porches may be written", v[0])
		}
	case ddicConfig:
		k.queueCalls++
		if k.queueCalls == k.failQueue {
			return syscall.EFAULT
		}
		k.queue = append(k.queue, *(*record)(arg))
	case ddicDone:
		var steps []string
		for _, r := range k.queue {
			cmd, params := unpack(k.t, r)
			if cmd == 0xFF {
				k.page = params[4]
				steps = append(steps, "page "+hex(k.page))
				continue
			}
			steps = append(steps, hex(k.page)+":"+hex(cmd)+"="+hex(params[0]))
			if !k.deaf[cmd] {
				k.regs[[2]byte{k.page, cmd}] = params[0]
			}
		}
		k.sent = append(k.sent, steps)
		k.queue = nil
	case getESD:
		p := (*esdPara)(arg)
		reg := byte(p.addr)
		if k.mute || k.muteAbove != 0 && reg >= k.muteAbove {
			return syscall.EFAULT
		}
		if k.asleep {
			return nil
		}
		k.readsOn = append(k.readsOn, k.page)
		if p.n != 1 {
			k.t.Errorf("read of %d bytes, want 1", p.n)
		}
		// As on the real controller, a read returns the answer to the read before it.
		*p.buf = k.answer
		if reg == powerMode {
			k.answer = 0x9C
		} else {
			k.answer = k.regs[[2]byte{k.page, reg}]
		}
	default:
		k.t.Errorf("unexpected ioctl %#x", req)
	}
	return nil
}

func hex(b byte) string { return fmt.Sprintf("%02X", b) }

// unpack undoes packet: the command and parameters of one queued record.
func unpack(t *testing.T, r record) (byte, []byte) {
	w := r.ins[:r.n]
	switch w[0] & 0xFFFF {
	case 0x0500:
		return byte(w[0] >> 16), nil
	case 0x1500:
		return byte(w[0] >> 16), []byte{byte(w[0] >> 24)}
	case 0x3902:
		n := int(w[0] >> 16)
		var b []byte
		for i := 0; i < n; i++ {
			b = append(b, byte(w[1+i/4]>>(8*(i%4))))
		}
		return b[0], b[1:]
	}
	t.Fatalf("record %#x is no DSI write", w)
	return 0, nil
}

// output runs f and returns what it printed.
func output(t *testing.T, f func() error) (string, error) {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	ferr := f()
	os.Stdout = orig
	w.Close()
	b, _ := io.ReadAll(r)
	return string(b), ferr
}

// The structs handed to the kernel are laid out as its 64-bit side reads them: struct ESD_PARA is 24
// bytes with the buffer pointer at 16, struct CONFIG_RECORD 148, struct MIPI_TIMING two words; and the
// ioctl numbers are the kernel's _IOW('X', 53), _IOWR('X', 46) and _IOR('X', 73) of an unsigned int.
func TestLayoutsAndNumbersMatchTheKernel(t *testing.T) {
	var e esdPara
	if unsafe.Sizeof(e) != 24 || unsafe.Offsetof(e.addr) != 0 || unsafe.Offsetof(e.typ) != 4 ||
		unsafe.Offsetof(e.n) != 8 || unsafe.Offsetof(e.buf) != 16 {
		t.Errorf("esdPara is %d bytes with n at %d and buf at %d", unsafe.Sizeof(e), unsafe.Offsetof(e.n), unsafe.Offsetof(e.buf))
	}
	if unsafe.Sizeof(record{}) != 148 {
		t.Errorf("record is %d bytes, want 148", unsafe.Sizeof(record{}))
	}
	for name, c := range map[string][2]uintptr{
		"MIPI_SET_TIMING":       {setTime, 0x40045835},
		"LCM_GET_ESD":           {getESD, 0xC004582E},
		"LCM_GET_DSI_TIMING":    {getTiming, 0x80045849},
		"MIPI_SET_CC":           {setCC, 0x40045837},
		"DRIVER_IC_CONFIG":      {ddicConfig, 0x8004582F},
		"DRIVER_IC_CONFIG_DONE": {ddicDone, 0x5800},
	} {
		if c[0] != c[1] {
			t.Errorf("%s = %#x, want %#x", name, c[0], c[1])
		}
	}
}

// porch 16 20 on the Innolux unit writes VFP and VBP, nothing else, and reads them back.
func TestPorchSetsTheHannStarValues(t *testing.T) {
	k := innolux(t)
	out, err := output(t, func() error { return setPorch(0, vertical, []string{"16", "20"}) })
	if err != nil {
		t.Fatal(err)
	}
	if k.vfp != 16 || k.vbp != 20 || len(k.sets) != 2 {
		t.Errorf("VFP %d VBP %d after %v", k.vfp, k.vbp, k.sets)
	}
	for _, want := range []string{"VFP 20 -> 16 and VBP 16 -> 20, read back", "until the next boot", "\nVFP: 16\n", "\nVBP: 20\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// hporch 52 30 does the same for the horizontal porches, through the kernel's byte rounding, though
// the pair adds up to more than the Innolux one: the line gets longer, as the HannStar unit's is.
func TestHporchSetsTheHannStarValues(t *testing.T) {
	k := innolux(t)
	out, err := output(t, func() error { return setPorch(0, horizontal, []string{"52", "30"}) })
	if err != nil {
		t.Fatal(err)
	}
	if k.get(tHFP) != 52 || k.get(tHBP) != 30 || k.vfp != 20 || k.vbp != 16 {
		t.Errorf("HFP %d HBP %d VFP %d VBP %d", k.get(tHFP), k.get(tHBP), k.vfp, k.vbp)
	}
	if !strings.Contains(out, "HFP 30 -> 52 and HBP 20 -> 30, read back from the controller; the refresh rate works out to about 61.6 Hz, from about 65.3 Hz; kept") {
		t.Errorf("output:\n%s", out)
	}
}

// The refresh rate is worked out as the controller times a frame: 65.3 Hz for the Innolux settings,
// 61.6 Hz for the HannStar unit's, and the kernel's per-line HFP for the lane timings both read is the
// 52 the HannStar unit shows.
func TestRefreshAndPerLineHFP(t *testing.T) {
	for _, tc := range []struct {
		vfp, vbp, hfp, hbp uint64
		want               string
	}{{20, 16, 30, 20, "65.3"}, {16, 20, 52, 30, "61.6"}, {20, 16, 20, 20, "66.6"}, {20, 16, 52, 50, "59.6"}} {
		if got := fmt.Sprintf("%.1f", refresh(212, 2, tc.vfp, tc.vbp, tc.hfp, tc.hbp)); got != tc.want {
			t.Errorf("refresh with HFP %d HBP %d = %s Hz, want %s", tc.hfp, tc.hbp, got, tc.want)
		}
	}
	if hz := refresh(212, 2, 20, 16, 2, 20); hz != 0 {
		t.Errorf("an HFP below 4 works out to %v Hz, want 0", hz)
	}
	if got := perLineHFP(hsd); got != 52 {
		t.Errorf("perLineHFP = %d, want 52", got)
	}
	if hz := rateOf(hsd); hz < minHz || hz > maxHz {
		t.Errorf("the HannStar unit's own values work out to %.1f Hz, outside the allowed range", hz)
	}
}

// Every even horizontal value in range reads back as written, so the read-back check is exact.
func TestEvenHorizontalValuesReadBackExactly(t *testing.T) {
	k := innolux(t)
	for v := uint32(horizontal.min); v <= uint32(horizontal.max); v += 2 {
		k.hfpWC, k.hbpWC = a4(v*3-12), a4((v+6)*3-10)
		if k.get(tHFP) != v || k.get(tHBP) != v {
			t.Errorf("%d reads back as HFP %d, HBP %d", v, k.get(tHFP), k.get(tHBP))
		}
	}
}

// Values out of range, odd horizontal ones, anything that is not a plain number, a vertical pair that
// would change the frame's number of lines and a horizontal pair that would take the refresh rate
// outside 60 to 66 Hz are refused before the kernel is asked to write anything.
func TestPorchRefusesUnsafeValues(t *testing.T) {
	for _, tc := range []struct {
		kind porchKind
		args []string
		want string
	}{
		{vertical, []string{"16"}, "two numbers"},
		{vertical, []string{"16", "20", "6"}, "two numbers"},
		{vertical, []string{"16", "0x14"}, "not a plain number"},
		{vertical, []string{"-16", "52"}, "not a plain number"},
		{vertical, []string{"+16", "20"}, "not a plain number"},
		{vertical, []string{"", "20"}, "not a plain number"},
		{vertical, []string{"16", "99999999999999999999"}, "not a plain number"},
		{vertical, []string{"5", "31"}, "outside 6 to 30"},
		{vertical, []string{"31", "5"}, "outside 6 to 30"},
		{vertical, []string{"0", "36"}, "outside 6 to 30"},
		{vertical, []string{"16", "21"}, "must stay 36"},
		{vertical, []string{"16", "16"}, "must stay 36"},
		{vertical, []string{"20", "20"}, "must stay 36"},
		{horizontal, []string{"10", "40"}, "outside 12 to 52"},
		{horizontal, []string{"20", "54"}, "outside 12 to 52"},
		{horizontal, []string{"21", "29"}, "odd"},
		{horizontal, []string{"20", "20"}, "about 66.6 Hz (it is about 65.3 Hz now), outside 60 to 66 Hz"},
		{horizontal, []string{"12", "12"}, "outside 60 to 66 Hz"},
		{horizontal, []string{"52", "50"}, "about 59.6 Hz (it is about 65.3 Hz now), outside 60 to 66 Hz"},
		{horizontal, []string{"52", "52"}, "outside 60 to 66 Hz"},
	} {
		k := innolux(t)
		_, err := output(t, func() error { return setPorch(0, tc.kind, tc.args) })
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s %v: %v, want an error with %q", tc.kind.cmd, tc.args, err, tc.want)
		}
		if len(k.sets) != 0 {
			t.Errorf("%s %v wrote %v", tc.kind.cmd, tc.args, k.sets)
		}
	}
}

// The values the panel runs already are not written again.
func TestPorchLeavesTheSameValuesAlone(t *testing.T) {
	k := innolux(t)
	out, err := output(t, func() error { return setPorch(0, vertical, []string{"20", "16"}) })
	if err != nil || len(k.sets) != 0 || !strings.Contains(out, "nothing changed") {
		t.Errorf("err %v, writes %v, output:\n%s", err, k.sets, out)
	}
}

// With the screen off the kernel refuses, and the tool says why.
func TestPorchWithTheScreenOff(t *testing.T) {
	k := innolux(t)
	k.screenOff = true
	_, err := output(t, func() error { return setPorch(0, vertical, []string{"16", "20"}) })
	if err == nil || !strings.Contains(err.Error(), "screen is off; nothing changed") {
		t.Errorf("err = %v", err)
	}
}

// The screen going off between the two writes leaves a mixed pair the kernel will not let be put
// back: the error says so plainly, with what the controller holds and that a reboot undoes it.
func TestPorchSaysWhenItCouldNotRestore(t *testing.T) {
	k := innolux(t)
	k.offAfter = 1
	_, err := output(t, func() error { return setPorch(0, vertical, []string{"16", "20"}) })
	if err == nil || !strings.Contains(err.Error(), "setting VBP: the kernel refused it") ||
		!strings.Contains(err.Error(), "NOT restored: VFP reads 16 and VBP reads 16, where they were 20 and 16; a reboot puts the boot values back") {
		t.Errorf("err = %v", err)
	}
	if strings.Contains(err.Error(), "nothing changed") || strings.Contains(err.Error(), "written back") {
		t.Errorf("err claims a restore that did not happen: %v", err)
	}
}

// A write that does not read back as written is an error, and the values from before are written
// back, so a half-applied pair never stays.
func TestPorchPutsBackAHalfAppliedPair(t *testing.T) {
	k := innolux(t)
	k.stuck = map[uint32]bool{tVBP: true}
	_, err := output(t, func() error { return setPorch(0, vertical, []string{"16", "20"}) })
	if err == nil || !strings.Contains(err.Error(), "did not take") || !strings.Contains(err.Error(), "VFP 20 and VBP 16 were written back") {
		t.Errorf("err = %v", err)
	}
	if k.vfp != 20 || k.vbp != 16 {
		t.Errorf("left at VFP %d VBP %d, want 20 and 16 as before", k.vfp, k.vbp)
	}
}

// A preset on a panel that answers reads: page, read, write, read, page 0, and a verdict for each
// register from what it read before and after.
func TestPresetReadsBack(t *testing.T) {
	k := innolux(t)
	out, err := output(t, func() error { return runPreset(0, presets["hsd-bb-c0"]) })
	if err != nil {
		t.Fatal(err)
	}
	if k.page != 0 || k.regs[[2]byte{0x11, 0xC0}] != 0x09 || k.regs[[2]byte{0x11, 0xBB}] != 0x00 {
		t.Errorf("page %#x, registers %v", k.page, k.regs)
	}
	if got := strings.Join(k.sent[0], " ") + " | " + strings.Join(k.sent[1], " ") + " | " + strings.Join(k.sent[2], " "); len(k.sent) != 3 ||
		got != "page 11 | 11:BB=00 11:C0=09 | page 00" {
		t.Errorf("sent %v", k.sent)
	}
	// The test read on page 0, then both registers before and after on the preset's page, each read
	// sent twice since the answer comes one read late.
	if string(k.readsOn) != "\x00\x00"+strings.Repeat("\x11", 8) {
		t.Errorf("reads were made on pages %x", k.readsOn)
	}
	for _, want := range []string{
		"the panel answers reads (power mode 0x9C)",
		"0xC0: took: read 0x80 before, 0x09 now",
		"0xBB: already read 0x00 before the write, so the write changed nothing",
		"until the next boot",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// A write the panel ignores is reported as not read back.
func TestPresetSaysWhenAWriteDidNotTake(t *testing.T) {
	k := innolux(t)
	k.deaf = map[byte]bool{0xC6: true}
	out, err := output(t, func() error { return runPreset(0, presets["hsd-c6"]) })
	if err != nil || !strings.Contains(out, "0xC6: did NOT read back: wrote 0x21, reads 0x00") || k.page != 0 {
		t.Errorf("err %v, page %#x, output:\n%s", err, k.page, out)
	}
}

// With the screen off the kernel answers a read with zeros and no error, and sends no write: the
// preset is refused, with nothing queued and no verdict made from the zeros.
func TestPresetWithTheScreenOff(t *testing.T) {
	k := innolux(t)
	k.asleep = true
	out, err := output(t, func() error { return runPreset(0, presets["hsd-bb-c0"]) })
	if err == nil || !strings.Contains(err.Error(), "screen is off: nothing was sent") {
		t.Errorf("err = %v", err)
	}
	if len(k.sent) != 0 || k.queueCalls != 0 || strings.Contains(out, "0x") {
		t.Errorf("sent %v after %d queue calls, output:\n%s", k.sent, k.queueCalls, out)
	}
}

// A panel that answers no read at all: the output says read-back is not possible, and the preset
// goes out as the one batch it always was.
func TestPresetWithoutReadBack(t *testing.T) {
	k := innolux(t)
	k.mute = true
	out, err := output(t, func() error { return runPreset(0, presets["hsd-c6"]) })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "read-back is not possible on this unit") || !strings.Contains(out, "unverified") {
		t.Errorf("output:\n%s", out)
	}
	if len(k.sent) != 1 || strings.Join(k.sent[0], " ") != "page 10 10:C6=21 page 00" || k.page != 0 {
		t.Errorf("sent %v, page %#x", k.sent, k.page)
	}
}

// A panel that answers standard reads but not those of its vendor registers: each is sent and
// reported as not verified, and the panel still ends on page 0.
func TestPresetWhenTheRegisterCannotBeRead(t *testing.T) {
	k := innolux(t)
	k.muteAbove = 0xB0
	out, err := output(t, func() error { return runPreset(0, presets["hsd-c6"]) })
	if err != nil || !strings.Contains(out, "0xC6: sent, NOT verified") || k.page != 0 ||
		k.regs[[2]byte{0x10, 0xC6}] != 0x21 {
		t.Errorf("err %v, page %#x, registers %v, output:\n%s", err, k.page, k.regs, out)
	}
}

// If queueing the writes fails, the panel is still returned to page 0 and nothing stays queued.
func TestPresetEndsOnPageZeroWhenQueueingFails(t *testing.T) {
	k := innolux(t)
	k.failQueue = 3 // page select, then BB, then C0 fails
	_, err := output(t, func() error { return runPreset(0, presets["hsd-bb-c0"]) })
	if err == nil || !strings.Contains(err.Error(), "queueing C0:09") {
		t.Errorf("err = %v", err)
	}
	if k.page != 0 || len(k.queue) != 0 {
		t.Errorf("page %#x with %d records still queued", k.page, len(k.queue))
	}
}

// show names the active lines for what they are (Panel Master calls them VPW), and diff-hsd marks
// what differs from the HannStar panel's values and names the command for each.
func TestShowAndDiff(t *testing.T) {
	innolux(t)
	out, err := output(t, func() error { return show(0) })
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"clock lane: low power between transfers (not continuous)\n", "\nactive lines: 960\n", "\nHFP: 30\n", "\nHBP: 20\n", "\nVFP: 20\n", "\nVBP: 16\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("show lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "VPW") {
		t.Errorf("show still prints VPW:\n%s", out)
	}

	out, err = output(t, func() error { return showDiff(0) })
	if err != nil {
		t.Fatal(err)
	}
	fields := map[string][]string{}
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) > 1 {
			fields[f[0]] = f
		}
	}
	for name, differs := range map[string]bool{"VFP": true, "VBP": true, "HFP": true, "HBP": true, "lanes": false, "LPX": false, "HPW": false} {
		f := fields[name]
		if got := len(f) > 0 && f[len(f)-1] == "differs"; got != differs {
			t.Errorf("%s: differs = %v, want %v (%q)", name, got, differs, f)
		}
	}
	for _, want := range []string{
		"clock lane       low power    continuous   differs",
		"VFP              20           16   differs",
		"LPX              4            4\n",
		"HFP              30           52   differs",
		"HannStar values are as panelprobe show read them on a HannStar unit\n",
		"refresh rate these work out to: 65.3 Hz here, 61.6 Hz on the HannStar unit\n",
		"about HFP: the HannStar's 52 is not its table's 20.",
		"with this unit's it comes to 52. clock continuous does not change HFP; only hporch does\n",
		"differs from the HannStar panel's: clock lane, HFP, HBP, VFP, VBP\n",
		"to try the HannStar value: panelprobe clock continuous\nto try the HannStar value: panelprobe porch 16 20\nto try the HannStar value: panelprobe hporch 52 30\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("diff-hsd lacks %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "panelprobe porch 16 20") != 1 || strings.Count(out, "panelprobe hporch 52 30") != 1 {
		t.Errorf("a command is named more than once:\n%s", out)
	}
}

// After the three HannStar settings, nothing differs any more.
func TestDiffAfterTheHannStarSettings(t *testing.T) {
	k := innolux(t)
	out, err := output(t, func() error {
		if err := setClock(0, "continuous"); err != nil {
			return err
		}
		if err := setPorch(0, vertical, []string{"16", "20"}); err != nil {
			return err
		}
		if err := setPorch(0, horizontal, []string{"52", "30"}); err != nil {
			return err
		}
		return showDiff(0)
	})
	if err != nil || k.cklp != 0 || !strings.Contains(out, "nothing differs from the HannStar panel's values") ||
		strings.Contains(out, "about HFP") {
		t.Errorf("err %v, output:\n%s", err, out)
	}
}

// Every HannStar value and every command named for one belongs to a value show prints.
func TestHannStarTableNamesShownValues(t *testing.T) {
	shown := map[string]bool{"clock lane": true, "DSI clock MHz": true, "lanes": true, "TE": true, "spread spectrum": true}
	for _, tm := range timings {
		shown[tm.name] = true
	}
	for name := range hsd {
		if !shown[name] {
			t.Errorf("hsd has %q, which show does not print", name)
		}
	}
	for name := range hsdTry {
		if _, ok := hsd[name]; !ok {
			t.Errorf("hsdTry has %q, which has no HannStar value", name)
		}
	}
}

// hporch works the refresh rate out from the Show 5 1st gen panels' size, so it runs on those alone.
func TestHporchOnlyOnTheShow5FirstGen(t *testing.T) {
	orig := cmdlinePath
	t.Cleanup(func() { cmdlinePath = orig })
	dir := t.TempDir()
	for line, want := range map[string]bool{
		"console=tty0 lcm=1-st7701s_wsvga_dsi_vdo_checkers_st_inx fps=5893":    true,
		"console=tty0 lcm=1-st7701s_wsvga_dsi_vdo_checkers_st_kd_hsd fps=5893": true,
		"console=tty0 lcm=1-st7701s_wsvga_dsi_vdo_cronos_st_inx":               false,
		"console=tty0 lcm=1-jd936x_wxga_dsi_vdo_crown_st_kd_hsd":               false,
	} {
		p := filepath.Join(dir, "cmdline")
		if err := os.WriteFile(p, []byte(line+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cmdlinePath = p
		if got := checkersPanel(); got != want {
			t.Errorf("checkersPanel() with %q = %v, want %v", line, got, want)
		}
	}
}

// A preset run whose output has gone away (ssh without a terminal, the connection dropped) still
// finishes and leaves the chip on page 0; without the signals ignored, the first line printed ends
// the program on the preset's page. Each case runs this test binary again with its standard output a
// pipe nobody reads.
func TestPresetSurvivesAClosedOutput(t *testing.T) {
	if mode := os.Getenv("PANELPROBE_CLOSED_OUTPUT"); mode != "" {
		k := innolux(t)
		if mode == "ignore" {
			ignoreSignals()
		}
		err := runPreset(0, presets["hsd-bb-c0"])
		fmt.Fprintf(os.Stderr, "finished: err %v, page %02X, C0 %02X\n", err, k.page, k.regs[[2]byte{0x11, 0xC0}])
		os.Exit(0)
	}
	for mode, want := range map[string]string{"ignore": "finished: err <nil>, page 00, C0 09\n", "default": ""} {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		r.Close()
		cmd := exec.Command(os.Args[0], "-test.run=^TestPresetSurvivesAClosedOutput$")
		cmd.Env = append(os.Environ(), "PANELPROBE_CLOSED_OUTPUT="+mode)
		cmd.Stdout = w
		var stderr strings.Builder
		cmd.Stderr = &stderr
		runErr := cmd.Run()
		w.Close()
		if stderr.String() != want {
			t.Errorf("%s: stderr %q, want %q", mode, stderr.String(), want)
		}
		if died := runErr != nil; died != (mode == "default") {
			t.Errorf("%s: run ended with %v", mode, runErr)
		}
	}
}

// Answers come one read late: a stale answer left from before is dropped, and each register gets the
// answer the read after it returned.
func TestReadRegsAnswersComeOneLate(t *testing.T) {
	k := innolux(t)
	k.answer = 0x77
	k.regs[[2]byte{0x00, 0x0B}] = 0x40
	k.regs[[2]byte{0x00, 0x05}] = 0x03
	v, e := readRegs(0, []byte{0x0A, 0x0B, 0x05})
	if e[0] != nil || e[1] != nil || e[2] != nil || v[0] != 0x9C || v[1] != 0x40 || v[2] != 0x03 {
		t.Errorf("values % X, errors %v", v, e)
	}
	if len(k.readsOn) != 4 {
		t.Errorf("%d reads, want 4", len(k.readsOn))
	}
}

// A watch round on a panel that answers nothing reports every register unanswered.
func TestReadRegsMute(t *testing.T) {
	k := innolux(t)
	k.mute = true
	_, e := readRegs(0, []byte{0x0A, 0x0B})
	if e[0] == nil || e[1] == nil {
		t.Errorf("errors %v", e)
	}
}

// A round between the first and last reads only the error count (two reads, the answer one late)
// and keeps the other values it was given.
func TestReadSampleErrorCountOnly(t *testing.T) {
	k := innolux(t)
	k.regs[[2]byte{0x00, 0x05}] = 0x02
	prev := mk(0x00, 0x9C, 0x00, 0x00, 0x00, 0xC0)
	s := readSample(0, &prev)
	if len(k.readsOn) != 2 || s.vals[0] != 0x02 || s.vals[1] != 0x9C || s.vals[5] != 0xC0 {
		t.Errorf("%d reads, values % X", len(k.readsOn), s.vals)
	}
	full := readSample(0, nil)
	if len(k.readsOn) != 2+len(watchRegs)+1 || full.vals[1] != 0x9C {
		t.Errorf("%d reads, values % X", len(k.readsOn), full.vals)
	}
}
