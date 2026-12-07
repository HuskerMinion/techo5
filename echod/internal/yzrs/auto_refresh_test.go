package yzrs

import (
	"context"
	"testing"
	"time"
)

// fakeClock jumps forward by whatever is waited for, so a whole day runs at once.
type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time { return c.now }
func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.now = c.now.Add(d)
	ch := make(chan time.Time, 1)
	ch <- c.now
	return ch
}

func TestAutoRefreshFiresAfterTheFiveSnapshotSlots(t *testing.T) {
	start := time.Date(2026, 12, 3, 7, 0, 0, 0, JST)
	clock := &fakeClock{now: start}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var slots, calledAt []time.Time
	RunAutoRefresh(ctx, clock, func(slot time.Time) {
		slots = append(slots, slot)
		calledAt = append(calledAt, clock.Now())
		if len(slots) == 6 {
			cancel()
		}
	})
	want := []string{"12/03 08:00", "12/03 12:00", "12/03 16:00", "12/03 20:00", "12/03 23:55", "12/04 08:00"}
	if len(slots) != len(want) {
		t.Fatalf("fired %d times, want %d", len(slots), len(want))
	}
	for i, s := range slots {
		if got := s.In(JST).Format("01/02 15:04"); got != want[i] || !calledAt[i].Equal(s.Add(autoRefreshDelay)) {
			t.Fatalf("slot %d: %s called at %v, want %s", i, got, calledAt[i], want[i])
		}
	}
}

// jumpClock moves the wall clock once, like the first network time after boot.
type jumpClock struct {
	fakeClock
	jumped bool
	to     time.Time
}

func (c *jumpClock) After(d time.Duration) <-chan time.Time {
	if !c.jumped {
		c.jumped = true
		c.now = c.to
		ch := make(chan time.Time, 1)
		ch <- c.now
		return ch
	}
	return c.fakeClock.After(d)
}

func TestAutoRefreshSkipsASlotPassedByAClockJump(t *testing.T) {
	clock := &jumpClock{fakeClock: fakeClock{now: time.Date(2026, 12, 3, 8, 14, 0, 0, JST)},
		to: time.Date(2026, 12, 3, 9, 30, 0, 0, JST)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var slots []time.Time
	RunAutoRefresh(ctx, clock, func(slot time.Time) { slots = append(slots, slot); cancel() })
	if len(slots) != 1 || slots[0].In(JST).Format("15:04") != "12:00" {
		t.Fatalf("missed 08:00 slot was fired or 12:00 lost: %v", slots)
	}
}

func TestAutoRefreshAfterRestartInsideTheDelay(t *testing.T) {
	// Started at 08:05, the 08:00 slot is still fetched, at 08:15.
	clock := &fakeClock{now: time.Date(2026, 12, 3, 8, 5, 0, 0, JST)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var at time.Time
	RunAutoRefresh(ctx, clock, func(slot time.Time) {
		if slot.In(JST).Format("15:04") == "08:00" {
			at = clock.Now()
		}
		cancel()
	})
	if at.In(JST).Format("15:04") != "08:15" {
		t.Fatalf("08:00 slot fetched at %v", at)
	}
}

func TestSnapshotSlotsMatchTheFreshnessRule(t *testing.T) {
	// The freshness deadline (store.go) stays the next slot plus 60 minutes.
	for _, tc := range []struct{ at, want string }{
		{"2026-12-03T00:00:00+09:00", "2026-12-03T09:00:00+09:00"},
		{"2026-12-03T08:00:00+09:00", "2026-12-03T13:00:00+09:00"},
		{"2026-12-03T15:59:59+09:00", "2026-12-03T17:00:00+09:00"},
		{"2026-12-03T20:00:00+09:00", "2026-12-04T00:55:00+09:00"},
		{"2026-12-03T23:55:00+09:00", "2026-12-04T09:00:00+09:00"},
		{"2026-12-03T23:59:00+09:00", "2026-12-04T09:00:00+09:00"},
		{"2026-12-03T14:30:00Z", "2026-12-04T00:55:00+09:00"}, // 23:30 JST
	} {
		ts, _ := time.Parse(time.RFC3339, tc.at)
		want, _ := time.Parse(time.RFC3339, tc.want)
		if got := vaultSnapshotDeadline(ts); !got.Equal(want) {
			t.Fatalf("%s: deadline %v, want %v", tc.at, got, want)
		}
		if got := NextSnapshotSlot(ts).Add(time.Hour); !got.Equal(want) {
			t.Fatalf("%s: slot+60 %v, want %v", tc.at, got, want)
		}
	}
}
