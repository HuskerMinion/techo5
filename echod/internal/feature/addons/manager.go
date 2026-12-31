package addons

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safename"
	"github.com/HuskerMinion/techo5/echod/internal/update"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// Root is where add-ons live: one folder each, on userdata, so they outlive updates and nothing of
// them is in the firmware image. On a Panel it is in the app's own files folder — it can write
// nowhere else (root_panel.go).
//
//	<id>/                0755 root: searchable, as the add-on's user has to reach bin/ and state/
//	<id>/bin/<program>   the release's binary, 0755 root, not writable by the add-on
//	<id>/bin/<file>      each extra file its entry pins, 0644 root, under the name addon.json gives it
//	<id>/addon.json      its manifest, as the catalog pinned it
//	<id>/installed.json  what was installed and what the owner agreed to, 0600 root: the daemon's alone
//	<id>/uid             the user id it runs as, kept with a state folder that outlives a removal
//	<id>/state/          0700, the add-on's own user's: kept across updates, its home, {state} in its arguments
//	<id>/uploads/        0700 root: sounds the owner uploaded for it (sound.upload), 0600 root each, kept
//	                     across updates, written only by the device (addonapi/serve, uploads.go)
//	<id>/log, log.1      what it writes, capped and rotated, root's and 0640
//
// The extra files are in bin/ with the program so that everything an update replaces is two names,
// bin and addon.json: staging, the switch, putting the old version back and recover move bin/ whole,
// and the files come and go with the program they were pinned with, never one without the other.
//
// It is a folder of its own on /data, not under /data/techo5-linux: the Dot's boot keeps that folder
// 0700 (it holds the Wi-Fi's password and the SSH host keys), and a user other than root could not get
// through it to its add-on.
//
// UploadsName is the folder in an add-on's that holds the sounds the owner uploaded for it: root's, beside
// its state folder rather than in it, so the daemon never writes into a folder the add-on could change.
const UploadsName = "uploads"

// RunDir is where per-add-on runtime sockets and scratch tmpfs folders (/run/techo5-addons/<id>/tmp)
// live in RAM; on a Panel, in the app's files folder, where nothing is ever mounted. Both are set
// per build in root_other.go and root_panel.go.

// Restarting: soon after an add-on that ran a while stops, then backing off to a minute for one that
// keeps stopping at once, and giving up after giveUpAfter of those in a row; Start tries again.
var (
	restartFirst = 2 * time.Second
	restartMost  = time.Minute
	ranLong      = 30 * time.Second
	giveUpAfter  = 5

	// trialFor is how long an updated add-on has to stay up before the version it replaced is
	// deleted. One that stops sooner is put back.
	trialFor = time.Minute
)

// States an add-on is in, as the card and Home Assistant say them.
const (
	StateRunning    = "running"
	StateStarting   = "starting"
	StateRestarting = "restarting"
	StateStopped    = "stopped"
	StateGaveUp     = "gave up"
	StateNoMemory   = "not enough memory"
	StateFailed     = "could not start"
	StateTooBig     = "stopped, using too much storage"
)

// Errors a caller can tell apart.
var (
	// ErrBusy is an install, update or removal asked for while another is running, or a change to an
	// add-on that one of them is working on.
	ErrBusy = errors.New("addons: another add-on is being installed, updated or removed; try again when it is done")
	// ErrNotAgreed is an install, or an update asking for more, without the box ticked.
	ErrNotAgreed = errors.New("addons: tick the box to say you understand the risk")
	// ErrAsksMore is an update from Home Assistant that asks for more than the owner agreed to: it is
	// installed only from the setup page, where the warning is shown.
	ErrAsksMore = errors.New("addons: this update asks for more than the version installed; install it from the setup page")
	// ErrNotRunning is a change asked for before the supervisor has started.
	ErrNotRunning = errors.New("addons: the add-on supervisor is not running")
	// ErrChanged is an install or update whose listing changed between the page and the press: what the
	// box agreed to is not what would be installed. The page shows the new listing.
	ErrChanged = errors.New("addons: the catalog changed since the page was shown; look at it again before you install")
	// ErrExpired is an install or update from a catalog past its expiry.
	ErrExpired = errors.New("addons: the catalog this device has is out of date, so nothing is installed from it until a fresh one is fetched")
	// ErrCannotInstall is an update whose offer already has a device problem (such as memory or board
	// capabilities) keeping it from installing here.
	ErrCannotInstall = errors.New("addons: cannot install")
	// ErrRolledBack is an update that stopped during its trial, so the version it replaced was put back.
	ErrRolledBack = errors.New("addons: update rolled back")
)

// record is installed.json.
type record struct {
	ID          string       `json:"id"`
	Version     string       `json:"version"`
	Name        string       `json:"name"`
	Author      string       `json:"author"`
	Arch        string       `json:"arch"`
	UID         uint32       `json:"uid"`
	Enabled     bool         `json:"enabled"`
	Agreed      catalog.Asks `json:"agreed"`
	AgreedAt    time.Time    `json:"agreed_at"`
	InstalledAt time.Time    `json:"installed_at"`
	// DiskMB is the storage its listing says it uses, which its state folder is held to (storageMB).
	DiskMB int `json:"disk_mb,omitempty"`
	// RolledBack is the version an update to it went back from, until the next update.
	RolledBack string `json:"rolled_back,omitempty"`
	// Requires is the installed version's catalog requires (device1 and the rest): what it was listed
	// as using, which the add-on API holds some events to.
	Requires []string `json:"requires,omitempty"`
	// Place is the page of the device its entities go on, as its catalog version gives it.
	Place string `json:"place,omitempty"`
	// Own is an add-on of the owner's own (own.go): not from the catalog, installed from an entry whose
	// address they gave on the setup page, which OwnURL keeps for their next check. Only that install
	// writes them, and no entry or manifest has a field that reaches them.
	Own    bool   `json:"own,omitempty"`
	OwnURL string `json:"own_url,omitempty"`
}

// addon is one installed add-on as the supervisor holds it.
type addon struct {
	rec record
	man catalog.Manifest

	// dir is its folder: Root/<id> for one the manager installed, the dev folder's for one the
	// owner dropped in by hand (dev.go).
	dir string
	dev bool // put on the device by hand: no installed.json, no update, no removal of its files

	state, problem string
	firewall       string // why its ports may not be open, when they may not

	writes writeMeter // how much it writes to storage (writes.go)

	tmpMounted int // MB of scratch tmpfs currently mounted for it

	cancel context.CancelFunc
	done   chan struct{} // closed when its supervising loop has ended
	exits  chan struct{} // a token each time it exits, for an update's trial

	// switching is held through a whole Start or Stop, so each finds the one before it done. It is
	// taken before the manager's mu.
	switching sync.Mutex

	// stopWhy is why it is being stopped, for its shutdown event (addonapi.Shutdown*); empty is the
	// daemon going down.
	stopWhy string

	// ownEntry is the entry of an add-on of the owner's own as CheckOwn last fetched it, ownChecked
	// when, and ownProblem why that did not work. Kept in memory only: after a restart there is no
	// update offered until the owner checks again.
	ownEntry   *catalog.Addon
	ownChecked time.Time
	ownProblem string
}

// API is the add-on API's server as the supervisor uses it. Open makes an add-on's socket before its
// program starts and answers the path for TECHO5_ADDON_API; Close takes it away when the add-on stops;
// Removed is told once an add-on has been removed, for what it set on the device to go with it.
type API interface {
	Open(g APIGrant) (string, error)
	Close(id string)
	Removed(id string)
}

// Stopper is an API that tells an add-on it is about to be stopped (stage 4's shutdown event), why
// and in how long; it is whether a connection of the add-on's was there to be told.
type Stopper interface {
	Stopping(id, why string, in time.Duration) bool
}

// Updater is an API that is told once an add-on update has committed (after the new version's
// record is written: after its trial passes when running, or immediately when updated while
// stopped). Never called during a trial or on rollback, so saved device state is cleared only once
// an update that dropped a capability is kept.
type Updater interface {
	Updated(g APIGrant)
}

// StreamAPI is an API that is served over a stream instead of a socket, as the Panel's is: Serve
// answers the grant over rw — a wasm module's standard input and output, bridged by the host that
// started it — until the stream ends. The identity a socket's SO_PEERCRED gives is, here, the module
// this supervisor started: the grant is chosen by the host, never claimed by the add-on. A host that
// serves streams is asked for one when the device runs add-ons as modules (wasmHost); the Linux
// path keeps the socket and its kernel check. The stream is a ReadWriteCloser because ServePipe asks
// its Close to end the connection: closing it is also what wakes a module waiting on its standard
// input.
type StreamAPI interface {
	Serve(g APIGrant, rw io.ReadWriteCloser) error
}

// APIGrant is an add-on as the API serves it: who it runs as, its manifest, and what the owner agreed
// to, of which it is granted the capabilities that are in both.
type APIGrant struct {
	ID     string
	Name   string
	UID    uint32
	Man    catalog.Manifest
	Agreed catalog.Asks
	// Dir is the add-on's folder and BinDir where its program and extra files are: bin/ under Dir
	// for one the manager installed, the dev folder itself for one dropped in by hand.
	Dir    string
	BinDir string
	// UploadsDir is where the sounds the owner uploads for it are kept, with sound.upload (UploadsName).
	UploadsDir string
	// Requires is its catalog version's requires (record.Requires).
	Requires []string
	// Place is the device page its entities go on (record.Place); empty is the device's own.
	Place string
}

// Capabilities is what the add-on is granted: what its manifest uses and the owner agreed to. The two
// are the same for an add-on installed or updated from the catalog, which pins them; the overlap is
// what is granted all the same, so nothing the box did not cover is.
func (g APIGrant) Capabilities() []string {
	var out []string
	for _, c := range g.Man.Capabilities {
		if c == addonapi.CapScreenHold && noVolumeKeys() {
			continue
		}
		// Hearing the room was agreed to with where the sound goes.
		if c == addonapi.CapTalk && (g.Man.Talk == nil || g.Man.Talk.Sends != g.Agreed.TalkSends) {
			continue
		}
		if slices.Contains(g.Agreed.Capabilities, c) {
			out = append(out, c)
		}
	}
	return out
}

