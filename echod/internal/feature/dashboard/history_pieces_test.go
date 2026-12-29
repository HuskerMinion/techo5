//go:build !dot

package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

// recorder answers for history as Home Assistant does, for sensors that report every so often: the state at the
// start of the span first, and then each report in it. A sensor with nothing in the span is left out.
type recorder struct {
	every    map[string]time.Duration
	since    map[string]time.Time // when a sensor's first report was, for one that is new
	calls    int
	most     int
	failFrom int // the call that fails, and all after it; 0 for none
}

func (r *recorder) call(_ context.Context, cmd map[string]any) (json.RawMessage, error) {
	r.calls++
	if r.failFrom > 0 && r.calls >= r.failFrom {
		return nil, errors.New("gone")
	}
	from, _ := time.Parse(time.RFC3339Nano, cmd["start_time"].(string))
	to, _ := time.Parse(time.RFC3339Nano, cmd["end_time"].(string))
	var parts []string
	for _, id := range cmd["entity_ids"].([]string) {
		every := r.every[id]
		var b strings.Builder
		for at := from.Truncate(every); !at.After(to); at = at.Add(every) {
			if at.Before(r.since[id]) {
				continue
			}
			if b.Len() > 0 {
				b.WriteByte(',')
			}
			// The value is the hours since the epoch, so that a point says where it belongs.
			fmt.Fprintf(&b, `{"s":"%.4f","lu":%.3f}`, float64(at.Unix())/3600, float64(at.UnixMilli())/1000)
		}
		if b.Len() == 0 {
			continue
		}
		parts = append(parts, fmt.Sprintf("%q:[%s]", id, b.String()))
	}
	raw := []byte("{" + strings.Join(parts, ",") + "}")
	r.most = max(r.most, len(raw))
	return raw, nil
}

// lineOf checks a graph's line is where its sensor was, as far as every (plus what thinning takes) allows.
func lineOf(t *testing.T, name string, pts []point, hours int, every time.Duration, from float64) {
	t.Helper()
	for i := 1; i < len(pts); i++ {
		if pts[i].at.Before(pts[i-1].at) {
			t.Fatalf("%s: point %d is older than the one before it", name, i)
		}
	}
	if len(pts) > historyMost {
		t.Errorf("%s: %d points kept", name, len(pts))
	}
	const n = 100
	now := float64(time.Now().Unix()) / 3600
	slack := every.Hours() + float64(hours)/(historyMost/2) + 0.01
	for i, v := range buckets(pts, hours, n) {
		at := now - float64(hours)*(1-float64(i+1)/n)
		if now-at > from {
			continue
		}
		if math.IsNaN(v) || at-v > slack || v-at > 0.01 {
			t.Fatalf("%s: %.1f hours ago it draws %.2f hours off", name, now-at, at-v)
		}
	}
}

// Ten days of sensors that report every 10 seconds come whole, every day of them, in answers far under what the
// connection takes; asked for at once they were 18 MB, which ended it (#1360).
func TestLongGraphsComeInPieces(t *testing.T) {
	r := &recorder{every: map[string]time.Duration{}}
	var ids []string
	for i := range 6 {
		id := fmt.Sprintf("sensor.busy%d", i)
		ids = append(ids, id)
		r.every[id] = 10 * time.Second
	}
	ids = append(ids, "sensor.slow")
	r.every["sensor.slow"] = 6 * time.Hour
	got := loadHours(t.Context(), r.call, ids, 240)
	for _, id := range ids {
		lineOf(t, id, got[id], 240, r.every[id], 240)
	}
	if r.most > 4*historyAim {
		t.Errorf("an answer of %d bytes", r.most)
	}
	t.Logf("%d calls, the largest %d bytes", r.calls, r.most)
}

