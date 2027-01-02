package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The process-wide store, at layout.StatePath. There is one device and one file, so callers use the
// package functions rather than being handed a Store. Atomic because a test's Use swaps it while
// goroutines another test started may still be reading it.
var (
	once   sync.Once
	shared atomic.Pointer[loaded]

	screenLangMu sync.RWMutex
	screenLangFn []func(string)

	brainLangMu sync.RWMutex
	brainLangFn []func(string)

	placeCountryMu sync.RWMutex
	placeCountryFn []func(string)
)

// OnScreenLanguage registers f to run whenever the process-wide config's Screen.Language is loaded
// or changed, so hot rendering paths can keep an atomic copy without cloning the config every frame.
// f is told the language now at once, in turn with every other telling (tellLanguage).
func OnScreenLanguage(f func(string)) {
	langTell.Lock()
	defer langTell.Unlock()
	screenLangMu.Lock()
	screenLangFn = append(screenLangFn, f)
	screenLangMu.Unlock()
	if l := shared.Load(); l != nil && l.s != nil {
		f(l.s.Get().Screen.Language)
	}
}

// OnBrainLanguage registers f to run whenever the process-wide config's Brain.Language is loaded or
// changed. f is told the language now at once, serialized with Screen.Language notifications under
// langTell so listeners that combine both never observe stale values out of order.
func OnBrainLanguage(f func(string)) {
	langTell.Lock()
	defer langTell.Unlock()
	brainLangMu.Lock()
	brainLangFn = append(brainLangFn, f)
	brainLangMu.Unlock()
	if l := shared.Load(); l != nil && l.s != nil {
		f(l.s.Get().Brain.Language)
	}
}

// OnPlaceCountry registers f to run whenever the process-wide config's Home.Place.Country is loaded
// or changed. f is told the country now at once, serialized under langTell with language
// notifications so listeners that combine language and region see a consistent order.
func OnPlaceCountry(f func(string)) {
	langTell.Lock()
	defer langTell.Unlock()
	placeCountryMu.Lock()
	placeCountryFn = append(placeCountryFn, f)
	placeCountryMu.Unlock()
	if l := shared.Load(); l != nil && l.s != nil {
		f(l.s.Get().Home.Place.Country)
	}
}

func isCurrentStore(st *Store) bool {
	l := shared.Load()
	return l != nil && l.s == st
}

func notifyScreenLanguage(lang string) {
	screenLangMu.RLock()
	fns := slices.Clone(screenLangFn)
	screenLangMu.RUnlock()
	for _, f := range fns {
		f(lang)
	}
}

func notifyBrainLanguage(lang string) {
	brainLangMu.RLock()
	fns := slices.Clone(brainLangFn)
	brainLangMu.RUnlock()
	for _, f := range fns {
		f(lang)
	}
}

func notifyPlaceCountry(country string) {
	placeCountryMu.RLock()
	fns := slices.Clone(placeCountryFn)
	placeCountryMu.RUnlock()
	for _, f := range fns {
		f(country)
	}
}

// loaded is the store and whatever its load reported, for callers that want to log it.
type loaded struct {
	s   *Store
	err error
}

func current() *loaded {
	first := false
	once.Do(func() {
		s, err := Load(layout.StatePath)
		shared.Store(&loaded{s, err})
		first = true
	})
	if first {
		// Outside once.Do: a listener that reads the config would wait on the once it is called from.
		tellLanguages()
	}
	return shared.Load()
}

func store() *Store { return current().s }

// Get is what the device is set to.
func Get() Config { return store().Get() }

// Set names something to change. Each leaf takes the lock, applies the change and writes the file:
//
//	config.Set().Speaker().Volume(8)
func Set() Writer { return store().Set() }

// LoadError reports a problem reading the file. Config is still usable: it starts from defaults and
// the file is overwritten on the next change.
func LoadError() error { return current().err }

// LanguageAnnounce is what a language split just added to the menu, named as the menu names it,
// empty when nothing moved: the start-up tells the owner once, in the language the device woke up
// in, that this one can be chosen now too (screen.go).
func LanguageAnnounce() string { return store().announceLang }

// Started records what echod was told at start-up.
func Started(d Device) { store().started(d) }

// Use points the process-wide store at another path. For tests.
func Use(path string) {
	once.Do(func() {})
	s, err := Load(path)
	shared.Store(&loaded{s, err})
	tellLanguages()
}

// UseWithRestore points the process-wide store at path, as Use does, and returns a function that
// restores the previous store and notifies screen-language listeners again. Calling restore more
// than once is harmless. For tests that must not leave the settings store changed for later tests.
func UseWithRestore(path string) (restore func()) {
	_ = current()
	s, err := Load(path)
	prev := shared.Swap(&loaded{s, err})
	tellLanguages()
	var restored sync.Once
	return func() {
		restored.Do(func() {
			shared.Store(prev)
			tellLanguages()
		})
	}
}

