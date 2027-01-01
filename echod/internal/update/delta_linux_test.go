//go:build linux

package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/update/delta"
	"github.com/HuskerMinion/techo5/echod/internal/update/kernel"
)

// deltaTar is a small Dot rootfs: what slotctl's rootfs_ok looks for, a shared library, /etc.
func deltaTar(t *testing.T, version string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	tw := tar.NewWriter(zw)
	add := func(name string, typ byte, mode int64, body, link string) {
		h := &tar.Header{Name: "./" + name, Typeflag: typ, Mode: mode, Linkname: link, Uid: os.Getuid(), Gid: os.Getgid()}
		if typ == tar.TypeReg {
			h.Size = int64(len(body))
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(body))
	}
	for _, d := range []string{"bin", "etc", "etc/techo5", "sbin", "usr", "usr/lib", "usr/local", "usr/local/bin"} {
		add(d+"/", tar.TypeDir, 0o755, "", "")
	}
	add("bin/busybox", tar.TypeReg, 0o755, "busybox", "")
	add("sbin/init", tar.TypeSymlink, 0o777, "", "/bin/busybox")
	add("etc/inittab", tar.TypeReg, 0o644, "::sysinit:/etc/techo5/boot.sh\n", "")
	add("etc/passwd", tar.TypeReg, 0o644, "root:x:0:0::/root:/bin/sh\n", "")
	add("etc/techo5/boot.sh", tar.TypeReg, 0o755, "#!/bin/sh\n", "")
	add("etc/techo5-release", tar.TypeReg, 0o644, "techo5 rootfs "+version+" built 2026-12-19T00:00Z\n", "")
	add("usr/lib/libbig.so", tar.TypeReg, 0o755, strings.Repeat("a library that does not change ", 2000), "")
	add("usr/local/bin/echod", tar.TypeReg, 0o755, testEchod(version), "")
	add("usr/local/bin/btbridge", tar.TypeLink, 0, "", "usr/local/bin/echod")
	tw.Close()
	zw.Close()
	return b.Bytes()
}

type deltaRig struct {
	root  string
	m     Manifest
	calls func() string
	bad   *bool // the pack is served changed
	free  *int64
}

func binaryOf(url string, b []byte) Binary {
	s := sha256.Sum256(b)
	return Binary{URL: url, SHA256: hex.EncodeToString(s[:]), Size: int64(len(b))}
}

func newDeltaRig(t *testing.T, version string) *deltaRig {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "techo5")
	for _, d := range []string{"slots/a/etc", "slots/b/etc"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(root, ".techo5-store"), nil, 0o644)
	os.WriteFile(filepath.Join(root, "active"), []byte("a\n"), 0o644)
	os.WriteFile(filepath.Join(root, "slots", "a.state"), []byte("good\n"), 0o644)
	os.WriteFile(filepath.Join(root, "slots", "b.state"), []byte("good\n"), 0o644)
	os.WriteFile(filepath.Join(root, "slots", "b", "etc", "techo5-release"), []byte(release40+"\n"), 0o644)
	sf := filepath.Join(dir, "slot")
	os.WriteFile(sf, []byte("a\n"), 0o644)
	mounts := filepath.Join(dir, "mounts")
	os.WriteFile(mounts, []byte("ubi0:userdata /store ubifs rw 0 0\n"), 0o644)
	callLog := filepath.Join(dir, "calls")
	tool := filepath.Join(dir, "slotctl")
	os.WriteFile(tool, []byte("#!/bin/sh\necho \"$@\" >> \""+callLog+"\"\nexit 0\n"), 0o755)

	tb := deltaTar(t, version)
	var pack bytes.Buffer
	made, err := delta.Make(bytes.NewReader(tb), version, rootfsArch(), &pack)
	if err != nil {
		t.Fatal(err)
	}
	idx := delta.Gzip(made.Raw)
	bad := new(bool)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rootfs.tar.gz":
			w.Write(tb)
		case "/files.idx.gz":
			w.Write(idx)
		case "/files.pack":
			p := pack.Bytes()
			if *bad {
				p = bytes.Clone(p)
				p[len(p)-5] ^= 1
			}
			http.ServeContent(w, r, "pack", time.Time{}, bytes.NewReader(p))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	set(t, &storeDir, dir)
	set(t, &rootfsDir, filepath.Join(dir, "rootfs"))
	set(t, &slotFile, sf)
	set(t, &slotctl, tool)
	set(t, &procMounts, mounts)
	set(t, &inPlaceBoard, true)
	set(t, &deltaBoard, true)
	set(t, &slotMargin, int64(1024))
	set(t, &kernel.Default.Dir, filepath.Join(dir, "kernel"))
	set(t, &mountedAt, func(string) bool { return false })
	set(t, &syncAll, func() {})
	free := new(int64)
	*free = 1 << 30
	set(t, &freeAt, func(string) int64 { return *free })

	rootfs := binaryOf(srv.URL+"/rootfs.tar.gz", tb)
	rootfs.Delta = &Delta{Index: binaryOf(srv.URL+"/files.idx.gz", idx), Pack: binaryOf(srv.URL+"/files.pack", pack.Bytes())}
	return &deltaRig{
		root: root,
		m:    Manifest{Version: version, Rootfs: map[string]Binary{rootfsArch(): rootfs}},
		calls: func() string {
			b, _ := os.ReadFile(callLog)
			return strings.TrimSpace(string(b))
		},
		bad:  bad,
		free: free,
	}
}

