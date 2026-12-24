//go:build linux

package update

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const ramRootfsReserve int64 = 64 << 20 // keep RAM available for echod and the unpack

var ramRootfsDir = "/run"

// ramRootfsLayoutOK positively identifies the separate-volume Brownie layout.
// Do not use !oneVolume alone: it also means that a device number was unknown.
func ramRootfsLayoutOK() bool {
	if !inPlaceBoard || inPlaceSuffix != "-brownie" {
		return false
	}
	root := storeRoot()
	for _, name := range []string{".techo5-store", "slot-volumes"} {
		st, err := os.Lstat(filepath.Join(root, name))
		if err != nil || !st.Mode().IsRegular() {
			return false
		}
	}
	for _, name := range []string{"inplace.pending", "slot-volumes-618", "migrating-618"} {
		if !absent(filepath.Join(root, name)) {
			return false
		}
	}
	booted := bootedSlot()
	if booted != "a" && booted != "b" {
		return false
	}
	active, err := os.ReadFile(filepath.Join(root, "active"))
	if err != nil || strings.TrimSpace(string(active)) != booted {
		return false
	}
	state, err := slotState(root, booted)
	if err != nil || state != "good" {
		return false
	}
	other := "b"
	if booted == "b" {
		other = "a"
	}
	state, err = slotState(root, other)
	if err != nil || (state != "good" && state != "bad" && state != "none") {
		return false
	}
	a, b := filepath.Join(root, "slots", "a"), filepath.Join(root, "slots", "b")
	for _, path := range []string{a, b} {
		st, err := os.Lstat(path)
		if err != nil || !st.IsDir() {
			return false
		}
	}
	// The TECHO5-only conversion mounts system_a over the store's slot b;
	// slot a stays in userdata. Require the actual mount, not just its marker.
	rdev, rok := deviceOf(root)
	adev, aok := deviceOf(a)
	bdev, bok := deviceOf(b)
	return rok && aok && bok && rdev == adev && adev != bdev && mountedAt(b)
}

// ramRootfsCapacity measures both the real tmpfs and available physical RAM.
// A missing measurement is a refusal, unlike the permissive flash room check.
var ramRootfsCapacity = func(path string) (int64, int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	if uint32(st.Type) != 0x01021994 { // TMPFS_MAGIC
		return 0, 0, fmt.Errorf("%s is not tmpfs", path)
	}
	return int64(st.Bavail) * int64(st.Bsize), memAvailable(), nil
}

func ramRootfsRoom(size, free, available int64) error {
	// Count the whole archive, not the partial download on flash, and leave
	// the shared /run filesystem and physical memory some breathing room.
	if size <= 0 || free < slotMargin || free-slotMargin < size {
		return fmt.Errorf("tmpfs has %d bytes free for a %d-byte archive (need %d bytes to spare)", free, size, slotMargin)
	}
	if available < ramRootfsReserve || available-ramRootfsReserve < size {
		return fmt.Errorf("RAM has %d bytes available for a %d-byte archive (need %d bytes to spare)", available, size, ramRootfsReserve)
	}
	return nil
}

func prepareRAMRootfs(size int64) (string, error) {
	// What a daemon that died during an earlier try left: it holds RAM until the next reboot. Installs
	// run one at a time, so none of it is in use.
	if old, _ := filepath.Glob(filepath.Join(ramRootfsDir, "techo5-rootfs-*")); len(old) > 0 {
		for _, d := range old {
			os.RemoveAll(d)
		}
	}
	free, available, err := ramRootfsCapacity(ramRootfsDir)
	if err != nil {
		return "", err
	}
	if err := ramRootfsRoom(size, free, available); err != nil {
		return "", err
	}
	// A private directory keeps the full and partial archives together.
	return os.MkdirTemp(ramRootfsDir, "techo5-rootfs-")
}
