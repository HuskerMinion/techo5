//go:build !dot

package dashboard

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"math"
	"slices"
	"strconv"
	"time"
)

// A graph card's line is the entity's recent history: read from Home Assistant when the page opens,
// and after that added to as the state changes.

type point struct {
	at time.Time
	v  float64
}

const (
	// historyFirst is how far back the first request for history goes. It says how much the entities
	// report, and the ones after it reach as much further back as should bring historyAim bytes: one answer
	// for everything over a week can pass what the connection takes, which ends it (hass.wsReadLimit).
	historyFirst = 3 * time.Hour
	historyAim   = 1 << 20
	// historyLeast and historyGrow keep that guess in bounds: a request's least span, and the most times
	// longer it may be than the one before, since a sensor quiet for the last hours may not have been before.
	historyLeast = 5 * time.Minute
	historyGrow  = 8
	// historyReports is how many reports are read of one entity: a day of one a second, ten days of one
	// every ten. Its line starts where they end, as it does where Home Assistant kept no more.
	historyReports = 100_000
	// historyWait is how long all of it may take; the dashboard waits for it, and has 30 seconds for everything.
	// A week of four sensors took a Home Assistant 14 seconds, asked for at once or in pieces.
	historyWait = 20 * time.Second
)

// loadHistory is the numeric history of the graphed entities, each over its own last hours. Entities
// with the same hours are asked for together: one time for all of them would be the longest, and one long
// graph would then have every busy sensor on the page send as much.
func loadHistory(ctx context.Context, call caller, graphs map[string]int) map[string][]point {
	out := map[string][]point{}
	ctx, cancel := context.WithTimeout(ctx, historyWait)
	defer cancel()
	// The shortest first: they are quick, and a long one may take all the time there is.
	by := byHours(graphs)
	for _, hours := range slices.Sorted(maps.Keys(by)) {
		maps.Copy(out, loadHours(ctx, call, by[hours], hours))
	}
	return out
}

// byHours is the graphed entities by how many hours their graphs show.
func byHours(graphs map[string]int) map[int][]string {
	out := map[int][]string{}
	for id, hours := range graphs {
		out[hours] = append(out[hours], id)
	}
	return out
}

// caller is hass.Live's Call.
type caller func(context.Context, map[string]any) (json.RawMessage, error)

// loadHours is the numeric history of entities over the last hours, or as much of it as historyReports
// and ctx allow, the newest first.
func loadHours(ctx context.Context, call caller, entities []string, hours int) map[string][]point {
	out := map[string][]point{}
	now := time.Now()
	start := now.Add(-time.Duration(hours) * time.Hour)
	left := slices.Sorted(slices.Values(entities))
	reports := map[string]int{}
	began := map[string]point{} // the state each entity had where what was read of it begins
	span := historyFirst
	for to := now; len(left) > 0 && to.After(start); {
		from := to.Add(-span)
		if from.Before(start.Add(historyLeast)) {
			from = start
		}
		var raw json.RawMessage
		err := ctx.Err() // out of time: a call would still have Home Assistant look it all up
		if err == nil {
			raw, err = call(ctx, map[string]any{
				"type":                     "history/history_during_period",
				"start_time":               from.UTC().Format(time.RFC3339Nano),
				"end_time":                 to.UTC().Format(time.RFC3339Nano),
				"entity_ids":               left,
				"minimal_response":         true,
				"no_attributes":            true,
				"significant_changes_only": false,
			})
		}
		var got map[string][]struct {
			S  string  `json:"s"`
			LU float64 `json:"lu"`
		}
		if err == nil {
			err = json.Unmarshal(raw, &got)
		}
		if err != nil {
			slog.Info("dashboard: graphs start later than they ask", "hours", hours, "read", now.Sub(to).Round(time.Minute), "err", err)
			break
		}
		for id, list := range got {
			var h []point
			for _, p := range list {
				v, err := strconv.ParseFloat(p.S, 64)
				if err != nil {
					continue
				}
				sec, frac := math.Modf(p.LU)
				at := time.Unix(int64(sec), int64(frac*1e9))
				if at.Before(from) {
					began[id] = point{at: from, v: v}
					continue
				}
				h = append(h, point{at: at, v: v})
			}
			if len(h) > 0 {
				out[id] = append(thin(h, hours), out[id]...)
			}
			reports[id] += len(list)
		}
		left = slices.DeleteFunc(left, func(id string) bool {
			if reports[id] < historyReports || !from.After(start) {
				return false
			}
			slog.Info("dashboard: a graph starts later than it asks, its sensor reports so often",
				"entity", id, "hours", hours, "read", now.Sub(from).Round(time.Minute))
			return true
		})
		took := to.Sub(from)
		// Bounded before it is a Duration: a quiet week's few bytes would be more than one holds.
		grow := min(historyGrow, historyAim/float64(max(len(raw), 1)))
		span = max(time.Duration(float64(took)*grow), historyLeast)
		to = from
	}
	for id, p := range began {
		// Only where the line begins: a sensor that was new, or not there, has none from the pieces before,
		// and this one is then older than what they read.
		if h := out[id]; len(h) == 0 || p.at.Before(h[0].at) {
			out[id] = append([]point{p}, h...)
		}
	}
	for id, h := range out {
		out[id] = keep(h, hours)
	}
	return out
}

// historyMost is how many points an entity's history keeps: far more than a graph's width, far less
// than a sensor reporting every second for a week would pile up.
const historyMost = 1500

// keep is a history trimmed to the last hours, and past historyMost points thinned.
func keep(h []point, hours int) []point {
	cut := time.Now().Add(-time.Duration(hours) * time.Hour)
	for len(h) > 2 && h[1].at.Before(cut) {
		h = h[1:]
	}
	if len(h) <= historyMost {
		return h
	}
	return thin(h, hours)
}

// thin is a history with the last point of each of historyMost/2 equal stretches of the hours, so that every
// part of a graph keeps as many as any other and the line its shape. The first point stays too.
func thin(h []point, hours int) []point {
	if len(h) <= historyMost/2 || hours <= 0 {
		return h
	}
	step := time.Duration(hours) * time.Hour / (historyMost / 2)
	out := make([]point, 0, historyMost/2+2)
	for i, p := range h {
		if i == 0 || i == len(h)-1 || p.at.UnixNano()/int64(step) != h[i+1].at.UnixNano()/int64(step) {
			out = append(out, p)
		}
	}
	return out
}

// buckets is a history over the last hours as n values, oldest first: each the value at the end of
// its slice of time, carried on through slices with no change, so a sensor that reports rarely is
// a flat line rather than a gap.
func buckets(pts []point, hours, n int) []float64 {
	if len(pts) == 0 || n <= 0 {
		return nil
	}
	end := time.Now()
	start := end.Add(-time.Duration(hours) * time.Hour)
	step := end.Sub(start) / time.Duration(n)
	out := make([]float64, 0, n)
	i := 0
	have := false
	var last float64
	// The value before the window starts is where the line begins.
	for i < len(pts) && pts[i].at.Before(start) {
		last, have = pts[i].v, true
		i++
	}
	for b := 1; b <= n; b++ {
		until := start.Add(step * time.Duration(b))
		for i < len(pts) && !pts[i].at.After(until) {
			last, have = pts[i].v, true
			i++
		}
		if have {
			out = append(out, last)
		} else {
			out = append(out, math.NaN())
		}
	}
	return out
}