func TestADeltaUpdateBuildsTheOtherSlotAndSwitches(t *testing.T) {
	rig := newDeltaRig(t, "v1.9.0")
	var phases []string
	if err := installRootfs(t.Context(), rig.m, nil, func(p string) { phases = append(phases, p) }); err != nil {
		t.Fatal(err)
	}
	if got := rig.calls(); got != "-s "+rig.root+" switch b" {
		t.Errorf("slotctl calls %q, want one switch to b", got)
	}
	b := filepath.Join(rig.root, "slots", "b")
	if v := otherSlotIn(rig.root, "a").Version; v != "v1.9.0" {
		t.Errorf("slot b holds %q", v)
	}
	// The state file is slotctl switch's to write: the build never writes one.
	if _, err := os.Stat(filepath.Join(rig.root, "slots", "b.state")); !os.IsNotExist(err) {
		t.Errorf("b.state: %v", err)
	}
	if !rootfsOK(b) {
		t.Error("the built slot is not a rootfs")
	}
	if _, err := os.Stat(filepath.Join(b, delta.SumsFile)); err != nil {
		t.Errorf("no %s: %v", delta.SumsFile, err)
	}
	if !strings.Contains(strings.Join(phases, " "), installStep) {
		t.Errorf("phases %v", phases)
	}
	// No tarball was stored and nothing is left in the download folder.
	if names, _ := os.ReadDir(filepath.Join(rig.root, "incoming")); len(names) != 0 {
		t.Errorf("left in incoming: %v", names)
	}
}

// keptPrevious checks slot b still holds the previous release, good, with nothing the build made left.
func keptPrevious(t *testing.T, root string) {
	t.Helper()
	if st := otherSlotIn(root, "a"); st.State != "good" || st.Version != "v1.6.40" {
		t.Errorf("slot b is now %+v, want the previous release kept", st)
	}
	for _, n := range []string{"b" + nextSuffix, "b" + oldSuffix, "b" + buildingSuffix} {
		if !absent(filepath.Join(root, "slots", n)) {
			t.Errorf("%s left", n)
		}
	}
}

func TestAFailedDeltaKeepsThePreviousReleaseAndFetchesTheTarball(t *testing.T) {
	rig := newDeltaRig(t, "v1.9.0")
	*rig.bad = true
	if err := installRootfs(t.Context(), rig.m, nil, nil); err != nil {
		t.Fatal(err)
	}
	// The fallback is today's path: slotctl install with the tarball.
	if got := rig.calls(); !strings.HasPrefix(got, "install ") || strings.Contains(got, "switch") {
		t.Errorf("slotctl calls %q, want one install and no switch", got)
	}
	// The build was beside slot b, which still holds the previous release (the stand-in slotctl does not
	// unpack), and nothing the build made is left.
	keptPrevious(t, rig.root)
}

// No room for the delta, or an index that cannot be had, leaves the other slot (the rollback) as it was:
// nothing of it is touched before the build is known to be possible.
func TestAFailedDeltaBeforeTheBuildLeavesTheOtherSlotAlone(t *testing.T) {
	untouched := func(t *testing.T, rig *deltaRig) {
		t.Helper()
		if st := otherSlotIn(rig.root, "a"); st.State != "good" || st.Version != "v1.6.40" {
			t.Errorf("slot b is now %+v", st)
		}
		if !absent(filepath.Join(rig.root, "slots", "b"+buildingSuffix)) {
			t.Error("slot b was marked as being built")
		}
	}
	rig := newDeltaRig(t, "v1.9.0")
	*rig.free = 2048
	err := installDelta(t.Context(), rig.m, rootfsArch(), rig.m.Rootfs[rootfsArch()], nil, nil)
	if err == nil || !strings.Contains(err.Error(), "nothing was removed") {
		t.Fatalf("err %v", err)
	}
	untouched(t, rig)

	rig = newDeltaRig(t, "v1.9.0")
	b := rig.m.Rootfs[rootfsArch()]
	d := *b.Delta
	d.Index.URL += ".missing"
	b.Delta = &d
	if err := installDelta(t.Context(), rig.m, rootfsArch(), b, nil, nil); err == nil {
		t.Fatal("built without an index")
	}
	untouched(t, rig)
}

// Running out of room part way through a file stops the build there; what it made goes, and the previous
// release beside it stays.
func TestNoRoomMidFileStopsTheBuild(t *testing.T) {
	rig := newDeltaRig(t, "v1.9.0")
	calls := 0
	set(t, &freeAt, func(string) int64 {
		calls++
		if calls > 3 { // room at the check before the build, none once it is writing
			return 100
		}
		return 1 << 30
	})
	err := installDelta(t.Context(), rig.m, rootfsArch(), rig.m.Rootfs[rootfsArch()], nil, nil)
	if !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("err %v, want ENOSPC", err)
	}
	keptPrevious(t, rig.root)
}

