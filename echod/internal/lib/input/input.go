// Package input reads Linux evdev devices directly, with no cgo and no getevent.
package input

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

// Event types we care about.
const (
	EvSyn = 0x00
	EvKey = 0x01
	EvRel = 0x02
	EvAbs = 0x03
	EvSw  = 0x05
	EvRep = 0x14
)

// sizeof(struct input_event): a timeval of two kernel longs, then u16 type, u16 code, s32 value,
// with the tail padded back out to the timeval's alignment. evdev rejects a read shorter than one
// whole event with EINVAL rather than returning a truncated one, so this has to be right.
const (
	longSize  = strconv.IntSize / 8
	eventSize = 2*longSize + 8

	evType  = 2 * longSize
	evCode  = evType + 2
	evValue = evCode + 2
)

// Event is one evdev record. The timestamp is kept at the width the kernel reports it.
type Event struct {
	Sec, Usec uint64
	Type      uint16
	Code      uint16
	Value     int32
}

func (e Event) TypeName() string {
	switch e.Type {
	case EvSyn:
		return "SYN"
	case EvKey:
		return "KEY"
	case EvRel:
		return "REL"
	case EvAbs:
		return "ABS"
	case EvSw:
		return "SW"
	case EvRep:
		return "REP"
	}
	return fmt.Sprintf("TYPE_%d", e.Type)
}

func (e Event) CodeName() string {
	if e.Type != EvKey {
		return fmt.Sprintf("%d", e.Code)
	}
	return fmt.Sprintf("KEY_%d", e.Code)
}

func (e Event) String() string {
	action := ""
	if e.Type == EvKey {
		switch e.Value {
		case 0:
			action = " release"
		case 1:
			action = " press"
		case 2:
			action = " repeat"
		}
	}
	return fmt.Sprintf("%-4s %-16s value=%d%s", e.TypeName(), e.CodeName(), e.Value, action)
}

// Device is an open evdev node.
type Device struct {
	Path string
	Name string
	f    *os.File

	closeOnce sync.Once
	closeErr  error
}

// Open opens one event node and reads its reported name.
func Open(path string) (*Device, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	return &Device{Path: path, Name: nameFor(path), f: f}, nil
}

// nameFor reads the device name from sysfs, which avoids an EVIOCGNAME ioctl.
func nameFor(path string) string {
	base := filepath.Base(path)
	b, err := os.ReadFile("/sys/class/input/" + base + "/device/name")
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(b))
}

// Read blocks for the next event.
func (d *Device) Read() (Event, error) {
	var buf [eventSize]byte
	if _, err := readFull(d.f, buf[:]); err != nil {
		return Event{}, err
	}
	return Event{
		Sec:   word(buf[0:]),
		Usec:  word(buf[longSize:]),
		Type:  binary.LittleEndian.Uint16(buf[evType:]),
		Code:  binary.LittleEndian.Uint16(buf[evCode:]),
		Value: int32(binary.LittleEndian.Uint32(buf[evValue:])),
	}, nil
}

// word reads a kernel long, which is what the timestamp is made of.
func word(b []byte) uint64 {
	if longSize == 4 {
		return uint64(binary.LittleEndian.Uint32(b))
	}
	return binary.LittleEndian.Uint64(b)
}

// Close releases the node. Closing it twice is expected rather than a failure: a service ends a
// blocking read by closing the node from the side (the Run methods in hardware/touch and the other
// input services do that), and the supervisor then closes the service on its way out. The first
// answer is kept and returned again, so a real close failure is still reported and the second,
// expected one is not.
func (d *Device) Close() error {
	d.closeOnce.Do(func() { d.closeErr = d.f.Close() })
	return d.closeErr
}

func readFull(f *os.File, b []byte) (int, error) {
	n := 0
	for n < len(b) {
		m, err := f.Read(b[n:])
		if err != nil {
			return n, err
		}
		n += m
	}
	return n, nil
}

