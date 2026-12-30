//go:build linux && dot && donut

package update

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/update/delta"
)

func TestAddonUpdateReserveOnCrumpet(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "techo5")
	slots := filepath.Join(root, "slots")
	a := filepath.Join(slots, "a")
	b := filepath.Join(slots, "b")
	addons := filepath.Join(dir, "addons")

	put := func(path string, size int64) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := f.Truncate(size); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := func(from, to string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(from, to); err != nil {
			t.Fatal(err)
		}
	}

	set(t, &storeDir, dir)
	set(t, &slotFile, filepath.Join(dir, "booted"))
	set(t, &inPlaceBoard, inPlaceBoard)
	set(t, &inPlaceSuffix, inPlaceSuffix)
	set(t, &deltaBoard, deltaBoard)
	set(t, &markedBoard, markedBoard)
	set(t, &memFloor, memFloor)
	set(t, &creditShare, creditShare)
	set(t, &fsRatio, func(string) float64 { return ubifsRatio })
	set(t, &mountedAt, func(string) bool { return false })
	set(t, &deviceOf, func(string) (uint64, bool) { return 1, true })
	set(t, &procMounts, filepath.Join(dir, "mounts"))
	set(t, &flashEstimate, func(string) int64 {
		t.Error("the add-on check read and compressed a whole slot")
		return 0
	})
	set(t, &addonReserveCrumpet, func() bool { return true })
	inPlaceForCrumpet(true)

	write(filepath.Join(root, ".techo5-store"), "")
	write(procMounts, "/dev/root / ubifs rw 0 0"+string(byte(10)))
	write(slotFile, "a\n")
	write(filepath.Join(root, "active"), "a\n")
	write(filepath.Join(slots, "a.state"), "good\n")
	if err := os.MkdirAll(a, 0o755); err != nil {
		t.Fatal(err)
	}

	check := func(name string, want int64, wantOK bool) {
		t.Helper()
		got, ok := AddonUpdateReserveMB(addons)
		if got != want || ok != wantOK {
			t.Errorf("%s: reserve = %d, %v; want %d, %v", name, got, ok, want, wantOK)
		}
	}
	check("empty running slot", 0, false)

	// Sizes like those of a crumpet release. The daemon's second name and the files every release keeps
	// are not written again.
	put(filepath.Join(a, "usr/local/bin/echod"), 44_564_640)
	link(filepath.Join(a, "usr/local/bin/echod"), filepath.Join(a, "usr/local/bin/btbridge"))
	put(filepath.Join(a, "usr/local/lib/techo5/helper"), 10_000_000)
	put(filepath.Join(a, "usr/lib/libkept.so"), 20<<20)
	put(filepath.Join(a, "etc/config"), 1<<20)
	put(filepath.Join(a, "etc/empty"), 0)

	plan, ok := expectedDelta(a)
	if !ok {
		t.Fatal("no expected delta")
	}
	want := delta.Plan{WriteBytes: 44_564_640 + 10_000_000 + 1<<20, Fetched: 2, Copied: 2, Linked: 1}
	if plan.WriteBytes != want.WriteBytes || plan.Fetched != want.Fetched || plan.Copied != want.Copied || plan.Linked != want.Linked {
		t.Fatalf("plan = %+v, want %+v", *plan, want)
	}
	need := deltaNeed(slots, &want, 0)
	ceil := func(n int64) int64 { return (n + (1 << 20) - 1) >> 20 }
	single := ceil(need + 2<<20)
	check("one slot", single, true)

	// A larger daemon makes the next update's reserve larger.
	if err := os.Truncate(filepath.Join(a, "usr/local/bin/echod"), 44_564_640+10<<20); err != nil {
		t.Fatal(err)
	}
	grown := want
	grown.WriteBytes += 10 << 20
	check("larger daemon", ceil(deltaNeed(slots, &grown, 0)+2<<20), true)
	if err := os.Truncate(filepath.Join(a, "usr/local/bin/echod"), 44_564_640); err != nil {
		t.Fatal(err)
	}

	// A spare slot with no measurement gives no credit.
	put(filepath.Join(b, "usr/local/bin/echod"), 40<<20)
	link(filepath.Join(a, "usr/lib/libkept.so"), filepath.Join(b, "usr/lib/libkept.so"))
	write(filepath.Join(slots, "b.state"), "good\n")
	write(filepath.Join(b, delta.SumsFile), "test sums\n")
	check("spare slot without a record", single, true)

	recordFlash(slots, "b", 20<<20)
	credit := int64(20<<20) * crumpetCredit / 100
	two := ceil(need + 2<<20 - credit)
	check("spare slot with a record", two, true)

	// A record larger than what is left of the spare slot is bounded by its own files.
	recordFlash(slots, "b", 100<<20)
	own := int64(float64(40<<20)*crumpetRatio) + deltaPerFile +
		int64(float64(len("test sums\n"))*crumpetRatio) + deltaPerFile
	check("bounded by the spare slot's own files", ceil(need+2<<20-creditOf(own)), true)

	// A record of another tree does not count.
	recordFlash(slots, "b", 25<<20)
	write(filepath.Join(b, delta.SumsFile), "another tree\n")
	check("stale record", single, true)

	write(filepath.Join(root, "active"), "b\n")
	check("switch pending", 0, false)
	write(filepath.Join(root, "active"), "a\n")

	deviceOf = func(p string) (uint64, bool) {
		if p == addons {
			return 2, true
		}
		return 1, true
	}
	check("add-ons on another filesystem", 0, false)
	deviceOf = func(string) (uint64, bool) { return 1, true }

	ratio := fsRatio
	fsRatio = func(string) float64 { return 1 }
	check("not UBIFS", 0, false)
	fsRatio = ratio

	addonReserveCrumpet = func() bool { return false }
	check("another board", 0, false)
	addonReserveCrumpet = func() bool { return true }

	if err := os.RemoveAll(a); err != nil {
		t.Fatal(err)
	}
	check("running slot missing", 0, false)
}