func TestDeltaWhereKeepsThePreviousRelease(t *testing.T) {
	set(t, &slotMargin, int64(8<<20))
	set(t, &deltaSyncEvery, int64(4<<20))
	set(t, &fsRatio, func(string) float64 { return 0.75 })
	plan := &delta.Plan{WriteBytes: 44 << 20, Fetched: 5}
	need := deltaNeed("/x", plan, 0)
	root := t.TempDir()
	slots := filepath.Join(root, "slots")
	b := filepath.Join(slots, "b")
	os.MkdirAll(filepath.Join(b, "etc"), 0o755)
	os.WriteFile(filepath.Join(b, "own"), []byte(testEchod("v1.0.0")+strings.Repeat("words that compress ", 20000)), 0o644)
	os.WriteFile(filepath.Join(b, delta.SumsFile), []byte("a list\n"), 0o644)
	sp := spareSlot{root: root, name: "b", dir: b, size: dirSize(b)}
	est := flashEstimate(b)
	// Fits in free space: built beside the previous release, which is kept.
	if first, err := deltaWhere(need, "/x", plan, 0, sp); err != nil || first {
		t.Errorf("fits: first %v err %v", first, err)
	}
	// No record: credited by the estimate of its own files now.
	if got := spareFreed(sp); got != est {
		t.Errorf("no record: credit %d, want the estimate %d", got, est)
	}
	// A record that took less than the estimate says: its four fifths.
	recordFlash(slots, "b", est/2)
	if got := spareFreed(sp); got != est/2*4/5 {
		t.Errorf("record under the estimate: credit %d, want %d", got, est/2*4/5)
	}
	// A record that took more: never above the estimate of the files that are its own now.
	recordFlash(slots, "b", est*10)
	if got := spareFreed(sp); got != est {
		t.Errorf("record over the estimate: credit %d, want %d", got, est)
	}
	credit := spareFreed(sp)
	if first, err := deltaWhere(need-credit, "/x", plan, 0, sp); err != nil || !first {
		t.Errorf("fits once emptied: first %v err %v", first, err)
	}
	if _, err := deltaWhere(need-credit-1, "/x", plan, 0, sp); err == nil || !strings.Contains(err.Error(), "nothing was removed") {
		t.Errorf("short even once emptied: %v", err)
	}
	if deltaNeed("/x", plan, 16<<20) != need+16<<20 {
		t.Error("the spool is not counted")
	}
}

// A blob is held in memory only up to the cap and with the floor to spare beside it.
func TestBlobsAreHeldInMemoryOnlyWithRoomToSpare(t *testing.T) {
	avail := int64(400 << 20)
	set(t, &memAvailable, func() int64 { return avail })
	if !blobInMemory(16 << 20) {
		t.Error("echod's 16 MB blob with 400 MB available was spooled")
	}
	if blobInMemory(memBlobCap + 1) {
		t.Error("a blob over the cap was held in memory")
	}
	avail = memFloor + 10<<20
	if blobInMemory(16 << 20) {
		t.Error("a 16 MB blob was held with less than the floor beside it")
	}
	avail = -1
	if blobInMemory(1) {
		t.Error("a blob was held in memory with MemAvailable unknown")
	}
	plan := &delta.Plan{Steps: []delta.Step{
		{Entry: delta.Entry{Path: "a", Type: delta.TypeFile, Size: 50, Offset: 0, Length: 30 << 20}, How: delta.Fetch},
		{Entry: delta.Entry{Path: "b", Type: delta.TypeFile, Size: 50, Offset: 30 << 20, Length: 1 << 20}, How: delta.Fetch},
	}}
	avail = 400 << 20
	decided := map[int64]bool{}
	for _, b := range plan.Blobs() {
		decided[b.Offset] = blobInMemory(b.Length)
	}
	if got := spoolNeed(plan, decided); got != 30<<20 {
		t.Errorf("spoolNeed %d, want the 30 MB blob over the cap", got)
	}
}

func TestNoDeltaWhereTheBoardOrManifestHasNone(t *testing.T) {
	rig := newDeltaRig(t, "v1.9.0")
	set(t, &deltaBoard, false)
	if err := installDelta(t.Context(), rig.m, rootfsArch(), rig.m.Rootfs[rootfsArch()], nil, nil); !errors.Is(err, errNoDelta) {
		t.Errorf("err %v", err)
	}
	set(t, &deltaBoard, true)
	b := rig.m.Rootfs[rootfsArch()]
	b.Delta = nil
	if err := installDelta(t.Context(), rig.m, rootfsArch(), b, nil, nil); !errors.Is(err, errNoDelta) {
		t.Errorf("err %v", err)
	}
	// A slot on trial is never emptied for a build.
	os.WriteFile(filepath.Join(rig.root, "slots", "b.state"), []byte("trial 1\n"), 0o644)
	if err := installDelta(t.Context(), rig.m, rootfsArch(), rig.m.Rootfs[rootfsArch()], nil, nil); !errors.Is(err, errNoDelta) {
		t.Errorf("err %v", err)
	}
	if _, err := os.Stat(filepath.Join(rig.root, "slots", "b", "etc", "techo5-release")); err != nil {
		t.Error("a slot on trial was emptied")
	}
}

