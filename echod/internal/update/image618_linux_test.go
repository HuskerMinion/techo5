//go:build linux

package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Image-slot updates (INSTALLER-618 10): every test runs against a fake store, a stand-in slotctl that logs
// its commands, a fake UBI volume and a local server. Nothing here has run on a unit.

const testLEB = 4096

// squashImage is size bytes that start like a SquashFS image (magic, bytes_used) and differ at every position.
func squashImage(size int) []byte {
	b := make([]byte, size)
	for i := range b {
		b[i] = byte(i*13 + i/97)
	}
	binary.LittleEndian.PutUint32(b, squashMagic)
	binary.LittleEndian.PutUint64(b[squashBytesUsed:], uint64(size-37))
	return b
}

func sha(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

// imgRig is an image-mode Dot 4: the store, the booted slot, a stand-in slotctl and a server.
type imgRig struct {
	t        *testing.T
	dir      string
	store    string
	log      string
	body     []byte
	srv      *httptest.Server
	mu       sync.Mutex
	ranges   []string
	noRange  bool // the server ignores Range and sends it all
	cutOnce  int  // bytes to send before the first response dies
	cut      bool
	bin      Binary
	rebooted int
}

func newImgRig(t *testing.T, booted string, states map[string]string, size int) *imgRig {
	t.Helper()
	dir := t.TempDir()
	r := &imgRig{t: t, dir: dir, store: filepath.Join(dir, "store", "techo5"), log: filepath.Join(dir, "calls")}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(r.store, "slots"), 0o755))
	must(os.WriteFile(filepath.Join(r.store, ".techo5-store"), nil, 0o644))
	must(os.WriteFile(filepath.Join(r.store, imageMarker), []byte("system_b\n"), 0o644))
	must(os.WriteFile(filepath.Join(r.store, "active"), []byte(booted+"\n"), 0o644))
	for s, st := range states {
		must(os.WriteFile(filepath.Join(r.store, "slots", s+".state"), []byte(st+"\n"), 0o644))
	}
	// the booted slot is a proper image slot (its .meta), so it is no legacy tree
	must(os.WriteFile(filepath.Join(r.store, "slots", booted+".meta"), []byte("release=1.0.0\nimage_sha256="+strings.Repeat("a", 64)+"\n"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "slot"), []byte(booted+"\n"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "abi"), []byte("T5_KERNEL_ABI=3\n"), 0o644))
	// the stand-in slotctl: logs "<command and arguments>", prints out-<cmd>, fails with rc-<cmd>
	tool := filepath.Join(dir, "slotctl")
	script := fmt.Sprintf(`#!/bin/sh
[ "$1" = -s ] && shift 2
echo "$*" >> %[1]s
c=$1
[ -e %[2]s/rc-$c ] && echo "refused: $c" >&2
[ -e %[2]s/out-$c ] && cat %[2]s/out-$c
[ -e %[2]s/rc-$c ] && exit $(cat %[2]s/rc-$c)
exit 0
`, r.log, dir)
	must(os.WriteFile(tool, []byte(script), 0o755))
	must(os.WriteFile(filepath.Join(dir, "out-reconcile"), []byte("row 0 steady\n"), 0o644))

	r.body = squashImage(size)
	r.srv = httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(r.srv.Close)
	r.bin = Binary{URL: r.srv.URL + "/dot4-618.img", SHA256: sha(r.body), Size: int64(size), MinKernelABI: 2}

	set(t, &storeDir, filepath.Dir(r.store)) // the Dot 4 store is <storeDir>/techo5
	set(t, &slotFile, filepath.Join(dir, "slot"))
	set(t, &slotctl, tool)
	set(t, &abiFile, filepath.Join(dir, "abi"))
	set(t, &imageBoard, func() bool { return true })
	set(t, &runningKernel, func() string { return "6.18.56-mt8512" })
	set(t, &lockWait, 200*time.Millisecond)
	set(t, &freeAt, func(string) int64 { return 100 << 20 })
	set(t, &imageReboot, func() error { r.rebooted++; return nil })
	set(t, &rollbackReboot, func() error { r.rebooted++; return nil })
	set(t, &busyWait, time.Millisecond)
	return r
}

// A unit on its way back to 4.9 boots Amazon's kernel with the 6.18 marker still in the store: not image mode, so
// the 4.9 daemon neither reconciles nor writes images there.
func TestThe49KernelIsNeverImageMode(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good"}, 2*testLEB)
	if !imageMode() {
		t.Fatal("6.18 with the marker is not image mode")
	}
	set(t, &runningKernel, func() string { return "4.9.77+" })
	if imageMode() {
		t.Error("4.9 with the marker is image mode")
	}
	ReconcileImage(context.Background())
	if b, _ := os.ReadFile(r.log); len(b) != 0 {
		t.Errorf("4.9 ran slotctl on the image store: %s", b)
	}
}

func (r *imgRig) serve(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	r.ranges = append(r.ranges, req.Header.Get("Range"))
	cut := r.cutOnce > 0 && !r.cut
	if cut {
		r.cut = true
	}
	r.mu.Unlock()
	if cut {
		w.Header().Set("Content-Length", fmt.Sprint(len(r.body)))
		w.Write(r.body[:r.cutOnce])
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}
	if r.noRange {
		req.Header.Del("Range")
	}
	http.ServeContent(w, req, "img", time.Time{}, bytes.NewReader(r.body))
}

