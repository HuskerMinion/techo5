// Package metrics reads what the machine says about itself: how hot it is, how many cores are
// running, how much memory is left, and where on the network it can be found.
//
// The readings are files in sysfs or proc, so one costs nothing and a missing one is not an error — a
// board that does not have a sensor simply has no value for it.
package metrics

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/nl80211"
)

// Paths are relative to a root so a test can point them at a directory of fixtures rather than at the
// machine running the test.
type Reader struct {
	Root string
}

// Reading is one number the board reported, and whether it reported one at all.
type Reading struct {
	Value float64
	Known bool
}

func known(v float64) Reading { return Reading{Value: v, Known: true} }

// Temperatures are the thermal zones by the name the kernel gives them, in degrees. On a biscuit that
// is mtktscpu for the CPU and mtktswmt for the wifi and Bluetooth combo chip, plus board sensors.
//
// Every zone is looked at, not a fixed count: the 2nd gen Show 5 has sixteen and puts the CPU at
// twelve, and nothing says another board stops there. A zone that names itself and reports no
// temperature, as the virtual ones on the Show 5 do, is left out. Zones are taken in the kernel's
// order, thermal_zone2 before thermal_zone12, and where two share a name the first is the one kept.
//
// The kernel reports millidegrees.
func (r Reader) Temperatures() map[string]float64 {
	out := map[string]float64{}
	zones, _ := filepath.Glob(r.path("sys/class/thermal/thermal_zone*"))
	slices.SortFunc(zones, func(a, b string) int { return cmp.Compare(zoneNumber(a), zoneNumber(b)) })
	for _, zone := range zones {
		name, err := text(zone + "/type")
		if err != nil {
			continue
		}
		if _, seen := out[name]; seen {
			continue
		}
		milli, err := number(zone + "/temp")
		if err != nil {
			continue
		}
		// MediaTek's mtktswmt asks the combo chip through the WMT stub. The Lenovo Smart Clock's MT7668
		// is a chip of its own on SDIO that the stub does not know, so the zone is there and reads 0:
		// no reading, not 0 degrees, as with wifi_temp below.
		if name == "mtktswmt" && milli == 0 {
			continue
		}
		out[name] = milli / 1000
	}
	if _, exists := out["mtktscpu"]; !exists {
		if temp, ok := out["cpu-thermal"]; ok {
			out["mtktscpu"] = temp
		}
	}
	// The Echo Dot 5th gen's MT7663 driver (Amazon's mt76x3, amazon_wifi_temp_sensor.c) has a zone of its
	// own, wifi_temp, which reads 0 while the radio does not answer: no reading then, not 0 degrees.
	if _, exists := out["mtktswmt"]; !exists {
		if temp, ok := out["wifi_temp"]; ok && temp > 0 && temp <= 150 {
			out["mtktswmt"] = temp
		}
	}
	if _, exists := out["mtktswmt"]; !exists {
		if raw, err := text(r.path("proc/net/wlan/get_temperature")); err == nil {
			if key, value, ok := strings.Cut(raw, "="); ok && strings.TrimSpace(key) == "Temperature" {
				if temp, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil && temp >= -40 && temp <= 150 {
					out["mtktswmt"] = temp
				}
			}
		}
	}
	if _, exists := out["mtktswmt"]; !exists {
		if temp, ok := r.mt76Temperature(); ok {
			out["mtktswmt"] = temp
		}
	}
	return out
}

// mt76Temperature is the radio's temperature on a mainline kernel's mt76 driver: the 2nd gen Show 8's
// MT7663 reports it through a hwmon device named mt7615_phy0, where the kernel's driver offers it, in
// millidegrees. Zero is the firmware not answering, not a reading: a
// radio that is on is never that cold.
func (r Reader) mt76Temperature() (float64, bool) {
	devices, _ := filepath.Glob(r.path("sys/class/hwmon/hwmon*"))
	for _, dev := range devices {
		name, err := text(dev + "/name")
		if err != nil || !strings.HasPrefix(name, "mt7615_phy") {
			continue
		}
		milli, err := number(dev + "/temp1_input")
		if temp := milli / 1000; err == nil && temp > 0 && temp <= 150 {
			return temp, true
		}
	}
	return 0, false
}