func TestAnIndexForAnotherReleaseIsRefused(t *testing.T) {
	rig := newDeltaRig(t, "v1.9.0")
	m := rig.m
	m.Version = "v1.9.1"
	if err := installDelta(t.Context(), m, rootfsArch(), m.Rootfs[rootfsArch()], nil, nil); err == nil || !strings.Contains(err.Error(), "is for") {
		t.Errorf("err %v", err)
	}
}

// A rollback to a slot whose shared files changed since it was built is refused before slotctl runs.
func TestRollBackChecksTheSlotsSharedFiles(t *testing.T) {
	ran, reboots := rollbackRig(t, "b", map[string][2]string{"a": {"good", release40}, "b": {"good", release40}}, 0, nil)
	a := filepath.Join(storeDir, "slots", "a")
	os.MkdirAll(filepath.Join(a, "usr/lib"), 0o755)
	os.WriteFile(filepath.Join(a, "usr/lib/x.so"), []byte("one"), 0o644)
	s := sha256.Sum256([]byte("one"))
	ra, _ := os.OpenRoot(a)
	defer ra.Close()
	if err := delta.WriteSums(ra, []delta.Sum{{Path: "usr/lib/x.so", SHA256: hex.EncodeToString(s[:]), Mode: 0o644, UID: os.Getuid(), GID: os.Getgid()}}); err != nil {
		t.Fatal(err)
	}
	list, _ := os.ReadFile(filepath.Join(a, delta.SumsFile))
	os.WriteFile(filepath.Join(a, "usr/lib/x.so"), []byte("two"), 0o644)
	if err := RollBack(nil); err == nil || !strings.Contains(err.Error(), "not the tree it was built as") {
		t.Fatalf("err %v", err)
	}
	if ran() || *reboots != 0 {
		t.Error("slotctl ran or the unit rebooted")
	}
	os.WriteFile(filepath.Join(a, "usr/lib/x.so"), []byte("one"), 0o644)
	// A list emptied, cut short or with its header gone is refused, never read as a shorter list; so is
	// one that cannot be read at all.
	for name, bad := range map[string][]byte{
		"empty":       nil,
		"cut short":   list[:len(list)-20],
		"no header":   list[bytes.IndexByte(list, '\n')+1:],
		"header only": list[:bytes.IndexByte(list, '\n')+1],
	} {
		os.WriteFile(filepath.Join(a, delta.SumsFile), bad, 0o644)
		if err := RollBack(nil); err == nil {
			t.Errorf("%s list: rolled back", name)
		}
	}
	os.Remove(filepath.Join(a, delta.SumsFile))
	os.Mkdir(filepath.Join(a, delta.SumsFile), 0o755) // there, and not a file that can be read
	if err := RollBack(nil); err == nil {
		t.Error("unreadable list: rolled back")
	}
	os.Remove(filepath.Join(a, delta.SumsFile))
	os.WriteFile(filepath.Join(a, delta.SumsFile), list, 0o644)
	if ran() || *reboots != 0 {
		t.Error("slotctl ran or the unit rebooted")
	}
	if err := RollBack(nil); err != nil {
		t.Fatalf("an intact slot: %v", err)
	}
}

// Emptying a slot frees only the files whose every name is in it: files it shares with the other slot
// stay, so they are not counted.
func TestDirSizeCreditsOnlyInodesWhollyInside(t *testing.T) {
	d := t.TempDir()
	a, b := filepath.Join(d, "a"), filepath.Join(d, "b")
	os.Mkdir(a, 0o755)
	os.Mkdir(b, 0o755)
	os.WriteFile(filepath.Join(a, "shared"), make([]byte, 5000), 0o644)
	os.Link(filepath.Join(a, "shared"), filepath.Join(b, "shared"))
	os.WriteFile(filepath.Join(b, "own"), make([]byte, 300), 0o644)
	os.Link(filepath.Join(b, "own"), filepath.Join(b, "own2"))
	os.WriteFile(filepath.Join(b, "plain"), make([]byte, 20), 0o644)
	if got := dirSize(b); got != 320 {
		t.Errorf("dirSize(b) = %d, want 320 (own once, plain, not shared)", got)
	}
	if got := dirSize(d); got != 5320 {
		t.Errorf("dirSize of both = %d, want 5320", got)
	}
}

