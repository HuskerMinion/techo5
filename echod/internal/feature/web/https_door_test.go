package web

import (
	"bytes"
	"io"
	"log/slog"
	"strings"
	"testing"
)

// An IPv6 door that cannot be made (no ip6tables-legacy) is said once, not every round; IPv4 still opens,
// and an IPv6 door that opens again lets the next failure be said.
func TestIPv6DoorFailureIsSaidOnce(t *testing.T) {
	oldRun, oldOn, oldLog := doorRun, doorOn, slog.Default()
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { doorRun, doorOn = oldRun, oldOn; slog.SetDefault(oldLog); doorV6Failed.Store(false) })
	doorOn = func() bool { return true }
	v6ok := false
	doorRun = func(tool string, args ...string) error {
		if tool == doorTools[1] && !v6ok {
			return io.ErrClosedPipe
		}
		if args[0] == "-C" {
			return io.ErrClosedPipe // never there: every round adds
		}
		return nil
	}
	said := func() int { return strings.Count(buf.String(), "for IPv6") }
	for range 3 {
		if err := httpsDoor(true); err != nil {
			t.Fatalf("an IPv6 failure failed the door: %v", err)
		}
	}
	if n := said(); n != 1 {
		t.Fatalf("the IPv6 failure was said %d times in 3 rounds, want 1:\n%s", n, buf.String())
	}
	v6ok = true
	httpsDoor(true)
	v6ok = false
	httpsDoor(true)
	if n := said(); n != 2 {
		t.Errorf("a failure after IPv6 opened again was said %d times in all, want 2", n)
	}
}
