package upload

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// setMemReadings replaces the watch's /proc readers and interval for one test.
func setMemReadings(t *testing.T, rss func(int) (uint64, bool), avail func() (uint64, bool)) {
	t.Helper()
	oldRSS, oldAvail, oldEvery := readChildRSS, readAvailDuringJob, memWatchEvery
	readChildRSS, readAvailDuringJob, memWatchEvery = rss, avail, 5*time.Millisecond
	t.Cleanup(func() { readChildRSS, readAvailDuringJob, memWatchEvery = oldRSS, oldAvail, oldEvery })
}

func TestParseVmRSS(t *testing.T) {
	status := "Name:\tvendorwake-exec\nVmPeak:\t  600000 kB\nVmRSS:\t   98304 kB\nThreads:\t5\n"
	if got, ok := parseVmRSS(strings.NewReader(status)); !ok || got != 96<<20 {
		t.Fatalf("parseVmRSS = %d, %v; want %d, true", got, ok, 96<<20)
	}
	if _, ok := parseVmRSS(strings.NewReader("Name:\tzombie\nState:\tZ\n")); ok {
		t.Fatal("parseVmRSS found a VmRSS in a status without one")
	}
}

func TestCheckJobMemory(t *testing.T) {
	const childCap = 192 << 20
	cases := []struct {
		name     string
		rss      uint64
		rssOK    bool
		avail    uint64
		availOK  bool
		wantTrip bool
	}{
		{"normal", 120 << 20, true, 200 << 20, true, false},
		{"at the cap and the floor", childCap, true, uint64(memWatchFloorBytes), true, false},
		{"child over its cap", childCap + 1<<20, true, 300 << 20, true, true},
		{"unit under the floor", 60 << 20, true, uint64(memWatchFloorBytes) - 1<<20, true, true},
		{"readings unavailable", 0, false, 0, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			setMemReadings(t,
				func(int) (uint64, bool) { return c.rss, c.rssOK },
				func() (uint64, bool) { return c.avail, c.availOK })
			err := checkJobMemory(1234, childCap)
			if c.wantTrip {
				if !errors.Is(err, ErrLowResources) {
					t.Fatalf("got %v, want ErrLowResources", err)
				}
				if kind, _, _ := ClassifyError(err); kind != ErrKindLowResources {
					t.Fatalf("ClassifyError = %q, want %q", kind, ErrKindLowResources)
				}
			} else if err != nil {
				t.Fatalf("got %v, want no trip", err)
			}
		})
	}
}

func TestMemWatchTripsOnceAndStops(t *testing.T) {
	var polls atomic.Int32
	setMemReadings(t,
		func(int) (uint64, bool) {
			if polls.Add(1) >= 3 {
				return 400 << 20, true
			}
			return 100 << 20, true
		},
		func() (uint64, bool) { return 500 << 20, true })
	var trips atomic.Int32
	w := startMemWatch(context.Background(), 1234, 192<<20, func() { trips.Add(1) })
	deadline := time.Now().Add(5 * time.Second)
	for w.Err() == nil && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	w.Stop()
	if !errors.Is(w.Err(), ErrLowResources) || trips.Load() != 1 {
		t.Fatalf("err=%v trips=%d, want ErrLowResources and one trip", w.Err(), trips.Load())
	}
}

func TestMemWatchNoTripAtNormalLevels(t *testing.T) {
	var polls atomic.Int32
	setMemReadings(t,
		func(int) (uint64, bool) { polls.Add(1); return 150 << 20, true },
		func() (uint64, bool) { return 120 << 20, true })
	w := startMemWatch(context.Background(), 1234, 192<<20, func() { t.Error("tripped at normal levels") })
	deadline := time.Now().Add(5 * time.Second)
	for polls.Load() < 20 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	w.Stop()
	if w.Err() != nil || polls.Load() < 20 {
		t.Fatalf("err=%v after %d polls, want none after 20", w.Err(), polls.Load())
	}
	// Stop is final: no more polls after it returns.
	n := polls.Load()
	time.Sleep(30 * time.Millisecond)
	if polls.Load() != n {
		t.Fatal("the watch kept polling after Stop")
	}
}

// A real job (the extractor child running) ends with ErrLowResources and nothing kept when
// the child passes its cap or the unit falls under the floor while the file is being read.
func TestRunEndsOnLowMemory(t *testing.T) {
	for _, c := range []struct {
		name  string
		rss   uint64
		avail uint64
	}{
		{"child over its cap", 1 << 40, 1 << 40},
		{"unit under the floor", 1 << 20, 1 << 20},
	} {
		t.Run(c.name, func(t *testing.T) {
			stagingRoot := withTempStagingRoot(t)
			storeDir := newTestStore(t)
			img := buildValidSystemTar(t, "athena", "7500123", "PS7500/123")
			var pidSeen atomic.Int64
			setMemReadings(t,
				func(pid int) (uint64, bool) { pidSeen.Store(int64(pid)); return c.rss, true },
				func() (uint64, bool) { return c.avail, true })
			// The file never arrives, so only the watch can end the job.
			tr := &fakeTransport{
				data: img,
				onRequest: func(reqCtx context.Context, off, n int64) error {
					<-reqCtx.Done()
					return reqCtx.Err()
				},
			}
			job := newTestJob(t, context.Background(), tr, int64(len(img)))
			start := time.Now()
			_, err := Run(context.Background(), job, "athena", storeDir, nil)
			if !errors.Is(err, ErrLowResources) {
				t.Fatalf("Run: got %v, want ErrLowResources", err)
			}
			if kind, _, _ := ClassifyError(err); kind != ErrKindLowResources {
				t.Fatalf("ClassifyError = %q, want %q", kind, ErrKindLowResources)
			}
			if elapsed := time.Since(start); elapsed > 10*time.Second {
				t.Fatalf("low memory took %v to end the job", elapsed)
			}
			if pidSeen.Load() <= 0 {
				t.Fatal("the watch never read the child's resident size")
			}
			assertStagingEmpty(t, stagingRoot)
		})
	}
}

// A meminfo with MemTotal and neither MemAvailable nor MemFree is no reading, not zero available, so
// it cannot trip the watch; a real zero still reads as zero.
func TestMemAvailableNeedsAField(t *testing.T) {
	if _, ok := parseProcMemAvailable(strings.NewReader("MemTotal:  989552 kB\n")); ok {
		t.Error("MemTotal alone read as an available amount")
	}
	if v, ok := parseProcMemAvailable(strings.NewReader("MemTotal: 989552 kB\nMemAvailable: 0 kB\n")); !ok || v != 0 {
		t.Errorf("a real MemAvailable of 0 = %d, %v; want 0, true", v, ok)
	}
	if v, ok := parseProcMemAvailable(strings.NewReader("MemTotal: 989552 kB\nMemFree: 1000 kB\n")); !ok || v != 1000<<10 {
		t.Errorf("MemFree fallback = %d, %v; want %d, true", v, ok, 1000<<10)
	}
}
