package kernel

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// rig618 is a cronos on 4.9 (slot a booted), with a 6.18 slot (618, good) on a store, the mic FPGA
// program stored, and a stand-in for slotctl use618.
type rig618 struct {
	*rig
	old49, k618 []byte
	store       string
	made        []string // slots Make618Next was asked for
}

func newRig618(t *testing.T) *rig618 {
	t.Helper()
	old49 := mkCronosImage(t, "4.9", cronos49Cmdline, false)
	pin(t, old49)
	k618 := mkCronosImage(t, "6.18.a", cronos618Cmdline, true)
	r := &rig618{rig: newCronosRig(t, old49, nil), old49: old49, k618: k618}
	d := t.TempDir()
	r.store = d
	oldS, oldF, oldM := SlotStore, BootedSlotFile, Make618Next
	oldN, oldL, oldSum := fpgaName, fpgaLen, fpgaSum
	SlotStore = filepath.Join(d, "slots")
	BootedSlotFile = filepath.Join(d, "slot")
	t.Cleanup(func() {
		SlotStore, BootedSlotFile, Make618Next = oldS, oldF, oldM
		fpgaName, fpgaLen, fpgaSum = oldN, oldL, oldSum
	})
	os.MkdirAll(SlotStore, 0o755)
	os.WriteFile(BootedSlotFile, []byte("a\n"), 0o644)
	os.WriteFile(filepath.Join(d, "active"), []byte("a\n"), 0o644)
	os.WriteFile(filepath.Join(SlotStore, "a.state"), []byte("good\n"), 0o644)
	Make618Next = func(slot string) error {
		r.made = append(r.made, slot)
		return os.WriteFile(filepath.Join(r.store, "active618"), []byte(slot+"\n"), 0o644)
	}
	fw := []byte("fpga program")
	fpgaLen, fpgaSum = len(fw), sha(fw)
	r.p.Fw = filepath.Join(d, "fw")
	os.MkdirAll(r.p.Fw, 0o755)
	os.WriteFile(filepath.Join(r.p.Fw, fpgaName), fw, 0o644)
	r.slot("618", "good", k618)
	return r
}

// slot puts a 6.18 slot on the store with a state ("" none) and a kernel (nil: none).
func (r *rig618) slot(name, state string, img []byte) {
	r.t.Helper()
	k := filepath.Join(SlotStore, name, "usr/share/techo5/kernel")
	os.RemoveAll(filepath.Join(SlotStore, name))
	os.Remove(filepath.Join(SlotStore, name+".state"))
	os.MkdirAll(k, 0o755)
	if img != nil {
		os.WriteFile(filepath.Join(k, "boot-cronos.img"), img, 0o644)
		os.WriteFile(filepath.Join(k, "boot-cronos.img.sha256"), []byte(sha(img)+"  boot-cronos.img\n"), 0o644)
	}
	if img != nil {
		r.root(name)
	}
	if state != "" {
		os.WriteFile(filepath.Join(SlotStore, name+".state"), []byte(state+"\n"), 0o644)
	}
}

func TestRestoreTo49WritesTheChoiceAndMarksBadOnlyOnTrial(t *testing.T) {
	old49 := mkCronosImage(t, "4.9", cronos49Cmdline, false)
	pin(t, old49)
	cur := mkCronosImage(t, "6.18.a", cronos618Cmdline, true)
	for _, kind := range []string{"good", "trial", "none"} {
		r := newCronosRig(t, cur, old49)
		switch kind {
		case "good":
			r.p.writeState(state{kind: "good", written: sha(cur), length: len(cur), shipped: sha(cur)})
		case "trial":
			r.p.writeState(state{kind: "trial", tries: 1, written: sha(cur), length: len(cur), shipped: sha(cur)})
		}
		if err := RestoreTo49(r.p); err != nil {
			t.Fatal(err)
		}
		if !r.p.Chose49() || !Chose49(r.p) {
			t.Fatalf("%s: no chose-4.9 mark", kind)
		}
		if got := r.p.bad()[sha(cur)]; got != (kind == "trial") {
			t.Fatalf("%s: bad = %v", kind, got)
		}
		if !r.holds(old49) || r.state() != "" {
			t.Fatalf("%s: 4.9 not back or state left", kind)
		}
		if !strings.Contains(Status(r.p), "4.9 chosen by the owner") {
			t.Fatalf("%s: status does not say it:\n%s", kind, Status(r.p))
		}
	}
}

