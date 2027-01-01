package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// Group runs a set of services and keeps them running.
//
// Services are started in the order they were added and stopped in reverse, which is the only
// ordering there is: there is no dependency graph, because the order is short, fixed, and easier to
// read as a list than to derive. Anything that needs to wait for another service waits on a signal of
// its own rather than on being constructed later.
type Group struct {
	mu         sync.Mutex
	entries    []*entry
	started    bool
	stopping   bool
	beforeWait func()
}

type entry struct {
	svc    Service
	policy policy

	mu       sync.Mutex
	state    State
	err      error
	restarts int
	since    time.Time
}

// New makes an empty group.
func New() *Group { return &Group{} }

// Add registers a service. It is not started until Run.
func (g *Group) Add(svc Service, opts ...Option) {
	p := defaults()
	for _, o := range opts {
		o(&p)
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if g.started {
		// Adding after Run would silently never start, which is worse than saying so.
		slog.Error("service added after the group started", "service", svc.Name())
		return
	}
	g.entries = append(g.entries, &entry{
		svc:    svc,
		policy: p,
		state:  StateWaiting,
		since:  time.Now(),
	})
}

// SetBeforeWait connects one resident shutdown callback to both normal stop
// and required-service early failure, before any blocked Run is joined.
func (g *Group) SetBeforeWait(f func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.started {
		panic("service: late shutdown hook")
	}
	g.beforeWait = f
}

// Run starts everything and blocks until ctx is canceled and every service has stopped.
//
// A required service that cannot be acquired is fatal: Run returns its error without starting what
// follows, because a device missing something it cannot work without is better off restarting than
// limping. Anything else that fails is recorded and the rest carry on.
func (g *Group) Run(ctx context.Context) error {
	g.mu.Lock()
	if g.started {
		g.mu.Unlock()
		return errors.New("service: group already running")
	}
	g.started = true
	entries := append([]*entry(nil), g.entries...)
	g.mu.Unlock()

	// A required Start failure also has to cancel already-running services,
	// not merely invoke the pre-Wait ASP hook.
	running, cancel := context.WithCancel(ctx)
	defer cancel()

	var wg sync.WaitGroup
	started := make([]*entry, 0, len(entries))

	for _, e := range entries {
		// Acquire before running, in order, so a service that has to take a device off Android does
		// it while nothing else is competing for it.
		began := time.Now()
		if err := e.start(running); err != nil {
			e.set(StateFailed, err)
			if e.policy.required {
				cancel()
				slog.Error("required service unavailable, giving up", "service", e.svc.Name(), "err", err)
				g.stop(started, &wg)
				return fmt.Errorf("service: %s: %w", e.svc.Name(), err)
			}
			if e.policy.retryStart && e.policy.restart && !errors.Is(err, ErrAbsent) {
				e.set(StateRetrying, err)
				slog.Error("service unavailable, trying again", "service", e.svc.Name(), "err", err)
				started = append(started, e)
				wg.Add(1)
				safe.Go("service "+e.svc.Name(), func() {
					defer wg.Done()
					wait := e.policy.backoff
					if !e.reacquire(running, &wait) {
						e.set(StateStopped, nil)
						return
					}
					slog.Info("service started late", "service", e.svc.Name(), "after", time.Since(began).Round(time.Second))
					g.supervise(running, e)
				})
				continue
			}
			slog.Error("service unavailable, continuing without it", "service", e.svc.Name(), "err", err)
			continue
		}
		slog.Info("service started", "service", e.svc.Name(), "in", time.Since(began).Round(time.Millisecond))
		started = append(started, e)

		wg.Add(1)
		safe.Go("service "+e.svc.Name(), func() {
			defer wg.Done()
			g.supervise(running, e)
		})
	}

	<-ctx.Done()
	cancel()
	g.stop(started, &wg)
	return nil
}

// stop waits for the running services to return, then closes them in reverse order.
func (g *Group) stop(started []*entry, wg *sync.WaitGroup) {
	g.mu.Lock()
	g.stopping = true
	beforeWait := g.beforeWait
	g.mu.Unlock()

	if beforeWait != nil {
		beforeWait()
	}
	wg.Wait()

	for i := len(started) - 1; i >= 0; i-- {
		started[i].close()
	}
}

// run calls a service and turns a panic into an error, so the restart policy covers it. Recovering
// any further out would take the loop below with it, and the service would be gone for the life of
// the process rather than restarted.
func run(ctx context.Context, svc Service) (err error) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("recovered from a panic",
				"in", "service "+svc.Name(), "panic", r, "stack", string(debug.Stack()))
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return svc.Run(ctx)
}