// List returns every /dev/input/event* node with its name.
func List() ([]*Device, error) {
	paths, err := filepath.Glob("/dev/input/event*")
	if err != nil {
		return nil, err
	}
	var out []*Device
	for _, p := range paths {
		d, err := Open(p)
		if err != nil {
			continue
		}
		out = append(out, d)
	}
	return out, nil
}

// AbsInfo is what the kernel reports about one absolute axis: its current value and its range.
type AbsInfo struct {
	Value, Min, Max, Fuzz, Flat, Resolution int32
}

// Abs queries an absolute axis with EVIOCGABS, for a touchscreen's coordinate ranges.
func (d *Device) Abs(code uint16) (AbsInfo, error) {
	var info AbsInfo
	// _IOR('E', 0x40 + code, struct input_absinfo): 24 bytes, read direction.
	req := uintptr(0x80184540 + uint32(code))
	// Through the raw connection, not File.Fd(): Fd() puts the descriptor into blocking mode and
	// takes it out of the runtime's poller, after which Close no longer wakes a blocked Read — a
	// reader waiting for a touch that never comes would hang the shutdown.
	rc, err := d.f.SyscallConn()
	if err != nil {
		return info, fmt.Errorf("input: %s: %w", d.Path, err)
	}
	var errno syscall.Errno
	if err := rc.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(unsafe.Pointer(&info)))
	}); err != nil {
		return info, fmt.Errorf("input: %s: %w", d.Path, err)
	}
	if errno != 0 {
		return info, fmt.Errorf("input: EVIOCGABS %#x on %s: %w", code, d.Path, errno)
	}
	return info, nil
}

// Switch reads a switch's state now, with EVIOCGSW, rather than waiting for it to change.
//
// A switch is not a button: it reports a position that is already true when the daemon starts, and
// the kernel sends nothing until it moves. A camera shutter that was closed before the daemon came
// up would otherwise read as open until somebody touched it.
//
// The ioctl answers with a bitmap of every switch the device has, one bit per code, so the reply is
// sized to hold the code being asked about and the bit picked out of it.
func (d *Device) Switch(code uint16) (bool, error) {
	bytes := int(code)/8 + 1
	state := make([]byte, bytes)
	// _IOR('E', 0x1b, len): the length travels in the request's size field.
	req := uintptr(0x8000451b | uint32(bytes)<<16)
	// Through the raw connection, for the reason Abs gives.
	rc, err := d.f.SyscallConn()
	if err != nil {
		return false, fmt.Errorf("input: %s: %w", d.Path, err)
	}
	var errno syscall.Errno
	if err := rc.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(unsafe.Pointer(&state[0])))
	}); err != nil {
		return false, fmt.Errorf("input: %s: %w", d.Path, err)
	}
	if errno != 0 {
		return false, fmt.Errorf("input: EVIOCGSW %#x on %s: %w", code, d.Path, errno)
	}
	return state[code/8]&(1<<(code%8)) != 0, nil
}

// FindPrefix opens the first built-in event node whose reported name starts with prefix, for a driver
// that puts a per-unit suffix in the name (mainline edt-ft5x06: "generic ft5x06 (3e)", the module id).
func FindPrefix(prefix string) (*Device, error) {
	paths, err := filepath.Glob("/dev/input/event*")
	if err != nil {
		return nil, err
	}
	for _, p := range paths {
		if IsExternal(p) {
			continue
		}
		if strings.HasPrefix(nameFor(p), prefix) {
			return Open(p)
		}
	}
	return nil, fmt.Errorf("input: no device named %q or starting with it", prefix)
}

// Find opens the one built-in event node whose reported name matches, leaving every other node closed.
func Find(name string) (*Device, error) {
	paths, err := filepath.Glob("/dev/input/event*")
	if err != nil {
		return nil, err
	}
	for _, p := range paths {
		if IsExternal(p) {
			continue
		}
		if nameFor(p) != name {
			continue
		}
		return Open(p)
	}
	return nil, fmt.Errorf("input: no device named %q", name)
}