func TestTheChoiceIsMarkedBeforeTheImageAndGoesOnAFailedWrite(t *testing.T) {
	old49 := mkCronosImage(t, "4.9", cronos49Cmdline, false)
	pin(t, old49)
	cur := mkCronosImage(t, "6.18.a", cronos618Cmdline, true)
	r := newCronosRig(t, cur, old49)
	if err := os.Chmod(r.p.Boot, 0o444); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() == 0 {
		t.Skip("root writes a read-only file")
	}
	if err := RestoreTo49(r.p); err == nil {
		t.Fatal("a write to a read-only partition went through")
	}
	if r.p.Chose49() {
		t.Fatal("the choice stays marked after a write that never happened")
	}
}

func TestPrepareAndApplyRefuseWhileTheChoiceStands(t *testing.T) {
	cur := mkCronosImage(t, "6.18.a", cronos618Cmdline, true)
	next := mkCronosImage(t, "6.18.b", cronos618Cmdline, true)
	r := newCronosRig(t, cur, nil)
	writeFile(r.p.file(chose49), []byte("x\n"))
	ok, err := Prepare(r.p, slotWith(t, next), "618")
	if ok || !errors.Is(err, errChose49) {
		t.Fatalf("Prepare = %v, %v", ok, err)
	}
	if !r.holds(cur) || r.state() != "" {
		t.Fatal("Prepare changed something")
	}
	if ok, err := Apply(r.p); ok || err != nil || !r.holds(cur) {
		t.Fatalf("Apply = %v, %v", ok, err)
	}
	// without the mark it writes
	os.Remove(r.p.file(chose49))
	if ok, err := Prepare(r.p, slotWith(t, next), "618"); err != nil || !ok {
		t.Fatalf("Prepare without the mark = %v, %v", ok, err)
	}
}

// root fills a slot with what sl_slot_check wants of an arm-cronos618 root for the test kernel.
func (r *rig618) root(name string) {
	r.t.Helper()
	d := filepath.Join(SlotStore, name)
	put := func(rel, body string, mode os.FileMode) {
		os.MkdirAll(filepath.Dir(filepath.Join(d, rel)), 0o755)
		if err := os.WriteFile(filepath.Join(d, rel), []byte(body), mode); err != nil {
			r.t.Fatal(err)
		}
	}
	put("sbin/init", "#!/bin/sh\n", 0o755)
	put("etc/techo5/kernel-release", testRelease+"\n", 0o644)
	put("etc/techo5/kernel-build", testBuild+"\n", 0o644)
	put("etc/techo5/device.conf", "T5_BOARD=cronos\nT5_ROOTFS_KEY=arm-cronos618\n", 0o644)
	put("lib/modules/"+testRelease+"/extra/mt76x8_wlan.ko", "ko", 0o644)
	put("lib/modules/"+testRelease+"/modules.dep", "dep", 0o644)
}

