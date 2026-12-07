//go:build linux && !panel && !(cannoli && !brownie)

package maintenance

import (
	"testing"
	"unsafe"
)

// The FITRIM ioctl number and struct size must match Linux's uapi/linux/fs.h definition.
func TestFITRIMEncoding(t *testing.T) {
	if sz := unsafe.Sizeof(fstrimRange{}); sz != 24 {
		t.Fatalf("sizeof(fstrimRange) = %d, want 24", sz)
	}
	want := uintptr(3<<30) | unsafe.Sizeof(fstrimRange{})<<16 | uintptr('X')<<8 | 121
	if ioctlFITRIM != want {
		t.Fatalf("ioctlFITRIM = 0x%x, want 0x%x", uintptr(ioctlFITRIM), want)
	}
}
