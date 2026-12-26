package sendspin

import (
	"log/slog"
	"sync"
	"time"

	ssync "github.com/Sendspin/sendspin-go/pkg/sync"
)

// The device's own clock for timed music, as Unix microseconds: what the wall clock said when TECHO5
// started, plus the time since. The wall clock itself will not do. A device with no battery starts in
// 1970 and is set later, by Home Assistant or NTP, and an estimate of the server's clock made before
// that is 56 years out after it: the music was queued for then, and the room stayed silent
// (techo5-dot#199). This one never steps, so nothing has to notice one or wait for the time to be set.
var (
	started   = time.Now()
	startedAt = started.UnixMicro()
)

// Micros is that clock, now.
func Micros() int64 { return startedAt + time.Since(started).Microseconds() }

// Clock is what is known of a server's clock, from rounds of asking it the time. It is the library's
// ClockSync with Micros under it: that one reads the wall clock.
type Clock struct {
	mu      sync.Mutex
	filter  *ssync.TimeFilter
	rtt     int64
	quality ssync.Quality
	last    time.Time
	rounds  int
}

func NewClock() *Clock {
	return &Clock{filter: ssync.NewTimeFilter(ssync.DefaultTimeFilterConfig()), quality: ssync.QualityLost}
}

// The library's bounds on the filter's error for a quality, in microseconds, and how long one stands
// with no new round.
const (
	goodUnder     = 100
	degradedUnder = 5000
	qualityFor    = 5 * time.Second
)

// Round takes one: asked at t1 and answered at t4 by Micros, which the server's clock had as t2 and t3.
func (c *Clock) Round(t1, t2, t3, t4 int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rtt = (t4 - t1) - (t3 - t2)
	c.last = time.Now()
	offset := ((t2 - t1) + (t3 - t4)) / 2
	c.filter.Update(offset, c.rtt/2, t4)

	off := c.filter.GetError()
	switch {
	case off < goodUnder:
		c.quality = ssync.QualityGood
	case off < degradedUnder:
		c.quality = ssync.QualityDegraded
	default:
		c.quality = ssync.QualityLost
	}
	if c.rounds++; c.rounds <= 5 {
		slog.Info("music clock round", "round", c.rounds, "rtt_us", c.rtt, "offset_us", offset, "error_us", off)
	}
}

// Stats is the newest round's time in the network, in microseconds, and the quality it left.
func (c *Clock) Stats() (rtt int64, quality ssync.Quality) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rtt, c.quality
}

// Quality is how good the estimate is now: lost with no round in the last qualityFor.
func (c *Clock) Quality() ssync.Quality {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.last) > qualityFor {
		c.quality = ssync.QualityLost
	}
	return c.quality
}

// Server is what the server's clock says now, in microseconds. Before the first round it is Micros.
func (c *Clock) Server() int64 {
	if !c.filter.Synced() {
		return Micros()
	}
	return c.filter.ComputeServerTime(Micros())
}

// Until is how long it is until the server's clock says at.
func (c *Clock) Until(at int64) time.Duration {
	if c.filter.Synced() {
		at = c.filter.ComputeClientTime(at)
	}
	return time.Duration(at-Micros()) * time.Microsecond
}
