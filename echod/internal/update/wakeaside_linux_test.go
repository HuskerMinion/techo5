package update

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The two 2019 Dot 3s of techo5-dot#189, by the numbers they gave: about 24 MB of flash in the wake files.
func TestWakeFilesMakeTheRoomWhereItWasMissing(t *testing.T) {
	set(t, &creditShare, int64(85))
	const need, wake = 48_821_375, 24_500_000 * 85 / 100
	for _, c := range []struct {
		what               string
		free, credit, wake int64
		ok                 bool
	}{
		{"unit A", 10_244_096, 25_530_572, wake, true},
		{"unit B", 9_990_144, 25_307_750, wake, true},
		{"too little even so", 4_000_000, 20_000_000, wake, false},
		{"room for the slot, none to go back", 2_000_000, 15_000_000, 60_000_000, false},
		{"room not known", -1, 25_530_572, wake, false},
	} {
		if err := wakeAsideRoom(c.free, need, c.credit, c.wake); (err == nil) != c.ok {
			t.Errorf("%s: %v, want room %v", c.what, err, c.ok)
		}
	}
}

// wakeRig is a delta rig with no room until the wake files are set aside, then aside bytes free.
type wakeRig struct {
	*deltaRig
	away    bool // the files are in memory
	asides  int
	backs   int
	backErr error
	atBack  func()
	atAside func()

	recovers  int
	recoverOK bool
	backNever bool
	onRecover func()
}

