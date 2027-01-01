//go:build !dot || donut || cannoli || lidar || iris || octave

package speaker

import (
	"testing"
	"time"
)

// Every board but the Echo 2nd gen keeps the 10 s its amplifier was tried with (techo5-dot#93), and the
// jack's sleep is 10 s everywhere.
func TestOtherBoardsKeepTenSeconds(t *testing.T) {
	if got := ampIdleAfter(); got != 10*time.Second {
		t.Fatalf("ampIdleAfter %v, want 10s", got)
	}
	if jackIdleAfter != 10*time.Second {
		t.Fatalf("jackIdleAfter %v, want 10s", jackIdleAfter)
	}
}