func TestRestoreTo618HappyPath(t *testing.T) {
	r := newRig618(t)
	writeFile(r.p.file(chose49), []byte("x\n"))
	r.p.markBad(sha(r.k618))
	r.p.markBad(strings.Repeat("ab", 32)) // another kernel's entry stays
	if err := RestoreTo618(r.p); err != nil {
		t.Fatal(err)
	}
	if !r.holds(r.k618) || len(r.boot()) != len(r.old49)+16384 {
		t.Fatal("the 6.18 kernel is not in place, or the partition changed size")
	}
	s := readState(t, r.p)
	if s.kind != "trial" || s.tries != Tries || s.written != sha(r.k618) || s.shipped != sha(r.k618) || s.length != len(r.k618) {
		t.Fatalf("state %+v", s)
	}
	if prev, _ := os.ReadFile(r.p.file("prev.img")); !bytes.Equal(prev, r.old49) {
		t.Fatal("prev.img is not the 4.9 image")
	}
	if wb, _ := os.ReadFile(r.p.file("way-back-4.9.img")); !bytes.Equal(wb, r.old49) {
		t.Fatal("way-back-4.9.img is not kept")
	}
	if b, _ := os.ReadFile(r.p.file("prev-slot")); strings.TrimSpace(string(b)) != "a" {
		t.Fatalf("prev-slot %q", b)
	}
	if r.p.Chose49() || r.p.bad()[sha(r.k618)] || !r.p.bad()[strings.Repeat("ab", 32)] {
		t.Fatalf("marks: chose %v, bad %v", r.p.Chose49(), r.p.bad())
	}
	if len(r.made) != 1 || r.made[0] != "618" {
		t.Fatalf("slots made next: %v", r.made)
	}
	// way-back stays what it was when it is there already
	r2 := newRig618(t)
	other := mkCronosImage(t, "4.9-kept", cronos49Cmdline, false)
	writeFile(r2.p.file("way-back-4.9.img"), other)
	if err := RestoreTo618(r2.p); err != nil {
		t.Fatal(err)
	}
	if wb, _ := os.ReadFile(r2.p.file("way-back-4.9.img")); !bytes.Equal(wb, other) {
		t.Fatal("way-back-4.9.img was replaced")
	}
}

func TestRestoreTo618PicksTheSlotActive618NamesAndFallsBackToTheOther(t *testing.T) {
	r := newRig618(t)
	k2 := mkCronosImage(t, "6.18.b", cronos618Cmdline, true)
	r.slot("618b", "good", k2)
	os.WriteFile(filepath.Join(r.store, "active618"), []byte("618b\n"), 0o644)
	if err := RestoreTo618(r.p); err != nil || !r.holds(k2) || r.made[0] != "618b" {
		t.Fatalf("%v, made %v", err, r.made)
	}
	// 618b active but not good: 618 is used
	r = newRig618(t)
	r.slot("618b", "bad", mkCronosImage(t, "6.18.b", cronos618Cmdline, true))
	os.WriteFile(filepath.Join(r.store, "active618"), []byte("618b\n"), 0o644)
	if err := RestoreTo618(r.p); err != nil || !r.holds(r.k618) || r.made[0] != "618" {
		t.Fatalf("%v, made %v", err, r.made)
	}
}

