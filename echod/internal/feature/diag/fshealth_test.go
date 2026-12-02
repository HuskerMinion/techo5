package diag

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/update"
)

func withFakeFS(t *testing.T, mounts, bdev, errCount, bootStatus string, android bool) string {
	t.Helper()
	oldMounts, oldSys, oldLinux := fsMountsPath, fsExt4SysDir, fsLinuxDir
	oldStatus, oldCapable, oldAndroid, oldInst := fsStatusPath, fsCapablePath, fsOnAndroid, fsInstalling
	oldReboot, oldWait := fsReboot, fsRebootWait
	t.Cleanup(func() {
		fsMountsPath, fsExt4SysDir, fsLinuxDir = oldMounts, oldSys, oldLinux
		fsStatusPath, fsCapablePath, fsOnAndroid, fsInstalling = oldStatus, oldCapable, oldAndroid, oldInst
		fsReboot, fsRebootWait = oldReboot, oldWait
	})

	root := t.TempDir()
	fsMountsPath = filepath.Join(root, "mounts")
	if err := os.WriteFile(fsMountsPath, []byte(mounts), 0o644); err != nil {
		t.Fatal(err)
	}
	fsExt4SysDir = filepath.Join(root, "sys")
	if bdev != "" && errCount != "" {
		dir := filepath.Join(fsExt4SysDir, bdev)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "errors_count"), []byte(errCount+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	fsLinuxDir = filepath.Join(root, "techo5-linux")
	fsCapablePath = filepath.Join(root, "fsck-capable")
	if !android {
		if err := os.MkdirAll(fsLinuxDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fsCapablePath, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fsStatusPath = filepath.Join(root, "fsck-status")
	if bootStatus != "" {
		if err := os.WriteFile(fsStatusPath, []byte(bootStatus+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fsOnAndroid = func() bool { return android }
	fsInstalling = func() bool { return false }
	fsRebootWait = 0
	fsReboot = func() error { return nil }
	return root
}

func fsEntityIDs(es []esphome.Entity) []string {
	var out []string
	for _, e := range es {
		switch e := e.(type) {
		case *esphome.Sensor:
			out = append(out, e.ObjectID)
		case *esphome.Button:
			out = append(out, e.ObjectID)
		}
	}
	return out
}

func TestFSHealthOffersSensorAndCheckOnLinuxExt4(t *testing.T) {
	withFakeFS(t, "/dev/mmcblk0p16 /data ext4 rw,noatime,commit=60 0 0\n", "mmcblk0p16", "332", "repaired", false)
	h := newFSHealth()
	got := fsEntityIDs(h.entities())
	if len(got) != 2 || got[0] != "filesystem_errors" || got[1] != "check_filesystem" {
		t.Fatalf("entities = %v, want [filesystem_errors check_filesystem]", got)
	}
	if h.errors.Get() != 332 {
		t.Errorf("initial errors = %v, want 332", h.errors.Get())
	}
	if err := os.WriteFile(filepath.Join(fsExt4SysDir, "mmcblk0p16", "errors_count"), []byte("0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.sample()
	if h.errors.Get() != 0 {
		t.Errorf("sampled errors = %v, want 0", h.errors.Get())
	}
}

func TestFSHealthOmitsCheckButtonOnAndroidAndNonExt4(t *testing.T) {
	withFakeFS(t, "/dev/mmcblk0p16 /data ext4 rw,noatime 0 0\n", "mmcblk0p16", "0", "", true)
	h := newFSHealth()
	if got := fsEntityIDs(h.entities()); len(got) != 1 || got[0] != "filesystem_errors" {
		t.Errorf("android entities = %v, want only [filesystem_errors]", got)
	}

	// UBIFS (cannoli) or a host without /data on ext4 offers nothing.
	withFakeFS(t, "ubi0:userdata /data ubifs rw,noatime 0 0\n", "", "", "", false)
	h = newFSHealth()
	if got := h.entities(); len(got) != 0 {
		t.Errorf("ubifs entities = %v, want none", fsEntityIDs(got))
	}
}

func TestScheduleCheckReplacesSymlinkAndRebootsUnlessInstalling(t *testing.T) {
	root := withFakeFS(t, "/dev/mmcblk0p16 /data ext4 rw,noatime,commit=60 0 0\n", "mmcblk0p16", "2", "clean", false)
	victim := filepath.Join(root, "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(fsLinuxDir, fsNextBootName)
	if err := os.Symlink(victim, marker); err != nil {
		t.Fatal(err)
	}
	if st := FilesystemStatus(); st.Scheduled {
		t.Fatal("a symlink at fsck-next-boot was reported as scheduled")
	}

	if err := ScheduleFilesystemCheck(); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(victim); err != nil || string(b) != "keep" {
		t.Fatalf("victim changed: %q %v", b, err)
	}
	fi, err := os.Lstat(marker)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 {
		t.Fatalf("marker = %v %v", fi, err)
	}
	if !FilesystemStatus().Scheduled {
		t.Error("scheduled marker not reported")
	}
	if err := CancelFilesystemCheck(); err != nil {
		t.Fatal(err)
	}
	if FilesystemStatus().Scheduled {
		t.Error("canceled marker still reported")
	}

	// Mid-install refuses to reboot or touch the marker.
	fsInstalling = func() bool { return true }
	if err := CheckFilesystemAndReboot(); !errors.Is(err, update.ErrInstalling) {
		t.Fatalf("CheckFilesystemAndReboot while installing = %v, want ErrInstalling", err)
	}

	fsInstalling = func() bool { return false }
	var rebooted atomic.Int32
	done := make(chan struct{})
	fsReboot = func() error {
		rebooted.Add(1)
		close(done)
		return nil
	}
	if err := CheckFilesystemAndReboot(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("reboot did not run")
	}
	if rebooted.Load() != 1 || !FilesystemStatus().Scheduled {
		t.Errorf("rebooted=%d scheduled=%t", rebooted.Load(), FilesystemStatus().Scheduled)
	}

	if err := os.WriteFile(filepath.Join(fsLinuxDir, fsLogName), []byte("=== boot fsck ===\nrepaired 3 inodes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if s := fsBundleSummary(); !strings.Contains(s, "ext4 errors: 2") || !strings.Contains(s, "next boot: full check scheduled") {
		t.Errorf("bundle summary = %q", s)
	}
	if l := fsBundleLog(); !strings.Contains(l, "repaired 3 inodes") {
		t.Errorf("bundle log = %q", l)
	}
}
