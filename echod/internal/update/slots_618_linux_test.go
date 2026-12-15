//go:build linux && !dot && !spot && !panel

package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/update/kernel"
)

// A root that is none of a, b, 618 or 618b installs nothing: slotctl would name no pair. Refused before
// anything is fetched; slotctl is never run.
func TestAnUnknownRootInstallsNoRootfs(t *testing.T) {
	dir := t.TempDir()
	restoreSlot, restoreTool := slotFile, slotctl
	t.Cleanup(func() { slotFile, slotctl = restoreSlot, restoreTool })
	slotFile = filepath.Join(dir, "slot")
	if err := os.WriteFile(slotFile, []byte("x9\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	slotctl = filepath.Join(dir, "slotctl-must-not-run")

	m := Manifest{Version: "1.7.0", Rootfs: map[string]Binary{
		rootfsArch(): {URL: "https://nohost.invalid/techo5-rootfs-1.7.0.tar.gz", SHA256: strings.Repeat("d", 64), Size: 60 << 20},
	}}
	err := installRootfs(context.Background(), m, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "runs from slot x9") {
		t.Fatalf("installRootfs from slot x9: %v", err)
	}
	if _, err := os.Stat(slotctl); err == nil {
		t.Fatal("slotctl ran")
	}
}

// pairRig is a 2nd gen Show 5 on 6.18: the booted slot, a store with the pair, a stand-in slotctl that
// logs its arguments (and fails for the commands named in fail), a stand-in kernel writer, and a rootfs
// served by a test server. calls reads what ran, in order.
type pairRig struct {
	m       Manifest
	calls   func() string
	kernel  *[]string
	prepErr *error
}

func newPairRig(t *testing.T, booted string, states map[string]string, active, fail string) *pairRig {
	t.Helper()
	dir := t.TempDir()
	slots := map[string][2]string{}
	for n, st := range states {
		slots[n] = [2]string{st, "techo5 rootfs v1.9.0 built 2026-12-01T09:12Z"}
	}
	st := store(t, slots)
	if active != "" {
		os.WriteFile(filepath.Join(st, "active618"), []byte(active+"\n"), 0o644)
	}
	slot := filepath.Join(dir, "slot")
	os.WriteFile(slot, []byte(booted+"\n"), 0o644)
	log := filepath.Join(dir, "calls")
	tool := filepath.Join(dir, "slotctl")
	os.WriteFile(tool, []byte("#!/bin/sh\necho \"$@\" >> "+log+"\ncase \" "+fail+" \" in *\" $1 \"*) exit 1;; esac\nexit 0\n"), 0o755)
	body := []byte("a rootfs")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(body) }))
	t.Cleanup(srv.Close)
	sum := sha256.Sum256(body)
	arch0, board0 := arch, boardRootfs
	arch, boardRootfs = "arm", "cronos618"
	rig := &pairRig{kernel: &[]string{}, prepErr: new(error)}
	rig.m = Manifest{Version: "9.9.9", Rootfs: map[string]Binary{
		"arm-cronos618": {URL: srv.URL + "/r.tar.gz", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(body))},
	}}
	oldBuild, oldShipped := runningBuild, runningShipped
	runningShipped = func() string { return "" }
	oldSlot, oldTool, oldStore, oldDir, oldCronos, oldPrep, oldKrel := slotFile, slotctl, storeDir, rootfsDir, isCronosMainline, prepareKernel, runningKernel
	slotFile, slotctl, storeDir, rootfsDir = slot, tool, st, filepath.Join(dir, "rootfs")
	isCronosMainline = func() bool { return true }
	prepareKernel = func(slotDir, prev string) (bool, error) {
		*rig.kernel = append(*rig.kernel, slotDir+" "+prev)
		return true, *rig.prepErr
	}
	runningKernel = func() string { return "6.18.56-x" }
	runningBuild = func() string { return "#4242 SMP PREEMPT 2026-12-12 10:00:00 UTC" }
	t.Cleanup(func() {
		runningBuild, runningShipped = oldBuild, oldShipped
		arch, boardRootfs = arch0, board0
		slotFile, slotctl, storeDir, rootfsDir, isCronosMainline, prepareKernel, runningKernel = oldSlot, oldTool, oldStore, oldDir, oldCronos, oldPrep, oldKrel
	})
	rig.calls = func() string {
		b, _ := os.ReadFile(log)
		return strings.TrimSpace(string(b))
	}
	return rig
}

