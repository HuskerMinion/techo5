//go:build !dot

package addons

// storageReserveMB is the room left free on the storage partition when an add-on is installed or
// updated, so a firmware rootfs download (up to ~120 MB on an arm64 Show) and the device's own
// settings and logs always have space.
const storageReserveMB = 160

func storageReserve(string) int64 { return storageReserveMB }
