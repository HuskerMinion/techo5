package vendorwake

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/sandbox"
)

// The wake word the unit's own Amazon engine offers. It is a choice of its own beside our "Alexa"
// (owner, 2026-12-13): the same word, heard by Amazon's engine instead of our model, until it is
// measured better and becomes the default.
const (
	WordID     = "vendor_alexa" // wake.VendorPrefix + "alexa"; this package stays free of lib/wake (and TFLite) for vendorwake-exec
	WordPhrase = "Alexa (Amazon's engine)"

	// wordKeyword is the keyword the word's model set reports for the word itself.
	wordKeyword = "ALEXA"
	// stopKeyword is the follow-up keyword the ALEXA model set reports right after the word itself.
	stopKeyword = "STOP"
	// stopWindowSamples is how long after an accepted ALEXA wake a following STOP may end, in
	// 16 kHz helper samples (2 s): matches detect's addonStopWindow for "<word>, stop" said as one
	// phrase, leaving room for a short pause while ignoring stray later STOP reports.
	stopWindowSamples = 2 * sandbox.SampleRate
	// Locale is the fallback keyword model set the helper loads when the device's language has no model
	// on the unit.
	Locale = "en-US"

	// StoreDir is the Dots' device store, where the boot script and AdoptScript put the adopted engine.
	StoreDir = "/store/techo5"

	// AdoptScript is the board's own script that mounts its Fire OS system read-only, adopts the engine
	// into StoreDir and unmounts again (techo5-dot rootfs). Only Dot images have it.
	AdoptScript = "/usr/local/sbin/techo5-vendor-wake-adopt"
)

// Offerable is whether this image can run the vendor engine at all: the helper, its launcher and the
// board's adopt script are all there. Whether the unit's Fire OS has the engine is found out when
// somebody chooses the word (EnsureAdopted), not before, so no unit copies it unasked.
func Offerable() bool {
	for _, p := range []string{sandbox.DefaultHelperPath, sandbox.DefaultExecPath, AdoptScript} {
		if st, err := os.Stat(p); err != nil || !st.Mode().IsRegular() {
			return false
		}
	}
	return true
}

// Adopted is whether the store already holds the engine and the locale's keyword models.
func Adopted(store, locale string) bool {
	m, err := sandbox.DefaultManifest(locale)
	if err != nil {
		return false
	}
	st, err := os.Lstat(filepath.Join(store, DirName, filepath.FromSlash(strings.TrimPrefix(m, "/"))))
	return err == nil && st.Mode().IsRegular()
}

// TECHO5Build is the daemon's build string (layout.VersionString()), set by detect at start, handed to
// the adopt script as TECHO5_BUILD for the copy's manifest: this package does not import layout, to stay
// within vendorwake-exec's import allow-list.
var TECHO5Build string

// adoptScript is AdoptScript, a variable for tests.
var adoptScript = AdoptScript

// adoptRun runs AdoptScript; a test replaces it.
var adoptRun = func(ctx context.Context, locales string) (string, int, error) {
	cmd := exec.CommandContext(ctx, adoptScript, "--locales", locales)
	// Stopped (the word let go, the timeout, shutdown), the script gets SIGTERM rather than SIGKILL, so
	// its trap unmounts Fire OS, removes a ubiblock it made and frees the lock; the shell runs the trap
	// ([ring]'s check).
	// The script and what it starts are one process group, all sent SIGTERM: the copy ends at once and
	// the script's trap cleans up straight after (a lone shell would wait for its foreground copy).
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 30 * time.Second
	cmd.Env = append(os.Environ(), "TECHO5_BUILD="+TECHO5Build)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if ctx.Err() != nil {
		return out.String(), -1, ctx.Err()
	}
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code, err = ee.ExitCode(), nil
	}
	return out.String(), code, err
}

// errAdoptBusy is EnsureAdopted's answer while another copy holds the script's lock (often the one a
// moment ago for the same word, still tidying up after being let go).
//
//lint:ignore ST1005 the owner reads it as the wake word problem; Amazon is a name
var errAdoptBusy = errors.New("Amazon's engine is already being copied; try again in a minute")

