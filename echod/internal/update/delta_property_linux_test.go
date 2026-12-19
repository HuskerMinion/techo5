//go:build linux

package update

import (
	"crypto/sha256"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/update/delta"
)

// propertySeed fixes the random cases so a failure can be run again; it is printed with every failure.
const propertySeed = 20261219

// Many random two-slot stores on the UBIFS model: the spare slot's files incompressible, compressible or
// next to nothing, its own, shared with the running slot, or shared and then dropped there; its record
// valid, stale or missing; the free space near what the build needs. For each, what the spare is
// credited never exceeds what emptying it gives back, and a good spare is never emptied unless the
// update then goes through.
func TestTheCreditHoldsOnRandomStores(t *testing.T) {
	r := rand.New(rand.NewPCG(propertySeed, 1))
	const cases = 40
	for i := 0; i < cases; i++ {
		seed := r.Uint64()
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Logf("seed %d (TestTheCreditHoldsOnRandomStores, propertySeed %d, case %d)", seed, propertySeed, i)
			randomStore(t, seed)
		})
	}
}

func randomStore(t *testing.T, seed uint64) {
	r := rand.New(rand.NewPCG(seed, 2))
	rig, m := modelRig(t, 0)
	slots := filepath.Join(rig.root, "slots")
	a, b := filepath.Join(slots, "a"), filepath.Join(slots, "b")
	fail := func(format string, args ...any) {
		t.Helper()
		t.Fatalf("seed %d: "+format, append([]any{seed}, args...)...)
	}
	body := func(n int) []byte {
		out := make([]byte, n)
		switch r.IntN(3) {
		case 0: // does not compress
			for i := range out {
				out[i] = byte(r.Uint32())
			}
		case 1: // compresses as text does
			words := []string{"slot", "update", "rootfs", "daemon", "wake", "store", "audio "}
			var s strings.Builder
			for s.Len() < n {
				s.WriteString(words[r.IntN(len(words))])
				s.WriteByte(byte('a' + r.IntN(26)))
			}
			copy(out, s.String())
		default: // next to nothing
			for i := range out {
				out[i] = 'q'
			}
		}
		return out
	}
	os.MkdirAll(filepath.Join(a, "usr", "share"), 0o755)
	os.MkdirAll(filepath.Join(b, "usr", "share"), 0o755)
	var files []string
	var sums []delta.Sum
	for i, n := 0, 1+r.IntN(5); i < n; i++ {
		name := fmt.Sprintf("usr/share/f%d", i)
		data := body(4<<10 + r.IntN(400<<10))
		if err := os.WriteFile(filepath.Join(b, name), data, 0o644); err != nil {
			fail("%v", err)
		}
		if r.IntN(3) == 0 { // shared with the running slot from the start
			os.Link(filepath.Join(b, name), filepath.Join(a, name))
		}
		files = append(files, name)
		sums = append(sums, delta.Sum{Path: name, SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Mode: 0o644, UID: os.Getuid(), GID: os.Getgid()})
	}
	rb, _ := os.OpenRoot(b)
	delta.WriteSums(rb, sums)
	rb.Close()
	// The record: valid (what the tree took, give or take), stale (the list changed since), or none.
	switch r.IntN(3) {
	case 0:
		took := flashEstimate(b) * 5 / 4 * int64(85+r.IntN(45)) / 100
		recordFlash(slots, "b", took)
	case 1:
		recordFlash(slots, "b", int64(r.IntN(2<<20)))
		os.WriteFile(filepath.Join(b, delta.SumsFile), []byte("changed since\n"), 0o644)
	}
	// The running slot links some of the spare's files and drops names it had.
	for _, name := range files {
		switch r.IntN(4) {
		case 0:
			os.Link(filepath.Join(b, name), filepath.Join(a, name))
		case 1:
			os.Remove(filepath.Join(a, name))
		}
	}
	// What emptying the spare really gives back: its own files at what UBIFS takes for them, which is
	// about DEFLATE block by block (the bench measured 0.87 to 1.0 of it); here 0.85 to 1.3 of it.
	raw := flashEstimate(b) * 5 / 4
	m.spareFlash = raw * int64(85+r.IntN(45)) / 100
	sp, ok := findSpare(t.Context(), rig.root)
	if !ok {
		fail("no spare")
	}
	credit := spareFreed(sp)
	if credit > m.spareFlash {
		fail("credit %d for a spare that gives back %d", credit, m.spareFlash)
	}
	need := deltaNeed(slots, &delta.Plan{WriteBytes: 717478, Fetched: 7}, 0)
	m.base = need - credit + int64(r.IntN(160<<10)) - 100<<10
	err := installRootfs(t.Context(), rig.m, nil, nil)
	state, _ := slotState(rig.root, "b")
	if state != "good" && err != nil {
		fail("the good spare was given up and nothing installed (credit %d, gives back %d, free %d, need %d): %v",
			credit, m.spareFlash, m.base, need, err)
	}
}

