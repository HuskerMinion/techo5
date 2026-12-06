//go:build !dot || donut || cannoli

package speaker

import (
	"testing"
	"time"
)

// Every board but the Echo 2nd gen keeps the 10 s its amplifier was tried with (techo5-dot#93).
func TestOtherBoardsKeepTenSeconds(t *testing.T) {
	if idleAfter != idleAfterDefault || idleAfterDefault != 10*time.Second {
		t.Fatalf("idleAfter %v, want 10s", idleAfter)
	}
}
