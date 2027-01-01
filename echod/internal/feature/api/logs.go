package api

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	proto "github.com/ygelfand/go-esphome-device/api"

	"github.com/HuskerMinion/techo5/echod/internal/android/logd"
)

// waitForReader is how often to look for a client having subscribed. Nothing is lost while waiting,
// so checking often buys nothing.
const waitForReader = time.Second

// logSender is where a line goes: the server, or a test's record of what was sent.
type logSender interface {
	LogsSubscribed() bool
	Log(level proto.LogLevel, line string)
}

// pipeLogs sends the device's log to whoever subscribed, which is how it reaches Home Assistant's own
// log. How much arrives is Home Assistant's to decide: it asks for a level.
//
// The lines come by channel because sending them is a socket write, on whatever goroutine logged.
func (a *API) pipeLogs(ctx context.Context) {
	pipeLines(ctx, logd.Lines(), func() logSender { return a.server() })
}

func pipeLines(ctx context.Context, lines <-chan logd.Line, to func() logSender) {
	subscribed := false
	for {
		// Until something is listening there is nowhere to put a line, so they are left in the buffer
		// rather than drained into nothing. What waits there is the most recent of them, which is how
		// Home Assistant gets the log from before it connected — including the boot.
		if !to().LogsSubscribed() {
			subscribed = false
			select {
			case <-ctx.Done():
				return
			case <-time.After(waitForReader):
			}
			continue
		}
		if !subscribed {
			subscribed = true
			sendBacklog(lines, to())
		}

		select {
		case <-ctx.Done():
			return
		case l := <-lines:
			if l.Dropped > 0 {
				to().Log(proto.LogLevel_LOG_LEVEL_WARN, fmt.Sprintf("%d log lines dropped", l.Dropped))
			}
			to().Log(logLevel(l.Level), l.Text)
		}
	}
}

// sendBacklog sends what waited for a subscriber. The buffer keeps only the newest lines, so once it
// has filled nearly every line in it carries a drop of one: history given up by design, not a gap in a
// live log. Their drops go ahead of the backlog as one line at INFO rather than a warning per line,
// which at Home Assistant's default level is all that would show (#871).
func sendBacklog(lines <-chan logd.Line, to logSender) {
	var backlog []logd.Line
	var dropped uint64
drain:
	for {
		select {
		case l := <-lines:
			dropped += l.Dropped
			backlog = append(backlog, l)
		default:
			break drain
		}
	}
	if dropped > 0 {
		to.Log(proto.LogLevel_LOG_LEVEL_INFO,
			fmt.Sprintf("%d older log lines were dropped before this subscription", dropped))
	}
	for _, l := range backlog {
		to.Log(logLevel(l.Level), l.Text)
	}
}

func logLevel(l slog.Level) proto.LogLevel {
	switch {
	case l >= slog.LevelError:
		return proto.LogLevel_LOG_LEVEL_ERROR
	case l >= slog.LevelWarn:
		return proto.LogLevel_LOG_LEVEL_WARN
	case l >= slog.LevelInfo:
		return proto.LogLevel_LOG_LEVEL_INFO
	}
	return proto.LogLevel_LOG_LEVEL_DEBUG
}
