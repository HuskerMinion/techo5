package input

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBluetoothHIDDiscoveryExcludesUinputAndClassifiesDevices(t *testing.T) {
	root := t.TempDir()
	sysRoot := filepath.Join(root, "sys")
	devRoot := filepath.Join(root, "dev")
	if err := os.MkdirAll(filepath.Join(sysRoot, "class", "input"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(devRoot, "input"), 0o755); err != nil {
		t.Fatal(err)
	}

	makeNode := func(event, realRel, bus, name, uniq, keyMask, absMask string) string {
		realDir := filepath.Join(sysRoot, realRel)
		devDir := filepath.Join(realDir, "device")
		for _, sub := range []string{"id", "capabilities"} {
			if err := os.MkdirAll(filepath.Join(devDir, sub), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		_ = os.WriteFile(filepath.Join(devDir, "id", "bustype"), []byte(bus+"\n"), 0o644)
		_ = os.WriteFile(filepath.Join(devDir, "name"), []byte(name+"\n"), 0o644)
		_ = os.WriteFile(filepath.Join(devDir, "uniq"), []byte(uniq+"\n"), 0o644)
		_ = os.WriteFile(filepath.Join(devDir, "capabilities", "key"), []byte(keyMask+"\n"), 0o644)
		_ = os.WriteFile(filepath.Join(devDir, "capabilities", "abs"), []byte(absMask+"\n"), 0o644)
		if err := os.Symlink(realDir, filepath.Join(sysRoot, "class", "input", event)); err != nil {
			t.Fatal(err)
		}
		devNode := filepath.Join(devRoot, "input", event)
		_ = os.WriteFile(devNode, nil, 0o600)
		return devNode
	}

	// 1. Built-in GPIO button (BUS_HOST 0019): not external, not Bluetooth HID.
	gpioPath := makeNode("event0", "devices/platform/gpio-keys/input/input0/event0", "0019", "gpio-keys", "", "0", "0")
	// 2. BlueZ virtual uinput AVRCP node (BUS_BLUETOOTH 0005 under /devices/virtual/input/): excluded from HID!
	_ = makeNode("event1", "devices/virtual/input/input1/event1", "0005", "AVRCP", "", "0", "0")
	// 3. 8BitDo Pro 2 gamepad over uhid (BTN_SOUTH = 0x130 = bit 304 -> word 4 bit 48 in 64-bit mask).
	_ = makeNode("event2", "devices/virtual/misc/uhid/0005:2DC8:6006.0001/input/input2/event2",
		"0005", "8BitDo Pro 2", "E4:17:D8:AA:BB:CC",
		"1000000000000 0 0 0 0", "30027")
	// 4. Bluetooth keyboard (KEY_A=30, KEY_ENTER=28 -> 0x50000000 in word 0, 32-bit mask).
	kbPath := makeNode("event3", "devices/virtual/misc/uhid/0005:05AC:0255.0002/input/input3/event3",
		"0005", "Keychron K3", "AA:BB:CC:11:22:33",
		"50000000", "0")
	// 5. Unapproved Bluetooth keyboard: filtered out by allowAddr.
	_ = makeNode("event4", "devices/virtual/misc/uhid/0005:05AC:0255.0003/input/input4/event4",
		"0005", "Neighbor Keyboard", "DE:AD:BE:EF:00:01",
		"50000000", "0")
	// 6. Non-uhid/non-bluetooth symlink spoofing bustype 0005: rejected by lineage check.
	_ = makeNode("event5", "devices/platform/fake-bt/input/input5/event5",
		"0005", "Fake BT", "AA:BB:CC:11:22:33",
		"50000000", "0")
	// 7. 32-bit compat mask on arm64 kernel (BTN_SOUTH = 0x130 -> word 9 bit 16 = 0x10000) + HID_UNIQ fallback.
	_ = makeNode("event6", "devices/platform/soc/bluetooth/hci0/hci0:12/0005:045E:02FD.0004/input/input6/event6",
		"0005", "Xbox Wireless Controller", "",
		"10000 0 0 0 0 0 0 0 0 0", "0")
	ueventDir := filepath.Join(sysRoot, "devices/platform/soc/bluetooth/hci0/hci0:12/0005:045E:02FD.0004/input/input6/event6", "device", "device")
	_ = os.MkdirAll(ueventDir, 0o755)
	_ = os.WriteFile(filepath.Join(ueventDir, "uevent"), []byte("HID_NAME=Xbox Wireless Controller\nHID_UNIQ=11:22:33:44:55:66\n"), 0o644)

	if IsExternalAt(sysRoot, gpioPath) {
		t.Fatal("built-in gpio-keys reported as external")
	}
	if !IsExternalAt(sysRoot, kbPath) {
		t.Fatal("Bluetooth keyboard not reported as external")
	}
	if !capBitSet("10000 0 0 0 0 0 0 0 0 0", 0x130, 32) {
		t.Fatal("32-bit compat capability mask failed to decode BTN_SOUTH (0x130)")
	}

	allowed := map[string]bool{
		"e4:17:d8:aa:bb:cc": true,
		"aa:bb:cc:11:22:33": true,
		"11:22:33:44:55:66": true,
	}
	got := BluetoothHID(sysRoot, devRoot, func(addr string) bool { return allowed[strings.ToLower(addr)] })
	if len(got) != 3 {
		t.Fatalf("BluetoothHID = %+v, want 3 nodes (2 gamepads + 1 keyboard)", got)
	}
	if got[0].Name != "8BitDo Pro 2" || got[0].Kind != "gamepad" || got[0].HasKeys {
		t.Fatalf("gamepad node = %+v", got[0])
	}
	if got[1].Name != "Keychron K3" || got[1].Kind != "keyboard" || !got[1].HasKeys {
		t.Fatalf("keyboard node = %+v", got[1])
	}
	if got[2].Name != "Xbox Wireless Controller" || got[2].Address != "11:22:33:44:55:66" {
		t.Fatalf("uevent fallback node = %+v", got[2])
	}
}

func TestAVRCPNodeMatchesOutputDeviceOnly(t *testing.T) {
	root := t.TempDir()
	sysRoot := filepath.Join(root, "sys")
	devRoot := filepath.Join(root, "dev")
	_ = os.MkdirAll(filepath.Join(sysRoot, "class", "input"), 0o755)
	_ = os.MkdirAll(filepath.Join(devRoot, "input"), 0o755)
	make1 := func(event, realRel, name, uniq string) {
		real := filepath.Join(sysRoot, realRel)
		_ = os.MkdirAll(filepath.Join(real, "device"), 0o755)
		_ = os.WriteFile(filepath.Join(real, "device", "name"), []byte(name+"\n"), 0o644)
		_ = os.WriteFile(filepath.Join(real, "device", "uniq"), []byte(uniq+"\n"), 0o644)
		_ = os.WriteFile(filepath.Join(real, "dev"), []byte("13:77\n"), 0o644)
		if err := os.Symlink(real, filepath.Join(sysRoot, "class", "input", event)); err != nil {
			t.Fatal(err)
		}
	}
	make1("event3", "devices/virtual/input/input3/event3", "Boom (AVRCP)", "aa:bb:cc:dd:ee:01")
	make1("event4", "devices/virtual/input/input4/event4", "Other (AVRCP)", "aa:bb:cc:dd:ee:02")
	make1("event5", "devices/virtual/input/input5/event5", "Boom (AVRCP)", "aa:bb:cc:dd:ee:01") // newer, same device
	make1("event6", "devices/platform/x/input/input6/event6", "Boom (AVRCP)", "aa:bb:cc:dd:ee:01")
	var made []string
	old := mknodChar
	defer func() { mknodChar = old }()
	mknodChar = func(p string, major, minor uint32) error {
		if major != 13 || minor != 77 {
			t.Errorf("dev %d:%d", major, minor)
		}
		made = append(made, filepath.Base(p))
		return os.WriteFile(p, nil, 0o600)
	}
	if got := AVRCPNode(sysRoot, devRoot, "Boom", "AA:BB:CC:DD:EE:01"); filepath.Base(got) != "event5" {
		t.Fatalf("got %q, want event5 (newest of the device, not a non-virtual node)", got)
	}
	if len(made) != 1 || made[0] != "event5" {
		t.Fatalf("node made: %v", made)
	}
	if got := AVRCPNode(sysRoot, devRoot, "Other", ""); filepath.Base(got) != "event4" {
		t.Fatalf("name match: %q", got)
	}
	if got := AVRCPNode(sysRoot, devRoot, "Nobody", "aa:bb:cc:dd:ee:99"); got != "" {
		t.Fatalf("matched another device: %q", got)
	}
}