func TestRestoreTo618Refusals(t *testing.T) {
	cases := []struct {
		name string
		set  func(r *rig618)
		want string
	}{
		{"not cronos", func(r *rig618) { r.p.Board = Athena }, "only a 2nd gen Show 5"},
		{"running 6.18", func(r *rig618) { os.WriteFile(BootedSlotFile, []byte("618\n"), 0o644) }, "not running 4.9 from slot a or b"},
		{"no booted slot", func(r *rig618) { os.Remove(BootedSlotFile) }, "not running 4.9 from slot a or b"},
		{"switch pending", func(r *rig618) { os.WriteFile(filepath.Join(r.store, "active"), []byte("b\n"), 0o644) }, "switch is pending"},
		{"on trial, partition holds it", func(r *rig618) {
			r.p.writeState(state{kind: "trial", tries: 2, written: sha(r.old49), length: len(r.old49), shipped: sha(r.k618)})
		}, "on trial"},
		{"failed", func(r *rig618) { r.p.writeState(state{kind: "failed", shipped: sha(r.k618)}) }, "state is failed"},
		{"unreadable state", func(r *rig618) { writeFile(r.p.file("state"), []byte("rubbish\n")) }, "unreadable"},
		{"partition not a pinned 4.9", func(r *rig618) {
			os.WriteFile(r.p.Boot, append(bytes.Clone(r.k618), make([]byte, 16384)...), 0o644)
		}, "pinned 4.9"},
		{"no fpga program", func(r *rig618) { os.Remove(filepath.Join(r.p.Fw, fpgaName)) }, "run the 6.18 installer first"},
		{"wrong fpga program", func(r *rig618) { os.WriteFile(filepath.Join(r.p.Fw, fpgaName), []byte("other"), 0o644) }, "pinned length and sha256"},
		{"no 6.18 slot", func(r *rig618) {
			os.RemoveAll(filepath.Join(SlotStore, "618"))
			os.Remove(filepath.Join(SlotStore, "618.state"))
		}, "no whole 6.18 slot"},
		{"slot on trial", func(r *rig618) { r.slot("618", "trial 2", r.k618) }, "not good"},
		{"slot bad", func(r *rig618) { r.slot("618", "bad", r.k618) }, "not good"},
		{"slot never recorded", func(r *rig618) { r.slot("618", "", r.k618) }, "not good"},
		{"slot has no kernel", func(r *rig618) { r.slot("618", "good", nil) }, "no boot-cronos.img"},
		{"slot kernel hash wrong", func(r *rig618) {
			os.WriteFile(filepath.Join(SlotStore, "618/usr/share/techo5/kernel/boot-cronos.img.sha256"), []byte(strings.Repeat("0", 64)+"\n"), 0o644)
		}, "its sum says"},
		{"running slot not good", func(r *rig618) { os.WriteFile(filepath.Join(SlotStore, "a.state"), []byte("trial 0\n"), 0o644) }, "not good"},
		{"running slot has no state", func(r *rig618) { os.Remove(filepath.Join(SlotStore, "a.state")) }, "not good"},
		// slotctl reads a state through a command substitution: trailing newlines go, nothing else, so these
		// are not good to it and must not be here ([review]).
		{"running slot good with a trailing space", func(r *rig618) { os.WriteFile(filepath.Join(SlotStore, "a.state"), []byte("good \n"), 0o644) }, "not good"},
		{"running slot good with CRLF", func(r *rig618) { os.WriteFile(filepath.Join(SlotStore, "a.state"), []byte("good\r\n"), 0o644) }, "not good"},
		{"active with CRLF", func(r *rig618) { os.WriteFile(filepath.Join(r.store, "active"), []byte("a\r\n"), 0o644) }, "switch is pending"},
		{"active unreadable", func(r *rig618) { os.Remove(filepath.Join(r.store, "active")) }, "cannot be read"},
		{"active is a directory", func(r *rig618) {
			os.Remove(filepath.Join(r.store, "active"))
			os.Mkdir(filepath.Join(r.store, "active"), 0o755)
		}, "cannot be read"},
		{"slot kernel is 4.9", func(r *rig618) { r.slot("618", "good", mkCronosImage(t, "4.9x", cronos49Cmdline, false)) }, "slot 618"},
	}
	for _, c := range cases {
		r := newRig618(t)
		c.set(r)
		before := r.boot()
		err := RestoreTo618(r.p)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v; want it to say %q", c.name, err, c.want)
			continue
		}
		if !bytes.Equal(r.boot(), before) || len(r.made) != 0 {
			t.Errorf("%s: refused but touched the partition or the slot", c.name)
		}
		if _, e := os.Stat(r.p.file("prev-slot")); e == nil {
			t.Errorf("%s: refused but wrote prev-slot", c.name)
		}
	}
}

