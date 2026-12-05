package streaming

import (
	"testing"
	"time"
)

func TestAirPlayPosition(t *testing.T) {
	now := time.Now()
	p, ok := airplayPosition("Song", "1000/442000/8821000", now)
	if !ok || p.Pos != 10*time.Second || p.Dur != 200*time.Second {
		t.Fatalf("ten seconds into two hundred: %+v %v", p, ok)
	}
	// The frame numbers wrap around.
	p, ok = airplayPosition("Song", "4294923196/0/837900", now)
	if !ok || p.Pos != time.Second || p.Dur != 20*time.Second {
		t.Fatalf("across the wrap: %+v %v", p, ok)
	}
	for _, bad := range []string{"", "1/2", "a/b/c", "5/5/5"} {
		if _, ok := airplayPosition("Song", bad, now); ok {
			t.Errorf("%q was taken", bad)
		}
	}
}