// Held is an event node found by its name and kept open, for a state read often: a switch read every
// frame. Opening gpio-keys and closing it again took 12 ms on a Smart Display 8 on mainline (the
// driver's own open and close), reading its switches on a node already open 4.5 µs; the mute switch
// was read so in every frame the screen drew. A node that stops answering (gone, its number given to
// another) is let go and found again.
type Held struct {
	name string
	mu   sync.Mutex
	dev  *Device
}

// Hold is the node named name, opened when first read.
func Hold(name string) *Held { return &Held{name: name} }

// Switch is the held node's switch code, as Device.Switch reads it.
func (h *Held) Switch(code uint16) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.dev != nil {
		if on, err := h.dev.Switch(code); err == nil {
			return on, nil
		}
		h.dev.Close()
		h.dev = nil
	}
	d, err := Find(h.name)
	if err != nil {
		return false, err
	}
	on, err := d.Switch(code)
	if err != nil {
		d.Close()
		return false, err
	}
	h.dev = d
	return on, nil
}

// Grab takes or releases exclusive evdev delivery (EVIOCGRAB) on d so neither the kernel VT keyboard
// handler nor any other open descriptor receives events while grabbed.
func (d *Device) Grab(on bool) error {
	const eviocGrab = uintptr(0x40044590) // _IOW('E', 0x90, int)
	arg := uintptr(0)
	if on {
		arg = 1
	}
	rc, err := d.f.SyscallConn()
	if err != nil {
		return fmt.Errorf("input: %s: %w", d.Path, err)
	}
	var errno syscall.Errno
	if err := rc.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, eviocGrab, arg)
	}); err != nil {
		return fmt.Errorf("input: %s: %w", d.Path, err)
	}
	if errno != 0 {
		return fmt.Errorf("input: EVIOCGRAB(%v) on %s: %w", on, d.Path, errno)
	}
	return nil
}

const (
	BusUSB       = 0x03
	BusBluetooth = 0x05
)

// IsExternal reports whether path's sysfs bustype is an external USB or Bluetooth peripheral rather
// than a built-in board button or sensor.
func IsExternal(path string) bool {
	return IsExternalAt("/sys", path)
}

// IsExternalAt reports whether path is an external USB or Bluetooth input device under sysRoot.
func IsExternalAt(sysRoot, path string) bool {
	bus := busTypeAt(sysRoot, filepath.Base(path))
	return bus == BusBluetooth || bus == BusUSB
}

// busTypeAt is the bustype of the event node base (eventN) under sysRoot, or 0 when unread.
func busTypeAt(sysRoot, base string) uint16 {
	return busType(filepath.Join(sysRoot, "class", "input", base, "device"))
}

// busType is the bustype of the input device at dir (/sys/class/input/inputN, which an event node's
// device is), or 0 when unread.
func busType(dir string) uint16 {
	b, err := os.ReadFile(filepath.Join(dir, "id", "bustype"))
	if err != nil {
		return 0
	}
	v, err := strconv.ParseUint(strings.TrimSpace(string(b)), 16, 16)
	if err != nil {
		return 0
	}
	return uint16(v)
}

// HIDNode describes a connected external Bluetooth HID event node (a game controller or keyboard).
type HIDNode struct {
	Path    string
	Name    string
	Address string // lowercase peer MAC from sysfs uniq, when reported
	Kind    string // "gamepad" or "keyboard"
	HasKeys bool   // reports standard alphanumeric keyboard keys
}

