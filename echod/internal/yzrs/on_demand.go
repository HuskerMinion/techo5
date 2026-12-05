package yzrs

import (
	"context"
	"errors"
	"time"
)

type Metrics struct {
	AI     *AI          `json:"ai,omitempty"`
	Host   *HostMetrics `json:"host,omitempty"`
	Claude *Claude      `json:"claude,omitempty"`
	Times  *Times       `json:"times,omitempty"`
}

// Refresh is single-flight with a cooldown after completion. Tab changes do not call it.
// One Worker GET and one authenticated LAN measurement; no retries or cloud polling.
func (s *Store) Refresh(ctx context.Context, measure func(context.Context) (Metrics, error)) bool {
	s.mu.Lock()
	if s.refreshBusy || time.Now().Before(s.refreshUntil) {
		s.mu.Unlock()
		return false
	}
	s.refreshBusy = true
	s.refreshStatus = "更新中"
	s.mu.Unlock()
	go func() {
		inner, cancel := context.WithTimeout(ctx, 65*time.Second)
		defer cancel()
		started := time.Now()
		cloudErr := s.Fetch(inner, started)
		var m Metrics
		pcErr := errors.New("PC unavailable")
		if measure != nil {
			m, pcErr = measure(inner)
		}
		_, _, cacheErr := s.applyMetrics(m, started, time.Now())
		status := refreshResult(cloudErr, pcErr, cacheErr)
		s.mu.Lock()
		s.refreshStatus = status
		s.refreshBusy = false
		s.refreshUntil = time.Now().Add(5 * time.Second)
		s.mu.Unlock()
	}()
	return true
}

// refreshResult is the outcome of one refresh, worst first. Since phase 3A the PC
// result only says whether the PC answered: no lane it sends is on the screen any
// more (Claude and Times went in phase 1 and 2A), so their validity no longer
// decides it. The lanes are still validated and cached as before.
func refreshResult(cloudErr, pcErr, cacheErr error) string {
	switch {
	case cacheErr != nil:
		return "保存失敗 / LKG"
	case cloudErr != nil:
		return "VAULT未更新 / LKG"
	case pcErr != nil:
		return "PC未更新 / LKG"
	}
	return "更新済"
}

func (s *Store) RefreshStatus() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.refreshStatus
}

// Local measurements retain Vault's generation timestamp and independently monotonic lanes.
// Omitted, invalid, unhealthy or old results stale the previous validated measurement.
func (s *Store) applyMetrics(m Metrics, started, now time.Time) (aiOK, hostOK bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.snapshot == nil {
		return false, false, errors.New("no validated snapshot")
	}
	next := *s.snapshot
	aiOK = validAI(m.AI, now) && !m.AI.Updated.Before(started) && !m.AI.Updated.After(now) && m.AI.Live(now) &&
		(next.AI == nil || m.AI.Updated.After(next.AI.Updated))
	hostOK = validHost(m.Host, now) && !m.Host.Measured.Before(started) && m.Host.live(now) &&
		(next.Host == nil || m.Host.Measured.After(next.Host.Measured))
	if aiOK {
		next.AI = m.AI
	} else if next.AI != nil {
		a := *next.AI
		stale := true
		a.Codex.Stale = &stale
		next.AI = &a
	}
	if hostOK {
		next.Host = m.Host
	} else if next.Host != nil {
		h := *next.Host
		stale := true
		h.Stale = &stale
		next.Host = &h
	}
	// Claude and Times carry their own observation times and keep the previous
	// value on failure; they never regress.
	claudeOK := validClaude(m.Claude, now) && !m.Claude.Captured.After(now) &&
		(next.Claude == nil || !m.Claude.Captured.Before(next.Claude.Captured))
	if claudeOK {
		next.Claude = m.Claude
	}
	timesOK := validTimes(m.Times, now) && (next.Times == nil || m.Times.IssueNo >= next.Times.IssueNo)
	if timesOK {
		next.Times = m.Times
	}
	if err := saveJSON(s.Cache, &next); err != nil {
		return false, false, err
	}
	s.snapshot = &next
	return aiOK, hostOK, nil
}
