package metrics

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Process is one process as /proc tells it: what it is called, how much processor time it has had
// since it started, and how much memory it holds. Two readings apart say what it used between them.
type Process struct {
	PID  int
	Name string
	// Kernel is a kernel thread: it holds no memory of its own, and its name is the kernel's.
	Kernel bool
	// Ticks is its user and system time since it started, every thread of it together, in the clock
	// ticks CPUTime counts in.
	Ticks uint64
	// RSS is its resident memory in bytes, including what it shares with other processes.
	RSS uint64
}

// pfKthread is PF_KTHREAD in a process's flags: the kernel's own thread.
const pfKthread = 0x00200000

// Processes is every process /proc lists. One that ends while it is read is left out, as is one whose
// files it may not read (an app on a tablet sees only its own).
func (r Reader) Processes() []Process {
	dirs, err := os.ReadDir(r.path("proc"))
	if err != nil {
		return nil
	}
	page := uint64(os.Getpagesize())
	var out []Process
	for _, d := range dirs {
		pid, err := strconv.Atoi(d.Name())
		if err != nil || pid <= 0 {
			continue
		}
		if p, ok := r.process(pid, page); ok {
			out = append(out, p)
		}
	}
	return out
}

// process reads /proc/<pid>/stat. Its second field, the name, is in parentheses and may hold spaces and
// parentheses of its own, so the fields after it are counted from the last ')'.
func (r Reader) process(pid int, page uint64) (Process, bool) {
	dir := r.path("proc/" + strconv.Itoa(pid))
	body, err := os.ReadFile(dir + "/stat")
	if err != nil {
		return Process{}, false
	}
	s := string(body)
	open, end := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if open < 0 || end < open {
		return Process{}, false
	}
	f := strings.Fields(s[end+1:])
	if len(f) < 22 {
		return Process{}, false
	}
	// From the state on: flags is the 9th field of the line, utime and stime the 14th and 15th, rss
	// (in pages) the 24th.
	var v [4]uint64
	for i, at := range []int{6, 11, 12, 21} {
		n, err := strconv.ParseUint(f[at], 10, 64)
		if err != nil {
			return Process{}, false
		}
		v[i] = n
	}
	p := Process{PID: pid, Name: s[open+1 : end], Kernel: v[0]&pfKthread != 0, Ticks: v[1] + v[2], RSS: v[3] * page}
	if !p.Kernel {
		if name := commandName(dir); name != "" {
			p.Name = name
		}
	}
	return p, true
}

// commandName is the program a process was started as, from the first word of its command line: the
// kernel cuts the name in stat to 15 characters. A command line rewritten into a sentence (a process
// that names what it is doing) keeps the name in stat.
func commandName(dir string) string {
	body, err := os.ReadFile(dir + "/cmdline")
	if err != nil {
		return ""
	}
	argv0, _, _ := strings.Cut(string(body), "\x00")
	argv0 = strings.TrimPrefix(argv0, "-") // a login shell, -sh, is sh
	if argv0 == "" || strings.ContainsRune(argv0, ' ') {
		return ""
	}
	return filepath.Base(argv0)
}

// CoreTimes is each core's busy and total time since boot, in clock ticks, from /proc/stat's cpuN
// lines, by core number. Only online cores have a line. Measure between two readings over the cores
// in both: a core switched off and on again comes back with its idle time counted differently (on
// kernels that stop the tick, an offline core's idle comes from a counter that lags), which on
// CPUTime's sum of every core reads as a jump of idle time, and the processor as near idle.
func (r Reader) CoreTimes() map[int][2]uint64 {
	body, err := os.ReadFile(r.path("proc/stat"))
	if err != nil {
		return nil
	}
	out := map[int][2]uint64{}
	for line := range strings.SplitSeq(string(body), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 || !strings.HasPrefix(fields[0], "cpu") || fields[0] == "cpu" {
			continue
		}
		core, err := strconv.Atoi(fields[0][3:])
		if err != nil {
			continue
		}
		var busy, total uint64
		ok := true
		for i, f := range fields[1:] {
			v, err := strconv.ParseUint(f, 10, 64)
			if err != nil {
				ok = false
				break
			}
			total += v
			if i != 3 && i != 4 { // idle, iowait
				busy += v
			}
		}
		if ok {
			out[core] = [2]uint64{busy, total}
		}
	}
	return out
}