// calls is what slotctl was asked to do, one command per line.
func (r *imgRig) calls() []string {
	b, _ := os.ReadFile(r.log)
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

func (r *imgRig) ran(prefix string) bool {
	for _, c := range r.calls() {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func (r *imgRig) setOut(cmd, text string) {
	os.WriteFile(filepath.Join(r.dir, "out-"+cmd), []byte(text+"\n"), 0o644)
}

func (r *imgRig) fail(cmd string, rc int) {
	os.WriteFile(filepath.Join(r.dir, "rc-"+cmd), []byte(fmt.Sprint(rc)), 0o644)
}

func (r *imgRig) manifest() Manifest {
	return Manifest{Version: "1.2.3", Rootfs: map[string]Binary{rootfsKey618: r.bin}}
}

// fakeVol is the system_b volume in memory.
type fakeVol struct {
	lebs      [][]byte
	order     []string // "quiesce", "change 3", "restore"
	busyAt    int      // LEB whose change answers EBUSY (-1: none)
	idleFrom  int      // the Nth Idle call and later say a ubiblock exists (0: never)
	idleCalls int
	quiesce   error
	lostReply int // LEB whose change lands but answers an error (-1: none)
	flipAt    int // LEB whose first change stores the wrong byte (-1: none)
	flipped   bool
	failRead  bool // the next ReadLEB fails once
	onRestore func()
}

func newFakeVol(n int) *fakeVol {
	v := &fakeVol{busyAt: -1, lostReply: -1, flipAt: -1}
	for i := 0; i < n; i++ {
		// stale bytes of an older image, not 0xFF
		v.lebs = append(v.lebs, bytes.Repeat([]byte{0x5a}, testLEB))
	}
	return v
}

func (v *fakeVol) Geometry() (int, int, error) { return testLEB, len(v.lebs), nil }
func (v *fakeVol) Quiesce() error {
	v.order = append(v.order, "quiesce")
	return v.quiesce
}
func (v *fakeVol) Idle() error {
	v.idleCalls++
	if v.idleFrom > 0 && v.idleCalls >= v.idleFrom {
		return errors.New("a ubiblock device exists")
	}
	return nil
}
func (v *fakeVol) ChangeLEB(n int, data []byte) error {
	if n == v.busyAt {
		return ErrImageBusy
	}
	if len(data) != testLEB {
		return fmt.Errorf("LEB %d written with %d bytes, want a whole LEB", n, len(data))
	}
	v.order = append(v.order, fmt.Sprint("change ", n))
	v.lebs[n] = append([]byte(nil), data...)
	if n == v.flipAt && !v.flipped {
		v.flipped = true
		v.lebs[n][0] ^= 0xff
	}
	if n == v.lostReply {
		v.lostReply = -1
		return errors.New("the reply was lost")
	}
	return nil
}
func (v *fakeVol) ReadLEB(n, k int) ([]byte, error) {
	if v.failRead {
		v.failRead = false
		return nil, errors.New("read error")
	}
	return append([]byte(nil), v.lebs[n][:k]...), nil
}
func (v *fakeVol) Restore() error {
	v.order = append(v.order, "restore")
	if v.onRestore != nil {
		v.onRestore()
	}
	return nil
}

func (v *fakeVol) changes() int {
	n := 0
	for _, o := range v.order {
		if strings.HasPrefix(o, "change ") {
			n++
		}
	}
	return n
}

func (v *fakeVol) image(size int) []byte {
	var out []byte
	for _, l := range v.lebs {
		out = append(out, l...)
	}
	return out[:size]
}

// ---- detection and keys

func TestImageModeNeedsTheMarkerAndTheBoard(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good"}, 2*testLEB)
	if !imageMode() {
		t.Fatal("a Dot 4 build with the marker is not in image mode")
	}
	os.Remove(filepath.Join(r.store, imageMarker))
	if imageMode() {
		t.Error("a store without slot-volumes-618 is in image mode")
	}
	os.WriteFile(filepath.Join(r.store, imageMarker), nil, 0o644)
	set(t, &imageBoard, func() bool { return false })
	if imageMode() {
		t.Error("another board is in image mode")
	}
	set(t, &slotFile, filepath.Join(r.dir, "no-such-slot"))
	set(t, &imageBoard, func() bool { return true })
	if imageMode() {
		t.Error("a device that boots from no slot is in image mode")
	}
}

// The tree path is never tried in image mode: nothing is fetched and slotctl never runs.
func TestTheTreeInstallIsRefusedInImageMode(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good"}, 2*testLEB)
	err := installRootfs(context.Background(), r.manifest(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "SquashFS images") {
		t.Fatalf("installRootfs in image mode: %v", err)
	}
	if len(r.calls()) != 0 || len(r.ranges) != 0 {
		t.Errorf("slotctl %v or the server %v was reached", r.calls(), r.ranges)
	}
}

func TestTheImageEntryNeedsAKernelABI(t *testing.T) {
	m := Manifest{Version: "1.2.3", Binaries: map[string]Binary{"arm64-brownie": {URL: "u", SHA256: strings.Repeat("a", 64), Size: 1}},
		Rootfs: map[string]Binary{rootfsKey618: {URL: "u", SHA256: strings.Repeat("a", 64), Size: 1}}}
	if err := m.Valid(); err == nil || !strings.Contains(err.Error(), "minimum kernel ABI") {
		t.Fatalf("an image with no minimum ABI: %v", err)
	}
	b := m.Rootfs[rootfsKey618]
	b.MinKernelABI = 2
	m.Rootfs[rootfsKey618] = b
	if err := m.Valid(); err != nil {
		t.Fatal(err)
	}
}

// ---- reconciliation at start (10.3a)

func TestReconcileRowsBecomeActions(t *testing.T) {
	for _, c := range []struct {
		out    string
		phase  ImagePhase
		trial  bool
		inCard bool
	}{
		{"row 0 steady", ImageIdle, false, false},
		{"row 1 resume-or-cancel", ImageDownloadPending, false, false},
		{"row 2 resume", ImageChoice, true, true},
		{"row 3 abandoned-start-retired", ImageIdle, false, false},
		{"row 4 choice-resume-or-cancel", ImageChoice, false, true},
		{"row 5 not-ours-demoted", ImageIdle, false, false},
		{"row 5a not-ours-overwrite-target", ImageIdle, false, false},
		{"row 6 cancel-finished", ImageIdle, false, false},
		{"row 7 armed", ImageArmed, false, false},
		{"row 8 armed", ImageArmed, false, false},
		{"row 9 failed-trial-retired", ImageIdle, false, false},
		{"row 10 armed", ImageIdle, false, false},
		{"row 11 committed-retired", ImageIdle, false, false},
		{"row 12 not-verified-frozen", ImageFrozen, false, true},
		{"row 13 refuse", ImageBlocked, false, true},
	} {
		t.Run(c.out, func(t *testing.T) {
			r := newImgRig(t, "b", map[string]string{"b": "good"}, 2*testLEB)
			r.setOut("reconcile", c.out)
			if strings.HasPrefix(c.out, "row 13") {
				r.fail("reconcile", 2)
			}
			os.MkdirAll(filepath.Join(r.store, "update-618"), 0o755)
			os.WriteFile(filepath.Join(r.store, "update-618", "txn"), []byte("id=7\nslot=a\ndigest=d\nsize=1\nstage=trial-set\n"), 0o644)
			st := ReconcileImage(context.Background())
			if !st.Mode || st.Phase != c.phase {
				t.Fatalf("%s: phase %q, want %q (%+v)", c.out, st.Phase, c.phase, st)
			}
			if (st.Message != "") != c.inCard && c.phase != ImageArmed && c.phase != ImageDownloadPending {
				t.Errorf("%s: card message %q", c.out, st.Message)
			}
			if got := r.ran("trial-set a"); got != c.trial {
				t.Errorf("%s: trial-set ran %v, want %v (calls %v)", c.out, got, c.trial, r.calls())
			}
			// never resumed, cancelled or switched on its own
			for _, bad := range []string{"resume", "cancel", "switch", "rollback", "txn-begin", "install"} {
				if r.ran(bad) {
					t.Errorf("%s: reconciliation ran slotctl %s", c.out, bad)
				}
			}
			if CurrentImageStatus().Phase != c.phase {
				t.Errorf("the status was not kept: %+v", CurrentImageStatus())
			}
		})
	}
}

func TestReconcileDoesNothingOnOtherStores(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good"}, 2*testLEB)
	os.Remove(filepath.Join(r.store, imageMarker))
	if st := ReconcileImage(context.Background()); st.Mode {
		t.Errorf("a store without the marker reconciled: %+v", st)
	}
	if len(r.calls()) != 0 {
		t.Errorf("slotctl ran: %v", r.calls())
	}
}

func TestTheOwnerChoosesRow4(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good"}, 2*testLEB)
	r.setOut("reconcile", "row 4 choice-resume-or-cancel")
	if st := ReconcileImage(context.Background()); st.Phase != ImageChoice {
		t.Fatal(st)
	}
	if err := ImageResume(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if !r.ran("resume") || r.rebooted != 1 {
		t.Errorf("resume: calls %v, reboots %d", r.calls(), r.rebooted)
	}
	// cancel passes slotctl's refusal on, and no reboot follows a cancel
	r.fail("cancel", 1)
	err := ImageCancel(context.Background())
	if err == nil || !strings.Contains(err.Error(), "refused: cancel") {
		t.Fatalf("a refused cancel: %v", err)
	}
	os.Remove(filepath.Join(r.dir, "rc-cancel"))
	if err := ImageCancel(context.Background()); err != nil || r.rebooted != 1 {
		t.Errorf("cancel: %v, reboots %d", err, r.rebooted)
	}
}

// ---- admission

func TestAdmissionRefusals(t *testing.T) {
	cases := []struct {
		name  string
		setup func(r *imgRig)
		want  string
	}{
		{"kernel ABI too low", func(r *imgRig) { r.bin.MinKernelABI = 4 }, "needs kernel ABI 4"},
		{"kernel ABI unreadable", func(r *imgRig) { os.Remove(abiFile) }, "ABI is not readable"},
		{"free space unreadable", func(r *imgRig) { freeAt = func(string) int64 { return -1 } }, "cannot be read"},
		{"no room", func(r *imgRig) { freeAt = func(string) int64 { return 2 << 20 } }, "short"},
		{"running slot not good", func(r *imgRig) { os.WriteFile(filepath.Join(r.store, "slots", "b.state"), []byte("trial 1\n"), 0o644) }, "must be good"},
		{"active is the other slot", func(r *imgRig) { os.WriteFile(filepath.Join(r.store, "active"), []byte("a\n"), 0o644) }, "must be good"},
		{"a return phase", func(r *imgRig) {
			os.MkdirAll(filepath.Join(r.store, "return-49"), 0o755)
			os.WriteFile(filepath.Join(r.store, "return-49", "phase"), []byte("requested\n"), 0o644)
		}, "return-49"},
		{"a move in progress", func(r *imgRig) { os.WriteFile(filepath.Join(r.store, "migrating-618"), nil, 0o644) }, "migrating-618"},
		{"the unit chose 4.9", func(r *imgRig) { os.WriteFile(filepath.Join(r.store, "chose-4.9"), nil, 0o644) }, "chose-4.9"},
		{"a pending switch", func(r *imgRig) { r.setOut("reconcile", "row 4 choice-resume-or-cancel") }, "not switched to"},
		{"a store no row describes", func(r *imgRig) { r.setOut("reconcile", "row 13 refuse"); r.fail("reconcile", 2) }, "not recognize"},
		{"slot a still the 4.9 tree", func(r *imgRig) {
			os.MkdirAll(filepath.Join(r.store, "slots", "a"), 0o755)
			os.WriteFile(filepath.Join(r.store, "slots", "a.state"), []byte("good\n"), 0o644)
			os.WriteFile(filepath.Join(r.store, "slots", "b.state"), []byte("good\n"), 0o644)
			os.WriteFile(filepath.Join(r.store, "slot-booted-b"), nil, 0o644)
		}, "4.9 system in slot a"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newImgRig(t, "b", map[string]string{"b": "good", "a": "bad"}, 2*testLEB)
			c.setup(r)
			err := installImage(context.Background(), manifestOf(r), nil, nil)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
			for _, w := range []string{"txn-begin", "meta-write", "trial-set", "resume", "switch", "install"} {
				if r.ran(w) {
					t.Errorf("slotctl %s ran after a refusal; calls %v", w, r.calls())
				}
			}
			if len(r.ranges) != 0 {
				t.Errorf("the server was asked for the image after a refusal")
			}
		})
	}
}

func manifestOf(r *imgRig) Manifest { return r.manifest() }

func TestAdmissionMathRemainingBytes(t *testing.T) {
	const size = 31 << 20
	need := int64(size) + imageMetaBytes + slotMargin + imageRetryMargin
	if err := admitA(need, size, 0); err != nil {
		t.Errorf("exactly enough: %v", err)
	}
	if err := admitA(need-1, size, 0); err == nil {
		t.Error("one byte short was admitted")
	}
	// a part file's bytes are already used in df: only what is left is budgeted
	if err := admitA(need-20<<20, size, 20<<20); err != nil {
		t.Errorf("a resume that fits the remaining bytes was refused: %v", err)
	}
	if err := admitA(need-20<<20-1, size, 20<<20); err == nil || !strings.Contains(err.Error(), "the rest of the image") {
		t.Errorf("a resume one byte short: %v", err)
	}
	if err := admitB(100<<20, int64(testLEB)*5+1, testLEB, 5); err == nil {
		t.Error("an image of 6 LEBs was admitted to a volume of 5")
	}
	if err := admitB(1<<20, testLEB, testLEB, 5); err == nil {
		t.Error("an update was admitted with no room for its records")
	}
}

// ---- target a

func TestUpdateWritesSlotAThroughTheFullOrder(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good", "a": "bad"}, 70*1024)
	// the old spare image goes only after txn-begin
	os.WriteFile(filepath.Join(r.store, "slots", "a.img"), []byte("old"), 0o644)
	os.WriteFile(filepath.Join(r.store, "slots", "a.meta"), []byte("release=0.9\n"), 0o644)
	// slotctl is not asked to remove them: the check below proves echod did, and only after w1/w2
	var phases []string
	err := installImage(context.Background(), r.manifest(), nil, func(p string) { phases = append(phases, p) })
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(r.store, "slots", "a.img"))
	if !bytes.Equal(got, r.body) {
		t.Fatal("slots/a.img is not the image")
	}
	if m, _ := filepath.Glob(filepath.Join(r.store, "slots", "a.img.*.part")); len(m) != 0 {
		t.Errorf("part files left: %v", m)
	}
	want := []string{"reconcile", "txn-begin a " + r.bin.SHA256 + " 71680 ", "meta-write a 1.2.3 2", "txn-stage staged", "trial-set a", "resume"}
	calls := r.calls()
	if len(calls) != len(want) {
		t.Fatalf("calls %v, want %v", calls, want)
	}
	for i, w := range want {
		if !strings.HasPrefix(calls[i], strings.TrimSpace(w)) {
			t.Errorf("call %d is %q, want %q", i, calls[i], w)
		}
	}
	if r.ran("install") || r.ran("inplace") {
		t.Error("the tree path ran")
	}
	if len(phases) == 0 || phases[0] != installStep {
		t.Errorf("phases %v", phases)
	}
	if st := CurrentImageStatus(); st.Phase != ImageArmed {
		t.Errorf("status %+v", st)
	}
}

// A cut mid-download: the part file stays, the next try asks for the rest only.
func TestSlotACutAndResume(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good", "a": "bad"}, 70*1024)
	r.cutOnce = 30000
	if err := installImage(context.Background(), r.manifest(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(r.ranges) < 2 || r.ranges[1] != "bytes=30000-" {
		t.Errorf("the second request was %v, want a range from the 30000 bytes kept", r.ranges)
	}
	got, _ := os.ReadFile(filepath.Join(r.store, "slots", "a.img"))
	if !bytes.Equal(got, r.body) {
		t.Fatal("slots/a.img is not the image after a resumed download")
	}
}

// A part file from an earlier run is resumed by the next update: slotctl says "resuming", the old image is not
// removed again, the budget is the remaining bytes, and a shortfall keeps the part file.
func TestSlotAResumeBudgetsTheRemainingBytes(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good", "a": "installing txn=9"}, 70*1024)
	to := filepath.Join(r.store, "slots", "a.img")
	part := partPath(to, r.bin)
	os.WriteFile(part, r.body[:60000], 0o644)
	r.setOut("txn-begin", "slotctl: resuming transaction 9 for slot a")
	// room for the remaining 11,680 bytes and the margins, not for the whole image
	set(t, &freeAt, func(string) int64 { return 11680 + imageMetaBytes + slotMargin + imageRetryMargin })
	if err := installImage(context.Background(), r.manifest(), nil, nil); err != nil {
		t.Fatalf("a resume that fits: %v", err)
	}
	if len(r.ranges) != 1 || r.ranges[0] != "bytes=60000-" {
		t.Errorf("requests %v", r.ranges)
	}
}

func TestSlotAResumeShortfallKeepsThePartFile(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good", "a": "installing txn=9"}, 70*1024)
	to := filepath.Join(r.store, "slots", "a.img")
	part := partPath(to, r.bin)
	os.WriteFile(part, r.body[:60000], 0o644)
	set(t, &freeAt, func(string) int64 { return 11680 + imageMetaBytes + slotMargin + imageRetryMargin - 1 })
	err := installImage(context.Background(), r.manifest(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "the rest of the image") {
		t.Fatalf("shortfall: %v", err)
	}
	if st, e := os.Stat(part); e != nil || st.Size() != 60000 {
		t.Errorf("the part file was not kept: %v", e)
	}
	if r.ran("txn-begin") {
		t.Error("a transaction was begun without room")
	}
}

// Cut after the rename and before the .meta: the whole image is there, nothing is downloaded again, and the
// meta-write (which hashes it) goes on.
func TestSlotAWholeImageFromACutAfterTheRename(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good", "a": "installing txn=9"}, 70*1024)
	os.WriteFile(filepath.Join(r.store, "slots", "a.img"), r.body, 0o644)
	r.setOut("txn-begin", "slotctl: resuming transaction 9 for slot a")
	if err := installImage(context.Background(), r.manifest(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(r.ranges) != 0 {
		t.Errorf("the image was fetched again: %v", r.ranges)
	}
	if !r.ran("meta-write a") {
		t.Errorf("calls %v", r.calls())
	}
}

// A download whose bytes are not the signed manifest's is refused and nothing is staged.
func TestAManifestMismatchRefusesTheImage(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good", "a": "bad"}, 70*1024)
	m := r.manifest()
	bin := m.Rootfs[rootfsKey618]
	bin.SHA256 = strings.Repeat("0", 64)
	m.Rootfs[rootfsKey618] = bin
	err := installImage(context.Background(), m, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "hash") {
		t.Fatalf("a wrong hash: %v", err)
	}
	for _, w := range []string{"meta-write", "txn-stage", "trial-set", "resume"} {
		if r.ran(w) {
			t.Errorf("slotctl %s ran after a hash mismatch", w)
		}
	}
	if _, e := os.Stat(filepath.Join(r.store, "slots", "a.img")); e == nil {
		t.Error("a.img exists after a hash mismatch")
	}
	// a body that is not SquashFS is refused too, and removed
	r2 := newImgRig(t, "b", map[string]string{"b": "good", "a": "bad"}, 70*1024)
	r2.body[0] ^= 0xff
	r2.bin.SHA256 = sha(r2.body)
	err = installImage(context.Background(), r2.manifest(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "SquashFS") || r2.ran("meta-write") {
		t.Fatalf("a body without a superblock: %v (calls %v)", err, r2.calls())
	}
}

func TestSlotctlRefusalStopsTheUpdate(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good", "a": "bad"}, 70*1024)
	r.fail("txn-begin", 1)
	err := installImage(context.Background(), r.manifest(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "refused: txn-begin") {
		t.Fatalf("a refused txn-begin: %v", err)
	}
	if len(r.ranges) != 0 {
		t.Error("the image was fetched after the transaction was refused")
	}
}

func TestAttemptsAreBounded(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good", "a": "bad"}, 70*1024)
	os.MkdirAll(filepath.Join(r.store, "update-618"), 0o755)
	os.WriteFile(filepath.Join(r.store, "update-618", "attempts-a"), []byte(r.bin.SHA256+" 3\n"), 0o644)
	err := installImage(context.Background(), r.manifest(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "3 attempts") || r.ran("txn-begin") {
		t.Fatalf("the fourth attempt: %v", err)
	}
}

// ---- target b

func bRig(t *testing.T, size int, lebs int) (*imgRig, *fakeVol) {
	r := newImgRig(t, "a", map[string]string{"a": "good", "b": "bad"}, size)
	v := newFakeVol(lebs)
	set(t, &ubiOpen, func() (ubiVolume, error) { return v, nil })
	return r, v
}

func TestUpdateWritesSlotBThroughTheVolume(t *testing.T) {
	size := 4*testLEB + 1000 // 5 LEBs, the last one padded
	r, v := bRig(t, size, 8)
	if err := installImage(context.Background(), r.manifest(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(v.image(size), r.body) {
		t.Fatal("the volume does not hold the image")
	}
	// the unused tail LEBs are the older image's stale bytes, untouched
	for i := 5; i < 8; i++ {
		if v.lebs[i][0] != 0x5a {
			t.Errorf("LEB %d was touched", i)
		}
	}
	// the last LEB is padded with 0xFF after the image bytes
	if last := v.lebs[4]; last[1000] != 0xff || last[testLEB-1] != 0xff {
		t.Error("the last LEB is not padded with 0xFF")
	}
	if v.order[0] != "quiesce" || v.order[len(v.order)-1] != "restore" || v.changes() != 5 {
		t.Errorf("order %v", v.order)
	}
	if r.ran("meta-write b") == false || !r.ran("trial-set b") {
		t.Errorf("calls %v", r.calls())
	}
	if _, err := os.Stat(filepath.Join(r.store, "update-618", "b.progress")); err == nil {
		t.Error("the checkpoint outlives the update")
	}
}

func TestSlotBBusyStopsAndResumes(t *testing.T) {
	size := 4*testLEB + 1000
	r, v := bRig(t, size, 8)
	v.busyAt = 2
	err := installImage(context.Background(), r.manifest(), nil, nil)
	if !errors.Is(err, ErrImageBusy) {
		t.Fatalf("EBUSY on LEB 2: %v", err)
	}
	if v.changes() != 2 {
		t.Errorf("%d LEBs written, want 2 (0 and 1)", v.changes())
	}
	cp, _ := os.ReadFile(filepath.Join(r.store, "update-618", "b.progress"))
	if !strings.Contains(string(cp), "lebs=2") {
		t.Errorf("checkpoint %q", cp)
	}
	if r.ran("meta-write") || r.ran("trial-set") {
		t.Error("the update went on after EBUSY")
	}
	// the next try: the volume is free; the download starts at LEB 2 and the first two are read back for the hash
	v.busyAt = -1
	r.setOut("txn-begin", "slotctl: resuming transaction 1 for slot b")
	r.ranges = nil
	if err := installImage(context.Background(), r.manifest(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(r.ranges) != 1 || r.ranges[0] != fmt.Sprintf("bytes=%d-", 2*testLEB) {
		t.Errorf("requests %v", r.ranges)
	}
	if !bytes.Equal(v.image(size), r.body) {
		t.Fatal("the volume does not hold the image after the resume")
	}
}

// The writer rechecks before every LEB: a ubiblock or another opener that appears between two LEBs stops it with
// no write for that LEB.
func TestSlotBRechecksBeforeEachLEB(t *testing.T) {
	size := 4*testLEB + 1000
	r, v := bRig(t, size, 8)
	v.idleFrom = 3 // fine for LEBs 0 and 1, an opener appears before LEB 2
	err := installImage(context.Background(), r.manifest(), nil, nil)
	if !errors.Is(err, ErrImageBusy) {
		t.Fatalf("an opener between LEBs: %v", err)
	}
	if v.changes() != 2 {
		t.Errorf("%d LEBs written, want 2", v.changes())
	}
}

func TestSlotBUbiblockStillOpenWritesNothing(t *testing.T) {
	r, v := bRig(t, 4*testLEB, 8)
	v.quiesce = fmt.Errorf("removing the ubiblock: %w", ErrImageBusy)
	err := installImage(context.Background(), r.manifest(), nil, nil)
	if !errors.Is(err, ErrImageBusy) || v.changes() != 0 || len(r.ranges) != 0 {
		t.Fatalf("err %v, writes %d, requests %v", err, v.changes(), r.ranges)
	}
}

func TestSlotBLostReplyAndBadReadBack(t *testing.T) {
	size := 3 * testLEB
	r, v := bRig(t, size, 8)
	v.lostReply = 1 // the LEB landed, the reply was lost: read back, found right, carried on
	v.flipAt = 2    // the first write of LEB 2 reads back wrong: that LEB alone is rewritten
	if err := installImage(context.Background(), r.manifest(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(v.image(size), r.body) {
		t.Fatal("the volume does not hold the image")
	}
	if v.changes() != 4 { // 0, 1 (reply lost, not rewritten), 2, 2 again
		t.Errorf("%d changes: %v", v.changes(), v.order)
	}
}

func TestSlotBWrongBytesAreRefused(t *testing.T) {
	size := 3 * testLEB
	r, v := bRig(t, size, 8)
	bin := r.bin
	bin.SHA256 = strings.Repeat("0", 64)
	m := Manifest{Version: "1.2.3", Rootfs: map[string]Binary{rootfsKey618: bin}}
	err := installImage(context.Background(), m, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "hashes to") {
		t.Fatalf("bytes that are not the release's: %v", err)
	}
	if r.ran("meta-write") || r.ran("resume") {
		t.Error("an image that failed its hash was staged")
	}
	cp, _ := os.ReadFile(filepath.Join(r.store, "update-618", "b.progress"))
	if !strings.Contains(string(cp), "lebs=0") {
		t.Errorf("the checkpoint of a bad image is kept: %q", cp)
	}
	_ = v
}

func TestSlotBVolumeTooSmall(t *testing.T) {
	r, _ := bRig(t, 5*testLEB, 4)
	err := installImage(context.Background(), r.manifest(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "5 LEBs") || r.ran("txn-begin") {
		t.Fatalf("an image bigger than the volume: %v", err)
	}
}

// A checkpoint for another image is ignored; the write starts at LEB 0.
func TestSlotBStaleCheckpointIsIgnored(t *testing.T) {
	size := 3 * testLEB
	r, v := bRig(t, size, 8)
	os.MkdirAll(filepath.Join(r.store, "update-618"), 0o755)
	os.WriteFile(filepath.Join(r.store, "update-618", "b.progress"), []byte("slot=b\ndigest="+strings.Repeat("e", 64)+"\nsize=12288\nlebs=2\n"), 0o644)
	r.setOut("txn-begin", "slotctl: resuming transaction 1 for slot b")
	if err := installImage(context.Background(), r.manifest(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if r.ranges[0] != "" || v.changes() != 3 {
		t.Errorf("requests %v, %d changes", r.ranges, v.changes())
	}
}

// ---- rollback and switch

func TestRollbackAndSwitchGoThroughSlotctl(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good", "a": "good"}, 2*testLEB)
	os.WriteFile(filepath.Join(r.store, "slots", "a.meta"), []byte("release=0.9.0\nimage_sha256="+strings.Repeat("c", 64)+"\n"), 0o644)
	if err := RollBack(nil); err != nil {
		t.Fatal(err)
	}
	if !r.ran("rollback") || r.rebooted != 1 {
		t.Errorf("rollback: calls %v, reboots %d", r.calls(), r.rebooted)
	}
	if err := SwitchSlot(context.Background(), "a", nil); err != nil || !r.ran("switch a") || r.rebooted != 2 {
		t.Errorf("switch: %v, calls %v", err, r.calls())
	}
	// slotctl's refusal is passed on and nothing restarts
	r.fail("rollback", 1)
	err := RollBack(nil)
	if err == nil || !strings.Contains(err.Error(), "refused: rollback") || r.rebooted != 2 {
		t.Errorf("a refused rollback: %v, reboots %d", err, r.rebooted)
	}
	r.fail("switch", 1)
	if err := SwitchSlot(context.Background(), "a", nil); err == nil || !strings.Contains(err.Error(), "refused: switch") {
		t.Errorf("a refused switch: %v", err)
	}
	if err := SwitchSlot(context.Background(), "c", nil); err == nil {
		t.Error("slot c was switched to")
	}
}

func TestRollbackToTheLegacyTreeIsRefusedWithoutAsking(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good", "a": "good"}, 2*testLEB)
	os.MkdirAll(filepath.Join(r.store, "slots", "a"), 0o755)
	err := RollBack(nil)
	if err == nil || !strings.Contains(err.Error(), "4.9") || len(r.calls()) != 0 || r.rebooted != 0 {
		t.Fatalf("rollback to the 4.9 slot: %v, calls %v", err, r.calls())
	}
	err = SwitchSlot(context.Background(), "a", nil)
	if err == nil || len(r.calls()) != 0 {
		t.Fatalf("switch to the 4.9 slot: %v, calls %v", err, r.calls())
	}
}

// The release a slot carries is read from its .meta.
func TestAnImageSlotsReleaseComesFromItsMeta(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good", "a": "good txn=5"}, 2*testLEB)
	os.WriteFile(filepath.Join(r.store, "slots", "a.meta"), []byte("release=0.9.0\nimage_sha256=x\n"), 0o644)
	s := otherSlotIn(storeRoot(), "b")
	if s.State != "good" || s.Version != "0.9.0" {
		t.Errorf("slot %+v", s)
	}
}

// The update lock is exclusive: a second writer waits and then fails closed.
func TestTheUpdateLockFailsClosed(t *testing.T) {
	newImgRig(t, "b", map[string]string{"b": "good"}, 2*testLEB)
	l, err := lockImageStore()
	if err != nil {
		t.Fatal(err)
	}
	defer unlockImageStore(l)
	if _, err := lockImageStore(); err == nil || !strings.Contains(err.Error(), "holds the update lock") {
		t.Fatalf("a second holder: %v", err)
	}
}

// Install leaves the lock to installImage: taken by both, the second would wait on the first and every update of an
// image store would be refused.
func TestInstallTakesTheImageStoreLockOnce(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "trial 2"}, 2*testLEB)
	m := r.manifest()
	m.URL, m.SHA256, m.Size = r.bin.URL, r.bin.SHA256, r.bin.Size
	err := Install(context.Background(), m, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "must be good") {
		t.Fatalf("want the refusal that comes after the lock, got %v", err)
	}
}

// The gate stops an update of an image store through Install as well, where the check is installImage's own.
func TestInstallOnAnImageStoreHonorsTheGate(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good"}, 2*testLEB)
	os.WriteFile(filepath.Join(r.store, "migrating-618"), []byte("state=active\n"), 0o644)
	m := r.manifest()
	m.URL, m.SHA256, m.Size = r.bin.URL, r.bin.SHA256, r.bin.Size
	err := Install(context.Background(), m, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "migrating-618") || len(r.calls()) != 0 {
		t.Fatalf("install under the gate: %v, calls %v", err, r.calls())
	}
}

// A rollback of an image store takes the lock once too, and reaches slotctl.
func TestRollBackTakesTheImageStoreLockOnce(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good", "a": "good"}, 2*testLEB)
	os.WriteFile(filepath.Join(r.store, "slots", "a.meta"), []byte("release=0.9.0\nimage_sha256=x\n"), 0o644)
	if err := RollBack(nil); err != nil || !r.ran("rollback") || r.rebooted != 1 {
		t.Fatalf("rollback: %v, calls %v, reboots %d", err, r.calls(), r.rebooted)
	}
}

// The tree stores' start-up sweep leaves an image store alone.
func TestTheSweepLeavesAnImageStoreAlone(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good", "a": "good"}, 2*testLEB)
	set(t, &deltaBoard, true)
	left := filepath.Join(r.store, "slots", "a"+nextSuffix)
	if err := os.MkdirAll(left, 0o755); err != nil {
		t.Fatal(err)
	}
	sweepHalfBuilt()
	if !present(left) {
		t.Error("the sweep removed a directory of an image store")
	}
}

func TestParseReconcileAndABI(t *testing.T) {
	if r, a, ok := parseReconcile("slotctl: no known state\nrow 13 refuse\n"); !ok || r != "13" || a != "refuse" {
		t.Errorf("%v %v %v", r, a, ok)
	}
	if _, _, ok := parseReconcile("garbage"); ok {
		t.Error("garbage parsed")
	}
	for in, want := range map[string]int{"T5_KERNEL_ABI=3\n": 3, "7\n": 7} {
		if n, err := parseABI(in); err != nil || n != want {
			t.Errorf("%q: %d %v", in, n, err)
		}
	}
	if _, err := parseABI("x"); err == nil {
		t.Error("an unreadable ABI parsed")
	}
}

// Row 2 after the owner's own update in this boot continues to the switch; after a reboot it is a choice.
func TestRow2ContinuesOnlyForAnUpdateStartedThisBoot(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good", "a": "bad"}, 2*testLEB)
	r.setOut("reconcile", "row 2 resume")
	os.MkdirAll(filepath.Join(r.store, "update-618"), 0o755)
	txn := fmt.Sprintf("id=7\nslot=a\ndigest=%s\nsize=%d\nstage=trial-set\n", r.bin.SHA256, r.bin.Size)
	os.WriteFile(filepath.Join(r.store, "update-618", "txn"), []byte(txn), 0o644)
	set(t, &updateStartedThisBoot, false)
	if err := installImage(context.Background(), r.manifest(), nil, nil); err == nil || r.ran("resume") {
		t.Fatalf("after a reboot row 2 went on: %v", err)
	}
	updateStartedThisBoot = true
	// a transaction for another release is never continued
	os.WriteFile(filepath.Join(r.store, "update-618", "txn"), []byte("id=7\nslot=a\ndigest="+strings.Repeat("9", 64)+"\nsize=1\nstage=trial-set\n"), 0o644)
	if err := installImage(context.Background(), r.manifest(), nil, nil); err == nil || r.ran("resume") {
		t.Fatalf("a row 2 of another release went on: %v", err)
	}
	os.WriteFile(filepath.Join(r.store, "update-618", "txn"), []byte(txn), 0o644)
	if err := installImage(context.Background(), r.manifest(), nil, nil); err != nil || !r.ran("resume") {
		t.Fatalf("in the same boot row 2 did not continue: %v %v", err, r.calls())
	}
}

// The store is nested (<storeDir>/techo5): rollback, the other-slot sensor and the .meta release read it there.
func TestTheNestedStoreIsReadByRollbackAndTheSensor(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good", "a": "good"}, 2*testLEB)
	os.WriteFile(filepath.Join(r.store, "slots", "a.meta"), []byte("release=0.9.0\nimage_sha256=x\n"), 0o644)
	if s, ok := OtherSlot(); !ok || s.State != "good" || s.Version != "0.9.0" {
		t.Errorf("OtherSlot %+v %v", s, ok)
	}
	if err := RollBack(nil); err != nil || !r.ran("rollback") {
		t.Fatalf("rollback on the nested store: %v", err)
	}
}

func spentAttempts(slot string) int {
	_, n := readAttempts(slot)
	return n
}

// Every hard verification failure spends an attempt, a resumed transaction included, and the third stops it.
func TestHardFailuresSpendAttemptsOnSlotA(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good", "a": "bad"}, 70*1024)
	m := r.manifest()
	bin := m.Rootfs[rootfsKey618]
	bin.SHA256 = strings.Repeat("0", 64)
	m.Rootfs[rootfsKey618] = bin
	r.setOut("txn-begin", "slotctl: resuming transaction 9 for slot a") // every try resumes the same transaction
	for i := 1; i <= 3; i++ {
		if err := installImage(context.Background(), m, nil, nil); err == nil || !strings.Contains(err.Error(), "hash") {
			t.Fatalf("try %d: %v", i, err)
		}
		if n := spentAttempts("a"); n != i {
			t.Fatalf("after try %d: %d attempts counted", i, n)
		}
	}
	r.ranges = nil
	err := installImage(context.Background(), m, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "3 attempts") || len(r.ranges) != 0 {
		t.Fatalf("the fourth try: %v, requests %v", err, r.ranges)
	}
}

func TestHardFailuresSpendAttemptsOnSlotB(t *testing.T) {
	r, _ := bRig(t, 3*testLEB, 8)
	bin := r.bin
	bin.SHA256 = strings.Repeat("0", 64)
	m := Manifest{Version: "1.2.3", Rootfs: map[string]Binary{rootfsKey618: bin}}
	r.setOut("txn-begin", "slotctl: resuming transaction 9 for slot b")
	for i := 1; i <= 3; i++ {
		if err := installImage(context.Background(), m, nil, nil); err == nil {
			t.Fatalf("try %d succeeded", i)
		}
	}
	if n := spentAttempts("b"); n != 3 {
		t.Fatalf("%d attempts counted", n)
	}
	if err := installImage(context.Background(), m, nil, nil); err == nil || !strings.Contains(err.Error(), "3 attempts") {
		t.Fatalf("the fourth try: %v", err)
	}
}

// A resumed transaction whose checkpoint cannot be read back restarts from LEB 0, and that spends an attempt.
func TestARestartFromLEB0OfAResumedWriteSpendsAnAttempt(t *testing.T) {
	size := 3 * testLEB
	r, v := bRig(t, size, 8)
	os.MkdirAll(filepath.Join(r.store, "update-618"), 0o755)
	os.WriteFile(filepath.Join(r.store, "update-618", "b.progress"),
		[]byte(fmt.Sprintf("slot=b\ndigest=%s\nsize=%d\nlebs=2\n", r.bin.SHA256, r.bin.Size)), 0o644)
	r.setOut("txn-begin", "slotctl: resuming transaction 9 for slot b")
	v.failRead = true
	if err := installImage(context.Background(), r.manifest(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if n := spentAttempts("b"); n != 1 || !bytes.Equal(v.image(size), r.body) {
		t.Errorf("%d attempts, image ok %v", n, bytes.Equal(v.image(size), r.body))
	}
}

// meta-write is asked for only after the ubiblock is back, and its refusal (slotctl's identity proof) stops the
// update before the stage moves.
func TestMetaWriteComesAfterTheUbiblockAndItsRefusalIsReported(t *testing.T) {
	r, v := bRig(t, 3*testLEB, 8)
	at := -1
	v.onRestore = func() { at = len(r.calls()) }
	r.fail("meta-write", 1)
	err := installImage(context.Background(), r.manifest(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "refused: meta-write") {
		t.Fatalf("a refused meta-write: %v", err)
	}
	calls := r.calls()
	if at < 0 || !strings.HasPrefix(calls[len(calls)-1], "meta-write") || at > len(calls)-1 {
		t.Errorf("restore at call %d, calls %v", at, calls)
	}
	for _, w := range []string{"txn-stage", "trial-set", "resume"} {
		if r.ran(w) {
			t.Errorf("slotctl %s ran after the meta-write refusal", w)
		}
	}
}

// A NEW transaction that fails hard counts once per call, not twice: exactly three tries, then a refusal.
func TestANewTransactionsHardFailureCountsOnce(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good", "a": "bad"}, 70*1024)
	m := r.manifest()
	bin := m.Rootfs[rootfsKey618]
	bin.SHA256 = strings.Repeat("0", 64)
	m.Rootfs[rootfsKey618] = bin
	for i := 1; i <= 3; i++ { // txn-begin answers as a new transaction every time
		if err := installImage(context.Background(), m, nil, nil); err == nil || !strings.Contains(err.Error(), "hash") {
			t.Fatalf("try %d: %v", i, err)
		}
		if n := spentAttempts("a"); n != i {
			t.Fatalf("after try %d: %d counted", i, n)
		}
	}
	if err := installImage(context.Background(), m, nil, nil); err == nil || !strings.Contains(err.Error(), "3 attempts") {
		t.Fatalf("the fourth try: %v", err)
	}
}

// A restart from LEB 0 and a final error in one call count once.
func TestARestartAndAFinalErrorInOneCallCountOnce(t *testing.T) {
	r, v := bRig(t, 3*testLEB, 8)
	bin := r.bin
	bin.SHA256 = strings.Repeat("0", 64)
	m := Manifest{Version: "1.2.3", Rootfs: map[string]Binary{rootfsKey618: bin}}
	os.MkdirAll(filepath.Join(r.store, "update-618"), 0o755)
	os.WriteFile(filepath.Join(r.store, "update-618", "b.progress"),
		[]byte(fmt.Sprintf("slot=b\ndigest=%s\nsize=%d\nlebs=2\n", bin.SHA256, bin.Size)), 0o644)
	r.setOut("txn-begin", "slotctl: resuming transaction 9 for slot b")
	v.failRead = true
	if err := installImage(context.Background(), m, nil, nil); err == nil {
		t.Fatal("a wrong hash was accepted")
	}
	if n := spentAttempts("b"); n != 1 {
		t.Errorf("%d attempts counted, want 1", n)
	}
}

// A refusal before the first byte (an HTTP 404) wrote no image and spends nothing.
func TestARefusalBeforeTheFirstByteSpendsNothing(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good", "a": "bad"}, 70*1024)
	r.srv.Config.Handler = http.NotFoundHandler()
	r.setOut("txn-begin", "slotctl: resuming transaction 9 for slot a")
	if err := installImage(context.Background(), r.manifest(), nil, nil); err == nil {
		t.Fatal("a 404 installed")
	}
	if n := spentAttempts("a"); n != 0 {
		t.Errorf("%d attempts counted for a 404", n)
	}
	rb, _ := bRig(t, 3*testLEB, 8)
	rb.srv.Config.Handler = http.NotFoundHandler()
	rb.setOut("txn-begin", "slotctl: resuming transaction 9 for slot b")
	if err := installImage(context.Background(), rb.manifest(), nil, nil); err == nil {
		t.Fatal("a 404 installed")
	}
	if n := spentAttempts("b"); n != 0 {
		t.Errorf("%d attempts counted for a 404 on b", n)
	}
}

// An unwritable checkpoint comes after a LEB was written: it counts, once per call, and the fourth call is refused.
func TestAnUnwritableCheckpointSpendsAnAttemptPerCall(t *testing.T) {
	r, _ := bRig(t, 3*testLEB, 8)
	os.MkdirAll(filepath.Join(r.store, "update-618", "b.progress.new"), 0o755) // writeDurable's temp name is a directory
	r.setOut("txn-begin", "slotctl: resuming transaction 9 for slot b")
	for i := 1; i <= 3; i++ {
		if err := installImage(context.Background(), r.manifest(), nil, nil); err == nil {
			t.Fatalf("try %d succeeded", i)
		}
		if n := spentAttempts("b"); n != i {
			t.Fatalf("after try %d: %d counted", i, n)
		}
	}
	if err := installImage(context.Background(), r.manifest(), nil, nil); err == nil || !strings.Contains(err.Error(), "3 attempts") {
		t.Fatalf("the fourth try: %v", err)
	}
}

// A server that ignores Range sends it all again to a resumed slot a: that restart from byte 0 spends the attempt.
func TestAServerThatIgnoresRangeSpendsAnAttemptOnSlotA(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good", "a": "installing txn=9"}, 70*1024)
	r.noRange = true
	r.setOut("txn-begin", "slotctl: resuming transaction 9 for slot a")
	os.WriteFile(partPath(filepath.Join(r.store, "slots", "a.img"), r.bin), r.body[:30000], 0o644)
	if err := installImage(context.Background(), r.manifest(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if n := spentAttempts("a"); n != 1 {
		t.Errorf("%d attempts counted for a restart from byte 0", n)
	}
	got, _ := os.ReadFile(filepath.Join(r.store, "slots", "a.img"))
	if !bytes.Equal(got, r.body) {
		t.Error("a.img is not the image")
	}
}

// A NEW transaction that is refused before its first byte (HTTP 404) has spent nothing yet.
func TestAFreshTransactionRefusedBeforeTheFirstByteSpendsNothing(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good", "a": "bad"}, 70*1024)
	r.srv.Config.Handler = http.NotFoundHandler() // txn-begin answers as a new transaction
	if err := installImage(context.Background(), r.manifest(), nil, nil); err == nil {
		t.Fatal("a 404 installed")
	}
	if n := spentAttempts("a"); n != 0 {
		t.Errorf("%d attempts counted for a fresh 404", n)
	}
}

// A fresh transaction that does receive image bytes spends exactly one attempt, even if it is then cut.
func TestAFreshTransactionSpendsOnItsFirstByte(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good", "a": "bad"}, 70*1024)
	if err := installImage(context.Background(), r.manifest(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if n := spentAttempts("a"); n != 1 {
		t.Errorf("%d attempts counted", n)
	}
}

// A resumed restart whose counter cannot be saved stops before the image is written, on a and on b.
func TestAFailedCounterSaveStopsTheAttempt(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good", "a": "installing txn=9"}, 70*1024)
	r.noRange = true
	r.setOut("txn-begin", "slotctl: resuming transaction 9 for slot a")
	os.MkdirAll(filepath.Join(r.store, "update-618", "attempts-a.new"), 0o755) // writeDurable's temp name is a directory
	os.WriteFile(partPath(filepath.Join(r.store, "slots", "a.img"), r.bin), r.body[:30000], 0o644)
	err := installImage(context.Background(), r.manifest(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "could not be counted") {
		t.Fatalf("a: %v", err)
	}
	if _, err := os.Stat(filepath.Join(r.store, "slots", "a.img")); err == nil {
		t.Error("a.img was written after the counter failed")
	}

	rb, v := bRig(t, 3*testLEB, 8)
	os.MkdirAll(filepath.Join(rb.store, "update-618", "attempts-b.new"), 0o755)
	os.WriteFile(filepath.Join(rb.store, "update-618", "b.progress"),
		[]byte(fmt.Sprintf("slot=b\ndigest=%s\nsize=%d\nlebs=2\n", rb.bin.SHA256, rb.bin.Size)), 0o644)
	rb.setOut("txn-begin", "slotctl: resuming transaction 9 for slot b")
	v.failRead = true
	err = installImage(context.Background(), rb.manifest(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "could not be counted") {
		t.Fatalf("b: %v", err)
	}
	if bytes.Equal(v.image(3*testLEB), rb.body) {
		t.Error("the image was written after the counter failed")
	}
}

// A fresh start from byte 0 whose counter cannot be saved writes nothing, on a and on b.
func TestAFreshStartWithAnUnwritableCounterWritesNothing(t *testing.T) {
	r := newImgRig(t, "b", map[string]string{"b": "good", "a": "bad"}, 70*1024)
	os.MkdirAll(filepath.Join(r.store, "update-618", "attempts-a.new"), 0o755)
	err := installImage(context.Background(), r.manifest(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "could not be counted") {
		t.Fatalf("a: %v", err)
	}
	if fi, err := os.Stat(partPath(filepath.Join(r.store, "slots", "a.img"), r.bin)); err == nil && fi.Size() > 0 {
		t.Errorf("a: %d bytes written", fi.Size())
	}

	rb, v := bRig(t, 3*testLEB, 8)
	os.MkdirAll(filepath.Join(rb.store, "update-618", "attempts-b.new"), 0o755)
	err = installImage(context.Background(), rb.manifest(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "could not be counted") {
		t.Fatalf("b: %v", err)
	}
	if n := v.changes(); n != 0 {
		t.Errorf("b: %d LEBs changed", n)
	}
}

// A resumed transaction with no usable checkpoint starts at LEB 0 and counts exactly one attempt first.
func TestAResumedSlotBWithNoCheckpointCountsBeforeWriting(t *testing.T) {
	rb, v := bRig(t, 3*testLEB, 8)
	rb.setOut("txn-begin", "slotctl: resuming transaction 9 for slot b")
	if err := installImage(context.Background(), rb.manifest(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if n := spentAttempts("b"); n != 1 {
		t.Errorf("%d attempts counted", n)
	}
	if !bytes.Equal(v.image(3*testLEB), rb.body) {
		t.Error("image not written")
	}
	// and with the counter unwritable, nothing is written
	rc, v2 := bRig(t, 3*testLEB, 8)
	rc.setOut("txn-begin", "slotctl: resuming transaction 9 for slot b")
	os.MkdirAll(filepath.Join(rc.store, "update-618", "attempts-b.new"), 0o755)
	if err := installImage(context.Background(), rc.manifest(), nil, nil); err == nil {
		t.Fatal("installed with an unwritable counter")
	}
	if v2.changes() != 0 {
		t.Errorf("%d LEBs changed", v2.changes())
	}
}

// A fresh slot b refused with 404 counts nothing and writes nothing.
func TestAFreshSlotBRefusedSpendsNothing(t *testing.T) {
	rb, v := bRig(t, 3*testLEB, 8)
	rb.srv.Config.Handler = http.NotFoundHandler()
	if err := installImage(context.Background(), rb.manifest(), nil, nil); err == nil {
		t.Fatal("404 installed")
	}
	if n := spentAttempts("b"); n != 0 {
		t.Errorf("%d attempts", n)
	}
	if v.changes() != 0 {
		t.Error("LEBs changed")
	}
}

// A server that cuts every connection and never resumes does not have the volume written over and over.
func TestSlotBIsNotRewrittenWithoutEnd(t *testing.T) {
	size := 4 * testLEB
	r, v := bRig(t, size, 8)
	set(t, &firstBackoff, time.Millisecond)
	set(t, &mostBackoff, time.Millisecond)
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked++
		w.Header().Set("Content-Length", strconv.Itoa(size)) // it says all, sends two LEBs and closes
		w.Write(r.body[:2*testLEB])
	}))
	defer srv.Close()
	m := r.manifest()
	bin := m.Rootfs[rootfsKey618]
	bin.URL = srv.URL
	m.Rootfs[rootfsKey618] = bin
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := installImage(ctx, m, nil, nil); !errors.Is(err, errBadResume) {
		t.Fatalf("ended with %v", err)
	}
	if v.changes() > 2*(badResumes+1) || asked > 2*(badResumes+1) {
		t.Errorf("%d LEB writes in %d requests", v.changes(), asked)
	}
}

// The last attempt, cut in its download, goes on from its checkpoint; with no checkpoint left it would have to
// start over, and that is refused with nothing written.
func TestACutLastAttemptGoesOnButDoesNotStartOver(t *testing.T) {
	size := 3 * testLEB
	for _, c := range []struct {
		name       string
		checkpoint bool
	}{{"with a checkpoint", true}, {"without one", false}} {
		t.Run(c.name, func(t *testing.T) {
			r, v := bRig(t, size, 8)
			dir := filepath.Join(r.store, "update-618")
			os.MkdirAll(dir, 0o755)
			os.WriteFile(filepath.Join(dir, "attempts-b"), []byte(r.bin.SHA256+" 3\n"), 0o644)
			os.WriteFile(filepath.Join(dir, "txn"), []byte(fmt.Sprintf("id=7\nslot=b\ndigest=%s\nsize=%d\nstage=downloading\n", r.bin.SHA256, r.bin.Size)), 0o644)
			if c.checkpoint {
				copy(v.lebs[0], r.body[:testLEB])
				os.WriteFile(filepath.Join(dir, "b.progress"), []byte(fmt.Sprintf("slot=b\ndigest=%s\nsize=%d\nlebs=1\n", r.bin.SHA256, r.bin.Size)), 0o644)
			}
			r.setOut("reconcile", "row 1 resume-or-cancel")
			r.setOut("txn-begin", "slotctl: resuming transaction 7 for slot b")
			err := installImage(context.Background(), r.manifest(), nil, nil)
			if n := spentAttempts("b"); n != 3 {
				t.Errorf("%d attempts counted", n)
			}
			if c.checkpoint {
				if err != nil || !bytes.Equal(v.image(size), r.body) || v.changes() != 2 {
					t.Fatalf("not carried on: %v, %d LEBs written", err, v.changes())
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "3 attempts") || v.changes() != 0 {
				t.Fatalf("a fourth start: %v, %d LEBs written", err, v.changes())
			}
		})
	}
}
