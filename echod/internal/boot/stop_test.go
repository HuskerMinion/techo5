package boot

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/service"
)

// untilStopped is a service that runs until its context ends, as the screen does.
type untilStopped struct {
	up  chan context.Context
	err error
}

func (*untilStopped) Name() string { return "until stopped" }

func (u *untilStopped) Start(context.Context) error { return u.err }

func (u *untilStopped) Run(ctx context.Context) error {
	u.up <- ctx
	<-ctx.Done()
	return nil
}

// The camera is put away while the screen and the rest still run, not as they go.
func TestTheCameraIsClosedBeforeTheServicesStop(t *testing.T) {
	was := closeCamera
	t.Cleanup(func() { closeCamera = was })

	svc := &untilStopped{up: make(chan context.Context, 1)}
	group := service.New()
	group.Add(svc)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var inner context.Context
	closed := 0
	closeCamera = func() {
		closed++
		time.Sleep(20 * time.Millisecond) // long enough for a stop that did not wait to show
		if inner.Err() != nil {
			t.Error("the services were told to stop before the camera was closed")
		}
	}

	var restarting string
	ended := make(chan error, 1)
	go func() { ended <- run(ctx, group, &restarting) }()
	inner = <-svc.up
	cancel()
	select {
	case err := <-ended:
		if err != nil || closed != 1 {
			t.Errorf("ended with %v, the camera closed %d times, want once and no error", err, closed)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the services were never told to stop")
	}
}

// A start that fails for good has no order to keep, but still puts the camera away.
func TestTheCameraIsClosedAfterAFailedStart(t *testing.T) {
	was := closeCamera
	t.Cleanup(func() { closeCamera = was })
	closed := 0
	closeCamera = func() { closed++ }

	group := service.New()
	group.Add(&untilStopped{err: errors.New("no device")}, service.Required())
	var restarting string
	if err := run(context.Background(), group, &restarting); err == nil || closed != 1 {
		t.Errorf("ended with %v, the camera closed %d times, want an error and once", err, closed)
	}
}
