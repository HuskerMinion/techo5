//go:build linux

// btbridge makes the MediaTek Bluetooth driver's raw H4 channel (/dev/stpbt,
// from the vendor mt76x8_bt module) look like a Linux HCI device by copying
// packets both ways through the kernel's virtual HCI driver (/dev/vhci,
// CONFIG_BT_HCIVHCI). BlueZ then sees hci0 like on any other board.
//
//	btbridge [-stp /dev/stpbt] [-vhci /dev/vhci] [-accept-as-peripheral]
//	btbridge -uart /dev/ttyMT1 -hcd <patch.hcd> [-baud 3000000]   (a Broadcom controller; brcm.go)
//
// Each read on either side returns one whole H4 packet (type byte first);
// each write must be one whole packet. The vendor driver's read returns 0
// bytes when its queue is empty instead of blocking, so that side is polled
// with select(2) and a short timeout, and it is never asked for more than it
// will give (read.go). A read that fails waits before the next one; anything
// else ends the bridge after a pause, so init's respawn does not spin.
//
// It is a package so that the Echo Dots' echod can carry it (cmd/internal/multicall: the root filesystem
// installs /usr/local/bin/btbridge as a hard link to echod, one Go runtime for both); cmd/btbridge
// builds it on its own, for the Echo Dot 5th gen's rescue Bluetooth payload and the Echo Shows.
package btbridge

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const vendorPkt = 0xff // HCI_VENDOR_PKT: vhci control packets, never forwarded

// Main runs the bridge with the command line args (without the program name). It returns only for
// a command line it cannot parse; otherwise the bridge runs until it fails, and then exits the process.
func Main(args []string) int {
	fs := flag.NewFlagSet("btbridge", flag.ContinueOnError)
	stpPath := fs.String("stp", "/dev/stpbt", "vendor driver's H4 character device")
	vhciPath := fs.String("vhci", "/dev/vhci", "kernel virtual HCI device")
	bdaddr := fs.String("bdaddr", "idme", "public address to give the controller first: 12 hex digits, "+
		"\"idme\" for the factory one from /proc/idme/bt_mac_addr, \"\" to leave the firmware's")
	uart := fs.String("uart", "", "a Broadcom controller on this tty instead of -stp (brcm.go)")
	hcd := fs.String("hcd", "", "with -uart: the firmware patch (.hcd) to load")
	baud := fs.Int("baud", 3000000, "with -uart: the speed to run the UART at once patched")
	maxPage := fs.Int("max-feature-page", -1, "report at most this extended features page to the kernel "+
		"(1 on the Echo Dot, whose controller refuses page 2 after claiming it); -1 leaves replies alone")
	p192 := fs.Bool("p192-keys", false, "report a phone's P-256 link keys to the kernel as the P-192 kind "+
		"(the Echo Show, whose controller encrypts them with E0; h4.go p192Key)")
	peripheral := fs.Bool("accept-as-peripheral", false, "accept incoming connections as peripheral, never "+
		"asking for a role switch (the Echo Dot, whose controller then cannot authenticate; h4.go acceptAsPeripheral)")
	legacyAdv := fs.Bool("legacy-advertising", false, "report no LE extended advertising, scanning or "+
		"connecting to the kernel, so it uses the legacy commands (the Echo Dot 5th gen, whose 5.4 kernel lets "+
		"an extended advertisement end after 2 s, and whose controller refuses the kernel's extended scan "+
		"once the BLE proxy scanned with the legacy one; h4.go hideExtAdv, hideExtScan)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	if *bdaddr == "idme" {
		b, err := os.ReadFile("/proc/idme/bt_mac_addr")
		if err != nil {
			fmt.Fprintf(os.Stderr, "btbridge: no factory address: %v\n", err)
		}
		*bdaddr = strings.TrimRight(strings.TrimSpace(string(b)), "\x00")
	}
	isSTP := *uart == ""
	readOnTimeout := isSTP && hasBtmtksdio()
	var stp int
	if !isSTP {
		fd, err := brcmInit(*uart, *hcd, *baud, *bdaddr)
		if err != nil {
			die("%s: %v", *uart, err)
		}
		stp = fd
	} else {
		fd, err := syscall.Open(*stpPath, syscall.O_RDWR|syscall.O_CLOEXEC, 0)
		if err != nil {
			die("open %s: %v", *stpPath, err)
		}
		stp = fd
	}
	if *bdaddr != "" && isSTP {
		if err := setBdaddr(stp, *bdaddr, readOnTimeout); err != nil {
			fmt.Fprintf(os.Stderr, "btbridge: set address %s: %v (keeping the controller's own)\n", *bdaddr, err)
		} else {
			fmt.Fprintf(os.Stderr, "btbridge: controller address set to %s\n", *bdaddr)
		}
	}
	vhci, err := os.OpenFile(*vhciPath, os.O_RDWR, 0)
	if err != nil {
		die("open %s: %v", *vhciPath, err)
	}
	// Register a primary (BR/EDR + LE) controller at once instead of waiting
	// for the driver's one-second timeout.
	if _, err := vhci.Write([]byte{vendorPkt, 0x00}); err != nil {
		die("vhci: create device: %v", err)
	}
	fmt.Fprintln(os.Stderr, "btbridge: hci device registered")

	errc := make(chan error, 2)
	go func() { errc <- vhciToStp(vhci, stp, *peripheral) }()
	go func() { errc <- stpToVhci(stp, vhci, *maxPage, *p192, *legacyAdv, isSTP, readOnTimeout) }()
	die("%v", <-errc)
	return 1
}