// busyRetry is how long Runner waits between tries while the copy is busy, up to busyFor.
var busyRetry, busyFor = 5 * time.Second, 3 * time.Minute

// EnsureAdopted copies the engine from the unit's own Fire OS into the store when the requested
// locale is not there yet (owner, 2026-12-13: on choosing the word, with no restart; only units that
// choose it pay the write).
//
// When the requested locale's region is absent from the unit's Fire OS, it tries other regional
// variants of the same language present on the unit before falling back to Locale (en-US). Once an
// adoption attempt finds no model for a candidate locale, that absence is remembered (in memory and
// in the store next to the manifest) so later starts skip Fire OS adoption until the wanted locale
// changes or the store is re-adopted. It updates <store>/vendor-wake/want to match the active
// locale set; switching back to en-US removes want, causing a single boot-time re-adoption on the
// next reboot to drop unused extra models. The error is worded for the owner.
func EnsureAdopted(ctx context.Context, store, locale string) (string, error) {
	locale = strings.TrimSpace(locale)
	if locale == "" {
		locale = Locale
	}

	candidates := CandidateLocales(locale, "")
	stamp := storeStamp(store)
	missing := loadMissingLocales(store, stamp)

	var toAdopt []string
	if eff, known := ResolveKnown(store, locale); known {
		if Adopted(store, eff) {
			if eff != locale {
				slog.Info("vendor wake: using available locale", "requested", locale, "active", eff)
			}
			syncWantForActive(store, eff)
			return eff, nil
		}
		if missing[eff] {
			if Adopted(store, Locale) {
				slog.Info("vendor wake: requested locale not in Fire OS; falling back to default", "requested", locale, "active", Locale)
				syncWantForActive(store, Locale)
				return Locale, nil
			}
		} else {
			toAdopt = []string{eff}
		}
	}

	if len(toAdopt) == 0 {
		for _, cand := range candidates {
			if cand == Locale || !missing[cand] {
				toAdopt = append(toAdopt, cand)
			}
		}
		if len(toAdopt) == 0 {
			toAdopt = []string{Locale}
		}
	}

	if err := runAdoptScript(ctx, toAdopt); err != nil {
		return "", err
	}

	adopted := AdoptedLocales(store)
	active := SelectLocale(locale, "", adopted)

	// If Fire OS carries an unlisted regional variant for the requested language
	// (discovered now in manifest.json's available_locales), adopt it once.
	if active == Locale && localePrimary(locale) != "en" {
		if avail, ok := manifestAvailableLocales(store); ok {
			if extra := SelectLocale(locale, "", avail); extra != Locale && !slices.Contains(toAdopt, extra) {
				if err := runAdoptScript(ctx, []string{extra}); err != nil {
					return "", err
				}
				toAdopt = append(toAdopt, extra)
				adopted = AdoptedLocales(store)
				active = SelectLocale(locale, "", adopted)
			}
		}
	}

	var missed []string
	for _, cand := range toAdopt {
		if cand != Locale && !Adopted(store, cand) {
			missed = append(missed, cand)
		}
	}
	if len(missed) > 0 {
		recordMissingLocales(store, storeStamp(store), missed)
	}

	if active != Locale && Adopted(store, active) {
		if active != locale {
			slog.Info("vendor wake: requested region not in Fire OS; using same-language model", "requested", locale, "active", active)
		}
		syncWantForActive(store, active)
		return active, nil
	}
	if Adopted(store, Locale) {
		if locale != Locale {
			slog.Info("vendor wake: requested locale not in Fire OS; falling back to default", "requested", locale, "active", Locale)
		}
		syncWantForActive(store, Locale)
		return Locale, nil
	}
	//lint:ignore ST1005 the owner reads it as the wake word problem; Amazon is a name
	return "", fmt.Errorf("Amazon's engine was copied, but without the %s keyword models", Locale)
}