// Store reads and writes one file.
type Store struct {
	path string

	mu sync.Mutex
	c  Config

	// readable is whether what is on disk was understood. It gates writing, because everything here is
	// written as one whole document: a store that fell back to defaults would replace a file it could
	// not read with a file that has nothing in it, turning a bad read into permanent loss.
	//
	// A missing file is readable. There is nothing to lose and the first change creates it.
	readable bool

	// was is the file as it was read, kept for the settings this build has no field for (unknown.go).
	was map[string]any

	// announceLang is what this Load's language move (screen.go) added to the menu, empty when
	// nothing moved. Set while loading and read-only after, so it needs no lock.
	announceLang string

	// held is how many HoldWrites are open: while any is, Update changes memory only, and dirty says
	// whether it did, for the last release to write.
	held  int
	dirty bool
}

// Load reads the file over the defaults, so a key the file does not mention keeps the value it was
// built with.
//
// A missing file is not an error: echod runs with defaults and writes it on the first change. An
// unreadable or unparseable one is — the caller may carry on with defaults, but nothing will be
// saved over it until someone has looked.
func Load(path string) (*Store, error) {
	st := &Store{path: path, c: Defaults()}

	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			st.c.Speaker.SoundsMoved = true  // a new device starts on the new default: nothing to move
			st.c.rescaleNightLight()         // nor a night clock level to put on the new scale
			st.c.Screen.LanguageMoved = true // nor a Valencian choice made under the old ca
			st.readable = true
			return st, nil
		}
		return st, err
	}
	if err := json.Unmarshal(b, &st.c); err != nil {
		return st, fmt.Errorf("config: %s: %w", path, err)
	}
	_ = json.Unmarshal(b, &st.was)
	st.c.moveSounds()
	st.c.rescaleNightLight()
	st.announceLang = st.c.moveLanguage()
	st.c.migrateSlideshowArt()
	st.c.migrateStyleCycle()

	st.readable = true
	return st, nil
}

// Get returns a copy. The wake words and alarm lists are copied too, or a caller holding the snapshot would be
// holding the store's own slice.
func (st *Store) Get() Config {
	st.mu.Lock()
	defer st.mu.Unlock()

	c := st.c
	c.Wake.Words = slices.Clone(st.c.Wake.Words)
	c.Alarms.List = slices.Clone(st.c.Alarms.List)
	for i := range c.Alarms.List {
		c.Alarms.List[i].RingOn = slices.Clone(c.Alarms.List[i].RingOn)
	}
	c.Alarms.Follow = slices.Clone(st.c.Alarms.Follow)
	c.Alarms.Snoozed = slices.Clone(st.c.Alarms.Snoozed)
	c.Alarms.Skipped = slices.Clone(st.c.Alarms.Skipped)
	if h := st.c.Alarms.Held; h != nil {
		held := *h
		c.Alarms.Held = &held
	}
	c.Timers.Local = slices.Clone(st.c.Timers.Local)
	c.Screen.WorldClocks = slices.Clone(st.c.Screen.WorldClocks)
	c.Screen.SwipeOrder = slices.Clone(st.c.Screen.SwipeOrder)
	c.Screen.SwipeExclude = slices.Clone(st.c.Screen.SwipeExclude)
	c.Screen.DrawerOrder = slices.Clone(st.c.Screen.DrawerOrder)
	c.Screen.DrawerExclude = slices.Clone(st.c.Screen.DrawerExclude)
	c.Home.Slideshow.Exclude = slices.Clone(st.c.Home.Slideshow.Exclude)
	c.Home.Slideshow.Sources = slices.Clone(st.c.Home.Slideshow.Sources)
	c.Home.Slideshow.Hidden = slices.Clone(st.c.Home.Slideshow.Hidden)
	c.BookPlaces.List = slices.Clone(st.c.BookPlaces.List)
	c.Deck = st.c.Deck.clone()
	c.Video = st.c.Video.clone()
	c.Share = st.c.Share.clone()
	return c
}

// Set names something to change in this store.
func (st *Store) Set() Writer { return Writer{st: st} }

func (st *Store) started(d Device) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.c.Device = d
}

