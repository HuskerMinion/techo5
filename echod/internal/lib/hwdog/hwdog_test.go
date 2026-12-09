package hwdog

import (
	"testing"
	"time"
)

func TestTheWatchdogIsFedWellInsideItsTimeout(t *testing.T) {
	for _, c := range []struct {
		t    int
		want time.Duration
	}{{60, 29 * time.Second}, {31, 14500 * time.Millisecond}, {2, time.Second}, {0, time.Second}} {
		if got := feedEvery(c.t); got != c.want {
			t.Errorf("feedEvery(%d) = %v, want %v", c.t, got, c.want)
		}
	}
}

func TestNoWatchdogNoFeeding(t *testing.T) {
	old := Path
	Path = t.TempDir() + "/none"
	defer func() { Path = old }()
	stop, _, err := Start()
	if err != ErrNone {
		t.Fatalf("err = %v, want ErrNone", err)
	}
	stop()
}
