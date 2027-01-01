package setup

import (
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
)

// Run the script as sent to a browser, with a clock we can advance and no network. A lost
// connection used to leave the last figures on the screen forever after three failed requests.
func TestResourcesRefreshAfterAnOutage(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("the Resources script test needs Node.js")
	}
	fakeResources(t)
	w := httptest.NewRecorder()
	resourcesSection(w)
	_, tail, ok := strings.Cut(w.Body.String(), "<script>")
	script, _, closed := strings.Cut(tail, "</script>")
	if !ok || !closed {
		t.Fatal("no Resources script")
	}
	const browser = `
const assert = require('assert').strict;
const body = {innerHTML:'last'}, state = {textContent:''}, timers = new Map();
const document = {hidden:false, getElementById:id=>({resources:body,'resources-state':state})[id]};
function setTimeout(fn,ms){timers.set(fn,ms);return fn}
function clearTimeout(fn){timers.delete(fn)}
function fire(ms){
  assert.equal(timers.size,1);
  const [fn,delay]=timers.entries().next().value;
  assert.equal(delay,ms);
  timers.delete(fn);
  return fn();
}
let calls=0, status=0;
async function fetch(url,options){
  calls++;
  if(!status) throw Error('offline');
  if(status===-1) return new Promise((_,reject)=>options.signal.addEventListener('abort',reject));
  return {ok:status===200,status,text:async()=>'new'};
}
`
	const exercise = `
process.exitCode=1; // An unresolved promise alone does not keep Node running.
(async()=>{
  document.hidden=true; await fire(3000); assert.equal(calls,0);
  document.hidden=false;
  for(const ms of [3000,6000,12000,24000,30000]){
    await fire(ms);
    assert.equal(body.innerHTML,'last'); assert.ok(state.textContent);
  }
  status=503; await fire(30000);
  if(typeof AbortController==='function'){
    status=-1; const stalled=fire(30000); fire(15000); await stalled;
  }
  status=200; await fire(30000);
  assert.equal(body.innerHTML,'new'); assert.equal(state.textContent,'');
  for(status of [401,403,404]){
    if(status!==401) start();
    state.textContent='';
    await fire(3000);
    assert.equal(timers.size,0); assert.ok(state.textContent);
  }
  process.exitCode=0;
})().catch(err=>{console.error(err)});
`
	cmd := exec.CommandContext(t.Context(), node, "-")
	cmd.Stdin = strings.NewReader(browser + "function start(){\n" + script + "\n}\nstart();\n" + exercise)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Resources refresh: %v\n%s", err, out)
	}
}

// The other tests here draw the Status tab, and with it the Resources card: they read an empty /proc
// rather than the machine running them, and do not wait for a second reading.
func init() {
	resReader = metrics.Reader{Root: filepath.Join(os.TempDir(), "techo5-setup-test-no-proc")}
	resSettle = 0
}

// fakeProc is a process for writeMachine: its name, ticks, resident pages, and whether it is a kernel
// thread.
type fakeProc struct {
	pid    int
	name   string
	ticks  uint64
	pages  uint64
	kernel bool
}

// writeMachine is a /proc and /sys for the Resources card: busy and idle time split over two online
// cores (cpu0 and cpu1) on /proc/stat, and a process per entry of procs.
func writeMachine(t *testing.T, root string, busy, idle uint64, procs []fakeProc) {
	t.Helper()
	files := map[string]string{
		"proc/stat": fmt.Sprintf("cpu  %d 0 0 %d 0 0 0 0 0 0\ncpu0 %d 0 0 %d 0 0 0 0 0 0\ncpu1 %d 0 0 %d 0 0 0 0 0 0\n",
			busy, idle, busy/2, idle/2, busy-busy/2, idle-idle/2),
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

func writeStat(t *testing.T, root, stat string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, "proc", "stat"), []byte(stat), 0o644); err != nil {
		t.Fatal(err)
	}
}

func fakeResources(t *testing.T) (root string, step func(d time.Duration)) {
	t.Helper()
	root = t.TempDir()
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	r, n, s, fo, d, dv, li, fl := resReader, resNow, resSettle, resFolders, resDisk, resDevice, resListsHere, resFlashLife
	resLast.Lock()
	last, ok, view, viewOK := resLast.sample, resLast.ok, resLast.view, resLast.viewOK
	resLast.ok, resLast.viewOK = false, false
	resLast.Unlock()
	t.Cleanup(func() {
		resReader, resNow, resSettle, resFolders, resDisk, resDevice, resListsHere, resFlashLife = r, n, s, fo, d, dv, li, fl
		resLast.Lock()
		resLast.sample, resLast.ok, resLast.view, resLast.viewOK = last, ok, view, viewOK
		resLast.Unlock()
	})
	resReader = metrics.Reader{Root: root}
	resListsHere = true
	resFlashLife = func() metrics.Reading { return metrics.Reading{} }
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
	resourcesBody(&b, resView{lists: true, topMem: []resUse{{name: "<img src=x>", count: 1, bytes: 1 << 20}}})
	if got := b.String(); strings.Contains(got, "<img") || !strings.Contains(got, "&lt;img src=x&gt;") {
		t.Fatalf("card:\n%s", got)
	}
}

