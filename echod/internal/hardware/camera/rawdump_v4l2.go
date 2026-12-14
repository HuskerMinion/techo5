//go:build !dot && !spot && !panel

package camera

import (
	"fmt"
	"log/slog"
	"os"
	"time"
)

// A one-frame raw dump for checking the packing on a new chain (the 2nd gen Show 5 on 6.18, review
// REVIEW-CRONOS-CAMERA-V4L2 MED-1): `touch /run/techo5/camera-dump` and the next frame, as the driver
// handed it over (before any repack), goes to /run/techo5/camera-raw.bin with its geometry beside it.
// /run is RAM: nothing reaches the eMMC. The trigger is looked for at most once a second, and removed
// before the frame is written, so one touch gives one frame.
var (
	dumpTrigger = "/run/techo5/camera-dump"
	dumpOut     = "/run/techo5/camera-raw.bin"
	dumpLast    time.Time
)

func dumpRaw(buf []byte, used int) {
	now := time.Now()
	if now.Sub(dumpLast) < time.Second {
		return
	}
	dumpLast = now
	if _, err := os.Stat(dumpTrigger); err != nil {
		return
	}
	if err := os.Remove(dumpTrigger); err != nil {
		return
	}
	n := used
	if n <= 0 || n > len(buf) {
		n = len(buf)
	}
	if err := os.WriteFile(dumpOut, buf[:n], 0o600); err != nil {
		slog.Warn("camera: raw dump", "err", err)
		return
	}
	info := fmt.Sprintf("width %d\nheight %d\nbytes_per_line %d\nused %d\nbuffer %d\n", sensorW, sensorH, bytesPerLine, used, len(buf))
	_ = os.WriteFile(dumpOut+".txt", []byte(info), 0o600)
	slog.Info("camera: raw frame dumped", "file", dumpOut, "bytes", n, "width", sensorW, "height", sensorH)
}
