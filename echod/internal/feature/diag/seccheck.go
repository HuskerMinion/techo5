package diag

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/lib/seccheck"
)

// secCheckEvery is how often the on-device security and eMMC self-check runs in the background,
// matching flashEvery: the first sample after start runs at once so Home Assistant has the verdict
// immediately, and unchanged states are not republished to Home Assistant's recorder.
const secCheckEvery = 10 * time.Minute

// sharedSecBootCache caches boot-invariant kernel probes (/dev/mem STRICT_DEVMEM and /proc/config.gz)
// across periodic sensor runs and diagnostics bundles so /dev/mem is probed at most once per boot.
var sharedSecBootCache seccheck.BootCache

// secBundleEnv builds the environment Bundle()'s "security check" section inspects; tests swap it.
var secBundleEnv = liveSecCheckEnv

func liveSecCheckEnv() seccheck.Env {
	c := config.Get()
	_, jumpErr := os.Stat("/run/techo5-airplay2-jump")
	return seccheck.Env{
		Root:           "/",
		Board:          layout.Board,
		OnAndroid:      layout.OnAndroid(),
		SSHEnabled:     c.Security.SSH,
		AirPlay2Active: c.Streaming.AirPlay && !c.Streaming.AirPlayClassic && jumpErr == nil,
		Cache:          &sharedSecBootCache,
	}
}

type secCheck struct {
	sensor    *esphome.TextSensor
	makeEnv   func() seccheck.Env
	mu        sync.Mutex
	sampledAt time.Time
	inFlight  atomic.Bool
}

// newSecCheck publishes the sensor only where the check is strict (seccheck.Strict): on the vendor
// kernels it would read "fail" on every unit for how the device is built. The command and the
// diagnostics download still report the details everywhere.
func newSecCheck() *secCheck {
	disabled := runtime.GOOS == "android" || layout.OnAndroid() || !coresHere ||
		!seccheck.Strict(seccheck.Env{Root: "/", Board: layout.Board})
	return newSecCheckWithEnv(liveSecCheckEnv, disabled)
}

func newSecCheckWithEnv(makeEnv func() seccheck.Env, disabled bool) *secCheck {
	if disabled {
		return &secCheck{}
	}
	return &secCheck{
		makeEnv: makeEnv,
		sensor: &esphome.TextSensor{
			Base: esphome.Base{
				ObjectID: "security_check",
				Name:     "Security check",
				Icon:     "mdi:shield-check",
				Category: esphome.CategoryDiagnostic,
			},
		},
	}
}

func (s *secCheck) entities() []esphome.Entity {
	if s == nil || s.sensor == nil {
		return nil
	}
	return []esphome.Entity{s.sensor}
}

func (s *secCheck) due(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sampledAt.IsZero() || now.Sub(s.sampledAt) >= secCheckEvery
}

// sampleAsync triggers a background self-check when due so slow wpa_cli or procfs walks never
// stall the fast CPU/memory/temperature metrics loop in Diag.Sample().
func (s *secCheck) sampleAsync(now time.Time) {
	if s == nil || s.sensor == nil || s.makeEnv == nil || !s.due(now) {
		return
	}
	if !s.inFlight.CompareAndSwap(false, true) {
		return
	}
	safe.Go("security check", func() {
		defer s.inFlight.Store(false)
		s.sample(now)
	})
}

func (s *secCheck) sample(now time.Time) {
	if s == nil || s.sensor == nil || s.makeEnv == nil {
		return
	}
	if !s.due(now) {
		return
	}
	env := s.makeEnv()
	if flag.Lookup("test.v") != nil && env.IsDefaultRoot() {
		return
	}
	if env.Cache == nil {
		env.Cache = &sharedSecBootCache
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	rep := seccheck.Run(ctx, env)

	s.mu.Lock()
	s.sampledAt = now
	state := rep.SensorState()
	changed := s.sensor.Get() != state
	if changed {
		s.sensor.Set(state)
	}
	s.mu.Unlock()

	if changed && !rep.Passed() {
		slog.Warn("security self-check failed", "failed", rep.FailedIDs())
	}
}

func secBundleSummary(ctx context.Context) string {
	if !coresHere || runtime.GOOS == "android" || layout.OnAndroid() {
		return ""
	}
	env := secBundleEnv()
	if flag.Lookup("test.v") != nil && env.IsDefaultRoot() {
		return ""
	}
	if env.Cache == nil {
		env.Cache = &sharedSecBootCache
	}
	rep := seccheck.Run(ctx, env)
	return rep.FormatText()
}