func TestRestoreTo618FailureLeavesTheUnitAsItWas(t *testing.T) {
	// the slot step fails: 4.9, no trial
	r := newRig618(t)
	Make618Next = func(string) error { return errors.New("store is read-only") }
	writeFile(r.p.file(chose49), []byte("x\n"))
	if err := RestoreTo618(r.p); err == nil {
		t.Fatal("went on without a slot")
	}
	if !r.holds(r.old49) || r.state() != "" || !r.p.Chose49() {
		t.Fatalf("state %q, chose %v", r.state(), r.p.Chose49())
	}
	// the write fails (the image does not fit the partition): 4.9 back, state and marks as they were
	r = newRig618(t)
	big := mkCronosImage(t, strings.Repeat("x", 9000), cronos618Cmdline, true)
	r.slot("618", "good", big)
	os.WriteFile(r.p.Boot, append(bytes.Clone(r.old49), bytes.Repeat([]byte{0xee}, 4096)...), 0o644)
	writeFile(r.p.file(chose49), []byte("x\n"))
	r.p.markBad(sha(big))
	if err := RestoreTo618(r.p); err == nil {
		t.Fatal("a failed write passed")
	}
	if !r.holds(r.old49) || r.state() != "" || !r.p.Chose49() || !r.p.bad()[sha(big)] {
		t.Fatalf("state %q, chose %v, bad %v", r.state(), r.p.Chose49(), r.p.bad())
	}
	if _, e := os.Stat(r.p.file("prev-slot")); e == nil {
		t.Fatal("prev-slot left")
	}
}

// A power cut after any step leaves 4.9 or a 6.18 kernel on trial, and the command runs again.
func TestRestoreTo618RetryThatFailsKeepsTheLeftoverTrialsSlot(t *testing.T) {
	// a run cut off after its state, then run again in the same boot, and this time the slot step fails: the
	// leftover trial keeps the prev-slot it had (the update hold and Clear read it), not a trial without one
	r := newRig618(t)
	writeFile(r.p.file(chose49), []byte("x\n"))
	writeFile(r.p.file("prev.img"), r.old49)
	writeFile(r.p.file("prev.sha256"), []byte(sha(r.old49)+"\n"))
	writeFile(r.p.file("prev-slot"), []byte("a\n"))
	r.p.writeState(state{kind: "trial", tries: Tries, written: sha(r.k618), length: len(r.k618), shipped: sha(r.k618)})
	Make618Next = func(string) error { return errors.New("store is read-only") }
	if err := RestoreTo618(r.p); err == nil {
		t.Fatal("went on without a slot")
	}
	b, err := os.ReadFile(r.p.file("prev-slot"))
	if err != nil || string(b) != "a\n" || readState(t, r.p).kind != "trial" || !r.holds(r.old49) {
		t.Fatalf("prev-slot %q (%v), state %q", b, err, readState(t, r.p).kind)
	}
	if !BackTo618Unfinished(r.p) {
		t.Fatal("the leftover trial no longer reads as an unfinished way back to 6.18")
	}
}

func TestRestoreTo618PowerCutBetweenSteps(t *testing.T) {
	for _, step := range []string{"after files", "after state", "after slot"} {
		r := newRig618(t)
		writeFile(r.p.file(chose49), []byte("x\n"))
		switch step {
		case "after files":
			writeFile(r.p.file("prev.img"), r.old49)
			writeFile(r.p.file("prev.sha256"), []byte(sha(r.old49)+"\n"))
			writeFile(r.p.file("prev-slot"), []byte("a\n"))
		case "after state", "after slot":
			writeFile(r.p.file("prev.img"), r.old49)
			writeFile(r.p.file("prev.sha256"), []byte(sha(r.old49)+"\n"))
			writeFile(r.p.file("prev-slot"), []byte("a\n"))
			r.p.writeState(state{kind: "trial", tries: Tries, written: sha(r.k618), length: len(r.k618), shipped: sha(r.k618)})
		}
		if !r.holds(r.old49) || !r.p.Chose49() {
			t.Fatalf("%s: not bootable as 4.9 with the choice kept", step)
		}
		// the 4.9 boot drops a trial the partition does not hold, as Boot does
		if again, err := Boot(r.p); again || err != nil || r.state() != "" {
			t.Fatalf("%s: Boot = %v, %v, state %q", step, again, err, r.state())
		}
		// the command runs again, and also on the leftover trial itself
		for _, leftover := range []bool{false, true} {
			if leftover {
				r.p.writeState(state{kind: "trial", tries: Tries, written: sha(r.k618), length: len(r.k618), shipped: sha(r.k618)})
			}
			r2 := *r
			if err := RestoreTo618(r2.p); err != nil {
				t.Fatalf("%s (leftover %v): %v", step, leftover, err)
			}
			if !r.holds(r.k618) || readState(t, r.p).kind != "trial" || r.p.Chose49() {
				t.Fatalf("%s: second run did not finish", step)
			}
			// put the unit back for the next variant
			os.WriteFile(r.p.Boot, append(bytes.Clone(r.old49), bytes.Repeat([]byte{0xee}, 16384)...), 0o644)
			writeFile(r.p.file(chose49), []byte("x\n"))
			r.p.writeState(state{})
		}
	}
	// a cut after the image: 6.18 on trial; its failure goes back (next test)
}