func newWakeRig(t *testing.T, aside int64) *wakeRig {
	w := &wakeRig{deltaRig: newDeltaRig(t, "v1.0.41")}
	dir := filepath.Join(w.root, "vendor-wake")
	set(t, &wakeAsideBoard, true)
	set(t, &asideShut, false)
	set(t, &flashEstimate, func(string) int64 { return 1 << 30 })
	set(t, &memAvailable, func() int64 { return 1 << 30 })
	set(t, &freeAt, func(string) int64 {
		if w.away {
			return aside
		}
		return 4_200_000 // a little less than the small release of the rig asks for with its margins
	})
	set(t, &TheWakeFiles, &WakeFiles{
		Dir:  func() string { return dir },
		Size: func() (int64, error) { return 37 << 20, nil },
		Away: func() bool { return w.away },
		Recover: func() {
			w.recovers++
			if w.onRecover != nil {
				w.onRecover()
			}
			if w.recoverOK {
				w.away = false
			}
		},
		SetAside: func(ctx context.Context) (func() error, error) {
			if w.atAside != nil {
				w.atAside()
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			w.asides++
			w.away = true
			return func() error {
				if !w.away {
					return nil
				}
				if w.atBack != nil {
					w.atBack()
				}
				w.backs++
				if err := w.backErr; err != nil {
					if !w.backNever {
						w.backErr = nil // it fits once the build is gone
					}
					return err
				}
				w.away = false
				return nil
			}, nil
		},
	})
	return w
}

func (w *wakeRig) install() error {
	return installDelta(context.Background(), w.m, rootfsArch(), w.m.Rootfs[rootfsArch()], nil, nil)
}

func TestAnUpdateWithNoRoomSetsTheWakeFilesAside(t *testing.T) {
	w := newWakeRig(t, 1<<32)
	w.atBack = func() {
		if w.calls() != "" {
			t.Error("switched slots while the wake files were only in memory")
		}
		if _, err := os.Stat(filepath.Join(w.root, "slots", "b"+nextSuffix)); err != nil {
			t.Errorf("put back before the new slot was built: %v", err)
		}
	}
	if err := w.install(); err != nil {
		t.Fatal(err)
	}
	if w.asides != 1 || w.backs != 1 || w.away {
		t.Errorf("set aside %d times, put back %d, still away %v", w.asides, w.backs, w.away)
	}
	if !strings.Contains(w.calls(), "switch b") {
		t.Errorf("slotctl was asked %q", w.calls())
	}
}

func TestWakeFilesGoBackHoweverTheUpdateEnds(t *testing.T) {
	for _, c := range []struct {
		what  string
		aside int64
		set   func(*wakeRig)
	}{
		{"the pack is bad", 1 << 32, func(w *wakeRig) { *w.bad = true }},
		{"no room left for them beside the new slot", 1<<30 + 1<<20, func(*wakeRig) {}},
		{"they do not fit after all", 1 << 32, func(w *wakeRig) { w.backErr = errors.New("full") }},
	} {
		t.Run(c.what, func(t *testing.T) {
			w := newWakeRig(t, c.aside)
			c.set(w)
			if err := w.install(); err == nil {
				t.Fatal("installed")
			}
			if w.away || w.asides != 1 {
				t.Errorf("set aside %d times, still away %v", w.asides, w.away)
			}
			if w.calls() != "" {
				t.Errorf("slotctl was asked %q", w.calls())
			}
			if _, err := os.Stat(filepath.Join(w.root, "slots", "b"+nextSuffix)); !errors.Is(err, os.ErrNotExist) {
				t.Error("the build is still there")
			}
			if got, _ := os.ReadFile(filepath.Join(w.root, "slots", "a.state")); string(got) != "good\n" {
				t.Errorf("the running slot is %q", got)
			}
		})
	}
}

func TestWakeFilesStayWhereTheyAre(t *testing.T) {
	for _, c := range []struct {
		what string
		set  func(*testing.T, *wakeRig)
	}{
		{"another board", func(t *testing.T, _ *wakeRig) { set(t, &wakeAsideBoard, false) }},
		{"little memory", func(t *testing.T, _ *wakeRig) { set(t, &memAvailable, func() int64 { return 90 << 20 }) }},
		{"there is room", func(t *testing.T, _ *wakeRig) { set(t, &freeAt, func(string) int64 { return 1 << 32 }) }},
	} {
		t.Run(c.what, func(t *testing.T) {
			w := newWakeRig(t, 1<<32)
			c.set(t, w)
			w.install()
			if w.asides != 0 {
				t.Error("set aside")
			}
		})
	}
}

// Files that cannot be put back end the update there: no other kind of install, which would reboot, and none
// later either until they are back.
func TestNothingRebootsWhileTheWakeFilesAreInMemory(t *testing.T) {
	w := newWakeRig(t, 1<<32)
	later := 0
	set(t, &recoverLater, func() { later++ })
	w.backErr, w.backNever = errors.New("full"), true
	if err := installRootfs(context.Background(), w.m, nil, nil); !errors.Is(err, errWakeAside) {
		t.Fatalf("installed, or refused for something else: %v", err)
	}
	if got := w.calls(); got != "" {
		t.Errorf("slotctl was asked %q", got)
	}
	if err := installRootfs(context.Background(), w.m, nil, nil); !errors.Is(err, errWakeAside) {
		t.Errorf("the next try: %v", err)
	}
	if later != 1 {
		t.Errorf("%d goes at it in the background, want 1", later)
	}
	set(t, &wakeAgain, time.Millisecond)
	w.onRecover = func() { w.recoverOK = w.recovers >= 4 }
	if recoverWakeAside(); w.away {
		t.Error("given up")
	}
	if w.backErr = nil; installRootfs(context.Background(), w.m, nil, nil) != nil || w.away {
		t.Errorf("once they are back: away %v", w.away)
	}
}

func TestARestartWaitsForTheWakeFiles(t *testing.T) {
	w := newWakeRig(t, 1<<32)
	restarted := make(chan bool)
	w.atBack = func() {
		w.atBack = nil
		go func() {
			FinishWakeAside()
			restarted <- w.away
		}()
		for stopped := false; !stopped; time.Sleep(time.Millisecond) {
			asideMu.Lock()
			stopped = asideNow != nil && asideNow.stopped
			asideMu.Unlock()
		}
		select {
		case <-restarted:
			t.Error("restarted with the files in memory")
		case <-time.After(50 * time.Millisecond):
		}
	}
	err := installRootfs(context.Background(), w.m, nil, nil)
	if !errors.Is(err, errWakeAside) {
		t.Errorf("the update went on: %v", err)
	}
	if <-restarted {
		t.Error("restarted with the files in memory")
	}
	if got := w.calls(); got != "" {
		t.Errorf("slotctl was asked %q", got)
	}
}

func TestARestartWhileTheWakeFilesAreBeingSetAside(t *testing.T) {
	w := newWakeRig(t, 1<<32)
	restarted := make(chan bool, 1)
	w.atAside = func() {
		go func() {
			FinishWakeAside()
			restarted <- w.away
		}()
		for stopped := false; !stopped; time.Sleep(time.Millisecond) {
			asideMu.Lock()
			stopped = asideNow != nil && asideNow.stopped
			asideMu.Unlock()
		}
		select {
		case <-restarted:
			t.Error("restarted while the files were moving")
		case <-time.After(50 * time.Millisecond):
		}
	}
	if err := installRootfs(context.Background(), w.m, nil, nil); !errors.Is(err, errWakeAside) {
		t.Errorf("the update went on: %v", err)
	}
	if <-restarted || w.asides != 0 || w.calls() != "" {
		t.Errorf("set aside %d times, slotctl %q", w.asides, w.calls())
	}
}

func TestNothingIsSetAsideOnceARestartHasBegun(t *testing.T) {
	w := newWakeRig(t, 1<<32)
	FinishWakeAside()
	if err := installRootfs(context.Background(), w.m, nil, nil); !errors.Is(err, errWakeAside) {
		t.Errorf("the update went on: %v", err)
	}
	if w.asides != 0 {
		t.Error("set aside")
	}
}

// What a try that was cut off left is cleared at the start, also where the files themselves are in place.
func TestTheStartAsksForACleanUpEvenWithTheFilesInPlace(t *testing.T) {
	w := newWakeRig(t, 1<<32)
	if recoverWakeAside(); w.recovers != 1 {
		t.Errorf("asked %d times, want once", w.recovers)
	}
}