func TestAPair618InstallGoesToTheOtherSlotAndWritesItsKernel(t *testing.T) {
	r := newPairRig(t, "618", map[string]string{"618": "good"}, "618", "")
	if err := installRootfs(context.Background(), r.m, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := r.calls(); !strings.HasPrefix(got, "install ") || strings.Count(got, "\n") != 0 {
		t.Fatalf("slotctl ran: %q; want one install", got)
	}
	if len(*r.kernel) != 1 || !strings.HasSuffix((*r.kernel)[0], "/slots/618b 618") {
		t.Fatalf("kernel prepared as %q; want the new slot 618b and the slot to go back to, 618", *r.kernel)
	}
	// from 618b the next one goes to 618
	r = newPairRig(t, "618b", map[string]string{"618": "good", "618b": "good"}, "618b", "")
	if err := installRootfs(context.Background(), r.m, nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(*r.kernel) != 1 || !strings.HasSuffix((*r.kernel)[0], "/slots/618 618b") {
		t.Fatalf("kernel prepared as %q", *r.kernel)
	}
}

func TestAPair618KernelThatCannotBeWrittenPutsTheRunningSlotBack(t *testing.T) {
	r := newPairRig(t, "618", map[string]string{"618": "good"}, "618", "")
	*r.prepErr = errors.New("no room")
	err := installRootfs(context.Background(), r.m, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "kernel could not be written") {
		t.Fatalf("install: %v", err)
	}
	calls := strings.Split(r.calls(), "\n")
	if len(calls) != 2 || calls[1] != "switch 618" {
		t.Fatalf("slotctl ran %q; want install, then switch 618", calls)
	}
	// and when even that fails, the error says where the unit stands
	r = newPairRig(t, "618", map[string]string{"618": "good"}, "618", "switch")
	*r.prepErr = errors.New("no room")
	if err := installRootfs(context.Background(), r.m, nil, nil); err == nil || !strings.Contains(err.Error(), "could not be made active again") {
		t.Fatalf("install: %v", err)
	}
}

func TestAPair618InstallIsRefusedBeforeAnythingIsFetched(t *testing.T) {
	cases := []struct {
		why    string
		booted string
		states map[string]string
		active string
		tweak  func(r *pairRig)
		want   string
	}{
		{"the running slot is on trial", "618b", map[string]string{"618": "good", "618b": "trial 2"}, "618b", nil, "not good"},
		{"the running slot is bad", "618", map[string]string{"618": "bad"}, "618", nil, "not good"},
		{"a switch is pending", "618", map[string]string{"618": "good", "618b": "good"}, "618b", nil, "pending"},
		{"not a 6.18 Show 5", "618", map[string]string{"618": "good"}, "618", func(*pairRig) { isCronosMainline = func() bool { return false } }, "not a 2nd gen Show 5"},
		{"another board's key", "618", map[string]string{"618": "good"}, "618", func(*pairRig) { boardRootfs = "" }, "arm-cronos618"},
	}
	for _, c := range cases {
		t.Run(c.why, func(t *testing.T) {
			r := newPairRig(t, c.booted, c.states, c.active, "")
			if c.tweak != nil {
				c.tweak(r)
			}
			err := installRootfs(context.Background(), r.m, nil, nil)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("installRootfs: %v, want it to say %q", err, c.want)
			}
			if r.calls() != "" || len(*r.kernel) != 0 {
				t.Fatalf("something ran: slotctl %q kernel %q", r.calls(), *r.kernel)
			}
		})
	}
}

func TestAPair618RollsBackToTheOtherSlotOnlyWhenTheKernelFits(t *testing.T) {
	good := "good"
	for _, c := range []struct {
		krel, build string
		want        bool
	}{
		{"6.18.56-x", "4242", true},
		{"6.18.56-x", "4243", false}, // the same release, another build of the kernel
		{"6.18.56-x", "", false},     // a slot from before build ids, on a kernel that has one
		{"6.18.60-y", "4242", false},
		{"", "", false},
	} {
		r := newPairRig(t, "618b", map[string]string{"618": good, "618b": good}, "618b", "")
		etc := filepath.Join(storeDir, "slots", "618", "etc", "techo5")
		os.MkdirAll(etc, 0o755)
		if c.krel != "" {
			os.WriteFile(filepath.Join(etc, "kernel-release"), []byte(c.krel+"\n"), 0o644)
		}
		if c.build != "" {
			os.WriteFile(filepath.Join(etc, "kernel-build"), []byte(c.build+"\n"), 0o644)
		}
		oldReboot := rollbackReboot
		rollbackReboot = func() error { return nil }
		err := RollBack(nil)
		rollbackReboot = oldReboot
		if c.want && (err != nil || r.calls() != "rollback") {
			t.Fatalf("%+v: %v, slotctl %q; want a rollback", c, err, r.calls())
		}
		if !c.want && (err == nil || r.calls() != "" || !strings.Contains(err.Error(), "kernel restore")) {
			t.Fatalf("%+v: %v, slotctl %q; want a refusal that names the kernel restore", c, err, r.calls())
		}
	}
}

// The same release and build, but the slot's kernel image is another (a DTB-only change): the kernel
// goes back first, as for another build; the same image, or no image or state to compare, rolls back.
func TestAPair618RollBackComparesTheKernelImage(t *testing.T) {
	const cur = "aaaa111122223333444455556666777788889999aaaabbbbccccddddeeeeffff"
	for _, c := range []struct {
		slotSum, running string
		want             bool
	}{
		{cur, cur, true},
		{"bbbb111122223333444455556666777788889999aaaabbbbccccddddeeeeffff", cur, false},
		{"", cur, true},    // a slot that carries no image sum
		{"bbbb", "", true}, // no kernel state to compare with
	} {
		r := newPairRig(t, "618b", map[string]string{"618": "good", "618b": "good"}, "618b", "")
		etc := filepath.Join(storeDir, "slots", "618", "etc", "techo5")
		os.MkdirAll(etc, 0o755)
		os.WriteFile(filepath.Join(etc, "kernel-release"), []byte("6.18.56-x\n"), 0o644)
		os.WriteFile(filepath.Join(etc, "kernel-build"), []byte("4242\n"), 0o644)
		if c.slotSum != "" {
			k := filepath.Join(storeDir, "slots", "618", "usr", "share", "techo5", "kernel")
			os.MkdirAll(k, 0o755)
			os.WriteFile(filepath.Join(k, "boot-cronos.img.sha256"), []byte(c.slotSum+"  boot-cronos.img\n"), 0o644)
		}
		running := c.running
		runningShipped = func() string { return running }
		oldReboot := rollbackReboot
		rollbackReboot = func() error { return nil }
		err := RollBack(nil)
		rollbackReboot = oldReboot
		if c.want && (err != nil || r.calls() != "rollback") {
			t.Fatalf("%+v: %v, slotctl %q; want a rollback", c, err, r.calls())
		}
		if !c.want && (err == nil || r.calls() != "" || !strings.Contains(err.Error(), "kernel restore")) {
			t.Fatalf("%+v: %v, slotctl %q; want a refusal that names the kernel restore", c, err, r.calls())
		}
	}
}

func TestBuildFitsRule(t *testing.T) {
	for _, c := range []struct {
		slot, run string
		want      bool
	}{
		{"4242", "#4242 SMP PREEMPT x", true},
		{"4242", "#4243 SMP PREEMPT x", false},
		{"", "#1 SMP PREEMPT x", true}, // old slot, old kernel
		{"", "", true},
		{"", "#4242 SMP", false},
		{"4242", "#1 SMP", false},
		{"4242", "", false},
	} {
		if got := buildFits(c.slot, c.run); got != c.want {
			t.Errorf("buildFits(%q, %q) = %v", c.slot, c.run, got)
		}
	}
}

func TestThePair618IsRolledBackToOnlyWhenGood(t *testing.T) {
	for st, ok := range map[string]bool{"good": true, "bad": false, "trial 1": false, "none": false} {
		d := store(t, map[string][2]string{"618": {st, release40}, "618b": {"good", release40}})
		if st == "none" {
			d = store(t, map[string][2]string{"618b": {"good", release40}})
		}
		o := otherSlotIn(d, "618b")
		if o.Name != "618" {
			t.Fatalf("other slot of 618b is %q", o.Name)
		}
		if err := canRollBack("618b", o); (err == nil) != ok {
			t.Errorf("state %q: canRollBack = %v", st, err)
		}
	}
}

// RollBack from slot 618 goes only to 618b, never to a or b (the 4.9 way back, both good here): with 618b
// never installed it refuses before slotctl runs.
func TestASlot618SystemDoesNotRollBack(t *testing.T) {
	dir := t.TempDir()
	restoreSlot, restoreTool, restoreStore := slotFile, slotctl, storeDir
	t.Cleanup(func() { slotFile, slotctl, storeDir = restoreSlot, restoreTool, restoreStore })
	slotFile = filepath.Join(dir, "slot")
	if err := os.WriteFile(slotFile, []byte("618\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	storeDir = filepath.Join(dir, "store")
	for _, s := range []string{"a", "b"} {
		if err := os.MkdirAll(filepath.Join(storeDir, "slots", s), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(storeDir, "slots", s+".state"), []byte("good\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	slotctl = filepath.Join(dir, "slotctl-must-not-run")
	if err := RollBack(nil); err == nil {
		t.Fatal("RollBack from slot 618 went ahead")
	}
}

func TestAPair618InstallIsRefusedOnAKernelTrialOrFailedState(t *testing.T) {
	sum := strings.Repeat("a", 64)
	for name, line := range map[string]string{
		"trial":      "trial 2 " + sum + " 100 " + sum,
		"failed":     "failed " + sum,
		"unreadable": "garbage",
	} {
		t.Run(name, func(t *testing.T) {
			r := newPairRig(t, "618", map[string]string{"618": "good"}, "618", "")
			old := kernel.Default.Dir
			kernel.Default.Dir = t.TempDir()
			t.Cleanup(func() { kernel.Default.Dir = old })
			os.WriteFile(filepath.Join(kernel.Default.Dir, "state"), []byte(line+"\n"), 0o644)
			err := installRootfs(context.Background(), r.m, nil, nil)
			if err == nil || !strings.Contains(err.Error(), "kernel state is "+name) {
				t.Fatalf("installRootfs: %v", err)
			}
			if r.calls() != "" || len(*r.kernel) != 0 {
				t.Fatalf("something ran: %q %q", r.calls(), *r.kernel)
			}
		})
	}
}