func runAdoptScript(ctx context.Context, locales []string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	out, code, err := adoptRun(ctx, strings.Join(locales, ","))
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("copying Amazon's engine from Fire OS took too long")
	}
	if err != nil {
		//lint:ignore ST1005 the owner reads it as the wake word problem; Amazon is a name
		return fmt.Errorf("Amazon's engine could not be copied from Fire OS: %w", err)
	}
	switch code {
	case 0:
		return nil
	case 5:
		return errors.New("this unit has no Fire OS left to take Amazon's engine from")
	case 6:
		return errors.New("this unit's Fire OS has no Amazon wake engine")
	case 4:
		return errAdoptBusy
	default:
		//lint:ignore ST1005 the owner reads it as the wake word problem; Amazon is a name
		return fmt.Errorf("Amazon's engine could not be copied from Fire OS (code %d): %s", code, lastLine(out))
	}
}

func syncWantForActive(store, active string) {
	if active == Locale {
		if err := WriteWantLocales(store, Locale); err != nil {
			slog.Warn("vendor wake: could not update wanted locales", "locale", Locale, "err", err)
		}
		return
	}
	// Only the locale in use: a first adoption may have copied several regions of the language
	// (es-US and es-MX), and boot.sh keeps what want lists, so the ones not in use drop out at the
	// next boot instead of staying on flash for good.
	if err := WriteWantLocales(store, active); err != nil {
		slog.Warn("vendor wake: could not update wanted locales", "locale", active, "err", err)
	}
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// helper is what Runner needs of a running sandboxed helper; a test replaces it.
type helper interface {
	Write(pcm []int16) error
	Lines() <-chan sandbox.Detection
	Close() error
}

// spawn starts one sandboxed helper; a test replaces it.
var spawn = func(ctx context.Context, store, locale string) (helper, error) {
	manifest, err := sandbox.DefaultManifest(locale)
	if err != nil {
		return nil, err
	}
	return sandbox.Spawn(ctx, sandbox.Config{
		Store:      store,
		HelperPath: sandbox.DefaultHelperPath,
		Manifest:   manifest,
		UID:        sandbox.DefaultUID,
		GID:        sandbox.DefaultGID,
		Logger:     slog.Default().With("engine", "vendor"),
	})
}

// Restart policy: a helper that stops is started again after a growing pause; crashCap stops in
// crashWindow and the engine is given up on (the word falls back to being unloaded, with the reason
// logged), which also caps what a crashing helper can write to the log over restarts.
const (
	crashCap    = 5
	crashWindow = 10 * time.Minute

	// frameQueue is how many frames wait for the helper before the newest are dropped: the audio path
	// never waits on it.
	frameQueue = 64

	// dropLogInterval is how often Runner checks for dropped or stalled frames so it writes at most
	// one diagnostic warning per minute and stays silent when no frames are lost.
	dropLogInterval = time.Minute
)

// The pause before a restart doubles from backoffMin to backoffMax (variables for tests).
var backoffMin, backoffMax = time.Second, time.Minute

// newDropTicker starts the periodic ticker for drop diagnostics; a test replaces it.
var newDropTicker = func(d time.Duration) (<-chan time.Time, func()) {
	t := time.NewTicker(d)
	return t.C, t.Stop
}

// Runner keeps one vendor engine running for the detect engine: adopted if need be, sandboxed,
// restarted when it stops. Feed and Heard never block.
type Runner struct {
	store, locale string
	frames        chan []int16
	heard         atomic.Bool
	heardStop     atomic.Bool
	ready         atomic.Bool
	dropped       atomic.Uint64
	stalled       atomic.Uint64
	sent          atomic.Uint64
	activeLocale  atomic.Pointer[string]
	failure       atomic.Pointer[string]
	cancel        context.CancelFunc
	done          chan struct{}
	pool          sync.Pool
}

// Start begins adopting (when needed) and running the engine in the background, once after (the same
// word's previous Runner, still stopping; nil for none) has ended: two helpers at once would share the
// sandbox uid's process limit and its memory cgroup.
func Start(store, locale string, after <-chan struct{}) *Runner {
	locale = strings.TrimSpace(locale)
	if locale == "" {
		locale = Locale
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &Runner{store: store, locale: locale, frames: make(chan []int16, frameQueue), cancel: cancel, done: make(chan struct{})}
	go func() {
		if after != nil {
			select {
			case <-after:
			case <-ctx.Done():
				// Done only once the one before has ended too: a word chosen again right after must
				// still wait for that helper, not start beside it.
				<-after
				close(r.done)
				return
			}
		}
		r.run(ctx)
	}()
	return r
}

// Done is closed once the Runner has stopped.
func (r *Runner) Done() <-chan struct{} { return r.done }

// Ready is whether a helper is up and listening (its READY seen); words are not scored before.
func (r *Runner) Ready() bool { return r.ready.Load() }

// ActiveLocale returns the keyword model locale the runner resolved and loaded, or empty before
// EnsureAdopted has finished.
func (r *Runner) ActiveLocale() string {
	if p := r.activeLocale.Load(); p != nil {
		return *p
	}
	return ""
}

// Feed hands one frame of 16 kHz mono audio to the engine, or drops it when the engine is behind.
func (r *Runner) Feed(frame []int16) {
	var buf []int16
	if p, ok := r.pool.Get().(*[]int16); ok && cap(*p) >= len(frame) {
		buf = (*p)[:len(frame)]
	} else {
		buf = make([]int16, len(frame))
	}
	copy(buf, frame)
	select {
	case r.frames <- buf:
	default:
		r.dropped.Add(1)
		r.pool.Put(&buf)
	}
}

// Heard is whether the engine accepted the word since the last call.
func (r *Runner) Heard() bool { return r.heard.Swap(false) }

// HeardStop is whether the engine accepted STOP within stopWindowSamples after an accepted word
// since the last call.
func (r *Runner) HeardStop() bool { return r.heardStop.Swap(false) }

// Failed is why the engine was given up on, once it has been.
func (r *Runner) Failed() (string, bool) {
	if p := r.failure.Load(); p != nil {
		return *p, true
	}
	return "", false
}

// Stop ends the engine and waits for it.
func (r *Runner) Stop() {
	r.cancel()
	<-r.done
}

// StopWithin ends the engine and waits for it at most d, reporting whether it had stopped.
func (r *Runner) StopWithin(d time.Duration) bool {
	r.cancel()
	select {
	case <-r.done:
		return true
	case <-time.After(d):
		return false
	}
}

func (r *Runner) fail(msg string) {
	slog.Error("vendor wake: given up", "reason", msg)
	r.failure.Store(&msg)
}

func (r *Runner) run(ctx context.Context) {
	defer close(r.done)
	active, err := EnsureAdopted(ctx, r.store, r.locale)
	for end := time.Now().Add(busyFor); errors.Is(err, errAdoptBusy) && time.Now().Before(end); {
		select {
		case <-ctx.Done():
			return
		case <-time.After(busyRetry):
		}
		active, err = EnsureAdopted(ctx, r.store, r.locale)
	}
	if err != nil {
		if ctx.Err() == nil {
			r.fail(err.Error())
		}
		return
	}
	r.activeLocale.Store(&active)
	slog.Info("vendor wake: using keyword models", "locale", active)
	dropCtx, dropCancel := context.WithCancel(ctx)
	var dropWG sync.WaitGroup
	dropWG.Add(1)
	go func() {
		defer dropWG.Done()
		r.logDrops(dropCtx)
	}()
	defer func() {
		dropCancel()
		dropWG.Wait()
	}()
	var crashes []time.Time
	pause := backoffMin
	for ctx.Err() == nil {
		started := time.Now()
		err := r.once(ctx, active)
		if ctx.Err() != nil {
			return
		}
		now := time.Now()
		if now.Sub(started) > crashWindow {
			crashes, pause = nil, backoffMin
		}
		kept := crashes[:0]
		for _, c := range crashes {
			if now.Sub(c) < crashWindow {
				kept = append(kept, c)
			}
		}
		crashes = append(kept, now)
		if len(crashes) >= crashCap {
			r.fail(fmt.Sprintf("Amazon's engine stopped %d times in %v (last: %v)", len(crashes), crashWindow, err))
			return
		}
		slog.Warn("vendor wake: the engine stopped; starting it again",
			"err", err,
			"in", pause,
			"dropped", r.dropped.Load(),
			"stalled", r.stalled.Load(),
		)
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
		pause = min(pause*2, backoffMax)
	}
}

// logDrops logs at most one warning per dropLogInterval when queue drops or stalled frames
// increased during that interval, staying silent when no frames were lost.
func (r *Runner) logDrops(ctx context.Context) {
	ticks, stop := newDropTicker(dropLogInterval)
	defer stop()
	var lastDropped, lastStalled, lastSent uint64
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
			dropped := r.dropped.Load()
			stalled := r.stalled.Load()
			sent := r.sent.Load()
			dDrop := dropped - lastDropped
			dStall := stalled - lastStalled
			dSent := sent - lastSent
			lastDropped, lastStalled, lastSent = dropped, stalled, sent
			if dDrop > 0 || dStall > 0 {
				slog.Warn("vendor wake: frames dropped",
					"dropped", dDrop,
					"stalled", dStall,
					"sent", dSent,
					"dropped_total", dropped,
					"stalled_total", stalled,
					"sent_total", sent,
				)
			}
		}
	}
}