// zoneNumber is the n of a thermal_zoneN path, or one past any zone for a name that has none.
func zoneNumber(path string) int {
	n, err := strconv.Atoi(strings.TrimPrefix(filepath.Base(path), "thermal_zone"))
	if err != nil {
		return math.MaxInt
	}
	return n
}

// ThermalZone reads one thermal zone by the name the kernel gives it, in degrees, without reading
// the rest of the board's zones. Where two zones share a name, the lower-numbered one is taken,
// matching Temperatures.
func (r Reader) ThermalZone(name string) Reading {
	zones, _ := filepath.Glob(r.path("sys/class/thermal/thermal_zone*"))
	slices.SortFunc(zones, func(a, b string) int { return cmp.Compare(zoneNumber(a), zoneNumber(b)) })
	for _, zone := range zones {
		kind, err := text(zone + "/type")
		if err != nil || kind != name {
			continue
		}
		milli, err := number(zone + "/temp")
		if err != nil || math.IsNaN(milli) || math.IsInf(milli, 0) {
			continue
		}
		return known(milli / 1000)
	}
	return Reading{}
}

// cpuZones are the names the CPU's zone goes by, best first. Amazon's MediaTek kernels call it
// mtktscpu, as the Dot's 3.18 and the Show 5's 4.9 do; a mainline kernel names it after its device
// tree node, cpu-thermal on the MT8183, and some older trees spell that with an underscore.
//
// Amazon's 5.4 kernel on the Echo Dot 5th gen (MT8519) has no mtktscpu: its SoC zones are soc_max, the
// hottest of the die's sensors, and one per cluster (cpu_little0 and on), so soc_max stands for the CPU.
var cpuZones = []string{"mtktscpu", "cpu-thermal", "cpu_thermal", "soc-thermal", "soc_thermal", "soc_max"}

// CPUTemperature picks the CPU out of what Temperatures found. Unknown on a kernel with no thermal
// driver at all. The mainline Show 8's kernel has its driver built in, and the zone is cpu-thermal.
func CPUTemperature(temps map[string]float64) Reading {
	for _, zone := range cpuZones {
		if v, ok := temps[zone]; ok {
			return known(v)
		}
	}
	return Reading{}
}

// BootTime is when the machine started, from the kernel's btime in /proc/stat. The kernel works it
// out from the wall clock on every read, so it moves when the clock is set and is right once NTP
// has run.
func (r Reader) BootTime() (time.Time, bool) {
	body, err := os.ReadFile(r.path("proc/stat"))
	if err != nil {
		return time.Time{}, false
	}
	for line := range strings.SplitSeq(string(body), "\n") {
		value, ok := strings.CutPrefix(line, "btime ")
		if !ok {
			continue
		}
		secs, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err != nil || secs <= 0 {
			return time.Time{}, false
		}
		return time.Unix(secs, 0), true
	}
	return time.Time{}, false
}

// CPUTime is the time the online cores have spent busy, and in all, since boot, in clock ticks, from
// /proc/stat's first line: two readings apart say how busy they were between them. Idle and waiting
// for I/O are not busy, so threads asleep in a driver, which push the load average up, are not.
func (r Reader) CPUTime() (busy, total uint64, ok bool) {
	body, err := os.ReadFile(r.path("proc/stat"))
	if err != nil {
		return 0, 0, false
	}
	line, _, _ := strings.Cut(string(body), "\n")
	fields := strings.Fields(line)
	if len(fields) < 5 || fields[0] != "cpu" {
		return 0, 0, false
	}
	var idle uint64
	for i, f := range fields[1:] {
		v, err := strconv.ParseUint(f, 10, 64)
		if err != nil {
			return 0, 0, false
		}
		total += v
		if i == 3 || i == 4 { // idle, iowait
			idle += v
		}
	}
	return total - idle, total, true
}

// Cores is how many the kernel could use and how many are online. They differ: this kernel hotplugs
// cores, so a device with four can be running two, and any figure about CPU usage means something
// different depending on which it is.
func (r Reader) Cores() (present, online Reading) {
	return r.count("sys/devices/system/cpu/present"), r.count("sys/devices/system/cpu/online")
}