// ErrRestart is a service asking to be started again. It is not a fault: the supervisor restarts it
// from the shortest delay, without walking the backoff up and without an error in the log.
//
// It exists because some services stop on purpose. The capture service is the one that does: on a
// board whose mute latch resets the microphone chip, the daemon hands the capture device back so the
// stream can be opened again, and the read already waiting in the kernel fails as the descriptor
// goes. That read error is the mechanism working, not a crash, and reporting it as a crash both
// misleads whoever reads the log and counts against a service that is behaving.
var ErrRestart = errors.New("restart requested")

// ErrAbsent is a Start saying that the device does not have what the service wants, so that trying again
// is no use.
var ErrAbsent = errors.New("not present on this device")

// supervise runs one service, restarting it if that is its policy.
func (g *Group) supervise(ctx context.Context, e *entry) {
	wait := e.policy.backoff

	for {
		e.set(StateRunning, nil)
		began := time.Now()

		err := run(ctx, e.svc)
		ran := time.Since(began)

		if ctx.Err() != nil {
			e.set(StateStopped, nil)
			slog.Info("service stopped", "service", e.svc.Name(), "ran", ran.Round(time.Second))
			return
		}
		if err == nil {
			// Finished on its own, which is what a one-shot service does.
			e.set(StateStopped, nil)
			slog.Info("service finished", "service", e.svc.Name())
			return
		}

		if !e.policy.restart {
			e.set(StateFailed, err)
			slog.Error("service failed", "service", e.svc.Name(), "err", err)
			return
		}

		// Asked for rather than fallen over: see ErrRestart.
		asked := errors.Is(err, ErrRestart)

		// A service that stayed up a good while is having a bad moment rather than a bad life, so it
		// starts again from the shortest delay. So does one that asked to be restarted.
		if asked || ran >= e.policy.steady {
			wait = e.policy.backoff
		}

		if asked {
			e.set(StateRetrying, nil)
			slog.Info("service restarting as asked", "service", e.svc.Name(),
				"ran", ran.Round(time.Millisecond), "in", wait)
		} else {
			e.set(StateRetrying, err)
			slog.Error("service failed, restarting", "service", e.svc.Name(),
				"err", err, "ran", ran.Round(time.Millisecond), "in", wait)
		}

		if !e.reacquire(ctx, &wait) {
			e.set(StateStopped, nil)
			return
		}
		e.countRestart()
		slog.Info("service restarted", "service", e.svc.Name(), "restarts", e.status().Restarts)
	}
}

// reacquire waits out the backoff and starts the service again, going round once more for as long as
// Start keeps failing. It reports false only when the context ended, and the caller then stops.
//
// Looping here rather than falling back into supervise is the point: a service whose Start failed has
// not got its device, its socket or its listener back, so Run would be called on a half-built service
// and reach a nil field on its first line. That panic is caught by run's recover, which makes a
// failed acquire look like a service that crashed and gets it counted as a restart — a restart policy
// standing in for the thing not being available yet. Waiting for an acquire that works keeps the
// backoff honest and the logs readable.
//
// The same failure is logged once an hour: every line is a write to flash, and this can go on for days.
func (e *entry) reacquire(ctx context.Context, wait *time.Duration) bool {
	var told string
	var toldAt time.Time
	for {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(*wait):
		}

		if next := *wait * 2; next <= e.policy.maxBackoff {
			*wait = next
		} else {
			*wait = e.policy.maxBackoff
		}

		// Let go of whatever it was holding before asking for it again: the point of a restart is
		// usually to re-acquire a device, and holding the old handle would refuse it.
		e.close()

		if err := e.start(ctx); err != nil {
			e.set(StateRetrying, err)
			if err.Error() != told || time.Since(toldAt) >= time.Hour {
				told, toldAt = err.Error(), time.Now()
				slog.Error("service could not be reacquired", "service", e.svc.Name(), "err", err)
			}
			continue
		}
		return true
	}
}

// Status is what every service is doing.
func (g *Group) Status() []Status {
	g.mu.Lock()
	entries := append([]*entry(nil), g.entries...)
	g.mu.Unlock()

	out := make([]Status, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.status())
	}
	return out
}

func (e *entry) start(ctx context.Context) error {
	s, ok := e.svc.(Starter)
	if !ok {
		return nil
	}
	return s.Start(ctx)
}

func (e *entry) close() {
	c, ok := e.svc.(Closer)
	if !ok {
		return
	}
	if err := c.Close(); err != nil {
		slog.Warn("closing a service failed", "service", e.svc.Name(), "err", err)
	}
}

func (e *entry) set(s State, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.state, e.err, e.since = s, err, time.Now()
}

func (e *entry) countRestart() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.restarts++
}

func (e *entry) status() Status {
	e.mu.Lock()
	defer e.mu.Unlock()

	return Status{
		Name:     e.svc.Name(),
		State:    e.state,
		Err:      e.err,
		Restarts: e.restarts,
		Since:    e.since,
	}
}
