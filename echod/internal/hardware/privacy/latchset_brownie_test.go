//go:build dot && cannoli && brownie

package privacy

import (
	"testing"
	"unsafe"
)

// The request has the kernel's layout (struct gpio_v2_line_request is 592 bytes), so the ioctl
// numbers are the kernel's: GPIO_V2_GET_LINE_IOCTL 0xc250b407, GPIO_V2_LINE_SET_VALUES_IOCTL 0xc010b40f.
func TestMuteSetIoctlsMatchTheKernel(t *testing.T) {
	if n := unsafe.Sizeof(gpioV2Request{}); n != 592 {
		t.Fatalf("gpio_v2_line_request is %d bytes, want 592", n)
	}
	if gpioV2GetLine != 0xc250b407 || gpioV2SetValues != 0xc010b40f {
		t.Fatalf("ioctls %#x %#x, want 0xc250b407 0xc010b40f", gpioV2GetLine, gpioV2SetValues)
	}
	if latchSet == nil {
		t.Fatal("the Echo Dot 4th gen build has no mute set line")
	}
}
