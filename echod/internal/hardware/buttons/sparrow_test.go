//go:build !dot && !spot && !panel

package buttons

import (
	"context"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/input"
)

// When a node fails, Run returns so the supervisor can reopen the nodes, and a board's poller stops
// with it: one left running beside the next run's would count every press twice and turn a move of
// the Smart Clock's microphone switch into a double tap.
func TestABoardPollerStopsWhenANodeFails(t *testing.T) {
	defer func(f func(context.Context, *Controller) error) { boardPoll = f }(boardPoll)
	stopped := make(chan struct{})
	boardPoll = func(ctx context.Context, _ *Controller) error {
		<-ctx.Done()
		close(stopped)
		return nil
	}
	c := &Controller{devices: []*input.Device{evdevRecords(t)}} // no records: its reader ends at once
	done := make(chan struct{})
	go func() {
		c.Run(context.Background())
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return when its node ended")
	}
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("the board's poller kept running after Run returned")
	}
}

// The Smart Clock's touchscreen is not read as buttons.
func TestTheSmartClockTouchscreenIsNotButtons(t *testing.T) {
	if !notButtons["mtk-tpd"] {
		t.Error("mtk-tpd would be read as buttons")
	}
}