func TestAFailedTrialAfterRestoreTo618PutsBack49AndItsSlot(t *testing.T) {
	r := newRig618(t)
	if err := RestoreTo618(r.p); err != nil {
		t.Fatal(err)
	}
	// the unit reboots into 6.18 slot 618
	os.WriteFile(BootedSlotFile, []byte("618\n"), 0o644)
	calls := 0
	oldR := RevertSlot
	RevertSlot = func() error { calls++; return nil }
	t.Cleanup(func() { RevertSlot = oldR })
	for i := 0; i < Tries; i++ {
		if again, err := Boot(r.p); again || err != nil {
			t.Fatalf("boot %d: %v, %v", i, again, err)
		}
	}
	again, err := Boot(r.p)
	if err != nil || !again {
		t.Fatalf("Boot = %v, %v; want the 4.9 kernel back and a reboot", again, err)
	}
	if !r.holds(r.old49) || r.state() != "" {
		t.Fatalf("4.9 not back, state %q", r.state())
	}
	if !r.p.bad()[sha(r.k618)] {
		t.Fatal("the failed kernel is not marked bad")
	}
	if calls != 0 {
		t.Fatal("slotctl rollback was used: that is the 6.18 pair's, and would name 618b")
	}
	if _, err := os.Stat(r.p.file("prev-slot")); err == nil {
		t.Fatal("prev-slot left")
	}
	if b, _ := os.ReadFile(filepath.Join(r.store, "active")); strings.TrimSpace(string(b)) != "a" {
		t.Fatal("the 4.9 slot is not the active one")
	}
	// run again: the bad kernel can be tried again by the owner
	os.WriteFile(BootedSlotFile, []byte("a\n"), 0o644)
	if err := RestoreTo618(r.p); err != nil || r.p.bad()[sha(r.k618)] {
		t.Fatalf("again: %v, bad %v", err, r.p.bad())
	}
}

func TestTheRevertToA4Dot9SlotSaysWhenItIsNotActive(t *testing.T) {
	r := newRig618(t)
	os.WriteFile(BootedSlotFile, []byte("618\n"), 0o644)
	os.WriteFile(filepath.Join(r.store, "active"), []byte("b\n"), 0o644)
	writeFile(r.p.file("prev-slot"), []byte("a\n"))
	if slot, err := r.p.revertSlot(); slot != "a" || err == nil {
		t.Fatalf("revertSlot = %q, %v; want an error naming the other active slot", slot, err)
	}
	// from 4.9 itself nothing is checked or done
	os.WriteFile(BootedSlotFile, []byte("a\n"), 0o644)
	writeFile(r.p.file("prev-slot"), []byte("a\n"))
	if _, err := r.p.revertSlot(); err != nil {
		t.Fatal(err)
	}
}