// Update applies a change and writes the file. A change the file could not take still holds in
// memory, and goes to disk with the next change that is saved: what callers count on for a value they
// make up once and must keep (the DLNA renderer's id), whether or not it could be saved.
func (st *Store) Update(f func(*Config)) error {
	var was, now, wasBrain, nowBrain, wasCountry, nowCountry string
	err := func() error {
		st.mu.Lock()
		defer st.mu.Unlock() // deferred, so a panic in f or the write never leaves the config locked
		was, wasBrain, wasCountry = st.c.Screen.Language, st.c.Brain.Language, st.c.Home.Place.Country
		defer func() { now, nowBrain, nowCountry = st.c.Screen.Language, st.c.Brain.Language, st.c.Home.Place.Country }()
		f(&st.c)
		if st.held > 0 {
			st.dirty = true
			return nil
		}
		return st.write()
	}()
	st.languageChanged(was, now)
	st.brainLanguageChanged(wasBrain, nowBrain)
	st.placeCountryChanged(wasCountry, nowCountry)
	return err
}

// languageChanged tells those registered with OnScreenLanguage of a new screen language, after an
// update has let go of the lock, so a listener may read the config.
// Told one at a time, each with the language as it is when told, so two updates racing each other
// never leave a listener with the older one.
func (st *Store) languageChanged(was, now string) {
	if now == was || !isCurrentStore(st) {
		return
	}
	tellLanguage()
}

func (st *Store) brainLanguageChanged(was, now string) {
	if now == was || !isCurrentStore(st) {
		return
	}
	tellBrainLanguage()
}

func (st *Store) placeCountryChanged(was, now string) {
	if now == was || !isCurrentStore(st) {
		return
	}
	tellPlaceCountry()
}

// tellLanguage tells those registered with OnScreenLanguage the process-wide store's screen language,
// read as it is told: one telling at a time, so a listener is never left with an older language than
// the one it was told before.
func tellLanguage() {
	langTell.Lock()
	defer langTell.Unlock()
	if l := shared.Load(); l != nil && l.s != nil {
		notifyScreenLanguage(l.s.Get().Screen.Language)
	}
}

func tellBrainLanguage() {
	langTell.Lock()
	defer langTell.Unlock()
	if l := shared.Load(); l != nil && l.s != nil {
		notifyBrainLanguage(l.s.Get().Brain.Language)
	}
}

func tellPlaceCountry() {
	langTell.Lock()
	defer langTell.Unlock()
	if l := shared.Load(); l != nil && l.s != nil {
		notifyPlaceCountry(l.s.Get().Home.Place.Country)
	}
}

func tellLanguages() {
	langTell.Lock()
	defer langTell.Unlock()
	if l := shared.Load(); l != nil && l.s != nil {
		c := l.s.Get()
		notifyScreenLanguage(c.Screen.Language)
		notifyBrainLanguage(c.Brain.Language)
		notifyPlaceCountry(c.Home.Place.Country)
	}
}

// langTell keeps the tellings of the screen language in order (tellLanguage, OnScreenLanguage).
var langTell sync.Mutex

// HoldWrites keeps what Update changes in memory, off the flash, until the release it returns is
// called: for a burst of changes, such as a stepper held down on the screen, which is then written
// once rather than once a step. Holds nest, and the last release writes what changed while any was
// held. A change that has to be on disk to count (UpdateOrUndo, UpdateChecked) is still written at
// once, and takes the held ones with it. Calling release more than once is harmless.
func HoldWrites() (release func()) { return store().HoldWrites() }

// Flush writes what HoldWrites is holding now, holds or not: for the daemon stopping while a stepper
// is held, which would lose those changes otherwise. The holds stay open, and a change after it is
// held again.
func Flush() { store().Flush() }

// Flush is the package's Flush for this store.
func (st *Store) Flush() {
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.dirty {
		return
	}
	if err := st.write(); err != nil {
		slog.Warn("config: writing the held changes failed", "path", st.path, "err", err)
	}
}

// HoldWrites is the package's HoldWrites for this store.
func (st *Store) HoldWrites() (release func()) {
	st.mu.Lock()
	st.held++
	st.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			st.mu.Lock()
			defer st.mu.Unlock()
			st.held--
			if st.held > 0 || !st.dirty {
				return
			}
			st.dirty = false
			if err := st.write(); err != nil {
				slog.Warn("config: writing the held changes failed", "path", st.path, "err", err)
			}
		})
	}
}

