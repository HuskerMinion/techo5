//go:build !linux

package update

// SharesStorageWithFireOS is about an Echo's own storage: there is none here.
func SharesStorageWithFireOS() bool { return false }