// What people have today is as it was: a day of one report a second, and a week of a slow sensor in few calls.
func TestTodaysGraphsAreAllThere(t *testing.T) {
	r := &recorder{every: map[string]time.Duration{"sensor.power": time.Second}}
	lineOf(t, "power", loadHours(t.Context(), r.call, []string{"sensor.power"}, 24)["sensor.power"], 24, time.Second, 24)

	r = &recorder{every: map[string]time.Duration{"sensor.day": 24 * time.Hour, "sensor.temp": 5 * time.Minute}}
	got := loadHours(t.Context(), r.call, []string{"sensor.day", "sensor.temp"}, 168)
	lineOf(t, "day", got["sensor.day"], 168, 24*time.Hour, 168)
	lineOf(t, "temp", got["sensor.temp"], 168, 5*time.Minute, 168)
	if r.calls > 3 {
		t.Errorf("%d calls for a week of two slow sensors", r.calls)
	}
}

// A sensor that reports too often for its span gets a shorter line, and the ones beside it keep theirs.
func TestATooBusySensorIsCutAlone(t *testing.T) {
	r := &recorder{every: map[string]time.Duration{"sensor.busy": time.Second, "sensor.temp": 5 * time.Minute}}
	got := loadHours(t.Context(), r.call, []string{"sensor.busy", "sensor.temp"}, 168)
	lineOf(t, "busy", got["sensor.busy"], 168, time.Second, 24)
	lineOf(t, "temp", got["sensor.temp"], 168, 5*time.Minute, 168)
	if oldest := time.Since(got["sensor.busy"][0].at); oldest > 100*time.Hour {
		t.Errorf("read %v of a report a second", oldest)
	}
}

// When Home Assistant stops answering, what was read is drawn, a sensor that did not change in it included.
func TestAGraphCutShortKeepsWhatWasRead(t *testing.T) {
	r := &recorder{every: map[string]time.Duration{"sensor.temp": 5 * time.Minute, "sensor.still": 1000 * time.Hour}, failFrom: 2}
	got := loadHours(t.Context(), r.call, []string{"sensor.temp", "sensor.still"}, 168)
	lineOf(t, "temp", got["sensor.temp"], 168, 5*time.Minute, 2.9)
	if len(got["sensor.still"]) == 0 {
		t.Error("no line for a sensor that kept its state")
	}
}

// A sensor that is new, or was not there for a while, has nothing before its first report. Its line is in order
// all the same, and drawn from there on.
func TestANewSensorsLineIsInOrder(t *testing.T) {
	now := time.Now()
	r := &recorder{every: map[string]time.Duration{"sensor.new": 5 * time.Minute, "sensor.temp": 5 * time.Minute},
		since: map[string]time.Time{"sensor.new": now.Add(-10 * time.Hour)}}
	got := loadHours(t.Context(), r.call, []string{"sensor.new", "sensor.temp"}, 48)
	lineOf(t, "new", got["sensor.new"], 48, 5*time.Minute, 9.9)
	lineOf(t, "temp", got["sensor.temp"], 48, 5*time.Minute, 48)
	if r.calls < 2 {
		t.Errorf("%d calls: not read in pieces, so this showed nothing", r.calls)
	}
}

// A sensor with nothing to say takes few calls, however long the graph.
func TestAQuietWeekIsFewCalls(t *testing.T) {
	r := &recorder{every: map[string]time.Duration{"sensor.none": time.Hour},
		since: map[string]time.Time{"sensor.none": time.Now().Add(time.Hour)}}
	loadHours(t.Context(), r.call, []string{"sensor.none"}, 168)
	if r.calls > 3 {
		t.Errorf("%d calls for a week with nothing in it", r.calls)
	}
}

// Once the time is up, nothing more is asked for.
func TestNoHistoryIsAskedForOutOfTime(t *testing.T) {
	r := &recorder{every: map[string]time.Duration{"sensor.a": time.Hour, "sensor.b": time.Hour, "sensor.c": time.Hour}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	loadHistory(ctx, r.call, map[string]int{"sensor.a": 6, "sensor.b": 12, "sensor.c": 48})
	if r.calls != 0 {
		t.Errorf("%d calls after the time was up", r.calls)
	}
}
