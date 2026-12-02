package diag

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/update"
)

// Variables for unit tests.
var (
	fsMountsPath  = "/proc/mounts"
	fsExt4SysDir  = "/sys/fs/ext4"
	fsLinuxDir    = "/data/techo5-linux"
	fsStatusPath  = "/run/techo5/fsck-status"
	fsCapablePath = "/run/techo5/fsck-capable"
	fsOnAndroid   = layout.OnAndroid
	fsInstalling  = update.Installing
	fsReboot      = rebootForFSCheck
	fsRebootWait  = 500 * time.Millisecond
)

const (
	fsNextBootName = "fsck-next-boot"
	fsLogName      = "fsck.log"
)

// FilesystemState is what the kernel and the last boot's fsck say about /data.
type FilesystemState struct {
	// Supported is whether /data is an ext4 filesystem whose error count can be read from sysfs.
	Supported bool
	// CanCheck is whether this Linux image runs e2fsck on /data at boot and honors fsck-next-boot.
	CanCheck bool
	// Device is the kernel block device name (for example mmcblk0p16), when Supported.
	Device string
	// Errors is /sys/fs/ext4/<Device>/errors_count.
	Errors int
	// BootStatus is what the last boot's e2fsck recorded ("clean", "checked", "repaired", or "failed ...").
	BootStatus string
	// Scheduled is whether fsck-next-boot asks the next boot for a full check.
	Scheduled bool
}

// fsHealth reports ext4 errors on /data and offers a button to run a full check on reboot.
// Reading errors_count comes from sysfs in memory and writes nothing to flash.
type fsHealth struct {
	bdev   string
	errors *esphome.Sensor
	check  *esphome.Button
}

func newFSHealth() *fsHealth {
	h := &fsHealth{}
	if runtime.GOOS == "android" || flag.Lookup("test.v") != nil && fsMountsPath == "/proc/mounts" {
		return h
	}
	bdev, errs, ok := dataExt4Errors()
	if !ok {
		return h
	}
	h.bdev = bdev
	h.errors = &esphome.Sensor{
		Base: esphome.Base{
			ObjectID: "filesystem_errors",
			Name:     "Filesystem errors",
			Icon:     "mdi:harddisk-remove",
			Category: esphome.CategoryDiagnostic,
		},
		StateClass: esphome.StateClassMeasurement,
		Decimals:   0,
	}
	h.errors.Set(float32(errs))

	status := readBootFSStatus()
	switch {
	case strings.HasPrefix(status, "failed"):
		slog.Error("userdata filesystem check failed at boot", "device", bdev, "status", status, "errors", errs)
	case status == "repaired":
		slog.Warn("userdata filesystem was repaired at boot", "device", bdev, "errors", errs)
	case status == "checked":
		slog.Info("userdata filesystem checked at boot", "device", bdev, "errors", errs)
	case errs > 0:
		slog.Warn("userdata filesystem has recorded ext4 errors", "device", bdev, "errors", errs)
	}

	if canScheduleFSCheck() {
		h.check = &esphome.Button{
			Base: esphome.Base{
				ObjectID: "check_filesystem",
				Name:     "Check filesystem and reboot",
				Icon:     "mdi:harddisk-plus",
				Category: esphome.CategoryDiagnostic,
			},
			DeviceClass: "restart",
			OnPress: func() {
				if err := CheckFilesystemAndReboot(); err != nil {
					slog.Warn("filesystem check on reboot refused", "err", err)
				}
			},
		}
	}
	return h
}

func (h *fsHealth) entities() []esphome.Entity {
	if h == nil {
		return nil
	}
	var out []esphome.Entity
	if h.errors != nil {
		out = append(out, h.errors)
	}
	if h.check != nil {
		out = append(out, h.check)
	}
	return out
}

func (h *fsHealth) sample() {
	if h == nil || h.errors == nil || h.bdev == "" {
		return
	}
	if n, ok := readExt4ErrorCount(h.bdev); ok {
		h.errors.Set(float32(n))
	}
}

// FilesystemStatus reports the live ext4 error count and boot check status for /data.
func FilesystemStatus() FilesystemState {
	bdev, errs, ok := dataExt4Errors()
	if !ok {
		return FilesystemState{}
	}
	canCheck := canScheduleFSCheck()
	scheduled := false
	if canCheck {
		if fi, err := os.Lstat(filepath.Join(fsLinuxDir, fsNextBootName)); err == nil && fi.Mode().IsRegular() {
			scheduled = true
		}
	}
	return FilesystemState{
		Supported:  true,
		CanCheck:   canCheck,
		Device:     bdev,
		Errors:     errs,
		BootStatus: readBootFSStatus(),
		Scheduled:  scheduled,
	}
}

