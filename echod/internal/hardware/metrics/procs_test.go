package metrics

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func fakeProcess(t *testing.T, root, pid, stat, cmdline string) {
	t.Helper()
	dir := filepath.Join(root, "proc", pid)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cmdline"), []byte(cmdline), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A process's time and memory come from its stat line, counted from the name's closing parenthesis
// (a name may hold spaces and parentheses), and its name from the program it was started as; a kernel
// thread keeps the kernel's name, and what is not a process is passed over.
func TestProcessesReadTimeMemoryAndName(t *testing.T) {
	root := t.TempDir()
	page := uint64(os.Getpagesize())
	// pid (comm) state ppid pgrp session tty tpgid flags minflt cminflt majflt cmajflt utime stime
	// cutime cstime priority nice threads itreal starttime vsize rss
	fakeProcess(t, root, "100", "100 (a (b) c) S 1 100 100 0 -1 4194560 10 0 0 0 250 50 0 0 20 0 12 0 900 1000000 300 18446744073709551615\n",
		"/usr/local/bin/techo5-with-a-long-name\x00--flag\x00")
	fakeProcess(t, root, "7", "7 (kworker/0:1) I 2 0 0 0 -1 69238880 0 0 0 0 0 40 0 0 20 0 1 0 5 0 0 18446744073709551615\n", "")
	fakeProcess(t, root, "200", "200 (nginx) S 1 200 200 0 -1 4194560 0 0 0 0 3 4 0 0 20 0 1 0 5 0 10 0\n",
		"nginx: worker process\x00")
	fakeProcess(t, root, "300", "300 (cut) S 1\n", "")
	if err := os.MkdirAll(filepath.Join(root, "proc", "self"), 0o755); err != nil {
		t.Fatal(err)
	}

	got := Reader{Root: root}.Processes()
	slices.SortFunc(got, func(a, b Process) int { return a.PID - b.PID })
	want := []Process{
		{PID: 7, Name: "kworker/0:1", Kernel: true, Ticks: 40},
		{PID: 100, Name: "techo5-with-a-long-name", Ticks: 300, RSS: 300 * page},
		{PID: 200, Name: "nginx", Ticks: 7, RSS: 10 * page},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Processes() = %+v, want %+v", got, want)
	}
}

// No /proc, as in a test or an app on a tablet that may not list it: no processes, not an error.
func TestProcessesWithoutProc(t *testing.T) {
	if got := (Reader{Root: t.TempDir()}).Processes(); got != nil {
		t.Fatalf("Processes() = %+v, want nil", got)
	}
}

func TestDiskOfATemporaryDirectory(t *testing.T) {
	free, total, _, err := Disk(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if total <= 0 || free < 0 || free > total {
		t.Fatalf("Disk() = free %d of %d", free, total)
	}
}