// noVolumeKeys is whether this device cannot release a held screen from its buttons: the Skylight
// Calendar 15, whatever its kernel reports. Its two volume keys are adc-keys on one ADC channel (a
// resistor ladder), and Linux adc-keys reports only the key nearest the voltage read, so both are never
// down together. The Shows all have both; a variable for tests.
var noVolumeKeys = layout.Skylight

// capProblem reports why caps cannot be granted on this device, or "" when every capability is supported.
func (m *Manager) capProblem(caps []string) string {
	if d := m.device(); (d.NoVolumeKeys || d.Board == "skylight") && slices.Contains(caps, addonapi.CapScreenHold) {
		return "holds the screen, and this device's volume buttons cannot release it"
	}
	return ""
}

// SetAPI gives the supervisor the add-on API's server.
func (m *Manager) SetAPI(api API) {
	m.mu.Lock()
	m.api = api
	m.mu.Unlock()
}

// APIGrantOf is an installed add-on's grant, when it speaks the API.
func (m *Manager) APIGrantOf(id string) (APIGrant, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.addons[id]
	if !ok || a.man.API == 0 {
		return APIGrant{}, false
	}
	return APIGrant{ID: id, Name: a.rec.Name, UID: a.rec.UID, Man: a.man, Agreed: a.rec.Agreed, Requires: a.rec.Requires, Place: a.rec.Place,
		Dir: a.dir, BinDir: a.binDir(), UploadsDir: filepath.Join(a.dir, UploadsName)}, true
}

// APIGrants is every installed add-on's that speaks the API, by id.
func (m *Manager) APIGrants() []APIGrant {
	m.mu.Lock()
	ids := make([]string, 0, len(m.addons))
	for id := range m.addons {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	slices.Sort(ids)
	var out []APIGrant
	for _, id := range ids {
		if g, ok := m.APIGrantOf(id); ok {
			out = append(out, g)
		}
	}
	return out
}

// job is the install, update or removal running now.
type job struct {
	ID, Version, What string
	At                float32
}

// Manager installs, runs, updates and removes add-ons. There is one (Get); tests make their own.
type Manager struct {
	root     string
	clock    clock
	fw       *firewall
	cat      *catalogStore
	device   func() catalog.Device
	download func(ctx context.Context, b update.Binary, to string, progress func(float32)) error

	// ownFetch and ownDownload fetch the entry of an add-on of the owner's own and the files it names
	// (own.go), by the rules for an address nothing signs (update.FetchOwn).
	ownFetch    func(ctx context.Context, url string, max int64) (b []byte, plain bool, err error)
	ownDownload func(ctx context.Context, b update.Binary, to string, progress func(float32)) error

	// changed is told when what Home Assistant shows may have changed: an add-on installed or removed
	// (its entity comes or goes), or its version or the catalog's.
	changed func(entitiesChanged bool)

	// api serves the add-on API to an add-on whose manifest speaks it (feature/addonapi), nil where
	// nothing does.
	api API

	op sync.Mutex // held for the whole of an install, update or removal

	mu      sync.Mutex
	ctx     context.Context // the supervisor's, while Run runs
	addons  map[string]*addon
	busy    *job
	lastJob string // how the last install, update or removal ended, when it did not go through
	// ownSeen is the entry of the owner's own the setup page is showing before its box (LookOwn).
	ownSeen *OwnListing
	loaded  atomic.Bool
}

func newManager(root string, c clock, run func(string, ...string) error) *Manager {
	return &Manager{
		root:     root,
		clock:    c,
		fw:       newFirewall(run),
		cat:      &catalogStore{dir: root, clock: c},
		device:   thisDevice,
		download: update.Download,
		ownFetch: update.FetchOwn, ownDownload: update.DownloadOwn,
		changed: func(bool) {},
		addons:  map[string]*addon{},
	}
}

// thisDevice is what catalog entries are checked against.
func thisDevice() catalog.Device {
	return catalog.Device{Family: family, Board: layout.Board, Running: layout.Version, Arch: runtime.GOARCH,
		NoVolumeKeys: noVolumeKeys()}
}

func (m *Manager) dir(id string) string { return filepath.Join(m.root, id) }

// binDir is where an add-on's program and extra files are: bin/ under its folder for one the
// manager installed, the folder itself for one the owner dropped in the dev folder, where the
// manifest and its program sit side by side.
func (a *addon) binDir() string {
	if a.dev {
		return a.dir
	}
	return filepath.Join(a.dir, "bin")
}

// program is the path of an add-on's program as its manifest names it.
func (a *addon) program(man catalog.Manifest) string {
	return filepath.Join(a.binDir(), man.Command[0])
}

// load reads the installed add-ons from their folders. A folder whose record or manifest does not read
// is left alone and said in the log: it is not started, and it is not deleted either. What an install
// the device went down in left behind is deleted, and every folder is given the modes it should have.
func (m *Manager) load() {
	if err := os.MkdirAll(m.root, 0o755); err == nil {
		_ = os.Chmod(m.root, 0o755)
	}
	m.cat.load()
	entries, err := os.ReadDir(m.root)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), ".incoming-") {
			_ = os.RemoveAll(filepath.Join(m.root, e.Name()))
			continue
		}
		if !e.IsDir() || !catalog.ValidID(e.Name()) {
			continue
		}
		m.recover(e.Name())
		a, err := m.read(e.Name())
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				slog.Warn("addons: an add-on's folder does not read; it is left as it is", "id", e.Name(), "err", err)
			}
			continue
		}
		m.modes(a.dir, a.rec, a.man)
		m.mu.Lock()
		m.addons[a.rec.ID] = a
		m.mu.Unlock()
	}
	m.loadDev()
	m.loaded.Store(true)
	m.mu.Lock()
	api := m.api
	m.mu.Unlock()
	if l, ok := api.(interface{ Loaded() }); ok {
		l.Loaded()
	}
}

// Loaded is whether the supervisor has finished reading installed add-ons from disk. Before it is
// true, callers must not treat a missing add-on (such as a saved add-on home face) as removed.
func (m *Manager) Loaded() bool { return m.loaded.Load() }

// modes gives an add-on's folders what they need for its user to run it and nothing more: the folder
// and bin/ searchable by anyone and root's, its extra files readable and not writable, state/ its
// user's alone. Go changes user before it changes
// to the state folder and runs the program, so a folder on the way that others cannot search stops
// the add-on before it starts. Set at every start, so a folder made by an older build is put right.
func (m *Manager) modes(dir string, rec record, man catalog.Manifest) {
	for _, d := range []string{dir, filepath.Join(dir, "bin")} {
		if err := os.Chmod(d, 0o755); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("addons: setting a folder's mode", "path", d, "err", err)
		}
	}
	// The record is the daemon's alone (writeRecord); one an older build wrote for anyone to read is
	// put right here, at every start.
	if err := os.Chmod(filepath.Join(dir, "installed.json"), recordMode); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("addons: setting the record's mode", "id", rec.ID, "err", err)
	}
	for _, f := range man.Files {
		// The names were checked when the manifest was read (catalog.ValidFileName), so each is a
		// file in bin/ and nothing else.
		p := filepath.Join(dir, "bin", f)
		if err := os.Chmod(p, 0o644); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("addons: setting an extra file's mode", "path", p, "err", err)
		}
	}
	state := filepath.Join(dir, "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		slog.Warn("addons: making the state folder", "path", state, "err", err)
		return
	}
	_ = os.Chmod(state, 0o700)
	if !RunsAsRoot(man.Root) {
		chown(state, credFor(rec.UID))
	}
}

