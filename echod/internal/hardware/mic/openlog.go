//go:build (!dot && !spot && !panel) || donut || cannoli || lidar

package mic

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// openLogEvery is how often the same trouble while opening the capture is logged as one.
const openLogEvery = time.Hour

// openLog says what goes wrong while the capture is opened, the same line once in openLogEvery and at
// Debug in between: an open that fails is tried again every 30 s, for days if need be, and each warning
// is a write to flash at once.
var openLog = opening{now: time.Now, log: slog.Log}

type opening struct {
	now func() time.Time
	log func(ctx context.Context, level slog.Level, msg string, args ...any)

	mu   sync.Mutex
	told map[string]time.Time
}

func (o *opening) warn(msg string, args ...any)  { o.say(slog.LevelWarn, msg, args) }
func (o *opening) error(msg string, args ...any) { o.say(slog.LevelError, msg, args) }

func (o *opening) say(level slog.Level, msg string, args []any) {
	line, now := fmt.Sprintln(append([]any{msg}, args...)...), o.now()
	o.mu.Lock()
	if at, ok := o.told[line]; ok && now.Sub(at) < openLogEvery {
		level = slog.LevelDebug
	} else {
		// What is old goes, so that lines which differ every time do not pile up.
		for l, at := range o.told {
			if now.Sub(at) >= openLogEvery {
				delete(o.told, l)
			}
		}
		if o.told == nil {
			o.told = map[string]time.Time{}
		}
		o.told[line] = now
	}
	o.mu.Unlock()
	o.log(context.Background(), level, msg, args...)
}