// BluetoothHID discovers connected external Bluetooth HID event nodes (uhid or hidp), excluding
// virtual uinput AVRCP nodes, and keeping only nodes whose peer MAC satisfies allowAddr when non-nil.
func BluetoothHID(sysRoot, devRoot string, allowAddr func(addr string) bool) []HIDNode {
	paths, err := filepath.Glob(filepath.Join(devRoot, "input", "event*"))
	if err != nil {
		return nil
	}
	// Linux's input_bits_to_string checks in_compat_syscall(), so 32-bit userspace on a 64-bit
	// kernel receives 32-bit hex words matching strconv.IntSize.
	wordBits := strconv.IntSize
	var out []HIDNode
	for _, devPath := range paths {
		base := filepath.Base(devPath)
		sysEvent := filepath.Join(sysRoot, "class", "input", base)
		if busTypeAt(sysRoot, base) != BusBluetooth {
			continue
		}
		// Require a real uhid or bluetooth sysfs lineage, excluding BlueZ's virtual uinput AVRCP
		// media-key nodes (/sys/devices/virtual/input/inputN/eventM) and any unresolvable link.
		realSys, err := filepath.EvalSymlinks(sysEvent)
		if err != nil {
			continue
		}
		norm := filepath.ToSlash(realSys)
		if strings.Contains(norm, "/devices/virtual/input/") ||
			(!strings.Contains(norm, "/uhid/") && !strings.Contains(norm, "/bluetooth/")) {
			continue
		}
		uniqBytes, _ := os.ReadFile(filepath.Join(sysEvent, "device", "uniq"))
		addr := strings.ToLower(strings.TrimSpace(string(uniqBytes)))
		if addr == "" {
			addr = hidUniqFromUevent(filepath.Join(sysEvent, "device", "device", "uevent"))
		}
		if allowAddr != nil && !allowAddr(addr) {
			continue
		}
		nameBytes, _ := os.ReadFile(filepath.Join(sysEvent, "device", "name"))
		name := strings.TrimSpace(string(nameBytes))
		if name == "" {
			name = "Bluetooth Input"
		}
		keyMask, _ := os.ReadFile(filepath.Join(sysEvent, "device", "capabilities", "key"))
		absMask, _ := os.ReadFile(filepath.Join(sysEvent, "device", "capabilities", "abs"))
		hasGamepad := capBitSet(string(keyMask), 0x130, wordBits) || // BTN_SOUTH / BTN_GAMEPAD
			capBitSet(string(keyMask), 0x120, wordBits) || // BTN_JOYSTICK
			capBitSet(string(keyMask), 0x220, wordBits) || // BTN_DPAD_UP
			(capBitSet(string(absMask), 0x00, wordBits) && !capBitSet(string(absMask), 0x35, wordBits))
		hasKeys := capBitSet(string(keyMask), 30, wordBits) && capBitSet(string(keyMask), 28, wordBits) // KEY_A && KEY_ENTER
		kind := "gamepad"
		if hasKeys && !hasGamepad {
			kind = "keyboard"
		}
		out = append(out, HIDNode{
			Path:    devPath,
			Name:    name,
			Address: addr,
			Kind:    kind,
			HasKeys: hasKeys,
		})
	}
	return out
}

func hidUniqFromUevent(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "HID_UNIQ="); ok {
			return strings.ToLower(strings.TrimSpace(rest))
		}
	}
	return ""
}

// KeysReported says whether every one of codes is reported by some built-in input device under
// sysRoot (/sys in use) whose name skip does not refuse: from each device's capabilities/key mask, so
// before any key is pressed. External USB and Bluetooth devices (a remote, a keyboard, a uhid node) are
// left out, as IsExternal leaves them out of the buttons: a remote's volume keys are not the device's.
func KeysReported(sysRoot string, skip func(name string) bool, codes ...uint16) bool {
	dirs, _ := filepath.Glob(filepath.Join(sysRoot, "class", "input", "input*"))
	found := map[uint16]bool{}
	for _, dir := range dirs {
		if bus := busType(dir); bus == BusUSB || bus == BusBluetooth {
			continue
		}
		name, _ := os.ReadFile(filepath.Join(dir, "name"))
		if skip != nil && skip(strings.TrimSpace(string(name))) {
			continue
		}
		mask, err := os.ReadFile(filepath.Join(dir, "capabilities", "key"))
		if err != nil {
			continue
		}
		for _, c := range codes {
			if capBitSet(string(mask), int(c), strconv.IntSize) {
				found[c] = true
			}
		}
	}
	return len(found) == len(codes)
}