// recover finishes or undoes an update the device went down in the middle of. The record is written
// with the new version only once the update has been kept, so a record that names the version in .old
// is an update still on trial, or one half switched: what is in .old goes back. A record that names the
// version in place is an update kept whose .old was not deleted yet.
//
// The switch moves two names, bin and addon.json, one at a time, so a power cut can fall between them:
// each is put back on its own, from .old, when its place is empty or holds the new version's; nothing
// is deleted from the add-on's folder unless there is something in .old to put in its place; and .old
// goes only once both names are back where they belong.
func (m *Manager) recover(id string) {
	dir := m.dir(id)
	old := filepath.Join(dir, ".old")
	defer os.RemoveAll(filepath.Join(dir, ".new"))
	if _, err := os.Stat(old); err != nil {
		return
	}
	version := func(path string) string {
		b, err := os.ReadFile(path)
		if err != nil {
			return ""
		}
		man, err := catalog.ParseManifest(b)
		if err != nil {
			return ""
		}
		return man.Version
	}
	var rec record
	if b, err := os.ReadFile(filepath.Join(dir, "installed.json")); err == nil {
		_ = json.Unmarshal(b, &rec)
	}
	inPlace := version(filepath.Join(dir, "addon.json"))
	for _, name := range []string{"bin", "addon.json"} {
		from, to := filepath.Join(old, name), filepath.Join(dir, name)
		if !exists(from) {
			continue
		}
		switch {
		case !exists(to):
			// Its place is empty: the switch moved it aside and went down before the new one came in,
			// or the new one never did.
		case rec.Version == "" || rec.Version == inPlace:
			continue // the version the record names is in place; this is the one it replaced
		default:
			_ = os.RemoveAll(to) // the new version's, on trial or half moved in
		}
		if err := os.Rename(from, to); err != nil {
			slog.Error("addons: putting the previous version back", "id", id, "name", name, "err", err)
		}
	}
	if exists(filepath.Join(dir, "bin")) && version(filepath.Join(dir, "addon.json")) == rec.Version {
		if inPlace != rec.Version {
			slog.Warn("addons: an update was not finished when the device went down; the version before it is back", "id", id, "version", rec.Version)
		}
		_ = os.RemoveAll(old)
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// read is one installed add-on from its folder.
func (m *Manager) read(id string) (*addon, error) {
	b, err := os.ReadFile(filepath.Join(m.dir(id), "installed.json"))
	if err != nil {
		return nil, err
	}
	var rec record
	if err := json.Unmarshal(b, &rec); err != nil {
		return nil, err
	}
	if rec.ID != id {
		return nil, fmt.Errorf("its record is %q's", rec.ID)
	}
	mb, err := os.ReadFile(filepath.Join(m.dir(id), "addon.json"))
	if err != nil {
		return nil, err
	}
	man, err := catalog.ParseManifest(mb)
	if err != nil {
		return nil, err
	}
	return &addon{rec: rec, man: man, state: StateStopped, dir: m.dir(id)}, nil
}

func (m *Manager) writeRecord(dir string, rec record) error {
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	// The daemon's alone: it holds, for an add-on of the owner's own, the whole address its entry came
	// from, which may carry a token, and no add-on's user has a use for another's record or its own.
	// The mode is set again after the write, as a file left from an older build keeps the one it had.
	path := filepath.Join(dir, "installed.json")
	if err := writeWhole(path, b, recordMode); err != nil {
		return err
	}
	return os.Chmod(path, recordMode)
}

// recordMode is installed.json's mode.
const recordMode = 0o600

// Run is the supervisor: it starts every installed add-on that is switched on, keeps the firewall's
// rules for them in place, holds their storage to what they said, fetches the catalog now and then,
// and stops them all when ctx ends.
func (m *Manager) Run(ctx context.Context) error {
	m.load()
	// Whatever a daemon that went down without closing it left open, whether or not anything is
	// installed now: an add-on removed by hand would otherwise keep its ports. And whatever it left
	// running: nothing of an add-on's user's should be, before this starts one.
	m.fw.reset()
	if canDrop() {
		killStrays()
		unmountStaleTmps(RunDir)
	}
	m.mu.Lock()
	m.ctx = ctx
	any := len(m.addons) > 0
	for _, a := range m.addons {
		if a.rec.Enabled {
			m.startLocked(a)
		}
	}
	m.mu.Unlock()
	if any {
		// Home Assistant may have read the entity list before the add-ons were loaded.
		m.changed(true)
	}

	ticks := 0
	for {
		if m.cat.due() {
			if changed, _ := m.cat.refresh(ctx); changed {
				m.changed(false)
			}
		}
		select {
		case <-ctx.Done():
			m.stopAll()
			return nil
		case <-m.clock.After(checkEvery):
		}
		if repaired, broken := m.fw.check(); repaired {
			slog.Warn("addons: the firewall's rules for the add-ons were missing (the image's firewall ran again?); put back")
		} else if broken != "" {
			slog.Warn("addons: the firewall's rules for the add-ons cannot all be put in place; their ports may not be reachable", "missing", broken)
		}
		if ticks++; ticks%storageEvery == 0 {
			m.checkStorage()
			m.checkWrites()
		}
	}
}

// checkEvery is how often the firewall's rules are checked, and storageEvery how many of those go by
// between looks at how much the add-ons keep, which walks their folders, and at how much they write.
var (
	checkEvery   = time.Minute
	storageEvery = 10
)

// storageMB is how much an add-on that says it uses diskMB may keep in its state folder before it is
// stopped: a few times what it said for a small add-on, and at most storageSlackMB above what a large
// one said, so one that grows a little is left alone and a large runtime cannot multiply across the
// partition.
const storageSlackMB = 256

func storageMB(diskMB int) int64 {
	d := int64(diskMB)
	return max(min(d*4, d+storageSlackMB), 64)
}

// checkStorage stops an add-on whose state folder holds more than it may.
func (m *Manager) checkStorage() {
	m.mu.Lock()
	var running []*addon
	for _, a := range m.addons {
		if a.cancel != nil {
			running = append(running, a)
		}
	}
	m.mu.Unlock()
	for _, a := range running {
		m.mu.Lock()
		rec, dir := a.rec, a.dir
		trying := m.busy != nil && m.busy.ID == rec.ID
		m.mu.Unlock()
		if trying {
			continue // an update owns it; stopping it here would read as the update failing its trial
		}
		used, limit := duMB(filepath.Join(dir, "state")), storageMB(rec.DiskMB)
		if used <= limit {
			continue
		}
		why := fmt.Sprintf("it keeps %d MB, and its listing says it uses about %d MB, so it was stopped at %d MB; "+
			"Start runs it again, and Remove can delete what it keeps", used, rec.DiskMB, limit)
		slog.Warn("addons: an add-on was stopped for the storage it uses", "id", rec.ID, "mb", used, "limit", limit)
		m.stopFor(a, addonapi.ShutdownStop)
		m.set(a, StateTooBig, why)
	}
}

// Refresh fetches the catalog now, for the card's Check now and Home Assistant's check.
func (m *Manager) Refresh(ctx context.Context) error {
	changed, err := m.cat.refresh(ctx)
	if changed {
		m.changed(false)
	}
	return err
}

func (m *Manager) stopAll() {
	m.mu.Lock()
	var list []*addon
	for _, a := range m.addons {
		if a.cancel != nil {
			a.cancel()
			list = append(list, a)
		}
	}
	m.ctx = nil
	m.mu.Unlock()
	for _, a := range list {
		m.mu.Lock()
		d := a.done
		m.mu.Unlock()
		if d != nil {
			<-d
		}
	}
}

// startLocked starts an add-on's supervising loop, with m.mu held.
func (m *Manager) startLocked(a *addon) {
	if a.cancel != nil || m.ctx == nil {
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)
	a.cancel, a.done = cancel, make(chan struct{})
	if a.exits == nil {
		a.exits = make(chan struct{}, 8)
	}
	a.state, a.problem, a.firewall = StateStarting, "", ""
	a.stopWhy = "" // a stop that found no program to tell (backoff) must not name the next one
	go m.keep(ctx, a, a.done)
}

// stopFor is stop, with why for the add-on's shutdown event.
func (m *Manager) stopFor(a *addon, why string) {
	m.mu.Lock()
	if a.cancel != nil {
		a.stopWhy = why
	}
	m.mu.Unlock()
	m.stop(a)
}

// tellStopping tells the add-on, through the API, that it is about to be stopped and why: the daemon
// going down unless something else stopped it. It then has stopGrace from the SIGTERM that follows.
func (m *Manager) tellStopping(a *addon, api API) {
	m.mu.Lock()
	why, id := a.stopWhy, a.rec.ID
	a.stopWhy = ""
	m.mu.Unlock()
	if why == "" {
		why = addonapi.ShutdownRestart
	}
	st, ok := api.(Stopper)
	if !ok {
		return
	}
	if st.Stopping(id, why, stopGrace) {
		// A moment for the event to go out ahead of the signal.
		time.Sleep(stopNotice)
	}
}

// stopNotice is how long an add-on told it is being stopped has before its SIGTERM; a variable for tests.
var stopNotice = 100 * time.Millisecond

// stop ends an add-on's supervising loop and waits for its program, and everything its user runs, to
// be gone.
func (m *Manager) stop(a *addon) {
	m.mu.Lock()
	cancel, done := a.cancel, a.done
	m.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	<-done
}

// set is a change of state, said in Home Assistant.
func (m *Manager) set(a *addon, state, problem string) {
	m.mu.Lock()
	a.state, a.problem = state, problem
	m.mu.Unlock()
	m.changed(false)
}

// RunsAsRoot is whether an add-on asking for root, or not, would run as root here: when it asks, and
// when this daemon could not run it as another user. The warning says so in bold either way. On a
// Panel it is false for every add-on: a wasm module runs inside the daemon under the runtime's cap,
// as no user at all — the places that read this to skip per-add-on-user work (its own user's
// processes, its own user's writes) have nothing to skip here, because the host leaves none.
func RunsAsRoot(asks bool) bool {
	if wasmHost {
		return false
	}
	return asks || !canDrop()
}

// cleanUp is what follows every exit of an add-on that does not run as root: everything else its user
// still runs is killed (a program can leave its process group, and would otherwise outlive a stop or a
// removal, and be there for the next start), and what it left in the shared temporary folders goes.
// A wasm module leaves nothing of either: it has no processes of its own, and its uid is the app's —
// killing it would be the daemon killing itself. Nor is uid 0 ever an add-on's user (the range starts
// at firstUID): a record that named it would have the daemon killing every root process there is.
func cleanUp(c *cred, id string) {
	if c == nil || c.UID == 0 || wasmHost {
		return
	}
	if err := killUID(c.UID); err != nil {
		slog.Error("addons: an add-on's processes would not die", "id", id, "err", err)
	}
	sweepUID(c.UID)
}

// keep runs an add-on until ctx ends, starting it again when it stops, with a backoff, and giving up
// after repeated fast crashes.
func (m *Manager) keep(ctx context.Context, a *addon, done chan struct{}) {
	defer func() {
		m.mu.Lock()
		if a.done == done {
			a.cancel, a.done = nil, nil
		}
		m.mu.Unlock()
		close(done)
	}()

	m.mu.Lock()
	rec, man, dir := a.rec, a.man, a.dir
	m.mu.Unlock()
	state := filepath.Join(dir, "state")
	// An add-on of the owner's own is never started as root, whatever is in its folder now: its entry
	// and its manifest were refused for asking, and this is the manifest read back from the storage, or
	// a device that cannot run it as another user.
	if rec.Own && RunsAsRoot(man.Root) {
		slog.Error("addons: an add-on of the owner's own would run as root; not started", "id", rec.ID)
		m.set(a, StateFailed, "it is an add-on of your own, which never runs as root, and it would here")
		exited(a)
		return
	}
	m.modes(dir, rec, man)
	// Whatever its user still runs from before (a daemon that went down without stopping it, a child
	// that left its group) goes before it starts: two copies would fight over its ports and its state.
	if !RunsAsRoot(man.Root) {
		cleanUp(credFor(rec.UID), rec.ID)
	}
	lf, err := openLog(filepath.Join(dir, "log"))
	if err != nil {
		m.set(a, StateFailed, "its log cannot be written: "+err.Error())
		exited(a)
		return
	}
	defer lf.Close()

	var c *cred
	if !RunsAsRoot(man.Root) && !wasmHost {
		// On a Panel there is no other user to run as and no filesystem to mount scratch on: the
		// module runs inside the daemon, and its bounds are the runtime's (wasm_panel.go).
		c = credFor(rec.UID)
	}
	sp := spec{
		ID:   rec.ID,
		Path: a.program(man),
		Args: man.Expand(state),
		Dir:  state,
		// TECHO5_ADDON_BIN is where its program and its extra files are, so it finds them by name
		// whatever the folder add-ons live in.
		Env: []string{addonPath(c == nil), "HOME=" + state, "TECHO5_ADDON=" + rec.ID,
			"TECHO5_ADDON_STATE=" + state, "TECHO5_ADDON_BIN=" + a.binDir()},
		Cred:     c,
		Out:      lf,
		MemoryMB: man.MemoryMB,
	}
	// On a Panel the compiled module lives as long as this loop keeps the add-on: every restart
	// finds the decode ready, and when this returns — stopped, given up on, or the daemon going
	// down — it is freed. On Linux this is nothing (wasm_panel.go, start_other.go).
	defer finishWasm(sp.Path)
	grant := APIGrant{ID: rec.ID, Name: rec.Name, UID: rec.UID, Man: man, Agreed: rec.Agreed, Requires: rec.Requires, Place: rec.Place,
		Dir: dir, BinDir: a.binDir(), UploadsDir: filepath.Join(dir, UploadsName)}
	if c != nil {
		if slices.Contains(grant.Capabilities(), addonapi.CapPanel) {
			// A browser and its compositor run dozens of threads across several processes, and 64-bit
			// Chromium reserves tens of gigabytes of untouched PROT_NONE cages that ulimit -v counts;
			// fits and oom_score_adj still hold it to physical memory.
			sp.NProc, sp.AddressMB = nprocPanelLimit, 0
		} else {
			sp.NProc, sp.AddressMB = nprocLimit, addressMB(man.MemoryMB, rec.Arch)
		}
	}
	// Its socket is made once, before the first start, and stays through its restarts: an add-on that
	// crashes finds it where it was. It goes when the add-on stops. An add-on running as root is never
	// given one (the API refuses root, so a root shell cannot pose as an add-on); the catalog refuses
	// a listing asking for both, and this is a device that cannot drop root for it.
	m.mu.Lock()
	api := m.api
	m.mu.Unlock()
	if man.API > 0 && api != nil {
		switch {
		case wasmHost:
			// On a Panel the add-on runs as a wasm module inside the daemon: there is no socket to
			// name and no other user to run as. Its standard input and output are the API, and the
			// host bridges them to the server for this grant — the identity the socket path reads
			// from the kernel is here the module this supervisor started, which nothing else can
			// hand over.
			if sa, ok := api.(StreamAPI); ok {
				sp.Serve = func(rw io.ReadWriteCloser) error { return sa.Serve(grant, rw) }
				sp.Env = append(sp.Env, addonapi.EnvStdio+"=1")
			} else {
				lf.Note("the add-on API cannot be served over a stream here")
			}
		case c == nil:
			lf.Note("the add-on API is not served to an add-on running as root")
		default:
			if path, err := api.Open(grant); err != nil {
				lf.Note("the add-on API could not be served: " + err.Error())
				slog.Warn("addons: the add-on API could not be served", "id", rec.ID, "err", err)
			} else {
				sp.Env = append(sp.Env, addonapi.EnvSocket+"="+path)
				defer api.Close(rec.ID)
			}
		}
	}

	if man.TmpMB > 0 && c != nil {
		sp.Env = append(sp.Env, addonapi.EnvTmp+"="+filepath.Join(RunDir, rec.ID, "tmp"))
	}

	wait, quick := restartFirst, 0
	for {
		// A device short of memory now may not be in a minute: this is a failure to start like any
		// other, tried again after the backoff and given up on with the rest. On a Panel the module
		// costs more than its cap — the interpreter's decode of it is the bulk of it — and the dev
		// path has no install-time check behind it, so this is the bound that holds there too.
		need := man.MemoryMB + man.TmpMB
		if wasmHost {
			need = wasmNeedMB(man.MemoryMB, sp.Path)
		}
		if ok, why := fits(need); !ok {
			lf.Note("not started: " + why)
			m.set(a, StateNoMemory, why)
			exited(a)
			quick++
		} else if ok, why := m.reserveTmp(a, man.TmpMB, c != nil); !ok {
			lf.Note("not started: " + why)
			m.set(a, StateNoMemory, why)
			exited(a)
			quick++
		} else if _, err := mountTmp(RunDir, rec.ID, man.TmpMB, c); err != nil {
			m.releaseTmp(a)
			lf.Note("could not start: " + err.Error())
			slog.Warn("addons: mounting scratch tmpfs", "id", rec.ID, "err", err)
			m.set(a, StateFailed, err.Error())
			exited(a)
			quick++
		} else if p, err := start(sp); err != nil {
			if man.TmpMB > 0 && c != nil {
				unmountTmp(RunDir, rec.ID)
				m.releaseTmp(a)
			}
			lf.Note("could not start: " + err.Error())
			slog.Warn("addons: an add-on could not start", "id", rec.ID, "err", err)
			m.set(a, StateFailed, err.Error())
			exited(a)
			quick++
		} else {
			who := "as root"
			switch {
			case c != nil:
				who = "as user " + strconv.Itoa(int(c.UID))
			case wasmHost: // a Panel: a module inside the daemon, which is an ordinary app (wasm_panel.go)
				who = "in its sandbox"
			}
			if rec.Own {
				who += ownNote
			}
			lf.Note("started " + rec.Version + " " + who)
			fwProblem := ""
			if err := m.fw.openFor(rec.ID, man.Ports); err != nil {
				fwProblem = err.Error()
				lf.Note(fwProblem)
				slog.Warn("addons: opening an add-on's ports", "id", rec.ID, "err", err)
			}
			m.mu.Lock()
			a.firewall = fwProblem
			m.mu.Unlock()
			m.mu.Lock()
			a.writes.begin(p.Pid(), m.clock.Now())
			m.mu.Unlock()
			m.set(a, StateRunning, "")
			start := m.clock.Now()
			gone := make(chan error, 1)
			go func() { gone <- p.Wait() }()
			select {
			case <-ctx.Done():
				m.tellStopping(a, api)
				p.Stop()
				<-gone
				m.wroteLast(a, p)
				m.fw.closeFor(rec.ID)
				cleanUp(c, rec.ID)
				if man.TmpMB > 0 && c != nil {
					unmountTmp(RunDir, rec.ID)
					m.releaseTmp(a)
				}
				lf.Note("stopped")
				m.set(a, StateStopped, "")
				return
			case err = <-gone:
			}
			m.wroteLast(a, p)
			m.fw.closeFor(rec.ID)
			cleanUp(c, rec.ID)
			if man.TmpMB > 0 && c != nil {
				unmountTmp(RunDir, rec.ID)
				m.releaseTmp(a)
			}
			ran := m.clock.Now().Sub(start)
			why := "exited"
			if err != nil {
				why = err.Error()
			}
			lf.Note(fmt.Sprintf("stopped by itself after %v: %s", ran.Round(time.Second), why))
			slog.Warn("addons: an add-on stopped", "id", rec.ID, "after", ran.Round(time.Second), "err", err)
			exited(a)
			if ran >= ranLong {
				wait, quick = restartFirst, 0
			} else {
				quick++
			}
		}
		if quick >= giveUpAfter {
			m.mu.Lock()
			last := a.state
			m.mu.Unlock()
			why := fmt.Sprintf("it stopped %d times in a row soon after starting, so it is not started again until Start is pressed", quick)
			if last == StateNoMemory {
				why = fmt.Sprintf("there was not enough memory for it %d times in a row, so it is not tried again until Start is pressed", quick)
			}
			lf.Note("given up: " + why)
			m.set(a, StateGaveUp, why)
			return
		}
		// One waiting for memory keeps saying so through the wait, which is the reason for it.
		m.mu.Lock()
		short := a.state == StateNoMemory
		m.mu.Unlock()
		if !short {
			m.set(a, StateRestarting, "")
		}
		select {
		case <-ctx.Done():
			m.set(a, StateStopped, "")
			return
		case <-m.clock.After(wait):
		}
		if quick > 0 {
			wait = min(wait*2, restartMost)
		}
	}
}

// reserveTmp reserves mb of simultaneous scratch tmpfs budget for a when unprivileged.
func (m *Manager) reserveTmp(a *addon, mb int, unpriv bool) (bool, string) {
	if mb <= 0 || !unpriv {
		return true, ""
	}
	capMB := tmpCapMB()
	m.mu.Lock()
	defer m.mu.Unlock()
	used := 0
	for _, other := range m.addons {
		if other != a {
			used += other.tmpMounted
		}
	}
	if used+mb > capMB {
		return false, fmt.Sprintf("needs %d MB of scratch memory, and running add-ons already hold %d of %d MB", mb, used, capMB)
	}
	a.tmpMounted = mb
	return true, ""
}

func (m *Manager) releaseTmp(a *addon) {
	m.mu.Lock()
	a.tmpMounted = 0
	m.mu.Unlock()
}

// wroteLast counts the last of what an add-on's program wrote, once it has exited.
func (m *Manager) wroteLast(a *addon, p process) {
	final, known := p.Wrote()
	m.mu.Lock()
	a.writes.end(final, known, m.clock.Now())
	m.mu.Unlock()
}

// exited tells an update on trial that the add-on is not up: it stopped, or never started.
func exited(a *addon) {
	select {
	case a.exits <- struct{}{}:
	default:
	}
}

// Start switches an add-on on and starts it, which is also how one that was given up on is tried again.
func (m *Manager) Start(id string) error { return m.enable(id, true) }

// Stop stops an add-on and leaves it off, across restarts, until Start.
func (m *Manager) Stop(id string) error { return m.enable(id, false) }

func (m *Manager) enable(id string, on bool) error {
	m.mu.Lock()
	a, ok := m.addons[id]
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("addons: %s is not installed", id)
	}
	a.switching.Lock()
	defer a.switching.Unlock()
	m.mu.Lock()
	switch {
	case m.addons[id] != a: // removed while this waited
		m.mu.Unlock()
		return fmt.Errorf("addons: %s is not installed", id)
	case m.ctx == nil:
		m.mu.Unlock()
		return ErrNotRunning
	case m.busy != nil && m.busy.ID == id:
		// An update on trial, or a removal, owns the add-on until it is done: a Stop now would be
		// undone by the trial's end, and a Start would race the removal.
		m.mu.Unlock()
		return ErrBusy
	}
	was := a.rec.Enabled
	a.rec.Enabled = on
	rec := a.rec
	dev := a.dev
	m.mu.Unlock()
	// A dev add-on's folder is the owner's: Start and Stop hold for this run only. For any other the
	// record is written only when it changes, as an automation may send the same command again and again.
	if !dev && on != was {
		if err := m.writeRecord(m.dir(id), rec); err != nil {
			m.mu.Lock()
			a.rec.Enabled = was // nothing was saved or stopped, so it must not say so
			m.mu.Unlock()
			m.changed(false)
			return err
		}
	}
	if on {
		m.mu.Lock()
		m.startLocked(a)
		m.mu.Unlock()
	} else {
		m.stopFor(a, addonapi.ShutdownStop)
	}
	m.changed(false)
	return nil
}

// begin takes the one install, update or removal allowed at a time.
func (m *Manager) begin(id, version, what string) (func(failed error), error) {
	if !m.op.TryLock() {
		return nil, ErrBusy
	}
	m.mu.Lock()
	m.busy = &job{ID: id, Version: version, What: what}
	m.lastJob = ""
	m.mu.Unlock()
	m.changed(false)
	return func(failed error) {
		m.mu.Lock()
		m.busy = nil
		if failed != nil {
			m.lastJob = failed.Error()
		}
		m.mu.Unlock()
		m.op.Unlock()
		m.changed(false)
	}, nil
}

// refused is what the card says for an install or update turned down before it began, as begin's end
// says it for one turned down after.
func (m *Manager) refused(err error) {
	if err == nil {
		return
	}
	m.mu.Lock()
	m.lastJob = err.Error()
	m.mu.Unlock()
	m.changed(false)
}

// progress is how far a download has got, said in Home Assistant at each whole percent.
func (m *Manager) progress(at float32) {
	m.mu.Lock()
	moved := false
	if m.busy != nil {
		moved = int(m.busy.At*100) != int(at*100)
		m.busy.At = at
	}
	m.mu.Unlock()
	if moved {
		m.changed(false)
	}
}

func (m *Manager) phase(what string) {
	m.mu.Lock()
	if m.busy != nil {
		m.busy.What = what
	}
	m.mu.Unlock()
	m.changed(false)
}

// offered is the catalog's entry for an add-on and the version of it this device would install.
func (m *Manager) offered(id, version string) (catalog.Addon, catalog.Version, error) {
	cat, ok := m.cat.get()
	if !ok {
		return catalog.Addon{}, catalog.Version{}, errors.New("addons: the catalog has not been fetched yet; try again in a minute")
	}
	if m.cat.expired() {
		return catalog.Addon{}, catalog.Version{}, ErrExpired
	}
	a, ok := cat.Find(id)
	if !ok {
		return a, catalog.Version{}, fmt.Errorf("addons: %s is not in the catalog", id)
	}
	v, ok := a.Version(version)
	if !ok {
		return a, v, fmt.Errorf("addons: the catalog has no %s %s", id, version)
	}
	if !a.Listed(v) {
		return a, v, fmt.Errorf("addons: %s %s is no longer listed", id, version)
	}
	if ok, why := v.RunsOn(m.device()); !ok {
		return a, v, fmt.Errorf("addons: %s %s %s", a.Name, version, why)
	}
	return a, v, nil
}

// nameClash is another installed add-on whose names in Home Assistant one of this add-on's would be:
// an add-on's id has its dashes made underscores there, so "foo" with an entity "bar_x" and "foo-bar"
// with one called "x" would both be addon_foo_bar_x, and "foo" with an entity "bar" would be "foo-bar"'s
// update entity. Two alike would leave one of them out of Home Assistant, so the second is refused.
func (m *Manager) nameClash(id string, man catalog.Manifest) error {
	mine := map[string]bool{}
	for _, o := range objectIDsOf(id, man) {
		mine[o] = true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for other, a := range m.addons {
		if other == id {
			continue
		}
		for _, o := range objectIDsOf(other, a.man) {
			if mine[o] {
				return fmt.Errorf("addons: its name in Home Assistant, %s, would be one of %s's", o, a.rec.Name)
			}
		}
	}
	return nil
}

// clash is another installed add-on already asking for one of these ports.
func (m *Manager) clash(id string, ports []catalog.Port) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for other, a := range m.addons {
		if other == id {
			continue
		}
		for _, p := range ports {
			for _, q := range a.rec.Agreed.Ports {
				if p.Overlaps(q) {
					return fmt.Errorf("addons: port %s is %s's already", p, a.rec.Name)
				}
			}
		}
	}
	return nil
}

// room checks the disk for a version, with what the build for arch downloads on top (its binary and
// its extra files) and storageReserveMB (reserve_other.go, reserve_dot.go) kept free for TECHO5
// updates. Storage the add-on's state folder already occupies on disk (during an update, or a
// reinstall over kept state) is not counted a second time against free space.
func (m *Manager) room(id string, v catalog.Version, arch string) error {
	free, err := freeMB(m.root)
	if err != nil {
		return nil // not knowing is not a reason to refuse
	}
	need, ok := neededMB(v, arch)
	if !ok {
		return errors.New("addons: its listing gives sizes that do not add up to an amount of storage")
	}
	if id != "" {
		already := min(max(duMB(filepath.Join(m.dir(id), "state")), 0), int64(v.DiskMB))
		need -= already
	}
	need += storageReserveMB
	if free < need {
		err := fmt.Errorf("addons: it needs about %d MB of room on the device's storage (%d MB of which TECHO5 keeps free for updates), and %d MB is free",
			need, storageReserveMB, free)
		if keepsFireOS() {
			err = fmt.Errorf("%w. This Echo also keeps Fire OS, which leaves little room for add-ons", err)
		}
		return err
	}
	return nil
}

// maxPartMB bounds each size room adds up, a petabyte: far past any device, and small enough that a few
// of them cannot overflow the sum.
const maxPartMB = 1 << 30

// neededMB is the room a version takes on the device, in whole megabytes, and whether its sizes make
// one. The catalog checks them (catalog.Version.valid), but this is the last word before writing to the
// storage, so a size that is negative, or so large the sum would wrap, refuses rather than passing as
// little or no room.
func neededMB(v catalog.Version, arch string) (int64, bool) {
	parts := []int64{int64(v.DiskMB), v.Binaries[arch].Size >> 20, 1}
	for _, f := range v.FilesFor(arch) {
		if f.Size < 0 || f.Size > maxPartMB<<20 {
			return 0, false
		}
		parts = append(parts, (f.Size+1<<20-1)>>20)
	}
	var need int64
	for _, p := range parts {
		if p < 0 || p > maxPartMB {
			return 0, false
		}
		need += p
	}
	return need, true
}

// fetchVersion downloads a version's manifest, binary and extra files into dir, checking each against
// the catalog. Any one that does not check out fails the whole: the caller deletes dir, and nothing of
// the version is installed.
func (m *Manager) fetchVersion(ctx context.Context, id string, v catalog.Version, dir string) (catalog.Manifest, error) {
	return m.fetchVersionAs(ctx, id, v, dir, false)
}

// fetchVersionAs is fetchVersion for a version of the catalog's, or with own, for one of an add-on of
// the owner's own: its files come by the rules for an address nothing signs (ownDownload), and a
// manifest that asks for root is refused whatever its entry said.
func (m *Manager) fetchVersionAs(ctx context.Context, id string, v catalog.Version, dir string, own bool) (catalog.Manifest, error) {
	download := m.download
	if own {
		download = m.ownDownload
	}
	d := m.device()
	b := v.Binaries[d.Arch]
	files := v.FilesFor(d.Arch)
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		return catalog.Manifest{}, err
	}
	mpath := filepath.Join(dir, "addon.json")
	if err := download(ctx, *v.Manifest, mpath, nil); err != nil {
		return catalog.Manifest{}, fmt.Errorf("addons: downloading its manifest: %w", err)
	}
	mb, err := os.ReadFile(mpath)
	if err != nil {
		return catalog.Manifest{}, err
	}
	man, err := catalog.ParseManifest(mb)
	if err != nil {
		return man, err
	}
	if err := man.Matches(id, v, d.Arch); err != nil {
		return man, fmt.Errorf("addons: refused: %w", err)
	}
	if own && (man.Root || v.Root) {
		return man, ErrOwnRoot
	}
	if err := os.Chmod(mpath, 0o644); err != nil {
		return man, err
	}
	m.phase("downloading")
	// One progress over everything downloaded, by size, so the card's percentage does not start over
	// for each file.
	total, done := b.Size, int64(0)
	for _, f := range files {
		total += f.Size
	}
	share := func(size int64) func(float32) {
		from := done
		done += size
		return func(at float32) {
			if total > 0 {
				m.progress(float32(float64(from)+float64(at)*float64(size)) / float32(total))
			}
		}
	}
	prog := filepath.Join(dir, "bin", man.Command[0])
	if err := download(ctx, b, prog, share(b.Size)); err != nil {
		return man, fmt.Errorf("addons: downloading it: %w", err)
	}
	if err := os.Chmod(prog, 0o755); err != nil {
		return man, err
	}
	// Under the catalog's names, which Matches has just found are the manifest's, each checked by its
	// size and hash as the binary is. Root's, as the daemon downloads them, and read-only to the add-on:
	// they are what was pinned, which the add-on reads and unpacks into its state, never changes.
	for _, f := range files {
		p, err := safename.Join(filepath.Join(dir, "bin"), f.Name)
		if err != nil {
			return man, err
		}
		if err := download(ctx, f.Binary, p, share(f.Size)); err != nil {
			return man, fmt.Errorf("addons: downloading its extra file %s: %w", f.Name, err)
		}
		if err := os.Chmod(p, 0o644); err != nil {
			return man, err
		}
	}
	return man, nil
}

