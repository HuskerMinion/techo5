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

// The first wake word the unit's own Amazon engine offered. It is a choice of its own beside our "Alexa"
// (owner, 2026-12-13): the same word, heard by Amazon's engine instead of our model, until it is
// measured better and becomes the default. The other words the unit's own copy holds are offered beside
// it (words.go).
const (
	WordID     = "vendor_alexa" // WordIDFor(wordKeyword)
	WordPhrase = "Alexa (Amazon's engine)"

	// wordKeyword is the folder of the Alexa model set, and the keyword it reports for the word itself.
	wordKeyword = "ALEXA"
	// stopKeyword is the follow-up keyword each word's model set reports right after the word itself.
	stopKeyword = "STOP"
	// stopWindowSamples is how long after an accepted ALEXA wake a following STOP may end, in
	// 16 kHz helper samples (2 s): matches detect's addonStopWindow for "<word>, stop" said as one
	// phrase, leaving room for a short pause while ignoring stray later STOP reports.
	stopWindowSamples = 2 * sandbox.SampleRate
	// stopWithin is the same window by wall clock, from when the wake was reported, for when the
	// engine's positions cannot be used (#866).
	stopWithin = 2 * time.Second

	// The engine's begin and end are taken as stream positions only when they are sane for one word:
	// end not before begin, at most maxWordSamples apart (3 s), and end at most positionSlackSamples
	// (1 s) past the samples written to this helper. The Echo 2nd gen's older engine gave an end that
	// kept every later word out as a repeat of the first (#866).
	maxWordSamples       = 3 * sandbox.SampleRate
	positionSlackSamples = sandbox.SampleRate
	// An accept that begins before the last wake's word ended is that word reported again only within
	// repeatWithin (2 s) of the wake; with positions that cannot be used, any accept within
	// repeatWithinByTime (1.5 s) of the wake is. No report keeps the word out for longer.
	repeatWithin       = 2 * time.Second
	repeatWithinByTime = 1500 * time.Millisecond

	// At most wakeLogBurst "word accepted" lines are written per wakeLogInterval; the next one
	// written says how many were left out.
	wakeLogBurst    = 10
	wakeLogInterval = time.Minute
	// Locale is the usual fallback keyword model set the helper loads when the device's language has no model
	// on the unit.
	Locale = "en-US"

	// AdoptScript is the board's own script that mounts its Fire OS system read-only, adopts the engine
	// into StoreDir and unmounts again (techo5-dot rootfs). Only Dot images have it.
	AdoptScript = "/usr/local/sbin/techo5-vendor-wake-adopt"
)

// Offerable is whether this image can offer the vendor engine as a wake word choice.
//
// The Panel never offers it; an image that ships the two helper binaries does. A Dot with Fire OS
// copies the engine from it when the word is chosen (EnsureAdopted), so no unit copies it unasked. Any
// other unit without a copy offers it as not set up (OfferedPhrase), until the owner brings a file.
func Offerable() bool {
	if isPanel {
		return false
	}
	if !isRegularFile(helperPath) || !isRegularFile(execPath) {
		return false
	}
	return StoreDir != ""
}

