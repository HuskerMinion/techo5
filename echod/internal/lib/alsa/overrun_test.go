package alsa

import (
	"errors"
	"syscall"
	"testing"
)

// Only a stream that runs again is an overrun got over; one that does not has to reach the caller as
// something else, or it reads EPIPE for ever.
func TestAnOverrunThatIsNotGotOverIsAnotherError(t *testing.T) {
	ok := func() error { return nil }
	bad := func() error { return syscall.EIO }

	if err := overrun(ok, ok); !errors.Is(err, ErrOverrun) {
		t.Errorf("a stream running again: %v, want ErrOverrun", err)
	}
	started := false
	err := overrun(bad, func() error { started = true; return nil })
	if errors.Is(err, ErrOverrun) || !errors.Is(err, syscall.EIO) {
		t.Errorf("prepare failed: %v, want its own error", err)
	}
	if started {
		t.Error("started a stream that could not be prepared")
	}
	if err := overrun(ok, bad); errors.Is(err, ErrOverrun) || !errors.Is(err, syscall.EIO) {
		t.Errorf("start failed: %v, want its own error", err)
	}
}