// An in-place install goes ahead only with the other slot empty: the ramdisk's slot_bytes would count
// files the two slots share as freed.
func TestInPlaceEmptiesTheOtherSlotFirst(t *testing.T) {
	rig := newDeltaRig(t, "v1.9.0")
	flag := filepath.Join(t.TempDir(), "inplace")
	os.WriteFile(flag, nil, 0o644)
	set(t, &inPlaceFlag, flag)
	tar := filepath.Join(rig.root, "incoming", "t.tar.gz")
	os.MkdirAll(filepath.Dir(tar), 0o755)
	os.WriteFile(tar, deltaTar(t, "v1.9.0"), 0o644)
	if err := installInPlace(t.Context(), tar, 1000, nil); err != nil {
		t.Fatal(err)
	}
	if !otherSlotEmpty(rig.root) {
		t.Error("the other slot was not emptied")
	}
	if _, err := os.Stat(filepath.Join(rig.root, "slots", "b.state")); !os.IsNotExist(err) {
		t.Error("b.state left")
	}
	if !strings.Contains(rig.calls(), "inplace") {
		t.Errorf("calls %q", rig.calls())
	}
	// With the other slot on trial it cannot be emptied: nothing is staged.
	os.MkdirAll(filepath.Join(rig.root, "slots", "b", "etc"), 0o755)
	os.WriteFile(filepath.Join(rig.root, "slots", "b", "etc", "x"), nil, 0o644)
	os.WriteFile(filepath.Join(rig.root, "slots", "b.state"), []byte("trial 2\n"), 0o644)
	if err := installInPlace(t.Context(), tar, 1000, nil); err == nil {
		t.Error("staged with the other slot on trial and full")
	}
}

// A running slot installed from a tarball gets a list of the files it shares with the new slot, and a
// rollback to it checks their content, mode and owner.
func TestTheRunningSlotKeepsAListOfWhatItShares(t *testing.T) {
	rig := newDeltaRig(t, "v1.9.0")
	a := filepath.Join(rig.root, "slots", "a")
	os.MkdirAll(filepath.Join(a, "usr/lib"), 0o755)
	lib := filepath.Join(a, "usr/lib/libbig.so")
	os.WriteFile(lib, []byte(strings.Repeat("a library that does not change ", 2000)), 0o755)
	os.Chmod(lib, 0o755)
	if err := installRootfs(t.Context(), rig.m, nil, nil); err != nil {
		t.Fatal(err)
	}
	fa, _ := os.Lstat(lib)
	fb, _ := os.Lstat(filepath.Join(rig.root, "slots", "b", "usr/lib/libbig.so"))
	if !os.SameFile(fa, fb) {
		t.Fatal("the unchanged library was not linked")
	}
	list, err := os.ReadFile(filepath.Join(a, delta.SumsFile))
	if err != nil || !strings.Contains(string(list), " usr/lib/libbig.so\n") {
		t.Fatalf("running slot's list: %q %v", list, err)
	}
	set(t, &storeDir, filepath.Dir(rig.root))
	if err := otherSlotIntact("a"); err != nil {
		t.Errorf("an intact slot: %v", err)
	}
	os.Chmod(lib, 0o700)
	if err := otherSlotIntact("a"); err == nil || !strings.Contains(err.Error(), "mode") {
		t.Errorf("a shared file whose mode changed: %v", err)
	}
}

// A slot a delta build was cut off in is emptied at the next start; anything else is left alone.
func TestAHalfBuiltSlotIsSweptAtStart(t *testing.T) {
	rig := newDeltaRig(t, "v1.9.0")
	b := filepath.Join(rig.root, "slots", "b")
	os.Remove(filepath.Join(rig.root, "slots", "b.state"))
	sweepHalfBuilt()
	if _, err := os.Stat(filepath.Join(b, "etc", "techo5-release")); err != nil {
		t.Fatal("a slot with no building mark was emptied")
	}
	// A build beside a slot with a state file: only the build's directories and mark go.
	os.WriteFile(filepath.Join(rig.root, "slots", "b"+buildingSuffix), []byte("v1.9.0\n"), 0o644)
	os.WriteFile(filepath.Join(rig.root, "slots", "b.state"), []byte("good\n"), 0o644)
	os.MkdirAll(filepath.Join(b+nextSuffix, "usr"), 0o755)
	os.MkdirAll(filepath.Join(b+oldSuffix, "usr"), 0o755)
	sweepHalfBuilt()
	if _, err := os.Stat(filepath.Join(b, "etc", "techo5-release")); err != nil {
		t.Fatal("a slot with a state file was emptied")
	}
	if !absent(b+nextSuffix) || !absent(b+oldSuffix) || !absent(filepath.Join(rig.root, "slots", "b"+buildingSuffix)) {
		t.Error("the build's directories or mark are left")
	}
	// A marked slot without a state file (swapped in before the switch, or emptied for the build) goes.
	os.WriteFile(filepath.Join(rig.root, "slots", "b"+buildingSuffix), []byte("v1.9.0\n"), 0o644)
	os.Remove(filepath.Join(rig.root, "slots", "b.state"))
	sweepHalfBuilt()
	if _, err := os.Stat(b); !os.IsNotExist(err) {
		t.Errorf("the half-built slot is still there: %v", err)
	}
	if !absent(filepath.Join(rig.root, "slots", "b"+buildingSuffix)) {
		t.Error("the building mark is still there")
	}
}

// The build stops with the margin still free, not half of it.
func TestTheBuildStopsWithTheMarginFree(t *testing.T) {
	rig := newDeltaRig(t, "v1.9.0")
	calls := 0
	set(t, &freeAt, func(string) int64 {
		if calls++; calls > 1 {
			return slotMargin - 1 // more than half the margin, less than all of it
		}
		return 1 << 30
	})
	err := installDelta(t.Context(), rig.m, rootfsArch(), rig.m.Rootfs[rootfsArch()], nil, nil)
	if !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("err %v, want ENOSPC", err)
	}
}

