//go:build linux && !dot && !panel

package btaudio

import (
	"log/slog"
	"os"
	"strings"
)

// On the 4.9 kernels (Echo Show 5, Echo Show 8 1st gen, Echo Spot) hid-core keeps a list of devices only
// a special driver may take, and hid-generic refuses them. A DualShock 4, or a pad that says it is one
// (an 8BitDo Pro 2 in its A mode), is on it: the Sony driver asks such a pad for its calibration first,
// a third-party pad never answers (bluetoothd: "HIDP GET_REPORT request timed out"), and the pad got no
// input at all, with HID_SONY built in or not. Newer kernels have no such list, which is why the same pad
// works on the Echo Show 8 2nd gen through hid-generic. Turning the list off makes the 4.9 units do the
// same, with no new kernel: hid.ignore_special_drivers is writable at runtime, and only devices bound
// after it is set are affected, so it is set before bluetoothd hands any pad over.
//
// Keyboards and mice with drivers of their own (Apple, Logitech) then run as plain HID devices there
// too, as the controllers on the newer kernels do.

var (
	osRelease            = "/proc/sys/kernel/osrelease"
	ignoreSpecialDrivers = "/sys/module/hid/parameters/ignore_special_drivers"
	hidBus               = "/sys/bus/hid"
)

// genericPads turns hid-core's special-driver list off on a 4.9 kernel; elsewhere it does nothing.
func genericPads() {
	rel, err := os.ReadFile(osRelease)
	if err != nil || !strings.HasPrefix(strings.TrimSpace(string(rel)), "4.9.") {
		return
	}
	cur, err := os.ReadFile(ignoreSpecialDrivers)
	if err != nil || strings.TrimSpace(string(cur)) == "1" {
		return
	}
	if err := os.WriteFile(ignoreSpecialDrivers, []byte("1"), 0); err != nil {
		slog.Warn("bluetooth: letting hid-generic take game controllers failed", "err", err)
		return
	}
	slog.Info("bluetooth: hid-generic takes game controllers (4.9 kernel)")
	// A pad that reconnected before this ran was passed over and sits with no driver: probe it again.
	devs, _ := os.ReadDir(hidBus + "/devices")
	for _, d := range devs {
		if _, err := os.Lstat(hidBus + "/devices/" + d.Name() + "/driver"); err == nil {
			continue
		}
		if err := os.WriteFile(hidBus+"/drivers_probe", []byte(d.Name()), 0); err != nil {
			slog.Debug("bluetooth: probing a HID device again", "dev", d.Name(), "err", err)
		}
	}
}
