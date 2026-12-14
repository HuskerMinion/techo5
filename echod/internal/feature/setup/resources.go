package setup

import (
	"cmp"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The Resources card, on Status: how busy the processor is and how hot, how much memory and storage
// is used, and which programs use the processor and the memory most, so that a device that has become
// slow or warm says what is doing it. It reads what /proc and /sys say, the same files the diagnostic
// sensors in Home Assistant come from, and with the page's script is brought up to date every few
// seconds while the tab is open (/setup/resources); without it, a reload does the same.
//
// The processor's use is what happened between two readings: the first one drawn waits half a second
// for a second reading, and after that each one is measured from the reading before it.

func init() {
	routes["/setup/resources"] = (*Feature).resourcesNow
	watching["/setup/resources"] = true
}

// Variables for the tests.
var (
	resReader = metrics.Reader{}
	resDisk   = metrics.Disk
	resDevice = func(dir string) (uint64, bool) {
		fi, err := os.Stat(dir)
		if err != nil {
			return 0, false
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			return 0, false
		}
		return uint64(st.Dev), true
	}
	resNow    = time.Now
	resSettle = 500 * time.Millisecond
	// resFolders are the filesystems said: the one the device keeps its state on (the data
	// partition on an Echo, the app's own folder on a Panel, where /data cannot be read), and the
	// system's.
	resFolders = []resFolder{{layout.StateDir, "web_resources_disk_data"}, {"/", "web_resources_disk_system"}}
	// resListsHere is whether the programs are listed: an app on Android sees only its own processes,
	// so a Panel's lists would name TECHO5 alone; it says it does not list them instead.
	resListsHere = runtime.GOOS != "android"
	// resFlashLife is the flash's wear, read once: the kernel reads it from the chip when it finds the
	// card and it does not move while the device runs.
	resFlashLife = sync.OnceValue(func() metrics.Reading {
		if dev := resReader.Flash(); dev != "" {
			return resReader.FlashLifeUsed(dev)
		}
		return metrics.Reading{}
	})
)

// resFolder is a filesystem the card says how full it is, by a folder on it and the name it is said by.
type resFolder struct{ dir, key string }

// resTop is how many programs each list names.
const resTop = 5

// resStale is how long a reading is measured from: one older than this, from a tab left a while
// ago, would say what the processor did over minutes rather than now.
const resStale = 30 * time.Second

// resSample is one reading of each core's time and of every process's.
type resSample struct {
	at    time.Time
	cores map[int][2]uint64
	procs []metrics.Process
}

func takeSample() resSample {
	return resSample{at: resNow(), cores: resReader.CoreTimes(), procs: processes()}
}

// processes is every process, where the programs are listed (resListsHere).
func processes() []metrics.Process {
	if !resListsHere {
		return nil
	}
	return resReader.Processes()
}

// coreTime is the busy and total time the cores had between two readings, over the cores online in
// both: a core switched off and back on between them is left out, its idle time having been counted
// another way while it was off (metrics.CoreTimes). This kernel switches cores on and off as load
// comes and goes, so a sum over all of them would now and then read the processor as near idle.
func coreTime(prev, cur resSample) (busy, total uint64) {
	for core, now := range cur.cores {
		was, ok := prev.cores[core]
		if !ok || now[0] < was[0] || now[1] < was[1] {
			continue
		}
		busy += now[0] - was[0]
		total += now[1] - was[1]
	}
	return busy, total
}

// resUse is one program in a list: processes of the same name are counted together (a program that
// runs several, or the kernel's threads of one kind), with how many there are.
type resUse struct {
	name   string
	kernel bool
	count  int
	share  float64 // percent of the whole processor, all its cores together
	bytes  uint64
}

// resView is what the card shows.
type resView struct {
	cpu             float64
	cpuKnown        bool
	present, online metrics.Reading
	load            metrics.Reading
	temp, radioTemp metrics.Reading
	memAvail        metrics.Reading // kB
	memTotal        metrics.Reading // kB
	disks           []resDiskUse
	flashLife       metrics.Reading
	topCPU, topMem  []resUse
	lists           bool // the programs are listed (resListsHere)
}

type resDiskUse struct {
	key         string
	used, total int64
}

// resLast is the reading the next one is measured from, and what was measured from it. Two browsers
// asking at once wait for each other rather than each measure from a reading the other just took.
var resLast struct {
	sync.Mutex
	sample resSample
	ok     bool
	view   resView // measured up to sample, when viewOK
	viewOK bool
}

// resFresh is how long what was measured is shown again rather than measured anew: a reload just after
// the card's own refresh, or a second browser, would otherwise measure over a few milliseconds.
const resFresh = time.Second

// measure reads what the card shows. wait is whether it may take a second reading when there is no
// recent one to measure the processor's use from. A find, which draws the tab only to search it, may
// not wait, not even for another browser's measuring: it goes without the processor's figures then.
func measure(wait bool) resView {
	if !wait {
		if !resLast.TryLock() {
			return measureRest(resView{}, processes())
		}
	} else {
		resLast.Lock()
	}
	defer resLast.Unlock()
	prev, ok := resLast.sample, resLast.ok
	if age := resNow().Sub(prev.at); resLast.viewOK && age >= 0 && age < resFresh {
		return resLast.view
	}
	cur := takeSample()
	if !ok || cur.at.Sub(prev.at) > resStale {
		ok = false
		// No core's time to read (an app on Android may not read /proc/stat): a second reading would
		// only hold the page up for nothing.
		if wait && len(cur.cores) > 0 {
			prev = cur
			time.Sleep(resSettle)
			cur, ok = takeSample(), true
		}
	}

	v := resView{}
	if busy, total := coreTime(prev, cur); ok && total > 0 {
		v.cpu, v.cpuKnown = min(100*float64(busy)/float64(total), 100), true
		v.topCPU = busiest(prev.procs, cur.procs, total)
	}
	v = measureRest(v, cur.procs)
	resLast.sample, resLast.ok = cur, true
	// One without the processor's figures is not shown again, as the next asking can measure them;
	// where they cannot be read at all it is, as the next asking would only read the same.
	resLast.view, resLast.viewOK = v, v.cpuKnown || len(cur.cores) == 0
	return v
}

// measureRest is what the card shows besides the processor's use: none of it needs two readings.
func measureRest(v resView, procs []metrics.Process) resView {
	v.topMem, v.lists = largest(procs), resListsHere
	v.present, v.online = resReader.Cores()
	v.load, _ = resReader.Load()
	temps := resReader.Temperatures()
	v.temp = metrics.CPUTemperature(temps)
	if t, found := temps["mtktswmt"]; found {
		v.radioTemp = metrics.Reading{Value: t, Known: true}
	}
	v.memAvail, v.memTotal = resReader.Memory()
	v.disks = disks()
	v.flashLife = resFlashLife()
	return v
}

// busiest is the programs that had the most processor time between two readings, as a share of all
// the time the processor had (total, the time of the cores online in both, together). A process that began between the
// readings counts from nothing; one that ended is not counted.
func busiest(prev, cur []metrics.Process, total uint64) []resUse {
	before := make(map[int]uint64, len(prev))
	for _, p := range prev {
		before[p.PID] = p.Ticks
	}
	return top(cur, func(p metrics.Process, u *resUse) {
		was := before[p.PID]
		if p.Ticks > was {
			u.share = min(u.share+100*float64(p.Ticks-was)/float64(total), 100)
		}
	}, func(u resUse) float64 { return u.share }, 0.05)
}

// largest is the programs holding the most memory. Kernel threads hold none of their own.
func largest(cur []metrics.Process) []resUse {
	return top(cur, func(p metrics.Process, u *resUse) { u.bytes += p.RSS },
		func(u resUse) float64 { return float64(u.bytes) }, 1)
}

// top adds each process to its program's line, then keeps the resTop lines by most, leaving out the
// ones below least. A kernel thread's name is counted by what it is (kerneltask).
func top(procs []metrics.Process, add func(metrics.Process, *resUse), most func(resUse) float64, least float64) []resUse {
	by := map[string]*resUse{}
	for _, p := range procs {
		name := p.Name
		if p.Kernel {
			name = kerneltask(name)
		}
		key := name
		if p.Kernel {
			key = "\x00" + name
		}
		u := by[key]
		if u == nil {
			u = &resUse{name: name, kernel: p.Kernel}
			by[key] = u
		}
		u.count++
		add(p, u)
	}
	var out []resUse
	for _, u := range by {
		if most(*u) >= least {
			out = append(out, *u)
		}
	}
	slices.SortFunc(out, func(a, b resUse) int {
		if c := cmp.Compare(most(b), most(a)); c != 0 {
			return c
		}
		return strings.Compare(a.name, b.name)
	})
	return out[:min(len(out), resTop)]
}

// kerneltask is what a kernel thread is, from its name: kworker/0:1 and kworker/1:2 are both kworker,
// and an interrupt's thread keeps its driver, irq/123-mtk-msdc being irq/mtk-msdc, since which driver
// is busy is the point of listing it.
func kerneltask(name string) string {
	if rest, ok := strings.CutPrefix(name, "irq/"); ok {
		if _, driver, ok := strings.Cut(rest, "-"); ok && driver != "" {
			return "irq/" + driver
		}
		return "irq"
	}
	name, _, _ = strings.Cut(name, "/")
	return name
}

// disks is how full each filesystem is, once each where two folders are on one, and leaving out one
// mounted read-only: a system image is full by design.
func disks() []resDiskUse {
	var out []resDiskUse
	seen := map[uint64]bool{}
	for _, f := range resFolders {
		dev, ok := resDevice(f.dir)
		if !ok || seen[dev] {
			continue
		}
		seen[dev] = true
		free, total, readOnly, err := resDisk(f.dir)
		if err != nil || readOnly || total <= 0 {
			continue
		}
		out = append(out, resDiskUse{key: f.key, used: max(total-free, 0), total: total})
	}
	return out
}

func resourcesSection(w http.ResponseWriter) {
	sectionOpen(w, "resources", tr("web_resources_title"))
	fmt.Fprint(w, `<style>
	  table.res{width:100%;border-collapse:collapse;font-variant-numeric:tabular-nums}
	  table.res th,table.res td{text-align:left;padding:.3rem .4rem;border-bottom:1px solid var(--line);vertical-align:top}
	  table.res th{color:var(--dimtext);font-weight:500;font-size:.85rem}
	  table.res td.n{text-align:right;white-space:nowrap}
	  .resbar{display:inline-block;width:5rem;height:.55rem;border-radius:999px;background:var(--field);overflow:hidden;margin-left:.5rem;vertical-align:middle}
	  .resbar b{display:block;height:100%;background:var(--accent)}
	 </style><div id="resources">`)
	finding := false
	if s, ok := w.(*sectionWriter); ok {
		finding = s.finding
	}
	resourcesBody(w, measure(!finding))
	// Keep the last reading through a network outage. Chain the requests even on a retry: the
	// next one waits for the body of this one, and a stalled request has a deadline of its own.
	fmt.Fprintf(w, `</div><div id="resources-state" role="status"></div>
	 <script>(function(){
	 var b=document.getElementById('resources'),state=document.getElementById('resources-state'),delay=3000;
	 if(!b||!state)return;
	 function again(){setTimeout(tick,delay)}
	 async function tick(){if(document.hidden){again();return}
	  var controller=typeof AbortController==='function'?new AbortController():null;
	  var timeout=controller&&setTimeout(function(){controller.abort()},15000);
	  try{
	   var r=await fetch('/setup/resources',{cache:'no-store',signal:controller?controller.signal:undefined});
	   if(r.status===401||r.status===403){state.textContent=%s;return}
	   if(r.status===404){state.textContent=%s;return}
	   if(!r.ok||r.redirected)throw new Error();
	   b.innerHTML=await r.text();state.textContent='';delay=3000
	  }catch(e){
	   state.textContent=%s;delay=Math.min(30000,delay*2)
	  }finally{clearTimeout(timeout)}
	  again()}
	 again()})()</script>`, trJS("web_not_let_in"), trJS("web_closed_title"), trJS("web_log_reconnecting"))
	fmt.Fprintf(w, `<p class="note" style="margin-bottom:0">%s</p>`, tr("web_resources_note"))
	sectionClose(w)
}

// resourcesNow is the card's contents as they are now, for the page's script to put in its place.
func (f *Feature) resourcesNow(w http.ResponseWriter, r *http.Request) {
	if _, in := f.session(r); !in {
		http.Error(w, tr("web_resources_not_let_in"), http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	resourcesBody(w, measure(true))
}

// resourcesBody writes what is measured: a line each for the processor, its temperature, the memory
// and the storage, and the two lists. A line with nothing measured is left out.
func resourcesBody(w io.Writer, v resView) {
	fmt.Fprint(w, `<div style="overflow-x:auto"><table class="res">`)
	row := func(label, value string, percent float64) {
		bar := ""
		if percent >= 0 {
			bar = fmt.Sprintf(`<span class="resbar"><b style="width:%.0f%%"></b></span>`, min(max(percent, 0), 100))
		}
		fmt.Fprintf(w, `<tr><th>%s</th><td>%s%s</td></tr>`, label, value, bar)
	}

	var cpu []string
	if v.cpuKnown {
		cpu = append(cpu, trf("web_resources_busy_s", "<strong>"+percentText(v.cpu)+"</strong>"))
	}
	if v.present.Known && v.online.Known {
		cpu = append(cpu, trf("web_resources_cores_d_d", int(v.online.Value), int(v.present.Value)))
	}
	if v.load.Known {
		cpu = append(cpu, trf("web_resources_load_s", fmt.Sprintf("%.2f", v.load.Value)))
	}
	if len(cpu) > 0 {
		percent := -1.0
		if v.cpuKnown {
			percent = v.cpu
		}
		row(tr("web_resources_processor"), strings.Join(cpu, " · "), percent)
	}

	var heat []string
	if v.temp.Known {
		heat = append(heat, trf("web_resources_temp_processor_s", "<strong>"+degrees(v.temp.Value)+"</strong>"))
	}
	if v.radioTemp.Known {
		heat = append(heat, trf("web_resources_temp_radio_s", degrees(v.radioTemp.Value)))
	}
	if len(heat) > 0 {
		row(tr("web_resources_temperature"), strings.Join(heat, " · "), -1)
	}

	if v.memTotal.Known && v.memAvail.Known && v.memTotal.Value > 0 {
		total := int64(v.memTotal.Value) << 10
		used := max(total-int64(v.memAvail.Value)<<10, 0)
		row(tr("web_resources_memory"), trf("web_resources_used_s_s", "<strong>"+sizeText(used)+"</strong>", sizeText(total)),
			100*float64(used)/float64(total))
	}

	for _, d := range v.disks {
		row(tr(d.key), trf("web_resources_used_s_s", "<strong>"+sizeText(d.used)+"</strong>", sizeText(d.total)),
			100*float64(d.used)/float64(d.total))
	}
	if v.flashLife.Known {
		row(tr("web_resources_flash_wear"), trf("web_resources_flash_wear_s", percentText(v.flashLife.Value)), -1)
	}
	fmt.Fprint(w, `</table></div>`)

	list := func(title string, uses []resUse, value func(resUse) string, none string) {
		fmt.Fprintf(w, `<p style="margin-bottom:.2rem"><strong>%s</strong></p>`, title)
		if len(uses) == 0 {
			fmt.Fprintf(w, `<p class="note" style="margin-top:0">%s</p>`, none)
			return
		}
		fmt.Fprint(w, `<div style="overflow-x:auto"><table class="res">`)
		for _, u := range uses {
			name := html.EscapeString(u.name)
			if u.count > 1 {
				name += fmt.Sprintf(" ×%d", u.count)
			}
			if u.kernel {
				name = trf("web_resources_kernel_s", name)
			}
			fmt.Fprintf(w, `<tr><td>%s</td><td class="n">%s</td></tr>`, name, value(u))
		}
		fmt.Fprint(w, `</table></div>`)
	}
	if !v.lists {
		fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_resources_nothing_listed"))
		return
	}
	if v.cpuKnown {
		list(tr("web_resources_top_processor"), v.topCPU, func(u resUse) string { return percentText(u.share) },
			tr("web_resources_nothing_busy"))
	}
	list(tr("web_resources_top_memory"), v.topMem, func(u resUse) string { return sizeText(int64(u.bytes)) },
		tr("web_resources_nothing_listed"))
}

// percentText is a share as the card says it: one decimal below ten, whole above.
func percentText(p float64) string {
	if p < 9.95 {
		return fmt.Sprintf("%.1f%%", p)
	}
	return fmt.Sprintf("%.0f%%", p)
}

func degrees(c float64) string { return fmt.Sprintf("%.0f °C", c) }

// sizeText is a size in MB, or GB from a thousand MB on.
func sizeText(n int64) string {
	switch {
	case n >= 1000<<20:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 10<<20:
		return fmt.Sprintf("%.0f MB", float64(n)/(1<<20))
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	}
}