// The building mark is gone before slotctl switch runs: a power cut between the two leaves no mark
// beside a slot on trial.
func TestTheBuildingMarkGoesBeforeTheSwitch(t *testing.T) {
	rig := newDeltaRig(t, "v1.9.0")
	seen := filepath.Join(t.TempDir(), "seen")
	tool := filepath.Join(t.TempDir(), "slotctl")
	script := fmt.Sprintf("#!/bin/sh\nif [ -e '%s' ]; then echo mark > '%s'; else echo none > '%s'; fi\n",
		filepath.Join(rig.root, "slots", "b"+buildingSuffix), seen, seen)
	os.WriteFile(tool, []byte(script), 0o755)
	set(t, &slotctl, tool)
	if err := installDelta(t.Context(), rig.m, rootfsArch(), rig.m.Rootfs[rootfsArch()], nil, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(seen); strings.TrimSpace(string(b)) != "none" {
		t.Errorf("at the switch the mark was %q", b)
	}
}

// The running slot's list grows with what a later build links; what it already listed stays as it was.
func TestTheRunningSlotsListIsMerged(t *testing.T) {
	d := t.TempDir()
	os.MkdirAll(filepath.Join(d, "etc"), 0o755)
	r, _ := os.OpenRoot(d)
	defer r.Close()
	h := func(c byte) string { return strings.Repeat(string(c), 64) }
	step := func(path string, c byte) delta.Step {
		return delta.Step{Entry: delta.Entry{Path: path, Type: delta.TypeFile, SHA256: h(c), Mode: 0o755}, How: delta.Link, From: path}
	}
	keepRunningSums(r, "a", &delta.Plan{Steps: []delta.Step{step("usr/lib/x", 'a')}})
	keepRunningSums(r, "a", &delta.Plan{Steps: []delta.Step{step("usr/lib/x", 'b'), step("usr/lib/y", 'c')}})
	sums, found, err := delta.ReadSums(r)
	if !found || err != nil || len(sums) != 2 {
		t.Fatalf("%v %v %+v", found, err, sums)
	}
	if sums[0].Path != "usr/lib/x" || sums[0].SHA256 != h('a') || sums[1].Path != "usr/lib/y" {
		t.Errorf("merged list %+v", sums)
	}
}

// A failed slotctl switch: whatever slotctl wrote is read back. The verified tree is never emptied behind
// it and the tarball path never runs over it.
func TestAFailedSwitchIsReconciledNotFallenBackFrom(t *testing.T) {
	for _, c := range []struct {
		name   string
		script string // what the stand-in slotctl does for "switch b" before it exits 1
		ok     bool   // the switch took
		active string
	}{
		// slotctl wrote the trial state and the active slot, then failed (its sync, or a kill after).
		{"state and active written", `echo "trial 2" > "$S/slots/b.state"; echo b > "$S/active"`, true, "b"},
		// slotctl wrote the trial state and was stopped before the active slot.
		{"state written only", `echo "trial 2" > "$S/slots/b.state"`, false, "a"},
		// slotctl wrote the active slot over a slot with no state (a slot it never marked).
		{"active written only", `echo b > "$S/active"`, false, "a"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rig := newDeltaRig(t, "v1.9.0")
			calls := filepath.Join(t.TempDir(), "calls")
			tool := filepath.Join(t.TempDir(), "slotctl")
			script := fmt.Sprintf(`#!/bin/sh
S=%s
echo "$@" >> %s
case "$*" in
*"switch b") %s; exit 1;;
*"switch a") echo a > "$S/active"; exit 0;;
*install*) exit 0;;
esac
`, rig.root, calls, c.script)
			os.WriteFile(tool, []byte(script), 0o755)
			set(t, &slotctl, tool)
			err := installRootfs(t.Context(), rig.m, nil, nil)
			if c.ok != (err == nil) {
				t.Fatalf("err %v", err)
			}
			if !c.ok && !errors.Is(err, errSwitchFailed) {
				t.Errorf("err %v, want errSwitchFailed", err)
			}
			log, _ := os.ReadFile(calls)
			if strings.Contains(string(log), "install") {
				t.Errorf("the tarball path ran after the switch: %s", log)
			}
			active, _ := os.ReadFile(filepath.Join(rig.root, "active"))
			if strings.TrimSpace(string(active)) != c.active {
				t.Errorf("active %q, want %s", active, c.active)
			}
			// The verified tree stays whole either way.
			if !rootfsOK(filepath.Join(rig.root, "slots", "b")) {
				t.Error("the verified tree was removed")
			}
			st, _ := slotState(rig.root, "b")
			if c.ok && st != "trial 2" || !c.ok && st != "none" {
				t.Errorf("slot b state %q", st)
			}
		})
	}
}