// Load is the one and five minute load averages.
func (r Reader) Load() (one, five Reading) {
	line, err := text(r.path("proc/loadavg"))
	if err != nil {
		return Reading{}, Reading{}
	}

	fields := strings.Fields(line)
	if len(fields) < 2 {
		return Reading{}, Reading{}
	}
	return parse(fields[0]), parse(fields[1])
}

// Memory is what the kernel says is available and what the board has, in kilobytes. Available rather
// than free: free counts only untouched pages and reads alarmingly low on a machine that is working
// properly.
func (r Reader) Memory() (available, total Reading) {
	body, err := os.ReadFile(r.path("proc/meminfo"))
	if err != nil {
		return Reading{}, Reading{}
	}

	for line := range strings.SplitSeq(string(body), "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		kb := parse(strings.TrimSuffix(strings.TrimSpace(value), " kB"))
		switch key {
		case "MemAvailable":
			available = kb
		case "MemTotal":
			total = kb
		}
	}
	return available, total
}

// Wifi is what the radio reports: the signal in dBm, and the bytes carried since boot.
//
// The signal is asked of nl80211 (lib/nl80211), as iw's link reads it: the station of the network the
// radio is joined to. A current kernel answers the first read of the wireless extensions' file,
// /proc/net/wireless, for a cfg80211 radio with a warning in its log, in the daemon's name ("uses
// wireless extensions which will stop working for Wi-Fi 7 hardware; use nl80211"), and one built without
// it, as the Show 8 2nd gen's is (#642), has no such file at all. So the file is read only where nl80211
// gives no answer, whatever the reason: a radio whose driver is not cfg80211's, one that gives no signal, a
// question the kernel refuses, a scan list that has lost the network in use. Where the file is missing
// too, wpa_supplicant is asked. Only a radio that nl80211 and the interface's own state both say is not
// joined has no signal without anything else being asked.
func (r Reader) Wifi() (signal, rx, tx Reading) {
	dbm, err := r.link()
	switch {
	case err == nil:
		signal = known(float64(dbm))
	case errors.Is(err, nl80211.ErrNotJoined) && r.linkDown():
	default:
		signal = r.signalElsewhere()
	}

	body, err := os.ReadFile(r.path("proc/net/dev"))
	if err != nil {
		return signal, Reading{}, Reading{}
	}

	for line := range strings.SplitSeq(string(body), "\n") {
		name, rest, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(name) != r.wifiInterface() {
			continue
		}
		if fields := strings.Fields(rest); len(fields) >= 9 {
			rx, tx = parse(fields[0]), parse(fields[8])
		}
	}
	return signal, rx, tx
}

// link is nl80211's answer for the interface's link, in dBm. A Reader with a Root of fixtures has
// only its files, and never asks the machine the test runs on.
func (r Reader) link() (int, error) {
	switch {
	case linkSignal != nil:
		return linkSignal(r.wifiInterface())
	case r.Root != "":
		return 0, nl80211.ErrNotWireless
	}
	return nl80211.Signal(r.wifiInterface())
}

// linkSignal, where a test sets it, answers in nl80211's place.
var linkSignal func(iface string) (int, error)

// linkDown is whether the kernel says the interface has no link. A driver that keeps no such state
// ("unknown"), or a state that cannot be read, is not taken for one.
func (r Reader) linkDown() bool {
	state, err := os.ReadFile(r.path("sys/class/net/" + r.wifiInterface() + "/operstate"))
	if err != nil {
		return false
	}
	switch strings.TrimSpace(string(state)) {
	case "down", "dormant", "lowerlayerdown":
		return true
	}
	return false
}