// allocUID is the user id an add-on is installed as: the one a state folder kept by its last removal
// is owned by, or else the next never given out, which is kept (next-uid) before it is used, so it is
// never given out twice, whatever happens after.
func (m *Manager) allocUID(id string) (uint32, error) {
	parse := func(b []byte) (uint32, bool) {
		n, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 32)
		return uint32(n), err == nil && n >= firstUID && n <= lastUID+1
	}
	if b, err := os.ReadFile(filepath.Join(m.dir(id), "uid")); err == nil {
		if n, ok := parse(b); ok && n <= lastUID {
			return n, nil
		}
	}
	next := uint32(firstUID)
	if b, err := os.ReadFile(filepath.Join(m.root, "next-uid")); err == nil {
		if n, ok := parse(b); ok {
			next = n
		}
	}
	// An older build gave out ids without the mark: none of those may be given again either.
	entries, _ := os.ReadDir(m.root)
	for _, e := range entries {
		if b, err := os.ReadFile(filepath.Join(m.root, e.Name(), "uid")); err == nil {
			if n, ok := parse(b); ok && n >= next {
				next = n + 1
			}
		}
	}
	if next > lastUID {
		return 0, errNoUID
	}
	if err := writeWhole(filepath.Join(m.root, "next-uid"), []byte(strconv.Itoa(int(next+1))+"\n"), 0o644); err != nil {
		return 0, err
	}
	return next, nil
}