// ScheduleFilesystemCheck marks /data for a full e2fsck -fy on the next device boot without
// restarting now.
func ScheduleFilesystemCheck() error {
	if !canScheduleFSCheck() {
		return errors.New("userdata boot check is not available on this system")
	}
	f, err := os.CreateTemp(fsLinuxDir, ".fsck-next-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if _, err := f.WriteString("requested\n"); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	// os.Rename replaces any symlink at the target path rather than following it.
	if err := os.Rename(tmp, filepath.Join(fsLinuxDir, fsNextBootName)); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	slog.Info("userdata filesystem check scheduled for the next boot")
	return nil
}

// CancelFilesystemCheck removes a pending next-boot check marker.
func CancelFilesystemCheck() error {
	if !canScheduleFSCheck() {
		return nil
	}
	err := os.Remove(filepath.Join(fsLinuxDir, fsNextBootName))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil {
		slog.Info("userdata filesystem check for the next boot canceled")
	}
	return err
}

// CheckFilesystemAndReboot marks /data for a full e2fsck -fy and reboots the device cleanly once the
// caller has had a moment to flush its reply. An install in progress is never interrupted.
func CheckFilesystemAndReboot() error {
	return CheckFilesystemAfter(fsRebootWait)
}

var fsRebooting atomic.Bool

// CheckFilesystemAfter marks /data for a full e2fsck -fy and reboots the device cleanly after wait.
// Refuses immediately if an update is being installed.
func CheckFilesystemAfter(wait time.Duration) error {
	if fsInstalling() {
		return update.ErrInstalling
	}
	if err := ScheduleFilesystemCheck(); err != nil {
		return err
	}
	if !fsRebooting.CompareAndSwap(false, true) {
		return nil
	}
	slog.Warn("rebooting to check the userdata filesystem")
	safe.Go("reboot for filesystem check", func() {
		defer fsRebooting.Store(false)
		if wait > 0 {
			time.Sleep(wait)
		}
		if fsInstalling() || !FilesystemStatus().Scheduled {
			slog.Info("reboot for filesystem check skipped: canceled or an update started")
			return
		}
		if err := fsReboot(); err != nil {
			slog.Error("reboot for filesystem check failed; the check remains scheduled for the next boot", "err", err)
		}
	})
	return nil
}

func canScheduleFSCheck() bool {
	if runtime.GOOS == "android" || fsOnAndroid() {
		return false
	}
	if _, _, ok := dataExt4Errors(); !ok {
		return false
	}
	capInfo, err := os.Lstat(fsCapablePath)
	if err != nil || !capInfo.Mode().IsRegular() {
		return false
	}
	fi, err := os.Lstat(fsLinuxDir)
	return err == nil && fi.IsDir()
}

func dataExt4Errors() (bdev string, errs int, ok bool) {
	f, err := os.Open(fsMountsPath)
	if err != nil {
		return "", 0, false
	}
	defer f.Close()

	var dev string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 3 && fields[1] == "/data" && fields[2] == "ext4" {
			dev = fields[0]
		}
	}
	if dev == "" {
		return "", 0, false
	}
	realDev := dev
	if resolved, err := filepath.EvalSymlinks(dev); err == nil && resolved != "" {
		realDev = resolved
	}
	name := filepath.Base(realDev)
	if name == "" || name == "." || name == "/" || name == ".." {
		return "", 0, false
	}
	n, ok := readExt4ErrorCount(name)
	if !ok {
		return "", 0, false
	}
	return name, n, true
}

func readExt4ErrorCount(bdev string) (int, bool) {
	b, err := os.ReadFile(filepath.Join(fsExt4SysDir, bdev, "errors_count"))
	if err != nil {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func readBootFSStatus() string {
	b, err := os.ReadFile(fsStatusPath)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func fsBundleSummary() string {
	st := FilesystemStatus()
	if !st.Supported {
		return ""
	}
	var parts []string
	parts = append(parts, fmt.Sprintf("device: %s", st.Device))
	parts = append(parts, fmt.Sprintf("ext4 errors: %d", st.Errors))
	if st.BootStatus != "" {
		parts = append(parts, "boot fsck: "+st.BootStatus)
	}
	if st.Scheduled {
		parts = append(parts, "next boot: full check scheduled")
	}
	return strings.Join(parts, "\n")
}

func fsBundleLog() string {
	p := filepath.Join(fsLinuxDir, fsLogName)
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	return tail(p, 80)
}