func isRegularFile(p string) bool {
	if p == "" {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

func hasAdoptScript() bool {
	return isRegularFile(adoptScript)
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

// helperPath, execPath and adoptScript are the shipped binary and script paths, variables for tests.
var (
	helperPath  = sandbox.DefaultHelperPath
	execPath    = sandbox.DefaultExecPath
	adoptScript = AdoptScript
)

// adoptRun runs AdoptScript; a test replaces it.
var adoptRun = func(ctx context.Context, locales, words string) (string, int, error) {
	args := []string{"--locales", locales}
	if words != "" {
		// Only when asked: a Dot image older than the word lists has a script that refuses the option.
		args = append(args, "--words", words)
	}
	cmd := exec.CommandContext(ctx, adoptScript, args...)
	// Stopped (the word let go, the timeout, shutdown), the script gets SIGTERM rather than SIGKILL, so
	// its trap unmounts Fire OS, removes a ubiblock it made and frees the lock; the shell runs the trap.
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

// ErrNotSetUp is why a word that is offered but not set up (OfferedPhrase) does not run.
//
//lint:ignore ST1005 the owner reads it as the wake word problem; Amazon is a name
var ErrNotSetUp = errors.New("Amazon's engine is not on this unit yet; upload your own Fire OS backup or update file on the setup page")

// errAdoptBusy is EnsureAdopted's answer while another copy holds the script's lock (often the one a
// moment ago for the same word, still tidying up after being let go).
//
//lint:ignore ST1005 the owner reads it as the wake word problem; Amazon is a name
var errAdoptBusy = errors.New("Amazon's engine is already being copied; try again in a minute")

// busyRetry is how long Runner waits between tries while the copy is busy, up to busyFor.
var busyRetry, busyFor = 5 * time.Second, 3 * time.Minute

// EnsureAdopted prepares the adopted engine in store and returns the keyword model locale to load.
//
// On images with no adopt script (Shows and Spot), EnsureAdopted never runs an adopt script: if a
// copy is already in store it picks the best adopted locale for the request and returns it; without
// a copy it returns an owner-facing error pointing to the setup page.
//
// On Dots (where AdoptScript is present), EnsureAdopted copies the engine from the unit's own Fire
// OS into the store when the requested locale is not there yet (owner, 2026-12-13: on choosing the
// word, with no restart; only units that choose it pay the write).
//
// When the requested locale's region is absent from the unit's Fire OS, it tries other regional
// variants of the same language present on the unit before falling back to Locale (en-US), or, on a unit
// without it (a UK Echo Dot 4), to another English one, or else any it has (fallbackLocale). Once an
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

	if !hasAdoptScript() {
		adopted := AdoptedLocales(store)
		active := SelectLocale(locale, "", adopted)
		if Adopted(store, active) {
			if active != locale {
				slog.Info("vendor wake: using adopted locale", "requested", locale, "active", active)
			}
			return active, nil
		}
		if Adopted(store, Locale) {
			if locale != Locale {
				slog.Info("vendor wake: requested locale not in adopted copy; falling back to default", "requested", locale, "active", Locale)
			}
			return Locale, nil
		}
		return "", ErrNotSetUp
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
			if fb := fallbackLocale(AdoptedLocales(store)); Adopted(store, fb) {
				slog.Info("vendor wake: requested locale not in Fire OS; falling back to default", "requested", locale, "active", fb)
				syncWantForActive(store, fb)
				return fb, nil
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
	if localePrimary(active) != localePrimary(locale) {
		if avail, ok := manifestAvailableLocales(store); ok {
			if extra := SelectLocale(locale, "", avail); localePrimary(extra) == localePrimary(locale) && !slices.Contains(toAdopt, extra) {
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
			slog.Info("vendor wake: requested locale not in Fire OS; using another", "requested", locale, "active", active)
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
	return "", errors.New("Amazon's engine was copied, but without keyword models in any language")
}

func runAdoptScript(ctx context.Context, locales []string) error {
	return runAdoptScriptWords(ctx, locales, nil)
}

func runAdoptScriptWords(ctx context.Context, locales, words []string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	out, code, err := adoptRun(ctx, strings.Join(locales, ","), strings.Join(words, ","))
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
		noFireOS.Store(true)
		return errors.New("this unit has no Fire OS left to take Amazon's engine from; upload your own Fire OS backup or update file on the setup page")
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

// WordSet is one word's model set as the helper loads it: the word, the locale it is taken from
// (WordLocale), and the folder of the set it runs in when that is not its own (WordFolder: HEY_DISNEY in
// ALEXA). Words in the same set share one decoder.
type WordSet struct {
	Word, Locale string
	Folder       string // empty: the word's own folder
}

// folder is the folder of the set the word runs in.
func (ws WordSet) folder() string {
	if ws.Folder != "" {
		return ws.Folder
	}
	return ws.Word
}

// spawn starts one sandboxed helper running every set at once (one engine, a decoder per set; a
// detection's Set is the index in sets); a test replaces it.
var spawn = func(ctx context.Context, store string, sets []WordSet) (helper, error) {
	manifests := make([]string, 0, len(sets))
	for _, ws := range sets {
		m, err := sandbox.WordManifest(ws.Locale, ws.folder())
		if err != nil {
			return nil, err
		}
		manifests = append(manifests, m)
	}
	if len(manifests) == 0 {
		return nil, errors.New("no word to listen for")
	}
	return sandbox.Spawn(ctx, sandbox.Config{
		Store:          store,
		HelperPath:     sandbox.DefaultHelperPath,
		Manifest:       manifests[0],
		ExtraManifests: manifests[1:],
		UID:            sandbox.DefaultUID,
		GID:            sandbox.DefaultGID,
		Logger:         slog.Default().With("engine", "vendor"),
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

// namelessCap is how many reports with no keyword, and not one with, before the engine is given up on. Fire
// OS 6.5.5.9's (NS6559, #866) hears the word but names it nowhere this helper reads, so it never wakes.
// What the engine does decides, not its age: the Echo 2nd gen's (NS6563) is as old and works.
const namelessCap = 10

var errNameless = errors.New("the engine reports words without saying which")

// crashedItself is whether a helper died of its own code, as Fire OS 6.5.4's engine does before it is ready
// (#866), rather than the sandbox failing to start it, which another copy of the engine would not mend.
func crashedItself(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "segmentation fault") || strings.Contains(err.Error(), "illegal instruction"))
}

// newerEngine is why this copy of the engine is no use and what to do, for the owner.
func (r *Runner) newerEngine(what string) string {
	from := ""
	if m, ok := readManifestMeta(r.store); ok && m.BuildID != "" {
		from = " (Fire OS " + m.BuildID + ")"
	}
	return "this copy of Amazon's engine" + from + " " + what + ". Copy it from a newer full Fire OS update file for this model"
}

// startSettle is how long a new Runner waits before it copies or spawns (a variable for tests).
var startSettle = 300 * time.Millisecond

// The pause before a restart doubles from backoffMin to backoffMax (variables for tests).
var backoffMin, backoffMax = time.Second, time.Minute

// clock is the wall clock the Runner judges repeats and STOP by; a test replaces it.
var clock = time.Now

// newDropTicker starts the periodic ticker for drop diagnostics; a test replaces it.
var newDropTicker = func(d time.Duration) (<-chan time.Time, func()) {
	t := time.NewTicker(d)
	return t.C, t.Stop
}

// Runner keeps one vendor engine running for the detect engine, listening for every word asked of it at
// once (one helper, a decoder per word): adopted if need be, sandboxed, restarted when it stops. Feed and
// Heard never block.
type Runner struct {
	store, locale  string
	words          []string
	frames         chan []int16
	heard          []atomic.Bool               // per word, in words' order
	endedAt        []atomic.Pointer[time.Time] // per word: when the word last heard ended (EndedAt), nil when not known
	heardStop      []atomic.Bool
	wordFailure    []atomic.Pointer[string] // per word: why it could not be listened for
	ready          atomic.Bool
	started, named bool // whether any helper came up, and any report had a keyword (the run goroutine's)
	dropped        atomic.Uint64
	stalled        atomic.Uint64
	sent           atomic.Uint64
	activeLocale   atomic.Pointer[string]
	failure        atomic.Pointer[string]
	wakeLog        wakeLog // used only by the run goroutine
	cancel         context.CancelFunc
	done           chan struct{}
	pool           sync.Pool
}

// Start begins adopting (when needed) and running the engine for words (folder names such as ALEXA and
// COMPUTER; at most sandbox.MaxModelSets, empty for Alexa alone) in the background, once after (the
// previous Runner, still stopping; nil for none) has ended: two helpers at once would share the sandbox
// uid's process limit and its memory cgroup.
func Start(store, locale string, words []string, after <-chan struct{}) *Runner {
	locale = strings.TrimSpace(locale)
	if locale == "" {
		locale = Locale
	}
	if len(words) == 0 {
		words = []string{wordKeyword}
	}
	words = slices.Clone(words)
	ctx, cancel := context.WithCancel(context.Background())
	r := &Runner{
		store: store, locale: locale, words: words,
		heard: make([]atomic.Bool, len(words)), heardStop: make([]atomic.Bool, len(words)),
		endedAt:     make([]atomic.Pointer[time.Time], len(words)),
		wordFailure: make([]atomic.Pointer[string], len(words)),
		frames:      make(chan []int16, frameQueue), cancel: cancel, done: make(chan struct{}),
	}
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
		// Two slots chosen together start one engine after the other, each restarting it with one more
		// word: a Runner let go of within startSettle never copies or spawns anything.
		select {
		case <-time.After(startSettle):
		case <-ctx.Done():
			close(r.done)
			return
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

// Words is the words this Runner listens for, in the order it was started with.
func (r *Runner) Words() []string { return slices.Clone(r.words) }

func (r *Runner) wordIndex(word string) int { return slices.Index(r.words, word) }

// Heard is whether the engine accepted the word since the last call.
func (r *Runner) Heard(word string) bool {
	if i := r.wordIndex(word); i >= 0 {
		return r.heard[i].Swap(false)
	}
	return false
}

// EndedAt is when the word last heard ended, by the engine's own positions, or the zero time when they
// could not say: an engine whose positions are unusable (the Echo 2nd gen's older one), or an end that is
// ahead of the audio or long past. Read it after Heard, whose word it is of.
func (r *Runner) EndedAt(word string) time.Time {
	if i := r.wordIndex(word); i >= 0 {
		if at := r.endedAt[i].Load(); at != nil {
			return *at
		}
	}
	return time.Time{}
}

// maxEndAge is the longest a word may have ended before the engine reports it. A Dot 5 reports it 130 to
// 165 ms after (2026-12-22); an end further back than this is not the end of the word just heard.
const maxEndAge = 600 * time.Millisecond

// wordEnd is when a word ended, reported at now with end its place in the stream, of which fed samples
// were written to the helper and queued more wait; nil when that cannot be the word just heard.
func wordEnd(usable bool, end, fed, queued uint64, now time.Time) *time.Time {
	if !usable || end > fed {
		return nil
	}
	// Compared as samples: as a time, an end near zero after a week of audio would overflow.
	behind := fed - end + queued
	if behind > uint64(maxEndAge*sandbox.SampleRate/time.Second) {
		return nil
	}
	age := time.Duration(behind) * time.Second / sandbox.SampleRate
	at := now.Add(-age)
	return &at
}

// HeardStop is whether the engine accepted the word's STOP within stopWindowSamples after the word
// since the last call.
func (r *Runner) HeardStop(word string) bool {
	if i := r.wordIndex(word); i >= 0 {
		return r.heardStop[i].Swap(false)
	}
	return false
}

// WordFailed is why one word could not be listened for (its model set is not on the unit) while the
// others run, once that is known.
func (r *Runner) WordFailed(word string) (string, bool) {
	if i := r.wordIndex(word); i >= 0 {
		if p := r.wordFailure[i].Load(); p != nil {
			return *p, true
		}
	}
	return "", false
}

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
	sets := r.wordSets(active)
	if len(sets) == 0 {
		if ctx.Err() == nil {
			r.fail("none of the chosen words is in this unit's copy of Amazon's engine")
		}
		return
	}
	slog.Info("vendor wake: using keyword models", "locale", active, "words", sets)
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
		hctx, end := beginEngine(ctx)
		err := r.once(hctx, sets)
		again := hctx.Err() != nil
		end()
		if ctx.Err() != nil {
			return
		}
		if again { // its files moved (restartEngines): not a crash, and nothing to wait for
			continue
		}
		if errors.Is(err, errNameless) {
			slog.Error("vendor wake: the engine's reports have no keyword", "reports", namelessCap)
			r.fail(r.newerEngine("hears words but can't say which"))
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
		if len(crashes) >= crashCap && !r.started && crashedItself(err) {
			slog.Error("vendor wake: the engine never started", "tries", len(crashes), "last", err)
			r.fail(r.newerEngine("doesn't start here"))
			return
		}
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

// The engines running now, so that one whose files move can be started again from where they are
// (restartEngines).
var (
	enginesMu sync.Mutex
	engines   = map[*engine]bool{}
)

type engine struct {
	stop context.CancelFunc
	done chan struct{}
}

// beginEngine is the context one helper runs under; end says the helper is gone.
func beginEngine(ctx context.Context) (hctx context.Context, end func()) {
	hctx, stop := context.WithCancel(ctx)
	e := &engine{stop: stop, done: make(chan struct{})}
	enginesMu.Lock()
	engines[e] = true
	enginesMu.Unlock()
	return hctx, func() {
		stop()
		enginesMu.Lock()
		delete(engines, e)
		enginesMu.Unlock()
		close(e.done)
	}
}

// restartEngines ends every helper running now and waits for each, at most d in all. Their Runners start
// new ones at once.
func restartEngines(d time.Duration) error {
	enginesMu.Lock()
	running := make([]*engine, 0, len(engines))
	for e := range engines {
		running = append(running, e)
		e.stop()
	}
	enginesMu.Unlock()
	late := time.NewTimer(d)
	defer late.Stop()
	for _, e := range running {
		select {
		case <-e.done:
		case <-late.C:
			return errors.New("the vendor engine did not stop in time")
		}
	}
	return nil
}

// wordSets resolves each word's model set under the active locale (WordLocale), marking the words the
// unit has no copy of as failed so the rest still run.
func (r *Runner) wordSets(active string) []WordSet {
	var sets []WordSet
	for i, w := range r.words {
		loc := WordLocale(r.store, active, w)
		if loc == "" {
			why := fmt.Sprintf("%s is not in this unit's copy of Amazon's engine", PhraseFor(w))
			slog.Warn("vendor wake: word not adopted", "word", w, "locale", active)
			r.wordFailure[i].Store(&why)
			continue
		}
		if loc != active {
			slog.Info("vendor wake: word not in this language; using another's model", "word", w, "locale", active, "from", loc)
		}
		ws := WordSet{Word: w, Locale: loc}
		if f := WordFolder(r.store, loc, w); f != w {
			ws.Folder = f
		}
		sets = append(sets, ws)
	}
	return sets
}

// helperSets is the sets one helper loads for words' sets, each once (words sharing a set share its
// decoder), and for each the indexes in words of the words it runs.
func helperSets(words []WordSet) ([]WordSet, [][]int) {
	var (
		sets  []WordSet
		inSet [][]int
	)
	for i, ws := range words {
		j := slices.IndexFunc(sets, func(s WordSet) bool { return s.folder() == ws.folder() && s.Locale == ws.Locale })
		if j < 0 {
			sets = append(sets, WordSet{Word: ws.folder(), Locale: ws.Locale})
			inSet = append(inSet, nil)
			j = len(sets) - 1
		}
		inSet[j] = append(inSet[j], i)
	}
	return sets, inSet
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
func (r *Runner) once(ctx context.Context, words []WordSet) error {
	sets, inSet := helperSets(words)
	h, err := spawn(ctx, r.store, sets)
	if err != nil {
		return err
	}
	defer h.Close()
	r.started = true
	nameless, _ := h.(interface{ DroppedInvalidKeywords() uint64 })
	// A detection the last helper made as it stopped is not this one's: it would wake the device the
	// moment this helper is ready.
	for i := range r.words {
		r.heard[i].Store(false)
		r.heardStop[i].Store(false)
	}
	// Each word's index in r.words, by its place in words.
	idx := make([]int, len(words))
	for i, ws := range words {
		idx[i] = r.wordIndex(ws.Word)
	}
	// Frames queued while no helper ran are stale.
	for len(r.frames) > 0 {
		<-r.frames
	}
	r.ready.Store(true)
	defer r.ready.Store(false)
	lines := h.Lines()
	stalls := 0
	var (
		gates  = make([]wordGate, len(words)) // one per word: each word's repeats and STOP are its own
		fed    uint64                         // samples written to this helper: no position the engine reports can be far past it
		warned bool                           // whether this helper's out-of-range positions were logged
	)
	for {
		select {
		case <-ctx.Done():
			return nil
		case d, ok := <-lines:
			if !ok {
				return errors.New("the helper ended its output")
			}
			r.named = true
			// Type 2 is an accepted detection; 0 is a candidate the engine turned down. Only the set's own
			// word wakes: each set also spots STOP right after its word, which is handled as "<word>, stop"
			// rather than a second wake (wordGate).
			if d.Type != 2 || d.Set < 0 || d.Set >= len(sets) {
				continue
			}
			// The word the report is of, among those run in its set; a STOP goes to the set's word woken
			// last.
			k := -1
			for _, i := range inSet[d.Set] {
				if d.Keyword == words[i].Word {
					k = i
				}
			}
			if d.Keyword == stopKeyword {
				for _, i := range inSet[d.Set] {
					if gates[i].stopArmed && (k < 0 || gates[i].wakeAt.After(gates[k].wakeAt)) {
						k = i
					}
				}
			}
			if k < 0 {
				continue
			}
			gate, wi := &gates[k], idx[k]
			usable := usablePositions(d, fed)
			if !usable && !warned {
				warned = true
				slog.Warn("vendor wake: engine positions out of range; telling a repeated report apart by time",
					"keyword", d.Keyword, "begin", d.Begin, "end", d.End, "fed", fed)
			}
			now := clock()
			if d.Keyword == stopKeyword {
				if gate.stop(d, usable, now) {
					r.heardStop[wi].Store(true)
				}
				continue
			}
			repeats := gate.repeats
			if gate.word(d, usable, now) {
				r.endedAt[wi].Store(wordEnd(usable, d.End, fed, uint64(len(r.frames)*FrameSamples), now))
				r.heard[wi].Store(true)
				r.wakeLog.wake(d, usable, repeats, now)
			}
		case f := <-r.frames:
			if !r.named && nameless != nil && nameless.DroppedInvalidKeywords() >= namelessCap {
				r.pool.Put(&f)
				return errNameless
			}
			n := uint64(len(f))
			err := h.Write(f)
			r.pool.Put(&f)
			switch {
			case err == nil:
				stalls = 0
				r.sent.Add(1)
				fed += n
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

// usablePositions is whether an accept's begin and end can be taken as positions in the samples fed
// to this helper (fed so far): the end past the begin (a word with no length says nothing about
// where it was, so 0..0 or begin == end takes the time rule), see maxWordSamples.
func usablePositions(d sandbox.Detection, fed uint64) bool {
	return d.End > d.Begin && d.End-d.Begin <= maxWordSamples && d.End <= fed+positionSlackSamples
}

// wordGate tells, for one helper, a wake from the same word reported again, and a STOP that follows a
// wake. The Dot 4 and Dot 5 engine reports one word a second time about a second later, past the
// detector's refractory, beginning before the first report ended (bench Dot 5, 2026-12-14): that is
// the word again, so it neither wakes again nor re-arms STOP. A report is judged so only shortly after
// the wake, by position when both reports have usable ones and by time when not, so no report, however
// odd its numbers, keeps later words out (#866).
type wordGate struct {
	woke       bool
	wakeAt     time.Time // when the last wake was reported
	wakeEnd    uint64    // where the last wake's word ended, when wakeUsable
	wakeUsable bool      // whether the last wake's positions could be used
	lastEnd    uint64    // the furthest end of the last wake's word and its repeats, when wakeUsable
	stopArmed  bool      // whether the last wake is open for one following STOP
	repeats    int       // reports taken as repeats since the last wake
}

// word judges one accepted report of the word, reporting whether it is a wake.
func (g *wordGate) word(d sandbox.Detection, usable bool, now time.Time) bool {
	if g.woke {
		since := now.Sub(g.wakeAt)
		repeat := since < repeatWithinByTime
		if usable && g.wakeUsable {
			repeat = since < repeatWithin && d.Begin < g.lastEnd
		}
		if repeat {
			if usable && g.wakeUsable {
				g.lastEnd = max(g.lastEnd, d.End)
			}
			g.repeats++
			return false
		}
	}
	*g = wordGate{woke: true, wakeAt: now, wakeEnd: d.End, wakeUsable: usable, lastEnd: d.End, stopArmed: true}
	return true
}

// stop judges one accepted STOP, reporting whether it follows the last wake within stopWindowSamples
// (by position) or stopWithin (by time, when either has no usable positions). It is taken once per
// wake; one ending at or before the wake's word is ignored, and one past the window ends the wait.
func (g *wordGate) stop(d sandbox.Detection, usable bool, now time.Time) bool {
	if !g.stopArmed {
		return false
	}
	if usable && g.wakeUsable {
		if d.End <= g.wakeEnd {
			return false
		}
		g.stopArmed = false
		return d.End-g.wakeEnd <= stopWindowSamples
	}
	g.stopArmed = false
	return now.Sub(g.wakeAt) <= stopWithin
}

// wakeLog writes one Info line per wake with what the engine reported, at most wakeLogBurst per
// wakeLogInterval, so a chatty engine cannot fill the log (or the flash under it).
type wakeLog struct {
	start   time.Time
	written int
	skipped uint64
}

func (l *wakeLog) wake(d sandbox.Detection, usable bool, repeats int, now time.Time) {
	if l.start.IsZero() || now.Sub(l.start) >= wakeLogInterval {
		l.start, l.written = now, 0
	}
	if l.written >= wakeLogBurst {
		l.skipped++
		return
	}
	l.written++
	args := []any{"word", d.Keyword, "begin", d.Begin, "end", d.End, "positions_usable", usable, "repeats_before", repeats}
	if l.skipped > 0 {
		args = append(args, "lines_left_out", l.skipped)
		l.skipped = 0
	}
	slog.Info("vendor wake: word accepted", args...)
}