// once runs one helper until it stops or ctx ends, and says why it stopped.
func (r *Runner) once(ctx context.Context, locale string) error {
	h, err := spawn(ctx, r.store, locale)
	if err != nil {
		return err
	}
	defer h.Close()
	// A detection the last helper made as it stopped is not this one's: it would wake the device the
	// moment this helper is ready.
	r.heard.Store(false)
	r.heardStop.Store(false)
	// Frames queued while no helper ran are stale.
	for len(r.frames) > 0 {
		<-r.frames
	}
	r.ready.Store(true)
	defer r.ready.Store(false)
	lines := h.Lines()
	stalls := 0
	var (
		lastEnd   uint64 // where the last accepted word ended, in this helper's samples
		wakeEnd   uint64 // where the accepted word that armed STOP ended, in this helper's samples
		stopArmed bool   // whether an accepted word is open for one following STOP
	)
	for {
		select {
		case <-ctx.Done():
			return nil
		case d, ok := <-lines:
			if !ok {
				return errors.New("the helper ended its output")
			}
			// Type 2 is an accepted detection; 0 is a candidate the engine turned down. Only the word's own
			// keyword wakes: the ALEXA set also spots STOP right after it, which is handled as "<word>, stop"
			// rather than a second wake, and only once within stopWindowSamples after an accepted word.
			// And the Dot 4 and Dot 5 engine reports one word a second time about a second later, past the
			// detector's refractory (bench Dot 5, 2026-12-14): an accept that begins before the last one
			// ended is that word again, so it neither wakes again nor re-arms STOP.
			if d.Type != 2 {
				continue
			}
			switch d.Keyword {
			case wordKeyword:
				if lastEnd == 0 || d.Begin >= lastEnd {
					r.heard.Store(true)
					wakeEnd = d.End
					stopArmed = true
				}
				lastEnd = max(lastEnd, d.End)
			case stopKeyword:
				if stopArmed && d.End > wakeEnd && d.End-wakeEnd <= stopWindowSamples {
					r.heardStop.Store(true)
					stopArmed = false
				} else if stopArmed && d.End > wakeEnd {
					stopArmed = false
				}
			}
		case f := <-r.frames:
			err := h.Write(f)
			r.pool.Put(&f)
			switch {
			case err == nil:
				stalls = 0
				r.sent.Add(1)
			case errors.Is(err, sandbox.ErrHelperStalled):
				r.stalled.Add(1)
				// A stalled frame is dropped; a helper that stays stalled is started again.
				if stalls++; stalls >= 10 {
					return err
				}
			default:
				return err
			}
		}
	}
}
