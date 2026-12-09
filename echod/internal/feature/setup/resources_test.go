package setup

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
)

// fakeMachine is a /proc and /sys for the Resources card: the processor's time on /proc/stat's first
// line, and a process per entry of procs (name, ticks, resident pages, kernel thread).
type fakeProc struct {
	pid    int
	name   string
	ticks  uint64
	pages  uint64
	kernel bool
}

func writeMachine(t *testing.T, root string, busy, idle uint64, procs []fakeProc) {
	t.Helper()
	files := map[string]string{
		"proc/stat":                            fmt.Sprintf("cpu  %d 0 0 %d 0 0 0 0 0 0\n", busy, idle),
		"proc/meminfo":                         "MemTotal:        1048576 kB\nMemFree:          100000 kB\nMemAvailable:     786432 kB\n",
		"proc/loadavg":                         "1.25 0.90 0.80 2/150 1234\n",
		"sys/devices/system/cpu/present":       "0-3",
		"sys/devices/system/cpu/online":        "0-1",
		"sys/class/thermal/thermal_zone0/type": "mtktscpu",
		"sys/class/thermal/thermal_zone0/temp": "54000",
		"sys/class/thermal/thermal_zone1/type": "mtktswmt",
		"sys/class/thermal/thermal_zone1/temp": "47000",
	}
	for _, p := range procs {
		flags := 4194560
		if p.kernel {
			flags = 69238880
		}
		dir := fmt.Sprintf("proc/%d/", p.pid)
		files[dir+"stat"] = fmt.Sprintf("%d (%s) S 1 1 1 0 -1 %d 0 0 0 0 %d 0 0 0 20 0 1 0 5 1000 %d 0\n",
			p.pid, p.name, flags, p.ticks, p.pages)
		files[dir+"cmdline"] = ""
		if !p.kernel {
			files[dir+"cmdline"] = "/usr/bin/" + p.name + "\x00"
		}
	}
	for name, body := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func fakeResources(t *testing.T) (root string, step func(d time.Duration)) {
	t.Helper()
	root = t.TempDir()
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	r, n, s, fo, d, dv := resReader, resNow, resSettle, resFolders, resDisk, resDevice
	resLast.Lock()
	last, ok := resLast.sample, resLast.ok
	resLast.ok = false
	resLast.Unlock()
	t.Cleanup(func() {
		resReader, resNow, resSettle, resFolders, resDisk, resDevice = r, n, s, fo, d, dv
		resLast.Lock()
		resLast.sample, resLast.ok = last, ok
		resLast.Unlock()
	})
	resReader = metrics.Reader{Root: root}
	resNow = func() time.Time { return now }
	resSettle = 0
	resFolders = []resFolder{{"/data", "web_resources_disk_data"}, {"/", "web_resources_disk_system"}, {"/same", "web_resources_disk_system"}}
	resDevice = func(dir string) (uint64, bool) {
		if dir == "/same" {
			return 1, true
		}
		return uint64(len(dir)), true // "/" is 1, so /same is the same filesystem as /
	}
	resDisk = func(dir string) (int64, int64, bool, error) {
		if dir == "/data" {
			return 3 << 30, 4 << 30, false, nil
		}
		return 0, 1 << 30, true, nil // a read-only system image
	}
	return root, func(d time.Duration) { now = now.Add(d) }
}

// Between two readings, each program's share is its time over all the processor's time, programs of
// one name are counted together, kernel threads by what they are, and the memory list is by resident
// memory; the read-only system image and a second folder on one filesystem are left out.
func TestResourcesMeasureBetweenTwoReadings(t *testing.T) {
	root, step := fakeResources(t)
	writeMachine(t, root, 1000, 9000, []fakeProc{
		{pid: 10, name: "techo5", ticks: 500, pages: 20000},
		{pid: 11, name: "go2rtc", ticks: 100, pages: 5000},
		{pid: 12, name: "sh", ticks: 1, pages: 100},
		{pid: 13, name: "sh", ticks: 1, pages: 100},
		{pid: 20, name: "kworker/0:1", ticks: 10, kernel: true},
		{pid: 21, name: "kworker/1:2", ticks: 10, kernel: true},
	})
	measure(false) // the first reading, to measure from
	step(2 * time.Second)
	// 1000 ticks of processor time pass, 400 of them busy: techo5 300, the kworkers 50 together.
	writeMachine(t, root, 1400, 9600, []fakeProc{
		{pid: 10, name: "techo5", ticks: 800, pages: 20000},
		{pid: 11, name: "go2rtc", ticks: 100, pages: 5000},
		{pid: 12, name: "sh", ticks: 1, pages: 100},
		{pid: 13, name: "sh", ticks: 1, pages: 100},
		{pid: 20, name: "kworker/0:1", ticks: 40, kernel: true},
		{pid: 21, name: "kworker/1:2", ticks: 30, kernel: true},
	})
	v := measure(false)
	if !v.cpuKnown || v.cpu != 40 {
		t.Fatalf("cpu = %v (%v), want 40", v.cpu, v.cpuKnown)
	}
	if len(v.topCPU) != 2 || v.topCPU[0].name != "techo5" || v.topCPU[0].share != 30 ||
		v.topCPU[1].name != "kworker" || !v.topCPU[1].kernel || v.topCPU[1].count != 2 || v.topCPU[1].share != 5 {
		t.Fatalf("topCPU = %+v", v.topCPU)
	}
	page := uint64(os.Getpagesize())
	if len(v.topMem) != 3 || v.topMem[0].name != "techo5" || v.topMem[0].bytes != 20000*page ||
		v.topMem[2].name != "sh" || v.topMem[2].count != 2 {
		t.Fatalf("topMem = %+v", v.topMem)
	}
	if len(v.disks) != 1 || v.disks[0].key != "web_resources_disk_data" || v.disks[0].used != 1<<30 {
		t.Fatalf("disks = %+v", v.disks)
	}

	var b strings.Builder
	resourcesBody(&b, v)
	got := b.String()
	for _, want := range []string{
		"<strong>40%</strong>", "2 of 4 cores on", "load 1.25", "<strong>54 °C</strong>", "Wi-Fi chip 47 °C",
		"<strong>256 MB</strong> used of 1.0 GB", "<strong>1.0 GB</strong> used of 4.0 GB",
		"<td>techo5</td><td class=\"n\">30%</td>", "<td>kworker ×2 (kernel)</td><td class=\"n\">5.0%</td>",
		"<td>sh ×2</td>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("card lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "System storage") {
		t.Errorf("card names the read-only system image:\n%s", got)
	}
}

// With no reading to measure from and no wait allowed (a find), the card says no processor figures
// rather than make them up, and still says the rest.
func TestResourcesWithoutAReadingToMeasureFrom(t *testing.T) {
	root, _ := fakeResources(t)
	writeMachine(t, root, 1000, 9000, []fakeProc{{pid: 10, name: "techo5", ticks: 500, pages: 20000}})
	v := measure(false)
	if v.cpuKnown || v.topCPU != nil {
		t.Fatalf("cpu = %v (%v), topCPU = %+v: measured from nothing", v.cpu, v.cpuKnown, v.topCPU)
	}
	var b strings.Builder
	resourcesBody(&b, v)
	if got := b.String(); strings.Contains(got, "Using the processor most") || !strings.Contains(got, "Using memory most") {
		t.Fatalf("card:\n%s", got)
	}
}

// A program's name comes from the device's own files: one made to look like markup is shown as text.
func TestResourcesEscapeProgramNames(t *testing.T) {
	var b strings.Builder
	resourcesBody(&b, resView{topMem: []resUse{{name: "<img src=x>", count: 1, bytes: 1 << 20}}})
	if got := b.String(); strings.Contains(got, "<img") || !strings.Contains(got, "&lt;img src=x&gt;") {
		t.Fatalf("card:\n%s", got)
	}
}