// UpdateOrUndo is Update for a setting that must not hold unless it was saved: one the file could not
// take is taken back whole, so the next change saved cannot write it behind everyone's back. Keep wake
// clips is one: turned on while the flash was failing, the recorder stays off, and the setting must
// too. A file that was never readable is the exception, since nothing is written over it all run: the
// change holds until the next start, as Update's do.
func (st *Store) UpdateOrUndo(f func(*Config)) error {
	var was, now, wasBrain, nowBrain, wasCountry, nowCountry string
	err := func() error {
		st.mu.Lock()
		defer st.mu.Unlock()
		was, wasBrain, wasCountry = st.c.Screen.Language, st.c.Brain.Language, st.c.Home.Place.Country
		defer func() { now, nowBrain, nowCountry = st.c.Screen.Language, st.c.Brain.Language, st.c.Home.Place.Country }()
		return st.updateOrUndo(f)
	}()
	st.languageChanged(was, now)
	st.brainLanguageChanged(wasBrain, nowBrain)
	st.placeCountryChanged(wasCountry, nowCountry)
	return err
}

func (st *Store) updateOrUndo(f func(*Config)) error {
	before := deepCopy(st.c)
	f(&st.c)
	err := st.write()
	var renamed afterRename
	switch {
	case err == nil, !st.readable:
	case errors.As(err, &renamed):
		// The new file is in place, only not yet flushed with its folder: the disk has the change, and
		// memory keeps it to match. Saved, as far as the caller goes, so what it does for the setting
		// (the recorder Keep wake clips turns on) matches both.
		slog.Warn("config: saved, but the folder could not be flushed after", "path", st.path, "err", err)
		err = nil
	default:
		st.c = before
	}
	return err
}

// UpdateChecked applies a change and writes the file only when f accepts it. A change f refuses, or
// one that could not be saved, is taken back whole — even when the file was never readable. Unlike
// UpdateOrUndo there is no run-long exception for an unreadable file, because this is for something
// the caller reports as done only once it is on disk, and memory alone must not be able to say so.
//
// f may change st.c before returning an error; the change is taken back either way.
func (st *Store) UpdateChecked(f func(*Config) error) error {
	var was, now, wasBrain, nowBrain, wasCountry, nowCountry string
	err := func() error {
		st.mu.Lock()
		defer st.mu.Unlock()
		was, wasBrain, wasCountry = st.c.Screen.Language, st.c.Brain.Language, st.c.Home.Place.Country
		defer func() { now, nowBrain, nowCountry = st.c.Screen.Language, st.c.Brain.Language, st.c.Home.Place.Country }()
		return st.updateChecked(f)
	}()
	st.languageChanged(was, now)
	st.brainLanguageChanged(wasBrain, nowBrain)
	st.placeCountryChanged(wasCountry, nowCountry)
	return err
}

func (st *Store) updateChecked(f func(*Config) error) error {
	before := deepCopy(st.c)
	if err := f(&st.c); err != nil {
		st.c = before
		return err
	}
	err := st.write()
	var renamed afterRename
	switch {
	case err == nil:
	case errors.As(err, &renamed):
		// As UpdateOrUndo: the new file is in place, only not yet flushed with its folder. Memory
		// keeps the change to match what is on disk, and the caller is told it was saved.
		slog.Warn("config: saved, but the folder could not be flushed after", "path", st.path, "err", err)
		err = nil
	default:
		st.c = before
	}
	return err
}

// afterRename is write failing after the new file took the old one's place: what is on disk is the
// change, though a power cut could still lose it.
type afterRename struct{ err error }

func (e afterRename) Error() string { return e.err.Error() }
func (e afterRename) Unwrap() error { return e.err }

// write replaces the file through a temporary one, flushed at every step, because the thing this has
// to survive is a reboot rather than a crash.
//
// A rename is atomic, which is enough for being killed: either the old file or the new one is there.
// It is not enough for losing power. The rename can reach the disk while the data behind it has not,
// and what comes back is the new name with nothing in it — which is how a device that had settings
// comes up with none. So the contents are flushed before the rename and the directory after it.
func (st *Store) write() error {
	if !st.readable {
		return fmt.Errorf("config: %s was not readable, refusing to write over it", st.path)
	}

	b, err := withUnknown(st.c, st.was)
	if err != nil {
		return err
	}
	b = append(b, '\n')

	dir := filepath.Dir(st.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	tmp := st.path + ".tmp"
	// Owner-only: the file holds passwords and tokens (the Reolink recorder's, Music Assistant's, the
	// cameras' for talking through them, a go2rtc server's). Set on the file itself too, since one left from an older
	// build keeps the mode it was made with.
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}

	if err := os.Rename(tmp, st.path); err != nil {
		return err
	}
	st.dirty = false // what HoldWrites held is in the file now too

	if runtime.GOOS == "windows" {
		return nil // directories cannot be synced there, and the rename is already durable enough
	}
	d, err := os.Open(dir)
	if err != nil {
		return afterRename{err}
	}
	defer func() { _ = d.Close() }()
	if err := d.Sync(); err != nil {
		return afterRename{err}
	}
	return nil
}