// A slot with a good state and a kernel but no root the 6.18 init accepts must not be written: the init
// rejects it before userspace can roll back (sysinit-lib.sh sl_slot_check).
func TestRestoreTo618RefusesASlotTheInitWouldReject(t *testing.T) {
	breaks := map[string]func(root string){
		"slot has no /sbin/init": func(d string) { os.Remove(filepath.Join(d, "sbin/init")) },
		"is not for kernel":      func(d string) { os.WriteFile(filepath.Join(d, "etc/techo5/kernel-release"), []byte("6.18.1\n"), 0o644) },
		"not an arm-cronos618 root": func(d string) {
			os.WriteFile(filepath.Join(d, "etc/techo5/device.conf"), []byte("T5_BOARD=cronos\n"), 0o644)
		},
		"kernel build #3":           func(d string) { os.WriteFile(filepath.Join(d, "etc/techo5/kernel-build"), []byte("3\n"), 0o644) },
		"predates kernel build ids": func(d string) { os.Remove(filepath.Join(d, "etc/techo5/kernel-build")) },
		"no mt76x8_wlan.ko":         func(d string) { os.Remove(filepath.Join(d, "lib/modules/"+testRelease+"/extra/mt76x8_wlan.ko")) },
		"no modules.dep":            func(d string) { os.Remove(filepath.Join(d, "lib/modules/"+testRelease+"/modules.dep")) },
		"has no /sbin/init":         func(d string) { os.Chmod(filepath.Join(d, "sbin/init"), 0o644) },
	}
	for want, brk := range breaks {
		// the only slot: refused, nothing written
		r := newRig618(t)
		brk(filepath.Join(SlotStore, "618"))
		before := r.boot()
		err := RestoreTo618(r.p)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v", want, err)
		}
		if !bytes.Equal(r.boot(), before) || len(r.made) != 0 || r.state() != "" {
			t.Errorf("%s: refused but wrote something", want)
		}
		// 618 first by active618 but broken: 618b, whole, is used
		r = newRig618(t)
		k2 := mkCronosImage(t, "6.18.b", cronos618Cmdline, true)
		r.slot("618b", "good", k2)
		brk(filepath.Join(SlotStore, "618"))
		if err := RestoreTo618(r.p); err != nil || !r.holds(k2) || len(r.made) != 1 || r.made[0] != "618b" {
			t.Errorf("%s: fall through: %v, made %v", want, err, r.made)
		}
	}
	// a symlinked /sbin/init is as good as the init's -L
	r := newRig618(t)
	os.Remove(filepath.Join(SlotStore, "618/sbin/init"))
	os.Symlink("../bin/busybox", filepath.Join(SlotStore, "618/sbin/init"))
	if err := RestoreTo618(r.p); err != nil {
		t.Fatal(err)
	}
}

// slotctl said yes but active618 does not name the slot: refused, the earlier steps undone.
func TestRestoreTo618RefusesWhenActive618DoesNotRead(t *testing.T) {
	r := newRig618(t)
	Make618Next = func(string) error { return nil } // exits 0, writes nothing
	os.WriteFile(filepath.Join(r.store, "active618"), []byte("618b\n"), 0o644)
	before := r.boot()
	err := RestoreTo618(r.p)
	if err == nil || !strings.Contains(err.Error(), "active618 reads") {
		t.Fatalf("error %v", err)
	}
	if !bytes.Equal(r.boot(), before) || r.state() != "" {
		t.Fatal("the partition or the state changed")
	}
	if _, e := os.Stat(r.p.file("prev-slot")); e == nil {
		t.Fatal("prev-slot left")
	}
}

// A choice of 4.9 that cannot be removed (a non-empty directory) stops the way to 6.18 before the write.
func TestRestoreTo618RefusesWhenTheChoiceCannotBeRemoved(t *testing.T) {
	r := newRig618(t)
	os.MkdirAll(filepath.Join(r.p.file(chose49), "x"), 0o755)
	r.p.markBad(sha(r.k618))
	before := r.boot()
	err := RestoreTo618(r.p)
	if err == nil || !strings.Contains(err.Error(), "could not be removed") {
		t.Fatalf("error %v", err)
	}
	if !bytes.Equal(r.boot(), before) || r.state() != "" || !r.p.Chose49() || !r.p.bad()[sha(r.k618)] {
		t.Fatal("the partition, state, choice or bad mark changed")
	}
	if _, e := os.Stat(r.p.file("prev-slot")); e == nil {
		t.Fatal("prev-slot left")
	}
}

