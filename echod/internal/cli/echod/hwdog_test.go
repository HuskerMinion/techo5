package echod

import "testing"

// Only boards whose watchdog lets go again on a stop on purpose are fed: on another, an update would end in a
// reset.
func TestTheBoardsWhoseWatchdogTheDaemonFeeds(t *testing.T) {
	for board, want := range map[string]bool{
		"cronos": true, "checkers": true, "crown": true, "rook": true, "amber": true, "lidar": true,
		"donut": false, "cannoli": false, "brownie": false, "laser": false, "churro": false, "": false,
	} {
		if got := hwdogBoard(board); got != want {
			t.Errorf("%q: %v, want %v", board, got, want)
		}
	}
}