// signalElsewhere is the signal /proc/net/wireless has for the interface, or wpa_supplicant's where
// there is no such file. The file keeps it as an unsigned byte, so anything above 127 is a negative dBm.
func (r Reader) signalElsewhere() (signal Reading) {
	body, err := os.ReadFile(r.path("proc/net/wireless"))
	if errors.Is(err, fs.ErrNotExist) {
		if out, err := wpaSignal(r.wifiInterface()); err == nil {
			return pollSignal(out)
		}
	}
	if err != nil {
		return Reading{}
	}
	for line := range strings.SplitSeq(string(body), "\n") {
		name, rest, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(name) != r.wifiInterface() {
			continue
		}
		if fields := strings.Fields(rest); len(fields) >= 3 {
			if level := parse(strings.TrimSuffix(fields[2], ".")); level.Known {
				if level.Value > 127 {
					level.Value -= 256
				}
				signal = level
			}
		}
	}
	return signal
}

// wpaSignal runs "wpa_cli signal_poll", which asks the supplicant about the access point the radio is
// joined to. The control socket is where the boot scripts open it. A variable for tests, and never waited
// for longer than a few seconds.
var wpaSignal = func(iface string) ([]byte, error) {
	path, err := toolPath("wpa_cli")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, path, "-p", "/run/wpa", "-i", iface, "signal_poll").Output()
}

// pollSignal is the "RSSI=-43" line of signal_poll, in dBm. A radio that is not joined answers FAIL, and
// one whose driver has no value says 0 or -9999: the signal is unknown then.
func pollSignal(out []byte) Reading {
	for line := range strings.SplitSeq(string(out), "\n") {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), "RSSI="); ok {
			if signal := parse(value); signal.Known && signal.Value < 0 && signal.Value > -128 {
				return signal
			}
			return Reading{}
		}
	}
	return Reading{}
}

// toolPath finds a program where the images keep it, wpa_cli in /sbin on the Dots, and
// otherwise on the PATH.
func toolPath(name string) (string, error) {
	for _, dir := range []string{"/usr/sbin/", "/sbin/", "/usr/bin/"} {
		if _, err := os.Stat(dir + name); err == nil {
			return dir + name, nil
		}
	}
	return exec.LookPath(name)
}

// wifiInterface is the only one on this board: wlan0 on every Echo, mlan0 on the Surface RT
// (layout.WifiInterface). A Reader with a Root of fixtures reads wlan0's.
func (r Reader) wifiInterface() string {
	if r.Root != "" {
		return "wlan0"
	}
	return layout.WifiInterface()
}

// count reads a cpu list like "0-3" or "0-1,3" and reports how many it names.
func (r Reader) count(path string) Reading {
	list, err := text(r.path(path))
	if err != nil {
		return Reading{}
	}

	var n float64
	for part := range strings.SplitSeq(list, ",") {
		lo, hi, ranged := strings.Cut(part, "-")
		first, err := strconv.Atoi(strings.TrimSpace(lo))
		if err != nil {
			continue
		}
		if !ranged {
			n++
			continue
		}
		last, err := strconv.Atoi(strings.TrimSpace(hi))
		if err != nil {
			continue
		}
		n += float64(last - first + 1)
	}
	if n == 0 {
		return Reading{}
	}
	return known(n)
}

func (r Reader) path(p string) string {
	if r.Root == "" {
		return "/" + p
	}
	return r.Root + "/" + p
}

// text reads a small kernel file with plain read calls, not os.File's. sysfs files accept epoll, so Go
// hands them to its poller, and one that answers EAGAIN (the Meta Portal's cam_thermal while the
// camera is held) is waited on forever: the HA API's start read the temperatures and never got past
// it. Here EAGAIN is an error like any other, and the zone is skipped.
func text(path string) (string, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return "", &fs.PathError{Op: "open", Path: path, Err: err}
	}
	defer syscall.Close(fd)
	var body []byte
	buf := make([]byte, 4096)
	for len(body) < 1<<20 {
		n, err := syscall.Read(fd, buf)
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return "", &fs.PathError{Op: "read", Path: path, Err: err}
		}
		if n <= 0 {
			break
		}
		body = append(body, buf[:n]...)
	}
	return strings.TrimSpace(string(body)), nil
}

func number(path string) (float64, error) {
	body, err := text(path)
	if err != nil {
		return 0, err
	}
	return strconv.ParseFloat(body, 64)
}

func parse(s string) Reading {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return Reading{}
	}
	return known(v)
}
