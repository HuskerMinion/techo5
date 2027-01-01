package maintenance

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"golang.org/x/sys/unix"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/busy"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
	"github.com/HuskerMinion/techo5/echod/internal/update"
)

const (
	// trimFrom and trimTo are the hours a trim may run in, local time: the same overnight window
	// automatic firmware installs use (feature/firmware, auto.go).
	trimFrom, trimTo = 2, 5

	// trimLook is how often the scheduler checks whether a trim is due, matching firmware's autoLoop.
	trimLook = 15 * time.Minute

	// trimEvery is the least time between trim attempts: at most once a week.
	trimEvery = 7 * 24 * time.Hour

	// trimPath is the filesystem to trim. Only /data: the store and rootfs are read-only on most
	// boards, and on the Dot 3 /data is the same ext4 filesystem as /, so one call covers it.
	trimPath = "/data"
)

var (
	// trimFS issues FITRIM on path and returns the bytes discarded. A variable so tests can stand
	// in for the ioctl.
	trimFS = trimDir

	// hasFlash reports whether this device has an eMMC to trim. Checked once when the trim loop
	// starts so a board without eMMC (or a workstation) does nothing.
	hasFlash = func() bool { return metrics.Reader{}.Flash() != "" }
)

// trimmer schedules the weekly /data trim, with the clock, idle check and state save injected so
// tests can drive it directly.
type trimmer struct {
	now  func() time.Time
	busy func(time.Time) bool
	save func(time.Time) error
	path string
	last time.Time
}

func newTrimmer() *trimmer {
	return &trimmer{
		now:  time.Now,
		busy: deviceBusy,
		save: func(at time.Time) error { return config.Set().Maintenance().LastTrim(at) },
		path: trimPath,
		last: config.Get().Maintenance.LastTrim,
	}
}

// runTrim wakes every trimLook and trims /data once a week during the quiet window while the
// device is idle.
func runTrim(ctx context.Context) {
	if !trimEnabled || !hasFlash() {
		return
	}
	tr := newTrimmer()
	t := time.NewTicker(trimLook)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			tr.step()
		}
	}
}

// step checks whether a trim is due now and runs it if so. It returns true whenever a trim was
// attempted, whether it succeeded or failed.
func (t *trimmer) step() bool {
	now := t.now()
	if !trimDue(now, t.last, t.busy(now)) {
		return false
	}
	t.last = now

	n, err := metrics.WithFlashTrim(func() (uint64, error) {
		return trimFS(t.path)
	})
	took := t.now().Sub(now)
	if took < 0 {
		took = 0
	}

	if saveErr := t.save(now); saveErr != nil {
		slog.Warn("flash: saving the last trim time failed", "err", saveErr)
	}

	if err != nil {
		if errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENOTTY) || errors.Is(err, unix.EINVAL) {
			slog.Info("flash: trimming the free space is not supported on this filesystem", "path", t.path, "err", err)
		} else {
			slog.Warn("flash: trimming the free space failed", "path", t.path, "err", err)
		}
		return true
	}
	slog.Info("flash: trimmed the free space", "bytes", n, "duration", took.Round(time.Millisecond))
	return true
}

// trimDue reports whether a trim should run at now: the wall clock is set, it is inside the
// overnight quiet hours, nothing is keeping the device busy, and at least a week has passed since
// the last attempt (or none has run yet, or the saved time lies in the future from a wrong clock).
func trimDue(now, last time.Time, busy bool) bool {
	if busy || !clockSet(now) {
		return false
	}
	if h := now.Hour(); h < trimFrom || h >= trimTo {
		return false
	}
	return last.IsZero() || last.After(now) || now.Sub(last) >= trimEvery
}

// clockSet reports whether the wall clock can be trusted, matching diag and wifiquiet: until NTP
// has run the RTC can be years behind, so neither the local hour nor the weekly gap is reliable.
func clockSet(now time.Time) bool { return now.Year() >= 2025 }

// deviceBusy reports whether anything is actively using the device right now: playback or sounds,
// a voice turn, a sounding ring/alarm/timer, a call or talk-back, a firmware install, or first-run
// setup.
func deviceBusy(now time.Time) bool {
	s := busy.Look(now)
	return s.Media || s.Sound || s.Voice || s.Ring || s.Call || update.Installing() || config.Get().FirstRunPending()
}