// hasBtmtksdio reports whether the btmtksdio kernel module is loaded. Its read
// never blocks and its poll does not report a chip reset, so reads still run
// after a select timeout when it is present.
func hasBtmtksdio() bool {
	_, err := os.Stat("/sys/module/btmtksdio")
	return err == nil
}

// vhciToStp forwards packets the kernel stack sends (vhci reads block), one whole packet per read.
func vhciToStp(vhci *os.File, stp int, peripheral bool) error {
	buf := make([]byte, 65536)
	for {
		n, err := vhci.Read(buf)
		if err != nil {
			return fmt.Errorf("vhci: read: %w", err)
		}
		if n == 0 || buf[0] == vendorPkt {
			continue // vhci's "device created" notice and the like
		}
		if peripheral && acceptAsPeripheral(buf[:n]) {
			fmt.Fprintln(os.Stderr, "btbridge: an incoming connection accepted as peripheral")
		}
		if err := writeAll(stp, buf[:n]); err != nil {
			return fmt.Errorf("stp: write %d bytes: %w", n, err)
		}
	}
}

// stpToVhci forwards packets from the controller, waiting with select before
// each read so a blocking driver is not called while idle (except btmtksdio,
// whose read never blocks and whose poll does not report a chip reset). What a
// read returns is framed into whole packets first (h4.go): the Echo Dot's
// driver does not keep packet boundaries. When exitOnHwErr is set (STP, not
// UART), a Hardware Error event is forwarded and then ends the bridge so the
// supervisor can reopen the device after a chip reset.
func stpToVhci(stp int, vhci *os.File, maxPage int, p192, legacyAdv, exitOnHwErr, readOnTimeout bool) error {
	buf := make([]byte, readSize)
	var framer h4Framer
	var runs backoff
	dropped := 0
	for {
		ready := selectRead(stp, 50*time.Millisecond)
		if !ready && !readOnTimeout {
			continue
		}
		n, err := syscall.Read(stp, buf)
		if err == syscall.EINTR {
			continue
		}
		if err == syscall.EAGAIN {
			// Nothing queued, said the other way round: the same as a read of no bytes.
			if ready {
				time.Sleep(10 * time.Millisecond)
			}
			continue
		}
		if err != nil {
			// Not fatal on its own — a driver refusing this read may take the next — but asking again
			// at once is what filled a Dot's kernel log and kept its cores awake, so this waits.
			pause, report, giveUp := runs.fail(err)
			if giveUp {
				return fmt.Errorf("stp: read: %w (%d times in a row)", err, giveUpAfter)
			}
			if report {
				fmt.Fprintf(os.Stderr, "btbridge: stp: read: %v (waiting; said once for the run)\n", err)
			}
			time.Sleep(pause)
			continue
		}
		if refused := runs.ok(); refused > 0 {
			fmt.Fprintf(os.Stderr, "btbridge: stp: reading again after %d refused\n", refused)
		}
		if n == 0 {
			if ready {
				time.Sleep(10 * time.Millisecond)
			}
			continue
		}
		for _, pkt := range framer.feed(buf[:n]) {
			fixSupportedCommands(pkt)
			if maxPage >= 0 && capFeaturePages(pkt, byte(maxPage)) {
				fmt.Fprintln(os.Stderr, "btbridge: extended features capped at page", maxPage)
			}
			if legacyAdv && hideExtAdv(pkt) {
				fmt.Fprintln(os.Stderr, "btbridge: LE extended advertising hidden from the kernel")
			}
			if legacyAdv && hideExtScan(pkt) {
				fmt.Fprintln(os.Stderr, "btbridge: LE extended scanning and connecting hidden from the kernel")
			}
			if p192 && p192Key(pkt) {
				fmt.Fprintln(os.Stderr, "btbridge: a new link key passed on as the P-192 kind")
			}
			if _, err := vhci.Write(pkt); err != nil {
				return fmt.Errorf("vhci: write %d bytes: %w", len(pkt), err)
			}
			if exitOnHwErr && isHardwareError(pkt) {
				return fmt.Errorf("stp: hardware error event (code 0x%02x); exiting for restart", pkt[3])
			}
		}
		if framer.dropped != dropped {
			fmt.Fprintf(os.Stderr, "btbridge: skipped %d bytes that began no packet\n", framer.dropped-dropped)
			dropped = framer.dropped
		}
	}
}