// An offer kept from an earlier check that has expired since is not installed.
func TestAnExpiredOfferKeptFromBeforeIsNotInstalled(t *testing.T) {
	set(t, &clockSet, func() bool { return true })
	set(t, &now, func() time.Time { return time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) })
	m := Manifest{Version: "v99.0.0", Expires: time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC),
		Binaries: map[string]Binary{arch: {URL: "http://127.0.0.1:1/never", SHA256: strings.Repeat("a", 64), Size: 1}}}
	if err := Install(t.Context(), m, nil, nil); !errors.Is(err, ErrExpired) {
		t.Fatalf("err %v, want ErrExpired", err)
	}
}

// Without the running slot's list of what it shares, nothing is shared: the delta is not built and the
// other slot is left as it was.
func TestNoListForTheRunningSlotNoDelta(t *testing.T) {
	rig := newDeltaRig(t, "v1.9.0")
	a := filepath.Join(rig.root, "slots", "a")
	os.MkdirAll(filepath.Join(a, "usr/lib"), 0o755)
	lib := filepath.Join(a, "usr/lib/libbig.so")
	os.WriteFile(lib, []byte(strings.Repeat("a library that does not change ", 2000)), 0o755)
	os.Chmod(lib, 0o755)
	os.Chmod(filepath.Join(a, "etc"), 0o555)
	t.Cleanup(func() { os.Chmod(filepath.Join(a, "etc"), 0o755) })
	err := installDelta(t.Context(), rig.m, rootfsArch(), rig.m.Rootfs[rootfsArch()], nil, nil)
	if err == nil || !strings.Contains(err.Error(), "nothing is shared") {
		t.Fatalf("err %v", err)
	}
	if st := otherSlotIn(rig.root, "a"); st.State != "good" || st.Version != "v1.6.40" {
		t.Errorf("slot b is now %+v", st)
	}
}

// Before a fetched file is written the room for all of it is asked for, so a file larger than what is
// left stops the build before it starts rather than eating the margin.
func TestRoomIsAskedForBeforeEachFile(t *testing.T) {
	rig := newDeltaRig(t, "v1.9.0")
	set(t, &fsRatio, func(string) float64 { return 1 })
	calls := 0
	set(t, &freeAt, func(string) int64 {
		if calls++; calls > 1 {
			return slotMargin + 10<<10 // above the margin, below the 62 KB library
		}
		return 1 << 30
	})
	err := installDelta(t.Context(), rig.m, rootfsArch(), rig.m.Rootfs[rootfsArch()], nil, nil)
	if !errors.Is(err, syscall.ENOSPC) || !strings.Contains(err.Error(), "next file needs") {
		t.Fatalf("err %v", err)
	}
}

// The running slot's list is evidence for a rollback: one that is there and cannot be read is kept as it
// is and stops the delta, never replaced by a list of what this build links.
func TestAnUnreadableRunningListIsKeptAndStopsTheDelta(t *testing.T) {
	rig := newDeltaRig(t, "v1.9.0")
	set(t, &storeDir, filepath.Dir(rig.root))
	a := filepath.Join(rig.root, "slots", "a")
	os.MkdirAll(filepath.Join(a, "bin"), 0o755)
	other := filepath.Join(a, "bin/other")
	os.WriteFile(other, []byte("original"), 0o755)
	os.Chmod(other, 0o755)
	ra, _ := os.OpenRoot(a)
	defer ra.Close()
	s := sha256.Sum256([]byte("original"))
	if err := delta.WriteSums(ra, []delta.Sum{{Path: "bin/other", SHA256: hex.EncodeToString(s[:]), Mode: 0o755, UID: os.Getuid(), GID: os.Getgid()}}); err != nil {
		t.Fatal(err)
	}
	if err := otherSlotIntact("a"); err != nil {
		t.Fatalf("intact: %v", err)
	}
	os.WriteFile(other, []byte("changed!"), 0o755)
	if err := otherSlotIntact("a"); err == nil {
		t.Fatal("a changed file passed")
	}
	list := filepath.Join(a, delta.SumsFile)
	os.Truncate(list, 40)
	cut, _ := os.ReadFile(list)
	if err := otherSlotIntact("a"); err == nil {
		t.Fatal("a cut list passed")
	}
	os.WriteFile(filepath.Join(a, "bin/busybox"), []byte("busybox"), 0o755)
	os.Chmod(filepath.Join(a, "bin/busybox"), 0o755)
	err := installDelta(t.Context(), rig.m, rootfsArch(), rig.m.Rootfs[rootfsArch()], nil, nil)
	if err == nil || !strings.Contains(err.Error(), "cannot be read") {
		t.Fatalf("err %v", err)
	}
	if now, _ := os.ReadFile(list); !bytes.Equal(now, cut) {
		t.Errorf("the unreadable list was replaced: %q", now)
	}
	if err := otherSlotIntact("a"); err == nil {
		t.Error("a rollback to the slot with a changed file passes after the delta")
	}
	if st := otherSlotIn(rig.root, "a"); st.State != "good" || st.Version != "v1.6.40" {
		t.Errorf("slot b is now %+v", st)
	}
}