// A core switched off and back on between two readings is left out of both the processor's figure and
// the programs' shares: its idle time comes back counted another way, and a sum over every core would
// read as the processor near idle.
func TestResourcesLeaveOutACoreSwitchedOffBetweenReadings(t *testing.T) {
	root, step := fakeResources(t)
	writeMachine(t, root, 0, 0, []fakeProc{{pid: 10, name: "techo5", pages: 1}})
	writeStat(t, root, "cpu  100 0 0 100 0 0 0 0 0 0\ncpu0 100 0 0 100 0 0 0 0 0 0\n")
	measure(false)
	step(2 * time.Second)
	// cpu0 had 100 ticks, 80 busy, all of them techo5's; cpu1 came on with a lagging idle count of 5000.
	writeMachine(t, root, 0, 0, []fakeProc{{pid: 10, name: "techo5", ticks: 80, pages: 1}})
	writeStat(t, root, "cpu  180 0 0 5120 0 0 0 0 0 0\ncpu0 180 0 0 120 0 0 0 0 0 0\ncpu1 0 0 0 5000 0 0 0 0 0 0\n")
	v := measure(false)
	if !v.cpuKnown || v.cpu != 80 || len(v.topCPU) != 1 || v.topCPU[0].share != 80 {
		t.Fatalf("cpu = %v (%v), topCPU = %+v, want 80 over cpu0 alone", v.cpu, v.cpuKnown, v.topCPU)
	}
}

// What was measured less than a second ago is shown again rather than measured over a few
// milliseconds; after that, it is measured anew.
func TestResourcesShowAFreshMeasureAgain(t *testing.T) {
	root, step := fakeResources(t)
	writeMachine(t, root, 1000, 9000, nil)
	measure(false)
	step(2 * time.Second)
	writeMachine(t, root, 1500, 9500, nil)
	if v := measure(false); v.cpu != 50 {
		t.Fatalf("cpu = %v, want 50", v.cpu)
	}
	step(200 * time.Millisecond)
	writeMachine(t, root, 1500, 9600, nil)
	if v := measure(false); v.cpu != 50 {
		t.Fatalf("cpu 200 ms later = %v, want the 50 measured before", v.cpu)
	}
	step(2 * time.Second)
	if v := measure(false); v.cpu != 0 {
		t.Fatalf("cpu 2 s later = %v, want 0, measured from the reading before", v.cpu)
	}
}

// A find does not wait for another browser's measuring: it goes without the processor's figures.
func TestResourcesFindDoesNotWaitForAMeasure(t *testing.T) {
	root, _ := fakeResources(t)
	writeMachine(t, root, 1000, 9000, []fakeProc{{pid: 10, name: "techo5", ticks: 500, pages: 20000}})
	resLast.Lock()
	done := make(chan resView, 1)
	go func() { done <- measure(false) }()
	select {
	case v := <-done:
		resLast.Unlock()
		if v.cpuKnown || len(v.topMem) != 1 {
			t.Fatalf("find measured %+v", v)
		}
	case <-time.After(5 * time.Second):
		resLast.Unlock()
		t.Fatal("a find waited for the measure in progress")
	}
}

// A kernel thread is counted by what it is, an interrupt's by its driver.
func TestKernelTask(t *testing.T) {
	for name, want := range map[string]string{
		"kworker/0:1": "kworker", "ksoftirqd/3": "ksoftirqd", "irq/123-mtk-msdc": "irq/mtk-msdc", "irq/9": "irq", "kthreadd": "kthreadd",
	} {
		if got := kerneltask(name); got != want {
			t.Errorf("kerneltask(%q) = %q, want %q", name, got, want)
		}
	}
}

// Where the programs are not listed (an app on Android sees only its own), the card says so in place
// of the two lists, and no process is read.
func TestResourcesWithoutLists(t *testing.T) {
	root, step := fakeResources(t)
	resListsHere = false
	writeMachine(t, root, 1000, 9000, []fakeProc{{pid: 10, name: "techo5", ticks: 500, pages: 20000}})
	measure(false)
	step(2 * time.Second)
	writeMachine(t, root, 1500, 9500, []fakeProc{{pid: 10, name: "techo5", ticks: 900, pages: 20000}})
	v := measure(false)
	if v.lists || v.topCPU != nil || v.topMem != nil || !v.cpuKnown {
		t.Fatalf("view = %+v", v)
	}
	var b strings.Builder
	resourcesBody(&b, v)
	got := b.String()
	if !strings.Contains(got, "does not list its programs") || strings.Contains(got, "Using the processor most") || strings.Contains(got, "techo5") {
		t.Fatalf("card:\n%s", got)
	}
}

// With no core's time to read (/proc/stat refused), the card does not wait for a second reading, and
// what it measured is shown again rather than read anew at once.
func TestResourcesWithoutCoresDoNotWait(t *testing.T) {
	root, _ := fakeResources(t)
	resSettle = time.Hour
	writeMachine(t, root, 1000, 9000, nil)
	if err := os.Remove(filepath.Join(root, "proc", "stat")); err != nil {
		t.Fatal(err)
	}
	done := make(chan resView, 1)
	go func() { done <- measure(true) }()
	select {
	case v := <-done:
		if v.cpuKnown {
			t.Fatalf("a processor figure from nothing: %+v", v)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("measure waited for a second reading with no cores to read")
	}
	resLast.Lock()
	cached := resLast.viewOK
	resLast.Unlock()
	if !cached {
		t.Fatal("the view without cores is not shown again")
	}
}

// Memory said available beyond the total is no memory used, not a negative size.
func TestResourcesUsedIsNeverNegative(t *testing.T) {
	var b strings.Builder
	resourcesBody(&b, resView{lists: true,
		memTotal: metrics.Reading{Value: 1024, Known: true}, memAvail: metrics.Reading{Value: 2048, Known: true}})
	if got := b.String(); !strings.Contains(got, "<strong>0.0 MB</strong> used of 1.0 MB") {
		t.Fatalf("card:\n%s", got)
	}
}