// Status says an unfinished way back to 6.18, and the choice of 4.9.
func TestStatusSaysTheChoiceAndAnUnfinishedWayBackTo618(t *testing.T) {
	r := newRig618(t)
	writeFile(r.p.file(chose49), []byte("x\n"))
	if s := Status(r.p); !strings.Contains(s, "4.9 chosen") {
		t.Fatalf("no choice in %q", s)
	}
	r.p.removeFile(chose49)
	r.p.writeState(state{kind: "trial", tries: 2, written: sha(r.k618), length: len(r.k618), shipped: sha(r.k618)})
	writeFile(r.p.file("prev-slot"), []byte("a\n"))
	if s := Status(r.p); !strings.Contains(s, "way back to 6.18") {
		t.Fatalf("no way back in %q", s)
	}
}

// The slot's own slotctl makes it next when it knows use618 (a 4.9 system older than use618 has a slotctl
// without it); a slot without one, one that does not know it, or a link falls back to the system's.
func TestSlotctlForPrefersTheSlotsOwn(t *testing.T) {
	oldS := SlotStore
	SlotStore = filepath.Join(t.TempDir(), "slots")
	t.Cleanup(func() { SlotStore = oldS })
	dir := filepath.Join(SlotStore, "618b", "usr/local/sbin")
	own := filepath.Join(dir, "slotctl")
	if got := slotctlFor("618b"); got != systemSlotctl {
		t.Fatalf("no slotctl in the slot: got %s, want %s", got, systemSlotctl)
	}
	os.MkdirAll(dir, 0o755)
	os.WriteFile(own, []byte("#!/bin/sh\ncmd_status() { :; }\n"), 0o755)
	if got := slotctlFor("618b"); got != systemSlotctl {
		t.Fatalf("a slotctl without use618: got %s, want %s", got, systemSlotctl)
	}
	os.WriteFile(own, []byte("#!/bin/sh\ncmd_use618() { :; }\n"), 0o644)
	if got := slotctlFor("618b"); got != own {
		t.Fatalf("a slotctl with use618: got %s, want %s", got, own)
	}
	os.Remove(own)
	other := filepath.Join(t.TempDir(), "slotctl")
	os.WriteFile(other, []byte("#!/bin/sh\ncmd_use618() { :; }\n"), 0o755)
	if err := os.Symlink(other, own); err != nil {
		t.Skip(err)
	}
	if got := slotctlFor("618b"); got != systemSlotctl {
		t.Fatalf("a link: got %s, want %s", got, systemSlotctl)
	}
}

// The real slotctl in this tree is what a 6.18 slot carries, and slotctlFor takes it.
func TestSlotctlForKnowsTheTreesSlotctl(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "tools", "linux", "slotctl"))
	if err != nil {
		t.Skip(err)
	}
	if !bytes.Contains(b, []byte("cmd_use618")) {
		t.Fatal("tools/linux/slotctl has no cmd_use618: slotctlFor would never take a slot's own")
	}
}

// A prev-slot that is there and cannot be read (a directory in its place) is refused before anything is
// written: a failed run could not put it back as it was.
func TestRestoreTo618RefusesAnUnreadablePrevSlot(t *testing.T) {
	r := newRig618(t)
	before := bytes.Clone(r.boot())
	if err := os.MkdirAll(r.p.file("prev-slot"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := RestoreTo618(r.p)
	if err == nil || !strings.Contains(err.Error(), "prev-slot") {
		t.Fatalf("err %v", err)
	}
	if !bytes.Equal(r.boot(), before) || len(r.made) != 0 || r.state() != "" {
		t.Fatal("refused but changed something")
	}
	if _, e := os.Stat(r.p.file("prev.img")); e == nil {
		t.Fatal("refused but wrote prev.img")
	}
}
