package yzrs

import (
	"context"
	"time"
)

// Phase 2 (2026-12) retired the 更新 button (owner decision 2026-12-01). The
// clock runs locally; the slow dashboard data is fetched automatically once at
// each Vault snapshot slot, with the same work a tap used to start (one Worker
// GET and one dashboard_refresh). A failed fetch waits for the next slot: no
// retries are added.
var snapshotSlots = [...]time.Duration{
	8 * time.Hour,
	12 * time.Hour,
	16 * time.Hour,
	20 * time.Hour,
	23*time.Hour + 55*time.Minute,
}

// NextSnapshotSlot is the first JST snapshot slot strictly after t.
func NextSnapshotSlot(t time.Time) time.Time {
	local := t.In(JST)
	midnight := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, JST)
	for _, offset := range snapshotSlots {
		if slot := midnight.Add(offset); slot.After(local) {
			return slot
		}
	}
	return midnight.AddDate(0, 0, 1).Add(snapshotSlots[0])
}

// autoRefreshDelay fetches a little after each slot, so the snapshot made at
// the slot has reached the Worker (owner decision 2026-12-03). It is a fixed
// offset, not a retry; the freshness deadline (slot + 60 minutes) is unchanged.
const autoRefreshDelay = 15 * time.Minute

// Clock lets tests run a whole day of slots without waiting.
type Clock interface {
	Now() time.Time
	After(time.Duration) <-chan time.Time
}

type SystemClock struct{}

func (SystemClock) Now() time.Time                         { return time.Now() }
func (SystemClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// missedSlot is how late a slot may still be served. A slot passed by a clock
// jump (for example the first network time after boot) is skipped, not fired.
const missedSlot = 2 * time.Minute

// RunAutoRefresh calls refresh once per snapshot slot, autoRefreshDelay after
// it, until ctx ends. It wakes at least once a minute so a corrected wall clock
// is noticed.
func RunAutoRefresh(ctx context.Context, clock Clock, refresh func(slot time.Time)) {
	for {
		slot := NextSnapshotSlot(clock.Now().Add(-autoRefreshDelay))
		due := slot.Add(autoRefreshDelay)
		for {
			wait := due.Sub(clock.Now())
			if wait <= 0 {
				break
			}
			select {
			case <-ctx.Done():
				return
			case <-clock.After(min(wait, time.Minute)):
			}
		}
		if ctx.Err() != nil {
			return
		}
		if late := clock.Now().Sub(due); late <= missedSlot {
			refresh(slot)
		}
	}
}
