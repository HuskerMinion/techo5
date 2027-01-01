//go:build linux

package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// TestRuntimeSettingsForTheFilter checks the binary is built with the runtime settings the extract
// child's seccomp filter relies on (godebug.go): naming of memory mappings off (no prctl) and the
// once-a-second re-read of the container CPU limit off (no pread64).
func TestRuntimeSettingsForTheFilter(t *testing.T) {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		t.Fatal("no build info")
	}
	want := map[string]bool{"decoratemappings=0": false, "updatemaxprocs=0": false}
	for _, s := range bi.Settings {
		if s.Key == "DefaultGODEBUG" {
			for _, kv := range strings.Split(s.Value, ",") {
				if _, ok := want[kv]; ok {
					want[kv] = true
				}
			}
			for kv, seen := range want {
				if !seen {
					t.Errorf("DefaultGODEBUG = %q, want %s", s.Value, kv)
				}
			}
			return
		}
	}
	t.Fatal("build info has no DefaultGODEBUG; want decoratemappings=0 and updatemaxprocs=0")
}

// runTestHelperMappingNames installs a seccomp filter that kills only the calling
// thread on prctl, as a 4.9 kernel's SECCOMP_RET_KILL does to a call the extract
// filter does not allow, then grows the heap the way a block OTA's pass cache does.
func runTestHelperMappingNames() error {
	runtime.LockOSThread()
	runtime.GOMAXPROCS(1)
	filter := []unix.SockFilter{
		{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: 0}, // seccomp_data.nr
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, Jt: 0, Jf: 1, K: uint32(unix.SYS_PRCTL)},
		{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_KILL_THREAD},
		{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ALLOW},
	}
	prog := unix.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("no_new_privs: %w", err)
	}
	if _, _, errno := syscall.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, unix.SECCOMP_FILTER_FLAG_TSYNC, uintptr(unsafe.Pointer(&prog))); errno != 0 {
		return fmt.Errorf("seccomp: %w", errno)
	}
	runtime.KeepAlive(filter)
	var keep [][]byte
	for i := 0; i < 4; i++ {
		b := make([]byte, 16<<20)
		b[len(b)-1] = 1
		keep = append(keep, b)
	}
	runtime.KeepAlive(keep)
	fmt.Println("grew")
	return nil
}

func runMappingNamesHelper(t *testing.T, env []string, limit time.Duration) (finished bool, out string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	var buf bytes.Buffer
	cmd := exec.Command(self, testHelperMappingNamesArg)
	cmd.Env = env
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			if strings.Contains(buf.String(), "seccomp:") {
				t.Skipf("seccomp filters unavailable here: %s", buf.String())
			}
			t.Fatalf("helper failed: %v: %s", err, buf.String())
		}
		return true, buf.String()
	case <-time.After(limit):
		_ = cmd.Process.Kill()
		<-done
		return false, buf.String()
	}
}

// TestHeapGrowthSurvivesThreadKillOnPrctl runs the binary's own runtime settings under
// a filter that kills only the thread making a prctl, as the Echo Show 5 1st gen's 4.9
// kernel did to the extract child (#866): with mapping names on, the first heap growth
// froze the whole child. With them off (godebug.go) the heap grows and the child goes on.
func TestHeapGrowthSurvivesThreadKillOnPrctl(t *testing.T) {
	if _, err := os.Stat("/proc/self/maps"); errors.Is(err, os.ErrNotExist) {
		t.Skip("no /proc")
	}
	finished, out := runMappingNamesHelper(t, []string{}, 30*time.Second)
	if !finished || !strings.Contains(out, "grew") {
		t.Fatalf("heap growth under a thread-kill-on-prctl filter froze the child (output %q)", out)
	}

	// The same with mapping names forced on shows the test can see the freeze, where the
	// kernel names mappings (5.17+ with CONFIG_ANON_VMA_NAME, or an Android kernel).
	finished, out = runMappingNamesHelper(t, []string{"GODEBUG=decoratemappings=1"}, 3*time.Second)
	if finished {
		t.Logf("with mapping names on the child still finished (%q): this kernel does not name mappings, so the freeze is not reproduced here", out)
	} else {
		t.Logf("with mapping names on the child froze, as on the Show")
	}
}