func capBitSet(raw string, bit int, defaultWordBits int) bool {
	words := strings.Fields(raw)
	if len(words) == 0 || bit < 0 {
		return false
	}
	wb := defaultWordBits
	for _, w := range words {
		if len(w) > 8 {
			wb = 64
			break
		}
	}
	wordIdx := bit / wb
	if wordIdx >= len(words) {
		return false
	}
	v, err := strconv.ParseUint(words[len(words)-1-wordIdx], 16, 64)
	if err != nil {
		return false
	}
	return v&(1<<uint(bit%wb)) != 0
}

// AVRCPNode finds the event node BlueZ makes for a connected Bluetooth device's AVRCP passthrough keys
// (a speaker's Vol+, Vol- and Play/Pause): a virtual uinput node named "<device name> (AVRCP)" whose
// uniq is the device's address. BluetoothHID leaves these nodes out; this reads only the one of the
// device given, matching its address (uniq) when BlueZ reports one, else its name. Of several (BlueZ
// makes a new node at each connect, and an old one can linger) the newest, the highest event number,
// is the live one; two connected devices of one name and no uniq are not told apart. When the node has no entry under devRoot (a rootfs whose mdev did not see it), the
// entry is made in devRoot from the node's major:minor in sysfs, on devtmpfs, so nothing is written to
// the flash. It returns "" when there is no such node (yet).
func AVRCPNode(sysRoot, devRoot, name, address string) string {
	paths, err := filepath.Glob(filepath.Join(sysRoot, "class", "input", "event*"))
	if err != nil {
		return ""
	}
	best, bestN := "", -1
	for _, sysEvent := range paths {
		base := filepath.Base(sysEvent)
		n, err := strconv.Atoi(strings.TrimPrefix(base, "event"))
		if err != nil || n <= bestN {
			continue
		}
		realSys, err := filepath.EvalSymlinks(sysEvent)
		if err != nil || !strings.Contains(filepath.ToSlash(realSys), "/devices/virtual/input/") {
			continue
		}
		nameBytes, _ := os.ReadFile(filepath.Join(sysEvent, "device", "name"))
		got := strings.TrimSpace(string(nameBytes))
		if !strings.HasSuffix(got, " (AVRCP)") {
			continue
		}
		uniqBytes, _ := os.ReadFile(filepath.Join(sysEvent, "device", "uniq"))
		uniq := strings.TrimSpace(string(uniqBytes))
		if uniq != "" && address != "" {
			if !strings.EqualFold(uniq, address) {
				continue
			}
		} else if !strings.EqualFold(strings.TrimSuffix(got, " (AVRCP)"), name) {
			continue
		}
		best, bestN = base, n
	}
	if best == "" {
		return ""
	}
	node := filepath.Join(devRoot, "input", best)
	if _, err := os.Stat(node); err != nil {
		devBytes, err := os.ReadFile(filepath.Join(sysRoot, "class", "input", best, "dev"))
		if err != nil {
			return ""
		}
		var major, minor uint32
		if _, err := fmt.Sscanf(strings.TrimSpace(string(devBytes)), "%d:%d", &major, &minor); err != nil {
			return ""
		}
		_ = os.MkdirAll(filepath.Dir(node), 0o755)
		if err := mknodChar(node, major, minor); err != nil && !errors.Is(err, os.ErrExist) {
			return ""
		}
	}
	return node
}
