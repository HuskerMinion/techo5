//go:build linux

package delta

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// release is one release's index and pack, served the way GitHub serves an asset: one range per request.
type release struct {
	x    *Index
	pack []byte
	url  string
	hits *atomic.Int32
}

func publish(t *testing.T, version string, h func(http.ResponseWriter, *http.Request, []byte) bool) *release {
	t.Helper()
	m, pack := makeAll(t, tarball(t, rootfs(version)), version)
	x, err := Parse(m.Raw)
	if err != nil {
		t.Fatal(err)
	}
	r := &release{x: x, pack: pack, hits: new(atomic.Int32)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.hits.Add(1)
		if h != nil && h(w, req, pack) {
			return
		}
		http.ServeContent(w, req, "pack", time.Time{}, bytes.NewReader(pack))
	}))
	t.Cleanup(srv.Close)
	r.url = srv.URL + "/pack"
	return r
}

// store is a slots directory with an empty running slot a and target b.
func newStore(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	for _, s := range []string{"a", "b"} {
		if err := os.Mkdir(filepath.Join(d, s), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

type buildOpts struct {
	create func(*os.Root, string) (File, error)
	tries  int
	link   bool
	memory func(int64) bool
}

// build makes slot target from r beside slot run, as the daemon does, and verifies it.
func build(t *testing.T, slots, run, target string, r *release, o buildOpts) (*Plan, error) {
	t.Helper()
	sr, err := os.OpenRoot(slots)
	if err != nil {
		t.Fatal(err)
	}
	defer sr.Close()
	rr, _ := sr.OpenRoot(run)
	defer rr.Close()
	tr, _ := sr.OpenRoot(target)
	defer tr.Close()
	ctx := context.Background()
	plan, err := MakePlan(ctx, r.x, rr, PlanOptions{Link: o.link})
	if err != nil {
		return nil, err
	}
	b := &Builder{Index: r.x, Plan: plan, Target: tr, Slots: sr, Run: rr, RunName: run, TargetName: target, MemBlob: 1 << 10}
	if o.create != nil {
		b.Create = func(name string) (File, error) { return o.create(tr, name) }
	}
	if o.memory != nil {
		b.InMemory = func(s Step) bool { return o.memory(s.Length) }
	}
	if err := b.Prepare(ctx); err != nil {
		return plan, err
	}
	f := &Fetcher{Client: http.DefaultClient, URL: r.url, Size: int64(len(r.pack)), Tries: o.tries, Backoff: time.Millisecond}
	if err := f.Fetch(ctx, plan.Blobs(), b.Blob); err != nil {
		return plan, err
	}
	if err := b.Finish(ctx); err != nil {
		return plan, err
	}
	return plan, VerifyTree(ctx, tr, r.x)
}

func same(t *testing.T, a, b string) bool {
	t.Helper()
	fa, err1 := os.Lstat(a)
	fb, err2 := os.Lstat(b)
	return err1 == nil && err2 == nil && os.SameFile(fa, fb)
}

func TestAFirstBuildFetchesEverythingAndADeltaOnlyWhatChanged(t *testing.T) {
	slots := newStore(t)
	// Slot a from nothing: every blob is fetched.
	v1 := publish(t, "v1.0.1", nil)
	plan, err := build(t, slots, "b", "a", v1, buildOpts{link: true})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Linked != 0 || plan.Copied != 1 /* the empty file */ {
		t.Fatalf("first build: %+v", plan)
	}

	// Slot b from v1.0.2 beside slot a: echod and the release stamp change, everything else is local.
	v2 := publish(t, "v1.0.2", nil)
	plan, err = build(t, slots, "a", "b", v2, buildOpts{link: true})
	if err != nil {
		t.Fatal(err)
	}
	var fetched []string
	for _, s := range plan.Steps {
		if s.How == Fetch {
			fetched = append(fetched, s.Path)
		}
	}
	if strings.Join(fetched, " ") != "etc/techo5-release usr/local/bin/echod" {
		t.Errorf("fetched %v", fetched)
	}
	if plan.FetchBytes >= int64(len(v2.pack))/4 {
		t.Errorf("fetched %d of a %d-byte pack", plan.FetchBytes, len(v2.pack))
	}
	a, b := filepath.Join(slots, "a"), filepath.Join(slots, "b")
	// Unchanged files under /usr, /lib, /bin, /sbin share the running slot's inode; /etc never does.
	for _, p := range []string{"usr/lib/libbig.so", "usr/lib/setuid", "bin/busybox.static"} {
		if !same(t, filepath.Join(a, p), filepath.Join(b, p)) {
			t.Errorf("%s is not linked to the running slot", p)
		}
	}
	for _, p := range []string{"etc/passwd", "etc/inittab", "etc/techo5/boot.sh"} {
		if same(t, filepath.Join(a, p), filepath.Join(b, p)) {
			t.Errorf("%s shares the running slot's inode", p)
		}
	}
	// The tree's own hard link is its own: btbridge is the new echod, not the old one.
	if !same(t, filepath.Join(b, "usr/local/bin/btbridge"), filepath.Join(b, "usr/local/bin/echod")) ||
		same(t, filepath.Join(b, "usr/local/bin/echod"), filepath.Join(a, "usr/local/bin/echod")) {
		t.Error("btbridge is not the new echod")
	}
	if l, _ := os.Readlink(filepath.Join(b, "sbin/init")); l != "/bin/busybox" {
		t.Errorf("sbin/init -> %q", l)
	}
	if fi, _ := os.Stat(filepath.Join(b, "usr/lib/setuid")); fi.Mode()&os.ModeSetuid == 0 {
		t.Error("setuid bit lost")
	}
	if fi, _ := os.Stat(filepath.Join(b, "tmp")); fi.Mode().Perm() != 0o755 {
		t.Errorf("tmp mode %v", fi.Mode())
	}
	// No temporary file is left.
	filepath.Walk(b, func(p string, _ os.FileInfo, _ error) error {
		if strings.Contains(p, tmpMark) {
			t.Errorf("left %s", p)
		}
		return nil
	})
}

func TestTheRunningSlotDecidesWhatIsFetched(t *testing.T) {
	slots := newStore(t)
	v1 := publish(t, "v1.0.1", nil)
	if _, err := build(t, slots, "b", "a", v1, buildOpts{link: true}); err != nil {
		t.Fatal(err)
	}
	a := filepath.Join(slots, "a")
	// A file changed on the unit is fetched, not linked; a file whose mode differs is copied, never
	// linked (a link would change the running slot's mode too); a file moved keeps being found by size.
	os.WriteFile(filepath.Join(a, "bin/busybox.static"), []byte("BUSYBOX"), 0o755)
	os.Chmod(filepath.Join(a, "usr/lib/setuid"), 0o755)
	os.Rename(filepath.Join(a, "usr/lib/libsame.so"), filepath.Join(a, "usr/lib/moved.so"))
	// A file in /etc with the content of a /usr file is copied, not linked.
	big, _ := os.ReadFile(filepath.Join(a, "usr/lib/libbig.so"))
	os.Remove(filepath.Join(a, "usr/lib/libbig.so"))
	os.WriteFile(filepath.Join(a, "etc/libbig.copy"), big, 0o755)

	sr, _ := os.OpenRoot(slots)
	defer sr.Close()
	rr, _ := sr.OpenRoot("a")
	defer rr.Close()
	plan, err := MakePlan(context.Background(), v1.x, rr, PlanOptions{Link: true})
	if err != nil {
		t.Fatal(err)
	}
	how := map[string]Step{}
	for _, s := range plan.Steps {
		how[s.Path] = s
	}
	want := map[string][2]any{
		"bin/busybox.static":  {Fetch, ""},
		"usr/lib/setuid":      {Copy, "usr/lib/setuid"},
		"usr/lib/libsame.so":  {Link, "usr/lib/moved.so"},
		"usr/lib/libbig.so":   {Link, "usr/lib/moved.so"},
		"etc/passwd":          {Copy, "etc/passwd"},
		"usr/local/bin/echod": {Link, "usr/local/bin/echod"},
	}
	for p, w := range want {
		if s := how[p]; s.How != w[0] || s.From != w[1] {
			t.Errorf("%s: how %d from %q, want %v", p, s.How, s.From, w)
		}
	}
	// Without links (slots on two filesystems) everything found is copied.
	plan, _ = MakePlan(context.Background(), v1.x, rr, PlanOptions{})
	if plan.Linked != 0 {
		t.Errorf("%d links with linking off", plan.Linked)
	}
}

func TestAPackThatIsNotTheIndexsIsRefusedBeforeDecompressing(t *testing.T) {
	slots := newStore(t)
	v1 := publish(t, "v1.0.1", func(w http.ResponseWriter, r *http.Request, pack []byte) bool {
		bad := bytes.Clone(pack)
		for i := range bad {
			bad[i] ^= 0x5a
		}
		http.ServeContent(w, r, "pack", time.Time{}, bytes.NewReader(bad))
		return true
	})
	_, err := build(t, slots, "b", "a", v1, buildOpts{tries: 3})
	if !errors.Is(err, ErrMismatch) {
		t.Fatalf("err %v, want a mismatch", err)
	}
	if n := v1.hits.Load(); n != 1 {
		t.Errorf("%d requests: a mismatch is not fetched again", n)
	}
}

func TestAServerThatWillNotSendRangesIsRefused(t *testing.T) {
	slots := newStore(t)
	v1 := publish(t, "v1.0.1", func(w http.ResponseWriter, _ *http.Request, pack []byte) bool {
		w.Write(pack) // 200, the whole pack
		return true
	})
	if _, err := build(t, slots, "b", "a", v1, buildOpts{}); !errors.Is(err, ErrNoRanges) {
		t.Fatalf("err %v, want ErrNoRanges", err)
	}
}

func TestACutDownloadCarriesOnFromTheNextBlob(t *testing.T) {
	slots := newStore(t)
	var n atomic.Int32
	v1 := publish(t, "v1.0.1", func(w http.ResponseWriter, r *http.Request, pack []byte) bool {
		if n.Add(1) != 1 {
			return false
		}
		// The first request: the headers of a whole answer, then a third of it, then the connection goes.
		rw := httptest.NewRecorder()
		http.ServeContent(rw, r, "pack", time.Time{}, bytes.NewReader(pack))
		for k, v := range rw.Header() {
			w.Header()[k] = v
		}
		w.WriteHeader(rw.Code)
		body := rw.Body.Bytes()
		w.Write(body[:len(body)/3])
		panic(http.ErrAbortHandler)
	})
	if _, err := build(t, slots, "b", "a", v1, buildOpts{tries: 3}); err != nil {
		t.Fatal(err)
	}
	if v1.hits.Load() < 2 {
		t.Error("the cut request was not followed by another")
	}
}

func TestAnExpiredAddressIsAskedForAgain(t *testing.T) {
	slots := newStore(t)
	var signed, expired atomic.Bool
	mux := http.NewServeMux()
	var pack []byte
	mux.HandleFunc("/release", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/signed", http.StatusFound)
	})
	mux.HandleFunc("/signed", func(w http.ResponseWriter, r *http.Request) {
		if signed.Load() && !expired.Swap(true) {
			http.Error(w, "expired", http.StatusForbidden)
			return
		}
		signed.Store(true)
		http.ServeContent(w, r, "pack", time.Time{}, bytes.NewReader(pack))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	v1 := publish(t, "v1.0.1", nil)
	pack = v1.pack
	v1.url = srv.URL + "/release"
	// Two blobs far apart so they are two requests: the second meets the 403 and goes back to /release.
	sr, _ := os.OpenRoot(slots)
	defer sr.Close()
	tr, _ := sr.OpenRoot("a")
	rr, _ := sr.OpenRoot("b")
	plan, _ := MakePlan(context.Background(), v1.x, rr, PlanOptions{})
	b := &Builder{Index: v1.x, Plan: plan, Target: tr, Slots: sr, Run: rr, RunName: "b", TargetName: "a"}
	if err := b.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	f := &Fetcher{Client: http.DefaultClient, URL: v1.url, Size: int64(len(pack)), MergeGap: -1, Backoff: time.Millisecond} // every blob its own request
	if err := f.Fetch(context.Background(), plan.Blobs(), b.Blob); err != nil {
		t.Fatal(err)
	}
	if !expired.Load() {
		t.Fatal("the signed address never expired in the test")
	}
	if err := b.Finish(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := VerifyTree(context.Background(), tr, v1.x); err != nil {
		t.Fatal(err)
	}
}

// full is a file on a filesystem that runs out of room after budget bytes in all.
type full struct {
	f      *os.File
	budget *int64
}

func (w full) Write(p []byte) (int, error) {
	if int64(len(p)) > *w.budget {
		n, _ := w.f.Write(p[:*w.budget])
		*w.budget = 0
		return n, syscall.ENOSPC
	}
	*w.budget -= int64(len(p))
	return w.f.Write(p)
}
func (w full) Sync() error  { return w.f.Sync() }
func (w full) Close() error { return w.f.Close() }

func TestNoRoomMidBuildStopsAtOnce(t *testing.T) {
	slots := newStore(t)
	v1 := publish(t, "v1.0.1", nil)
	budget := int64(50_000)
	_, err := build(t, slots, "b", "a", v1, buildOpts{tries: 3, create: func(r *os.Root, name string) (File, error) {
		f, err := r.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, err
		}
		return full{f, &budget}, nil
	}})
	if !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("err %v, want ENOSPC", err)
	}
	var local errLocal
	if !errors.As(err, &local) {
		t.Errorf("ENOSPC is not the unit's own failure: %v", err)
	}
	if n := v1.hits.Load(); n > 2 {
		t.Errorf("%d requests after the store was full", n)
	}
}

func TestTheBuilderStaysInTheSlot(t *testing.T) {
	slots := newStore(t)
	outside := t.TempDir()
	// A target that already has a symlink where the index has a directory: the build fails, and nothing
	// is written through it.
	os.Symlink(outside, filepath.Join(slots, "a", "usr"))
	v1 := publish(t, "v1.0.1", nil)
	if _, err := build(t, slots, "b", "a", v1, buildOpts{}); err == nil {
		t.Fatal("built over a planted symlink")
	}
	if names, _ := os.ReadDir(outside); len(names) != 0 {
		t.Errorf("wrote outside the slot: %v", names)
	}
	// A root on the target refuses names that leave it, whatever the index said.
	tr, _ := os.OpenRoot(filepath.Join(slots, "b"))
	defer tr.Close()
	for _, p := range []string{"../a/x", "/etc/x"} {
		if f, err := tr.OpenFile(p, os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			f.Close()
			t.Errorf("%s opened", p)
		}
	}
	os.Symlink("../../", filepath.Join(slots, "b", "up"))
	if f, err := tr.OpenFile("up/escaped", os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		f.Close()
		t.Error("wrote through a symlink out of the slot")
	}
}

func TestVerifyTreeFindsAnyDifference(t *testing.T) {
	slots := newStore(t)
	v1 := publish(t, "v1.0.1", nil)
	if _, err := build(t, slots, "b", "a", v1, buildOpts{}); err != nil {
		t.Fatal(err)
	}
	a := filepath.Join(slots, "a")
	check := func(name string, change, undo func()) {
		t.Helper()
		change()
		tr, _ := os.OpenRoot(a)
		defer tr.Close()
		if err := VerifyTree(context.Background(), tr, v1.x); err == nil {
			t.Errorf("%s: verified", name)
		}
		undo()
		if err := VerifyTree(context.Background(), tr, v1.x); err != nil {
			t.Fatalf("%s undone: %v", name, err)
		}
	}
	p := filepath.Join(a, "etc/passwd")
	orig, _ := os.ReadFile(p)
	check("content", func() { os.WriteFile(p, []byte("root:x:0:0::/root:/bin/s!\n"), 0o644) }, func() { os.WriteFile(p, orig, 0o644) })
	check("extra file", func() { os.WriteFile(filepath.Join(a, "etc/extra"), nil, 0o644) }, func() { os.Remove(filepath.Join(a, "etc/extra")) })
	check("mode", func() { os.Chmod(p, 0o666) }, func() { os.Chmod(p, 0o644) })
	init := filepath.Join(a, "sbin/init")
	check("symlink", func() { os.Remove(init); os.Symlink("/bin/sh", init) }, func() { os.Remove(init); os.Symlink("/bin/busybox", init) })
	bt := filepath.Join(a, "usr/local/bin/btbridge")
	echod, _ := os.ReadFile(filepath.Join(a, "usr/local/bin/echod"))
	check("hard link", func() { os.Remove(bt); os.WriteFile(bt, echod, 0o755) }, func() { os.Remove(bt); os.Link(filepath.Join(a, "usr/local/bin/echod"), bt) })
	check("missing", func() { os.Remove(filepath.Join(a, "etc/empty")) }, func() { os.WriteFile(filepath.Join(a, "etc/empty"), nil, 0o600) })
}

func TestSumsCatchASharedFileChangedLater(t *testing.T) {
	slots := newStore(t)
	v1 := publish(t, "v1.0.1", nil)
	if _, err := build(t, slots, "b", "a", v1, buildOpts{}); err != nil {
		t.Fatal(err)
	}
	tr, _ := os.OpenRoot(filepath.Join(slots, "a"))
	defer tr.Close()
	if found, err := CheckSums(context.Background(), tr); found || err != nil {
		t.Fatalf("no list yet: found %v err %v", found, err)
	}
	if err := WriteSums(tr, SumsOf(v1.x)); err != nil {
		t.Fatal(err)
	}
	if found, err := CheckSums(context.Background(), tr); !found || err != nil {
		t.Fatalf("found %v err %v", found, err)
	}
	list, _ := os.ReadFile(filepath.Join(slots, "a", SumsFile))
	if strings.Contains(string(list), "etc/") || !strings.Contains(string(list), "usr/lib/libbig.so") {
		t.Errorf("the list is not the shared files:\n%s", list)
	}
	// Something wrote into a shared file in place: a rollback to this slot must be refused.
	f, _ := os.OpenFile(filepath.Join(slots, "a", "usr/lib/libbig.so"), os.O_WRONLY, 0)
	f.WriteAt([]byte("X"), 10)
	f.Close()
	if _, err := CheckSums(context.Background(), tr); err == nil {
		t.Error("a changed shared file passed")
	}
}

// A store running out of room is seen inside a large file, not only after it: the build stops there and
// leaves no temporary file.
func TestRoomIsCheckedWhileAFileIsWritten(t *testing.T) {
	slots := newStore(t)
	v1 := publish(t, "v1.0.1", nil)
	sr, _ := os.OpenRoot(slots)
	defer sr.Close()
	tr, _ := sr.OpenRoot("a")
	rr, _ := sr.OpenRoot("b")
	plan, _ := MakePlan(context.Background(), v1.x, rr, PlanOptions{})
	full := errors.New("no room")
	calls := 0
	b := &Builder{Index: v1.x, Plan: plan, Target: tr, Slots: sr, Run: rr, RunName: "b", TargetName: "a",
		RoomEvery: 16 << 10, Room: func() error {
			if calls++; calls >= 3 {
				return full
			}
			return nil
		}}
	if err := b.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	f := &Fetcher{Client: http.DefaultClient, URL: v1.url, Size: int64(len(v1.pack)), Backoff: time.Millisecond}
	err := f.Fetch(context.Background(), plan.Blobs(), b.Blob)
	if !errors.Is(err, full) {
		t.Fatalf("err %v", err)
	}
	if n := v1.hits.Load(); n != 1 {
		t.Errorf("%d requests: no room is not retried", n)
	}
	filepath.Walk(filepath.Join(slots, "a"), func(p string, _ os.FileInfo, _ error) error {
		if strings.Contains(p, tmpMark) {
			t.Errorf("left %s", p)
		}
		return nil
	})
}

// A blob that may not be held in memory is spooled into the slot, and the spool is gone afterwards.
func TestABlobOverTheMemoryLimitIsSpooled(t *testing.T) {
	slots := newStore(t)
	v1 := publish(t, "v1.0.1", nil)
	var spooled []string
	_, err := build(t, slots, "b", "a", v1, buildOpts{memory: func(int64) bool { return false }, create: func(r *os.Root, name string) (File, error) {
		if strings.HasSuffix(name, spoolSuffix) {
			spooled = append(spooled, name)
		}
		return r.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(spooled) == 0 {
		t.Error("nothing was spooled with memory refused")
	}
}

// Linking is held to what can never let a write through one slot reach the other.
func TestOnlySafeInodesAreShared(t *testing.T) {
	slots := newStore(t)
	v1 := publish(t, "v1.0.1", nil)
	if _, err := build(t, slots, "b", "a", v1, buildOpts{link: true}); err != nil {
		t.Fatal(err)
	}
	a := filepath.Join(slots, "a")
	sr, _ := os.OpenRoot(slots)
	defer sr.Close()
	rr, _ := sr.OpenRoot("a")
	defer rr.Close()
	how := func(x *Index, spare *os.Root) map[string]Step {
		plan, err := MakePlan(context.Background(), x, rr, PlanOptions{Link: true, Spare: spare})
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]Step{}
		for _, s := range plan.Steps {
			m[s.Path] = s
		}
		return m
	}
	// A running file with a second name under /etc is copied: a write through /etc would reach the new slot.
	os.Link(filepath.Join(a, "usr/lib/setuid"), filepath.Join(a, "etc/setuid-too"))
	if s := how(v1.x, nil)["usr/lib/setuid"]; s.How != Copy {
		t.Errorf("a running file also named under /etc: how %d", s.How)
	}
	os.Remove(filepath.Join(a, "etc/setuid-too"))
	// A running file with a name in the spare slot (an earlier delta update) may still be linked: that name
	// goes before the build. One with a name anywhere else may not.
	os.MkdirAll(filepath.Join(slots, "b", "usr/lib"), 0o755)
	os.Link(filepath.Join(a, "usr/lib/setuid"), filepath.Join(slots, "b", "usr/lib/setuid"))
	spare, _ := sr.OpenRoot("b")
	defer spare.Close()
	if s := how(v1.x, spare)["usr/lib/setuid"]; s.How != Link {
		t.Errorf("a running file shared with the spare slot: how %d", s.How)
	}
	if s := how(v1.x, nil)["usr/lib/setuid"]; s.How != Copy {
		t.Errorf("a running file with a name outside both slots: how %d", s.How)
	}
	os.Remove(filepath.Join(slots, "b", "usr/lib/setuid"))
	// An index whose file has a second name under /etc never links that file.
	edited := *v1.x
	edited.Entries = append([]Entry{}, v1.x.Entries...)
	edited.Entries = append(edited.Entries, Entry{Path: "etc/shared", Type: TypeHardlink, Link: "usr/lib/libbig.so"})
	sort.Slice(edited.Entries, func(i, j int) bool { return edited.Entries[i].Path < edited.Entries[j].Path })
	if s := how(&edited, nil)["usr/lib/libbig.so"]; s.How != Copy {
		t.Errorf("a file the index also names under /etc: how %d", s.How)
	}
	if s := how(v1.x, nil)["usr/lib/libbig.so"]; s.How != Link {
		t.Errorf("the same file without the /etc name: how %d", s.How)
	}
}

// The fixture of a running file that also has a name under /etc: it is copied, so a write through that
// /etc name never reaches the new slot.
func TestAWriteThroughARunningAliasNeverReachesTheNewSlot(t *testing.T) {
	slots := newStore(t)
	v1 := publish(t, "v1.0.1", nil)
	if _, err := build(t, slots, "b", "a", v1, buildOpts{link: true}); err != nil {
		t.Fatal(err)
	}
	a, b := filepath.Join(slots, "a"), filepath.Join(slots, "b")
	os.Link(filepath.Join(a, "bin/busybox.static"), filepath.Join(a, "etc/mutable"))
	os.RemoveAll(b)
	os.Mkdir(b, 0o755)
	if _, err := build(t, slots, "a", "b", v1, buildOpts{link: true}); err != nil {
		t.Fatal(err)
	}
	if same(t, filepath.Join(a, "bin/busybox.static"), filepath.Join(b, "bin/busybox.static")) {
		t.Fatal("a file with a running /etc alias was linked")
	}
	f, _ := os.OpenFile(filepath.Join(a, "etc/mutable"), os.O_WRONLY, 0)
	f.WriteAt([]byte("X"), 0)
	f.Close()
	if got, _ := os.ReadFile(filepath.Join(b, "bin/busybox.static")); string(got) != "busybox" {
		t.Errorf("the new slot's busybox reads %q after a write through the running alias", got)
	}
}

// Before a fetched file the builder asks for room for it and, when its blob is spooled, for the blob too.
func TestRoomIsAskedForWithTheSpool(t *testing.T) {
	slots := newStore(t)
	v1 := publish(t, "v1.0.1", nil)
	sr, _ := os.OpenRoot(slots)
	defer sr.Close()
	tr, _ := sr.OpenRoot("a")
	rr, _ := sr.OpenRoot("b")
	plan, _ := MakePlan(context.Background(), v1.x, rr, PlanOptions{})
	type ask struct{ out, spool int64 }
	var asked []ask
	b := &Builder{Index: v1.x, Plan: plan, Target: tr, Slots: sr, Run: rr, RunName: "b", TargetName: "a",
		InMemory: func(s Step) bool { return s.Path != "usr/lib/libbig.so" },
		RoomFor:  func(out, spool int64) error { asked = append(asked, ask{out, spool}); return nil }}
	if err := b.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	f := &Fetcher{Client: http.DefaultClient, URL: v1.url, Size: int64(len(v1.pack)), Backoff: time.Millisecond}
	if err := f.Fetch(context.Background(), plan.Blobs(), b.Blob); err != nil {
		t.Fatal(err)
	}
	big, _ := v1.x.Lookup("usr/lib/libbig.so")
	found := false
	for _, a := range asked {
		if a.out == big.Size {
			found = a.spool == big.Length
		} else if a.spool != 0 {
			t.Errorf("a blob held in memory was counted as spooled: %+v", a)
		}
	}
	if !found {
		t.Errorf("libbig's spool was not asked for: %+v", asked)
	}
}
