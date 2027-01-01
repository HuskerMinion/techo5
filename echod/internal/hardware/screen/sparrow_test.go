//go:build !dot && !spot && !panel

package screen

import (
	"testing"
	"unsafe"
)

// The structs the Smart Clock's display goes through are the kernel's 32-bit compat layouts, and the
// ioctl numbers carry their sizes, so a field added or moved shows here before it reaches a unit. All
// are fixed width, so the sizes hold on any build that runs the test.
func TestTheSmartClockDisplayStructsAreTheKernels(t *testing.T) {
	for _, c := range []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"ion_allocation_data", unsafe.Sizeof(ionAlloc{}), 20},
		{"ion_fd_data", unsafe.Sizeof(ionFD{}), 8},
		{"ion_custom_data", unsafe.Sizeof(ionCustom{}), 8},
		{"ion_mm_data", unsafe.Sizeof(ionMM{}), 72},
		{"ion_sys_data", unsafe.Sizeof(ionSys{}), 52},
		{"disp_session_config", unsafe.Sizeof(dispSession{}), 36},
		{"disp_input_config", unsafe.Sizeof(dispInput{}), 100},
		{"disp_session_input_config", unsafe.Sizeof(dispSessionInput{}), 1284},
	} {
		if c.got != c.want {
			t.Errorf("%s: %d bytes, want %d", c.name, c.got, c.want)
		}
	}
}
