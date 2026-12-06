package input

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

// struct input_event starts with a struct timeval, two kernel longs: 16 bytes on a 32-bit build, 24
// on arm64. evdev refuses a read shorter than one event, so the size is checked against x/sys/unix's
// own per-architecture Timeval as well as the numbers the kernel headers give.
func TestEventLayout(t *testing.T) {
	var kernel struct {
		time      unix.Timeval
		typ, code uint16
		value     int32
	}
	if eventSize != unsafe.Sizeof(kernel) {
		t.Errorf("eventSize = %d, sizeof(struct input_event) = %d", eventSize, unsafe.Sizeof(kernel))
	}
	if evType != unsafe.Offsetof(kernel.typ) || evCode != unsafe.Offsetof(kernel.code) || evValue != unsafe.Offsetof(kernel.value) {
		t.Errorf("type/code/value at %d/%d/%d, want %d/%d/%d", evType, evCode, evValue,
			unsafe.Offsetof(kernel.typ), unsafe.Offsetof(kernel.code), unsafe.Offsetof(kernel.value))
	}
	if want := map[int]int{32: 16, 64: 24}[strconv.IntSize]; eventSize != want {
		t.Errorf("eventSize = %d, want %d", eventSize, want)
	}
}

// struct input_absinfo is six s32s on every ABI; EVIOCGABS carries its size.
func TestAbsInfoSize(t *testing.T) {
	if got := unsafe.Sizeof(AbsInfo{}); got != 24 {
		t.Errorf("sizeof(AbsInfo) = %d, want 24", got)
	}
}

// KeysReported reads each device's key mask from sysfs, skipping the devices skip names, and needs
// every code asked for.
func TestKeysReported(t *testing.T) {
	root := t.TempDir()
	dev := func(n, name, keys string) {
		dir := filepath.Join(root, "class", "input", n)
		if err := os.MkdirAll(filepath.Join(dir, "capabilities"), 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(dir, "name"), []byte(name+"\n"), 0o644)
		_ = os.WriteFile(filepath.Join(dir, "capabilities", "key"), []byte(keys+"\n"), 0o644)
	}
	dev("input0", "Goodix Capacitive TouchScreen", "0")
	dev("input1", "rk805 pwrkey", "10000000000000 0") // KEY_POWER (116): bit 52 of the second 64-bit word
	if KeysReported(root, nil, 114, 115) {
		t.Fatal("no device has the volume keys")
	}
	dev("input2", "adc-keys", "c000000000000 0") // KEY_VOLUMEDOWN and KEY_VOLUMEUP (114, 115): bits 50 and 51
	if !KeysReported(root, nil, 114, 115) {
		t.Fatal("adc-keys has both volume keys")
	}
	if KeysReported(root, func(n string) bool { return n == "adc-keys" }, 114, 115) {
		t.Fatal("a skipped device counted")
	}
	// A Bluetooth remote or a USB keyboard with volume keys is not the device's own buttons.
	for i, bus := range []string{"0005", "0003"} {
		root = t.TempDir()
		n := "input" + strconv.Itoa(i)
		dev(n, "Remote", "c000000000000 0")
		if err := os.MkdirAll(filepath.Join(root, "class", "input", n, "id"), 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(root, "class", "input", n, "id", "bustype"), []byte(bus+"\n"), 0o644)
		if KeysReported(root, nil, 114, 115) {
			t.Fatalf("an external device on bus %s counted", bus)
		}
	}
}