// selectRead is select(2) on one descriptor for reading. The descriptor's bit is set in a word of the
// platform's own width (32-bit words on arm, 64-bit on arm64 and amd64), where indexing Bits by fd/32
// was right only on 32-bit builds. The syscall package's, not x/sys/unix's: importing only the
// standard library lets echod's multicall run this before echod's own packages initialize.
func selectRead(fd int, d time.Duration) bool {
	var set syscall.FdSet
	const word = 8 * unsafe.Sizeof(set.Bits[0])
	set.Bits[uintptr(fd)/word] |= 1 << (uintptr(fd) % word)
	tv := syscall.NsecToTimeval(d.Nanoseconds())
	n, err := syscall.Select(fd+1, &set, nil, nil, &tv)
	return err == nil && n > 0
}

// fixSupportedCommands fills in the LE part of the controller's Read Local
// Supported Commands reply. The MT7668 firmware leaves octets 25-28 empty
// although it runs every command they stand for; the kernel builds the LE
// event mask from that table, so without them it never asks for advertising
// reports or LE connection events and every LE scan comes back empty. Only a
// reply with all four octets zero is touched.
func fixSupportedCommands(p []byte) {
	// 04 0E plen ncmd 02 10 status, then 64 octets of commands
	const first = 7
	if len(p) < first+64 || p[0] != 0x04 || p[1] != 0x0e || p[4] != 0x02 || p[5] != 0x10 || p[6] != 0 {
		return
	}
	le := p[first+25 : first+29]
	if le[0]|le[1]|le[2]|le[3] != 0 {
		return
	}
	// The Bluetooth 4.0 LE commands: octet 25 has a reserved bit 3, octet 28 ends at bit 6.
	copy(le, []byte{0xf7, 0xff, 0xff, 0x7f})
}

// setBdaddr sends MediaTek's vendor Set_BD_ADDR command (opcode 0xFC1A, six
// address bytes little-endian) straight to the controller before the kernel
// stack sees it, so hci0 comes up with the factory address rather than the
// firmware's default. Waits up to two seconds for the Command Complete.
func setBdaddr(stp int, hexaddr string, readOnTimeout bool) error {
	if len(hexaddr) != 12 {
		return fmt.Errorf("want 12 hex digits")
	}
	cmd := []byte{0x01, 0x1a, 0xfc, 0x06}
	for i := 5; i >= 0; i-- { // little-endian on the wire
		var v byte
		if _, err := fmt.Sscanf(hexaddr[2*i:2*i+2], "%02x", &v); err != nil {
			return fmt.Errorf("bad address")
		}
		cmd = append(cmd, v)
	}
	if err := writeAll(stp, cmd); err != nil {
		return err
	}
	buf := make([]byte, readSize)
	var framer h4Framer
	deadline := time.Now().Add(2 * time.Second)
	for {
		rem := time.Until(deadline)
		if rem <= 0 {
			break
		}
		ready := selectRead(stp, min(50*time.Millisecond, rem))
		if !ready && !readOnTimeout {
			continue
		}
		n, err := syscall.Read(stp, buf)
		if err == syscall.EINTR {
			continue
		}
		if err == syscall.EAGAIN || (n == 0 && err == nil) {
			if ready {
				time.Sleep(10 * time.Millisecond)
			}
			continue
		}
		if err != nil {
			return err
		}
		for _, pkt := range framer.feed(buf[:n]) {
			// Command Complete for 0xFC1A: 04 0E len ncmd 1A FC status
			if len(pkt) >= 7 && pkt[0] == 0x04 && pkt[1] == 0x0e && pkt[4] == 0x1a && pkt[5] == 0xfc {
				if pkt[6] != 0 {
					return fmt.Errorf("controller status 0x%02x", pkt[6])
				}
				return nil
			}
		}
	}
	return fmt.Errorf("no reply")
}

func writeAll(fd int, b []byte) error {
	full := 0
	for len(b) > 0 {
		n, err := syscall.Write(fd, b)
		if err == syscall.EINTR {
			continue
		}
		// The Dot's driver answers ENOSPC while its transmit queue is full: wait
		// for it to drain rather than tearing the bridge down (up to a second).
		if err == syscall.ENOSPC && full < 100 {
			full++
			time.Sleep(10 * time.Millisecond)
			continue
		}
		if err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}

func die(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "btbridge: "+format+"\n", args...)
	time.Sleep(3 * time.Second)
	os.Exit(1)
}
