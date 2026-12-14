//go:build !dot && !spot && !panel

package speaker

import (
	"context"
	"errors"
	"testing"
)

func TestCronosPlaybackChoice(t *testing.T) {
	bad := errors.New("no playback stream")
	cases := []struct {
		name            string
		mainline, found bool
		err             error
		want            playChoice
	}{
		{"4.9 card without the mainline name", false, false, nil, playLegacy},
		{"4.9 card with the name", false, true, nil, playFound},
		{"4.9 lookup failed", false, true, bad, playError},
		{"6.18 capture-only card", true, true, bad, playNone},
		{"6.18 no card at all", true, false, nil, playNone},
		{"6.18 with playback later", true, true, nil, playFound},
	}
	for _, c := range cases {
		if got := cronosPlayback(c.mainline, c.found, c.err); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
}

// Without playback, Start succeeds, holds nothing, and Run idles until told to stop.
func TestStartWithoutPlaybackIdles(t *testing.T) {
	p := &Player{}
	p.noPlayback = true
	ctx, cancel := ctxCancel()
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
}

// On the 6.18 cronos there is no DRAM hold, no codec writes and no playback front end to name; the
// 4.9 values are checked in paths_cronos_test.go. Both are independent of the host kernel.
func TestCronosValuesByKernel(t *testing.T) {
	if cronosDRAMHold(true) != "" || cronosPlaybackDevice(true) != 0 || len(cronosBoardInit(true)) != 0 {
		t.Error("6.18 cronos must have no DRAM hold, device 0 and no init writes")
	}
	if cronosDRAMHold(false) == "" || cronosPlaybackDevice(false) != 23 || len(cronosBoardInit(false)) == 0 {
		t.Error("4.9 cronos values changed")
	}
}

func ctxCancel() (context.Context, context.CancelFunc) {
	return context.WithCancel(context.Background())
}