// Install installs an add-on from the catalog and starts it. agreed is the box on the setup page's
// warning, ticked, and shown is what the card showed above it (catalog.Shown): nothing is installed
// without the box, nothing whose listing has changed since the page, and nothing but the setup page
// asks for an install.
func (m *Manager) Install(ctx context.Context, id, version, shown string, agreed bool) (err error) {
	return m.install(ctx, id, version, agreed, "", func() (catalog.Addon, catalog.Version, error) {
		entry, v, err := m.offered(id, version)
		if err == nil && shown != catalog.Shown(entry, v) {
			err = ErrChanged
		}
		return entry, v, err
	})
}

// install is Install once what is installed is known: offered answers the entry and the version, from
// the catalog, or for an add-on of the owner's own (ownURL not empty, the address its entry came from)
// the entry the setup page showed (InstallOwn), and refuses what may not be installed. Everything
// after is the same for both, but for where the files are fetched from and the mark in the record.
func (m *Manager) install(ctx context.Context, id, version string, agreed bool, ownURL string, offered func() (catalog.Addon, catalog.Version, error)) (err error) {
	own := ownURL != ""
	defer func() { m.refused(err) }()
	if !agreed {
		return ErrNotAgreed
	}
	end, err := m.begin(id, version, "checking")
	if err != nil {
		return err
	}
	defer func() { end(err) }()
	m.mu.Lock()
	running := m.ctx != nil
	_, have := m.addons[id]
	m.mu.Unlock()
	switch {
	case !running:
		return ErrNotRunning
	case have:
		return fmt.Errorf("addons: %s is installed already", id)
	}

	entry, v, err := offered()
	if err != nil {
		return err
	}
	if ok, why := fits(v.MemoryMB + v.TmpMB); !ok {
		return errors.New("addons: it " + why)
	}
	if v.TmpMB > tmpCapMB() {
		return fmt.Errorf("addons: it needs %d MB of scratch memory, and this device allows at most %d MB", v.TmpMB, tmpCapMB())
	}
	if why := m.capProblem(v.Capabilities); why != "" {
		return errors.New("addons: it " + why)
	}
	if err := m.clash(id, v.Ports); err != nil {
		return err
	}
	if err := os.MkdirAll(m.root, 0o755); err != nil {
		return err
	}
	if err := m.room(id, v, m.device().Arch); err != nil {
		return err
	}

	stage := filepath.Join(m.root, ".incoming-"+id)
	_ = os.RemoveAll(stage)
	defer os.RemoveAll(stage)
	man, err := m.fetchVersionAs(ctx, id, v, stage, own)
	if err != nil {
		return err
	}
	if own && RunsAsRoot(man.Root) {
		return ErrOwnRoot
	}
	if err := m.nameClash(id, man); err != nil {
		return err
	}
	uid, err := m.allocUID(id)
	if err != nil {
		return err
	}
	now := m.clock.Now()
	rec := record{ID: id, Version: v.Version, Name: entry.Name, Author: entry.Author, Arch: m.device().Arch, UID: uid,
		Enabled: true, Agreed: v.Asks(m.device().Arch), AgreedAt: now, InstalledAt: now, DiskMB: v.DiskMB,
		Requires: slices.Clone(v.Requires), Place: v.Place, Own: own, OwnURL: ownURL}

	// Into place: the add-on's folder may already be there, holding the state a removal kept.
	m.phase("installing")
	dir := m.dir(id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	_ = os.RemoveAll(filepath.Join(dir, "bin"))
	if err := os.Rename(filepath.Join(stage, "bin"), filepath.Join(dir, "bin")); err != nil {
		return err
	}
	if err := os.Rename(filepath.Join(stage, "addon.json"), filepath.Join(dir, "addon.json")); err != nil {
		return err
	}
	if err := writeWhole(filepath.Join(dir, "uid"), []byte(strconv.Itoa(int(uid))+"\n"), 0o644); err != nil {
		return err
	}
	// Whatever add-on kept the folder's state, it is this one's now (keptByCatalog).
	if err := os.Remove(filepath.Join(dir, ownKeptMark)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Sounds a removal kept go when the version installed now does not ask for sound.upload at all: its
	// card has no sounds form, so they could be neither seen nor deleted. Here at install and not when it
	// starts, since an update's trial starts it too, and a trial that rolls back must find them as they were.
	if !slices.Contains(man.Capabilities, addonapi.CapSoundUpload) {
		if err := serve.RemoveUploads(filepath.Join(dir, UploadsName)); err != nil {
			return err
		}
	}
	m.modes(dir, rec, man)
	if err := m.writeRecord(dir, rec); err != nil {
		return err
	}
	slog.Info("addons: installed", "id", id, "version", v.Version, "author", entry.Author, "root", RunsAsRoot(man.Root), "own", own)

	a := &addon{rec: rec, man: man, state: StateStopped, dir: dir}
	m.mu.Lock()
	m.addons[id] = a
	m.startLocked(a)
	m.mu.Unlock()
	m.changed(true)
	return nil
}

// Offer is a newer version of an installed add-on: what it is, what it asks that the owner has not
// agreed to, if anything, and what the card shows for it (catalog.Shown), which its form carries back.
// Problem is why it cannot be installed here, when it cannot.
type Offer struct {
	Version string
	More    []string
	// ByHA is an update Home Assistant's Install may agree to: everything new in it is ordinary
	// (Ordinary), and its summary there lists all of it.
	ByHA bool
	// Ordinary is an update that asks for nothing new but commands, entities, Home Assistant entities to
	// read and ordinary capabilities (catalog.Asks.OnlyOrdinary).
	Ordinary bool
	// OnlyReads is an update whose only new ask is entities to read. It is ordinary too; the summary
	// words it on its own when the list does not fit.
	OnlyReads bool
	Problem   string
	Shown     string
	// SHA256 is the hash the entry pins this device's program by, for an add-on of the owner's own: the
	// card shows the start of it beside the update, as nothing but that entry says what the new
	// version is.
	SHA256 string
}

// offer is the update for an installed add-on, if the catalog has one and is not out of date.
//
// An add-on of the owner's own is offered only what its own entry has, as the owner last had it
// checked (CheckOwn): never anything from the catalog, whether or not the catalog has come to list
// its id since.
func (m *Manager) offer(rec record) (catalog.Addon, catalog.Version, *Offer) {
	var entry catalog.Addon
	if rec.Own {
		var ok bool
		if entry, ok = m.ownOffered(rec.ID); !ok {
			return catalog.Addon{}, catalog.Version{}, nil
		}
	} else {
		cat, ok := m.cat.get()
		if !ok {
			return catalog.Addon{}, catalog.Version{}, nil
		}
		entry, ok = cat.Find(rec.ID)
		if !ok || m.cat.expired() {
			return entry, catalog.Version{}, nil
		}
	}
	v, ok := entry.Newest(m.device())
	if !ok || v.Version == rec.Version || !update.Newer(v.Version, rec.Version) {
		return entry, v, nil
	}
	asks := v.Asks(m.device().Arch)
	o := &Offer{Version: v.Version, More: asks.More(rec.Agreed), Shown: catalog.Shown(entry, v)}
	o.OnlyReads = asks.OnlyHARead(rec.Agreed)
	o.Ordinary = asks.OnlyOrdinary(rec.Agreed, OrdinaryCapability)
	_, o.ByHA = updateSummary(o)
	if rec.Own {
		o.Shown, o.SHA256 = ownShown(rec.OwnURL, entry, v), v.Binaries[m.device().Arch].SHA256
	}
	m.mu.Lock()
	heldMB := 0
	if cur := m.addons[rec.ID]; cur != nil {
		heldMB = cur.tmpMounted
		if cur.cancel != nil {
			heldMB += cur.man.MemoryMB
		}
	}
	m.mu.Unlock()
	if ok, why := fits(max((v.MemoryMB+v.TmpMB)-heldMB, 0)); !ok {
		o.Problem = "it " + why
	} else if v.TmpMB > tmpCapMB() {
		o.Problem = fmt.Sprintf("it needs %d MB of scratch memory, and this device allows at most %d MB", v.TmpMB, tmpCapMB())
	} else if why := m.capProblem(v.Capabilities); why != "" {
		o.Problem = "it " + why
	}
	return entry, v, o
}

// Update installs the newest version the catalog has of an add-on, and keeps it only if it stays up for
// trialFor; otherwise the version it replaced is put back. agreed is the setup page's box, which is
// asked only when the update asks for more than was agreed to, and shown what the card showed for the
// update; fromHA is Home Assistant's install, which is refused for such an update (ErrAsksMore), as the
// warning is not seen there, and which shows nothing to compare. The exception is an update whose
// new asks are all ordinary and all in its summary (Offer.ByHA): Home Assistant's Install agrees to it,
// and then shown is the card's, as its summary was when it was published.
func (m *Manager) Update(ctx context.Context, id, shown string, agreed, fromHA bool) (err error) {
	defer func() { m.refused(err) }()
	m.mu.Lock()
	a, ok := m.addons[id]
	var rec record
	if ok {
		rec = a.rec
	}
	supervising := m.ctx
	m.mu.Unlock()
	switch {
	case !ok:
		return fmt.Errorf("addons: %s is not installed", id)
	case supervising == nil:
		return ErrNotRunning
	case a.dev:
		// A dev add-on is the owner's folder, not the catalog's: there is no version of it to
		// install, and swapping a catalog version under it would leave the owner's files beside
		// a record that does not describe them (dev.go).
		return fmt.Errorf("addons: %s was put on the device by hand; it is not updated from the catalog — replace its files to update it", id)
	case rec.Own && fromHA:
		// With the owner on the setup page or not at all, whatever the update asks for.
		return ErrOwnSetup
	}
	// The trial ends early when the caller gives up or the daemon stops, whichever comes first.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopTrial := context.AfterFunc(supervising, cancel)
	defer stopTrial()
	if !rec.Own && m.cat.expired() {
		return ErrExpired
	}
	_, v, o := m.offer(rec)
	if o == nil {
		return fmt.Errorf("addons: there is no newer %s to install", rec.Name)
	}
	if o.Problem != "" {
		return fmt.Errorf("%w: %s", ErrCannotInstall, o.Problem)
	}
	haAgrees := fromHA && o.ByHA
	if (!fromHA || haAgrees) && shown != o.Shown {
		return ErrChanged
	}
	if len(o.More) > 0 && !haAgrees && (fromHA || !agreed) {
		if fromHA {
			return ErrAsksMore
		}
		return ErrNotAgreed
	}
	end, err := m.begin(id, v.Version, "checking")
	if err != nil {
		return err
	}
	defer func() { end(err) }()
	if rec.Own {
		// Its entry was held to the rules when it was fetched (CheckOwn); the device is held to them now.
		if v.Root || !canDrop() {
			return ErrOwnRoot
		}
	} else if _, _, err := m.offered(id, v.Version); err != nil {
		return err
	}
	if err := m.clash(id, v.Ports); err != nil {
		return err
	}
	if err := m.room(id, v, m.device().Arch); err != nil {
		return err
	}
	m.mu.Lock()
	rec = a.rec // as it is now, under the job: nothing else changes it from here
	listed := listedOf(a.rec, a.man)
	m.mu.Unlock()
	// Home Assistant is given the add-on's entities as soon as the new version switches in, so its
	// commands, entities and Home Assistant reads are there during its trial rather than a minute later,
	// and again at the end if the trial puts the version before it back.
	relist := func() {
		m.mu.Lock()
		now := listedOf(a.rec, a.man)
		m.mu.Unlock()
		if !slices.Equal(listed, now) {
			listed = now
			m.changed(true)
		}
	}
	defer relist()

	dir := m.dir(id)
	stage, old := filepath.Join(dir, ".new"), filepath.Join(dir, ".old")
	_ = os.RemoveAll(stage)
	_ = os.RemoveAll(old)
	defer os.RemoveAll(stage)
	man, err := m.fetchVersionAs(ctx, id, v, stage, rec.Own)
	if err != nil {
		return err
	}
	if err := m.nameClash(id, man); err != nil {
		return err
	}

	// The switch: the old version stopped and moved aside whole, the new one moved in, and started.
	m.phase("switching")
	wasOn := rec.Enabled
	m.stopFor(a, addonapi.ShutdownUpdate)
	if err := os.MkdirAll(old, 0o755); err != nil {
		m.restart(a, wasOn)
		return err
	}
	swap := func(from, to string) error {
		for _, name := range []string{"bin", "addon.json"} {
			if err := os.Rename(filepath.Join(from, name), filepath.Join(to, name)); err != nil {
				return err
			}
		}
		return nil
	}
	if err := swap(dir, old); err != nil {
		_ = swap(old, dir)
		m.restart(a, wasOn)
		return err
	}
	if err := swap(stage, dir); err != nil {
		putBack(dir, old)
		m.restart(a, wasOn)
		return err
	}
	next := rec
	// It stays as on or off as it was: an update installed while it was stopped is not a Start.
	next.Version, next.Enabled, next.RolledBack, next.DiskMB = v.Version, wasOn, "", v.DiskMB
	next.Requires, next.Place = slices.Clone(v.Requires), v.Place
	if len(o.More) > 0 {
		next.Agreed, next.AgreedAt = merged(rec.Agreed, v.Asks(m.device().Arch)), m.clock.Now()
	}
	m.modes(dir, next, man)

	if !wasOn {
		// Stopped, it stays stopped: the new version goes in without a trial, which would mean starting
		// it, and is tried the next time Start is pressed, as any start is.
		m.mu.Lock()
		a.rec, a.man = next, man
		m.mu.Unlock()
		relist()
		if err := m.writeRecord(dir, next); err != nil {
			return err
		}
		_ = os.RemoveAll(old)
		m.notifyUpdated(next, man, dir)
		slog.Info("addons: updated while stopped", "id", id, "from", rec.Version, "to", v.Version, "own", rec.Own)
		return nil
	}

	m.mu.Lock()
	a.rec, a.man = next, man
	for len(a.exits) > 0 {
		<-a.exits
	}
	m.startLocked(a)
	exits := a.exits
	m.mu.Unlock()
	relist()
	m.phase("trying")

	select {
	case <-exits:
		// It did not stay up: back to the version it replaced.
		slog.Warn("addons: an update did not stay up; going back", "id", id, "tried", v.Version, "back_to", rec.Version)
		m.stopFor(a, addonapi.ShutdownUpdate)
		putBack(dir, old)
		back, rerr := m.read(id)
		rec.RolledBack = v.Version
		m.mu.Lock()
		if rerr == nil {
			a.man = back.man
		}
		a.rec = rec
		m.mu.Unlock()
		_ = m.writeRecord(dir, rec)
		m.restart(a, wasOn)
		return fmt.Errorf("%w: %s %s did not stay up for %v, so %s is back", ErrRolledBack, rec.Name, v.Version, trialFor, rec.Version)
	case <-m.clock.After(trialFor):
	case <-ctx.Done():
		// The daemon is stopping before the trial was over: the record still names the version in
		// .old, so the next start puts it back (recover) rather than keep one that was never proved.
		return ctx.Err()
	}
	// The record first, as it is now: once it names the new version the update is kept, and an .old
	// left behind by a power cut here is only deleted at the next start.
	m.mu.Lock()
	kept := a.rec
	m.mu.Unlock()
	if err := m.writeRecord(dir, kept); err != nil {
		return err
	}
	_ = os.RemoveAll(old)
	m.notifyUpdated(kept, man, dir)
	slog.Info("addons: updated", "id", id, "from", rec.Version, "to", v.Version, "own", rec.Own)
	return nil
}

func (m *Manager) notifyUpdated(rec record, man catalog.Manifest, dir string) {
	m.mu.Lock()
	api := m.api
	m.mu.Unlock()
	u, ok := api.(Updater)
	if !ok {
		return
	}
	u.Updated(APIGrant{
		ID:         rec.ID,
		Name:       rec.Name,
		UID:        rec.UID,
		Man:        man,
		Agreed:     rec.Agreed,
		Requires:   slices.Clone(rec.Requires),
		Place:      rec.Place,
		BinDir:     filepath.Join(dir, "bin"),
		UploadsDir: filepath.Join(dir, UploadsName),
	})
}

// putBack moves the version in old back over whatever is in dir, name by name, deleting a name in dir
// only when old has one to put in its place.
func putBack(dir, old string) {
	for _, name := range []string{"bin", "addon.json"} {
		from, to := filepath.Join(old, name), filepath.Join(dir, name)
		if !exists(from) {
			continue
		}
		_ = os.RemoveAll(to)
		if err := os.Rename(from, to); err != nil {
			slog.Error("addons: putting the previous version back failed", "name", name, "err", err)
		}
	}
}

// restart starts an add-on again after an update stopped it, if it was on.
func (m *Manager) restart(a *addon, on bool) {
	if !on {
		return
	}
	m.mu.Lock()
	m.startLocked(a)
	m.mu.Unlock()
}

// merged is everything agreed to in either, but for the extra files, which are the ones agreed to now:
// a file is agreed to by its hash, and the ones before are not on the device any more.
func merged(a, b catalog.Asks) catalog.Asks {
	// What it uses of the add-on API is everything agreed to in either, as ports are.
	union := func(x, y []string) []string {
		out := slices.Clone(x)
		for _, s := range y {
			if !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
		return out
	}
	out := catalog.Asks{Ports: slices.Clone(a.Ports), Root: a.Root || b.Root, Files: slices.Clone(b.Files),
		Capabilities: union(a.Capabilities, b.Capabilities), Commands: union(a.Commands, b.Commands),
		Entities: union(a.Entities, b.Entities), HARead: union(a.HARead, b.HARead), HACall: union(a.HACall, b.HACall), BLE: union(a.BLE, b.BLE),
		Libraries: union(a.Libraries, b.Libraries), Assistant: slices.Clone(b.Assistant), Sends: b.Sends, TalkSends: b.TalkSends}
	// The assistant's commands were agreed to with what they send out: under other words for that, only
	// the ones just agreed to count, and one that comes back asks again.
	if a.Sends == b.Sends {
		out.Assistant = union(a.Assistant, b.Assistant)
	}
	for _, p := range b.Ports {
		covered := false
		for _, q := range out.Ports {
			if q.Covers(p) {
				covered = true
				break
			}
		}
		if !covered {
			out.Ports = append(out.Ports, p)
		}
	}
	return out
}

// Remove stops an add-on, kills whatever its user still runs, takes its ports out of the firewall and
// deletes its folder, the sounds uploaded for it included. With keepState its state folder stays, and
// the user id that owns it, its settings and the sounds uploaded for it, for the next install of it to
// carry on with.
func (m *Manager) Remove(id string, keepState bool) (err error) {
	m.mu.Lock()
	a, ok := m.addons[id]
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("addons: %s is not installed", id)
	}
	m.mu.Lock()
	version := a.rec.Version
	m.mu.Unlock()
	end, err := m.begin(id, version, "removing")
	if err != nil {
		return err
	}
	defer func() { end(err) }()
	m.stopFor(a, addonapi.ShutdownRemove)
	unmountTmp(RunDir, id)
	m.fw.closeFor(id)
	m.mu.Lock()
	rec, man := a.rec, a.man
	dir := a.dir
	m.mu.Unlock()
	if !RunsAsRoot(man.Root) {
		cleanUp(credFor(rec.UID), id)
	}
	m.mu.Lock()
	api := m.api
	m.mu.Unlock()
	if api != nil {
		// What it set on the device goes with it: its timers, and its entities with the reconnect below.
		api.Removed(id)
	}
	if a.dev {
		// The folder is the owner's: a removal of a dev add-on stops it and forgets it, and touches
		// no file of it. It comes back with the folder on the next start — deleting the folder is
		// the removal that lasts (dev.go).
	} else if keepState {
		// Whose they were, for the next install of the owner's own under this id (keptByCatalog). Written
		// before anything goes, so a removal cut off part way still says it.
		if rec.Own {
			if err := writeWhole(filepath.Join(dir, ownKeptMark), nil, 0o600); err != nil {
				return err
			}
		}
		// Its settings are its own, kept with its state for installing it again (feature/addonapi), and so
		// are the sounds the owner uploaded for it.
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			switch e.Name() {
			case "state", "uid", "settings.json", UploadsName, ownKeptMark:
				continue
			}
			if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
	} else if err := serve.WithUploadsLocked(func() error { return os.RemoveAll(dir) }); err != nil {
		// No sound uploaded on the setup page lands in the folder while it goes.
		return err
	}
	m.mu.Lock()
	delete(m.addons, id)
	m.mu.Unlock()
	slog.Info("addons: removed", "id", id, "kept_state", keepState, "own", rec.Own)
	m.changed(true)
	return nil
}

// Status is an installed add-on, for the card and Home Assistant.
type Status struct {
	ID, Name, Author, Version string
	Enabled                   bool
	State, Problem            string
	Firewall                  string // why its ports may not be open
	AsRoot                    bool
	Ports                     []catalog.Port
	Page                      string // with {device} in it
	Repo                      string
	Withdrawn                 string // why the catalog no longer lists it, or this version
	Icon                      string // its mark on the screen, as the catalog's entry for this version gives it ("" for its initials)
	NoDrawer                  bool   // its addon.json says "drawer": false: no tile under the drawer's Add-ons tab
	Update                    *Offer
	RolledBack                string
	Log                       string // its log file

	// Own is an add-on of the owner's own (own.go), not from the catalog and not looked over, which
	// everything that shows it says; OwnURL is the address its entry came from, as it is shown: without
	// its query (update.MaskAddress), the whole of it staying in the record. OwnChecked is when the
	// owner last had that entry checked for an update, since the daemon started, and OwnProblem why
	// that did not work. InCatalog is that the catalog has come to list its id: it stays the owner's
	// own all the same, and the card says how to move to the catalog's.
	Own        bool
	OwnURL     string
	OwnChecked time.Time
	OwnProblem string
	InCatalog  bool

	// WritesPerDay is how much it writes to storage, in bytes a day, when WritesKnown: there is a rate
	// once it has run for an hour since the daemon started (writes.go). WritesMuch is a rate past
	// writesWarnMB, more than TECHO5 itself writes.
	WritesPerDay            uint64
	WritesKnown, WritesMuch bool

	// Working is what an install, update or removal of it is doing now ("" for nothing), and At how far
	// its download has got, 0 to 1.
	Working string
	At      float32
}

// Installed is every installed add-on, by name.
func (m *Manager) Installed() []Status {
	m.mu.Lock()
	list := make([]*addon, 0, len(m.addons))
	for _, a := range m.addons {
		list = append(list, a)
	}
	m.mu.Unlock()
	out := make([]Status, 0, len(list))
	for _, a := range list {
		m.mu.Lock()
		s := Status{ID: a.rec.ID, Name: a.rec.Name, Author: a.rec.Author, Version: a.rec.Version, Enabled: a.rec.Enabled,
			State: a.state, Problem: a.problem, Firewall: a.firewall, AsRoot: RunsAsRoot(a.man.Root),
			Ports: a.man.Ports, Page: a.man.Page, RolledBack: a.rec.RolledBack, NoDrawer: catalog.Hidden(a.man.Drawer),
			Log: filepath.Join(a.dir, "log")}
		s.WritesPerDay, s.WritesKnown = a.writes.perDay()
		s.WritesMuch = s.WritesKnown && s.WritesPerDay > writesWarnMB<<20
		if m.busy != nil && m.busy.ID == a.rec.ID {
			s.Working, s.At = m.busy.What, m.busy.At
		}
		rec := a.rec
		s.Own, s.OwnURL, s.OwnChecked, s.OwnProblem = rec.Own, update.MaskAddress(rec.OwnURL), a.ownChecked, a.ownProblem
		if !rec.Own {
			s.OwnURL = ""
		}
		m.mu.Unlock()
		entry, _, o := m.offer(rec)
		s.Update = o
		if rec.Own {
			// Nothing of the catalog's is shown as its: no link, no withdrawal and no icon, which is the
			// reviewer's to give. Only that the catalog has its id now, when it does.
			if cat, ok := m.cat.get(); ok {
				_, s.InCatalog = cat.Find(rec.ID)
			}
			out = append(out, s)
			continue
		}
		s.Repo = entry.Repo
		if entry.ID != "" {
			if entry.Withdrawn != "" {
				s.Withdrawn = entry.Withdrawn
			} else if v, ok := entry.Version(rec.Version); ok && v.Withdrawn != "" {
				s.Withdrawn = v.Withdrawn
			}
			// The icon is the reviewer's, from the catalog the device believes, for the version installed:
			// never from the add-on, nor kept on the device (so nothing more is written).
			if v, ok := entry.Version(rec.Version); ok && catalog.ValidIcon(v.Icon) {
				s.Icon = v.Icon
			}
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Listing is an add-on in the catalog, for the card's Available list: the newest version that runs
// here, or when none does, the newest listed and why it does not. Shown is what the card shows for it
// (catalog.Shown), which the install form carries back. Files are the extra files this device's build
// of it brings, which the card lists above the box.
type Listing struct {
	Addon     catalog.Addon
	Version   catalog.Version
	Files     []catalog.File
	Runs      bool
	Why       string
	AsRoot    bool
	Installed bool
	Shown     string

	// NeedsNewer is an add-on with no version this build can read (catalog.Addon.NeedsNewer): Version
	// is only the newest one's number, and the card says it needs a newer TECHO5.
	NeedsNewer bool
}

// newestOf is the newest of versions.
func newestOf(versions []string) string {
	best := ""
	for _, v := range versions {
		if best == "" || (v != best && update.Newer(v, best)) {
			best = v
		}
	}
	return best
}

// Available is the catalog's add-ons, listed ones only, by name.
func (m *Manager) Available() []Listing {
	cat, ok := m.cat.get()
	if !ok {
		return nil
	}
	expired := m.cat.expired()
	m.mu.Lock()
	installed := map[string]bool{}
	for id := range m.addons {
		installed[id] = true
	}
	m.mu.Unlock()
	d := m.device()
	var out []Listing
	for _, a := range cat.Addons {
		if a.Withdrawn != "" {
			continue
		}
		l := Listing{Addon: a, Installed: installed[a.ID]}
		if v, ok := a.Newest(d); ok {
			l.Version, l.Runs = v, true
			if ok, why := fits(v.MemoryMB + v.TmpMB); !ok {
				l.Runs, l.Why = false, why
			} else if v.TmpMB > tmpCapMB() {
				l.Runs, l.Why = false, fmt.Sprintf("needs %d MB of scratch memory, and this device allows at most %d MB", v.TmpMB, tmpCapMB())
			} else if why := m.capProblem(v.Capabilities); why != "" {
				l.Runs, l.Why = false, why
			}
		} else if v, ok := a.Latest(); ok {
			_, l.Why = v.RunsOn(d)
			l.Version = v
		} else if a.NeedsNewer() {
			// Every version requires something this build does not know: the add-on is listed for a
			// newer TECHO5, which says so rather than leaving it out as though it were not there.
			l.NeedsNewer, l.Why = true, "needs a newer TECHO5"
			l.Version = catalog.Version{Version: newestOf(a.Skipped)}
		} else {
			continue
		}
		if expired && l.Runs {
			l.Runs, l.Why = false, "the catalog this device has is out of date; it offers nothing until a fresh one is fetched"
		}
		l.AsRoot = RunsAsRoot(l.Version.Root)
		l.Files = l.Version.FilesFor(d.Arch)
		l.Shown = catalog.Shown(a, l.Version)
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Addon.Name < out[j].Addon.Name })
	return out
}

// Busy is the install, update or removal running now, if one is.
func (m *Manager) Busy() (job, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.busy == nil {
		return job{}, false
	}
	return *m.busy, true
}

// LastProblem is why the last install, update or removal did not go through, if it did not.
func (m *Manager) LastProblem() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastJob
}

// CatalogState is when the catalog was last fetched, why the last fetch failed if it did, whether
// there is a catalog at all, and when the one there is expires.
func (m *Manager) CatalogState() (fetched time.Time, problem string, have bool, expires time.Time) {
	fetched, problem = m.cat.state()
	c, have := m.cat.get()
	return fetched, problem, have, c.Expires
}

// InstalledUID is whether uid is the user an installed add-on that is switched on runs as.
func (m *Manager) InstalledUID(uid uint32) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.addons {
		if a.rec.UID == uid && a.rec.Enabled {
			return true
		}
	}
	return false
}

// Tail is the last lines of an installed add-on's log.
func (m *Manager) Tail(id string, n int) []string {
	if !catalog.ValidID(id) {
		return nil
	}
	m.mu.Lock()
	dir := m.dir(id)
	if a, ok := m.addons[id]; ok {
		dir = a.dir
	}
	m.mu.Unlock()
	return tailLog(filepath.Join(dir, "log"), n)
}

// addonPath is the PATH an add-on starts with. A root add-on is trusted with the tools only root
// uses, such as iptables and ip, so it is given the sbin folders too; one that runs as its own user
// has no use for them.
func addonPath(root bool) string {
	if root {
		return "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	}
	return "PATH=/usr/local/bin:/usr/bin:/bin"
}
