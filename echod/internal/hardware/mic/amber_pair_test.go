//go:build !dot && !spot && !panel

package mic

import (
	"testing"
	"unsafe"
)

func TestGPIOv2RequestSize(t *testing.T) {
	if n := unsafe.Sizeof(gpioV2Request{}); n != 592 {
		t.Fatalf("gpio_v2_line_request is %d bytes, want 592", n)
	}
}