// Anything at the list's name that is not a regular file, and a list of no files, are refused for a
// rollback rather than read as no list.
func TestARollBackListMustBeARealOne(t *testing.T) {
	ran, reboots := rollbackRig(t, "b", map[string][2]string{"a": {"good", release40}, "b": {"good", release40}}, 0, nil)
	a := filepath.Join(storeDir, "slots", "a")
	list := filepath.Join(a, delta.SumsFile)
	os.Symlink("nowhere", list)
	if err := RollBack(nil); err == nil {
		t.Error("a dangling symlink for the list: rolled back")
	}
	os.Remove(list)
	empty := sha256.Sum256(nil)
	os.WriteFile(list, []byte(fmt.Sprintf("# techo5-files 1 0 %s\n", hex.EncodeToString(empty[:]))), 0o644)
	if err := RollBack(nil); err == nil {
		t.Error("a list of no files: rolled back")
	}
	ra, _ := os.OpenRoot(a)
	defer ra.Close()
	if err := delta.WriteSums(ra, nil); err == nil {
		t.Error("a list of no files was written")
	}
	if ran() || *reboots != 0 {
		t.Error("slotctl ran or the unit rebooted")
	}
}

func sweepRigWithNext(t *testing.T) (*deltaRig, string) {
	rig := newDeltaRig(t, "v1.9.0")
	next := filepath.Join(rig.root, "slots", "b"+nextSuffix)
	os.MkdirAll(filepath.Join(next, "usr"), 0o755)
	return rig, next
}

// The start-up sweep leaves the store alone while the 6.18 gate is up.
func TestSweepSkipsWhileGateUp(t *testing.T) {
	rig, next := sweepRigWithNext(t)
	writeGate(t, storeRoot())
	sweepHalfBuilt()
	if absent(next) {
		t.Fatal("the sweep deleted slots/b.next with the gate up")
	}
	_ = rig
}

// The start-up sweep returns promptly and deletes nothing while another process holds the lock.
func TestSweepSkipsWhileLockHeld(t *testing.T) {
	_, next := sweepRigWithNext(t)
	old := sweepLockWait
	sweepLockWait = 100 * time.Millisecond
	defer func() { sweepLockWait = old }()
	other, err := os.OpenFile(filepath.Join(storeRoot(), lockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	syscall.Flock(int(other.Fd()), syscall.LOCK_EX)
	start := time.Now()
	sweepHalfBuilt()
	if time.Since(start) > 3*time.Second {
		t.Error("the sweep did not return promptly")
	}
	if absent(next) {
		t.Fatal("the sweep deleted slots/b.next while the lock was held")
	}
	syscall.Flock(int(other.Fd()), syscall.LOCK_UN)
	sweepHalfBuilt()
	if !absent(next) {
		t.Error("the sweep did not run once the lock was free")
	}
}

// On a flat (non-Dot) read-only store the sweep still runs as before and creates nothing.
func TestSweepOnReadOnlyFlatStoreRuns(t *testing.T) {
	rig := newDeltaRig(t, "v1.9.0")
	flat := storeDir
	ents, _ := os.ReadDir(rig.root)
	for _, e := range ents {
		os.Rename(filepath.Join(rig.root, e.Name()), filepath.Join(flat, e.Name()))
	}
	next := filepath.Join(flat, "slots", "b"+nextSuffix)
	os.MkdirAll(filepath.Join(next, "usr"), 0o755)
	os.Chmod(flat, 0o555)
	defer os.Chmod(flat, 0o755)
	sweepHalfBuilt()
	if !absent(next) {
		t.Error("the sweep did not run on the flat store")
	}
	if _, err := os.Lstat(filepath.Join(flat, lockName)); err == nil {
		t.Error("a lock file was created")
	}
}

// The Dot 5 of techo5-dot#167: Fire OS kept, one slot filled, Amazon's wake engine in the store, 55288 KiB
// free. The delta from v1.0.112 to v1.0.113 writes 57.1 MB, about 29 MB of flash, and has to go through; so
// does the one after it, once the other slot, now a delta's, is emptied.
func TestDeltaFitsBesideOneSlot(t *testing.T) {
	set(t, &fsRatio, func(string) float64 { return ubifsRatio })
	plan := &delta.Plan{WriteBytes: 57_097_664, Fetched: 11, Linked: 1116}
	const free = 55288 << 10
	if first, err := deltaWhere(free, "/x", plan, 0, spareSlot{name: "b", missing: true}); err != nil || first {
		t.Fatalf("beside the running slot: empty first %v, %v", first, err)
	}
	const took = 29_000_000
	set(t, &flashEstimate, func(string) int64 { return took * 4 / 5 })
	sp := spareSlot{root: t.TempDir(), name: "b", dir: t.TempDir(), size: 57_097_664}
	if first, err := deltaWhere(free-took, "/x", plan, 0, sp); err != nil || !first {
		t.Fatalf("the next one: empty first %v, %v", first, err)
	}
	// Room for the flash it really takes, but not for the margins: refused, and nothing is removed.
	if _, err := deltaWhere(took, "/x", plan, 0, spareSlot{name: "b", missing: true}); err == nil {
		t.Fatal("a delta without its margins was let through")
	}
}