// [review]'s TestReviewBenchLinks, kept: a file b shared with a becomes b's own when a drops its link,
// and b's record, measured on its other files, must not lend that file its ratio. The good slot stays.
func TestReviewBenchLinks(t *testing.T) {
	rig, m := modelRig(t, 140<<10)
	slots := filepath.Join(rig.root, "slots")
	b := filepath.Join(slots, "b")
	m.spareFlash = 340 << 10
	aFile := filepath.Join(slots, "a", "shared")
	if err := os.WriteFile(aFile, []byte(strings.Repeat("q", 760<<10)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(aFile, filepath.Join(b, "shared")); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(b, "own"), []byte(testEchod("old")), 0o644)
	os.WriteFile(filepath.Join(b, delta.SumsFile), []byte("unchanged list\n"), 0o644)
	recordFlash(slots, "b", 288<<10)
	if err := os.Remove(aFile); err != nil {
		t.Fatal(err)
	}
	sp, _ := findSpare(t.Context(), rig.root)
	if c := spareFreed(sp); c > m.spareFlash {
		t.Errorf("credit %d for a slot that gives back %d", c, m.spareFlash)
	}
	if err := installRootfs(t.Context(), rig.m, nil, nil); err == nil {
		t.Fatal("installed with no room")
	}
	if st, _ := slotState(rig.root, "b"); st != "good" {
		t.Errorf("slot b is %q: the rollback slot was given up", st)
	}
}

// [review]'s TestReviewMix, kept: b's own files change from an incompressible one (measured) to one that
// compresses to almost nothing, its list unchanged and its own bytes smaller, equal or larger. The credit
// follows the files that are its own now, and the good slot stays.
func TestReviewMix(t *testing.T) {
	for _, inherit := range []int{0, 640, 1280} {
		t.Run(fmt.Sprint(inherit), func(t *testing.T) {
			rig, m := modelRig(t, 400<<10)
			slots := filepath.Join(rig.root, "slots")
			b := filepath.Join(slots, "b")
			a := filepath.Join(slots, "a")
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			for _, d := range []string{a, b} {
				check(os.MkdirAll(filepath.Join(d, "usr/share"), 0o755))
			}
			var sums []delta.Sum
			for _, name := range []string{"usr/share/blob", "usr/share/text"} {
				body := []byte(testEchod("old"))
				if name == "usr/share/text" {
					body = []byte(strings.Repeat("q", max(640, inherit)<<10))
				}
				check(os.WriteFile(filepath.Join(b, name), body, 0o644))
				sums = append(sums, delta.Sum{Path: name, SHA256: fmt.Sprintf("%x", sha256.Sum256(body)), Mode: 0o644, UID: os.Getuid(), GID: os.Getgid()})
			}
			root, err := os.OpenRoot(b)
			check(err)
			check(delta.WriteSums(root, sums))
			root.Close()
			if inherit != 0 {
				check(os.Link(filepath.Join(b, "usr/share/text"), filepath.Join(a, "usr/share/text")))
			}
			recordFlash(slots, "b", 600<<10)
			check(os.Link(filepath.Join(b, "usr/share/blob"), filepath.Join(a, "usr/share/blob")))
			if inherit != 0 {
				check(os.Remove(filepath.Join(a, "usr/share/text")))
			}
			m.spareFlash = 52 << 10
			sp, _ := findSpare(t.Context(), rig.root)
			if c := spareFreed(sp); c > m.spareFlash {
				t.Errorf("credit %d for a slot that gives back %d", c, m.spareFlash)
			}
			if err := installRootfs(t.Context(), rig.m, nil, nil); err == nil {
				t.Fatal("installed with no room")
			}
			if st, _ := slotState(rig.root, "b"); st != "good" {
				t.Errorf("slot b is %q: the rollback slot was given up", st)
			}
		})
	}
}

// The spare slot is estimated once per install attempt, however many checks ask (the delta's, then the
// tarball path's), and not at all when the build fits without emptying it. On a Dot 5 one estimate of a
// whole tree takes about half a minute.
func TestTheSpareIsEstimatedOncePerAttempt(t *testing.T) {
	// Short of room, a spare from a tarball (no record): the delta asks, refuses; the tarball path asks.
	rig, m := modelRig(t, 80<<10)
	b := filepath.Join(rig.root, "slots", "b")
	os.MkdirAll(filepath.Join(b, "usr", "share"), 0o755)
	os.WriteFile(filepath.Join(b, "usr", "share", "text"), []byte(strings.Repeat("q", 1400<<10)), 0o644)
	m.spareFlash = 630 << 10
	before := estimateRuns.Load()
	if err := installRootfs(t.Context(), rig.m, nil, nil); err == nil {
		t.Fatal("installed with no room")
	}
	if n := estimateRuns.Load() - before; n != 1 {
		t.Errorf("the spare was estimated %d times in one attempt", n)
	}
	// A second attempt estimates again (nothing is kept between attempts).
	before = estimateRuns.Load()
	installRootfs(t.Context(), rig.m, nil, nil)
	if n := estimateRuns.Load() - before; n != 1 {
		t.Errorf("the second attempt estimated %d times", n)
	}

	// Room enough without emptying the spare: no estimate at all.
	rig, _ = modelRig(t, 4<<20)
	before = estimateRuns.Load()
	if err := installRootfs(t.Context(), rig.m, nil, nil); err != nil {
		t.Fatal(err)
	}
	if n := estimateRuns.Load() - before; n != 0 {
		t.Errorf("the spare was estimated %d times though the build fitted beside it", n)
	}
}
