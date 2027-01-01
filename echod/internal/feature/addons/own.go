package addons

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/internal/update"
)

// An add-on of the owner's own (#966) is one that is not in the catalog: the owner gives the setup
// page the address of its entry, one add-on as the catalog would list it, hosted anywhere, and it is
// installed as a catalog add-on is. Its files are checked against the hashes in the entry, the same
// consent screen lists everything it asks for, it runs as a user of its own with only the ports it
// declares opened, and it is held to every limit a catalog add-on is (catalog.ParseEntry reads it with
// the catalog's own checks).
//
// Nobody looked it over and nothing signs its entry, so it is held to more:
//
//   - It never runs as root: an entry that asks to is refused (catalog.OwnAllowed), so is a manifest
//     that does, so is an install on a device that could not run it as another user, and one whose
//     record says it is the owner's own is not started as root whatever its files say (keep).
//   - It is installed, and updated, only from the setup page: InstallOwn has no other caller, the
//     add-on API has no request that reaches it, and Home Assistant's install of an update is refused
//     for it (ErrOwnSetup). Nothing checks its address by itself: the entry is fetched again only when
//     the owner presses the button, and an update that asks for more shows the consent screen again.
//   - It cannot take an id the catalog this device believes has, listed, withdrawn or for a newer
//     TECHO5, so it cannot stand where a catalog add-on would. With no catalog believed yet (a device
//     that has never been online) there is nothing to check against, and the mark below is what tells
//     it apart.
//   - It is marked as the owner's own wherever it is shown (Status.Own), from its record, which only
//     the install here writes: nothing in an entry or a manifest sets or clears it.
//
// Should the catalog later list its id, nothing changes by itself: it keeps running, stays the
// owner's own, and is never updated or replaced from the catalog (offer reads only its own entry). The
// card says the catalog has it now; removing it, keeping what it keeps, and installing the catalog's
// carries its state and settings over, as both are kept by id in its folder (Remove).
//
// What is remembered is in its record, and nowhere in the device's settings: that it is the owner's
// own, and the address its entry came from, for the owner's next check.

// Errors of an add-on of the owner's own a caller can tell apart.
var (
	// ErrOwnSetup is an update of one asked for from Home Assistant: it is checked for and installed
	// only from the setup page, with the owner there.
	ErrOwnSetup = errors.New("addons: an add-on of your own is updated only from the device's setup page")
	// ErrOwnRoot is one that would run as root.
	ErrOwnRoot = errors.New("addons: an add-on of your own never runs as root")
	// ErrOwnInCatalog is one whose id the catalog has.
	ErrOwnInCatalog = errors.New("addons: the catalog has an add-on with this id, and an add-on of your own cannot take its place; give yours another id")
	// ErrOwnKept is one whose id is that of a removed add-on from the catalog whose state and settings
	// were kept.
	ErrOwnKept = errors.New("addons: a removed add-on from the catalog kept its settings and what it stores under this id, which an add-on of your own does not take over; give yours another id")
	// ErrOwnNotSeen is an install of an entry the page is not showing: none was fetched, or the daemon
	// restarted since.
	ErrOwnNotSeen = errors.New("addons: the entry is not the one this page showed; give its address again")
)

// OwnListing is an entry of the owner's own as the setup page shows it before the box: the address it
// came from, the add-on, and the version of it this device would install, with the extra files its
// build brings. Shown is the digest of all of it the install form carries back (ownShown).
//
// URL is the whole address, which the install keeps in the record to fetch from again; From is the
// address as it is shown (update.MaskAddress), without a query that may hold a token.
type OwnListing struct {
	URL     string
	From    string
	Addon   catalog.Addon
	Version catalog.Version
	Files   []catalog.File
	Shown   string
}

// ownShown is catalog.Shown for an entry of the owner's own: a digest of the address it came from and
// of the whole of the version the page shows, its downloads' hashes among it. A catalog's entry cannot
// change under a version (catalog.Unchanged); nothing holds this one to that, so everything that
// would be installed is in what the box agrees to.
func ownShown(rawURL string, a catalog.Addon, v catalog.Version) string {
	b, _ := json.Marshal(struct {
		URL, ID, Name, Author, Summary string
		Version                        catalog.Version
	}{rawURL, a.ID, a.Name, a.Author, a.Summary, v})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

// ownEntry fetches and reads the entry at rawURL, as typed or as kept, and answers the address as it
// is kept with it.
func (m *Manager) ownEntry(ctx context.Context, rawURL string) (string, catalog.Addon, error) {
	addr, err := update.OwnAddress(rawURL)
	if err != nil {
		return "", catalog.Addon{}, fmt.Errorf("addons: %w", err)
	}
	b, plain, err := m.ownFetch(ctx, addr, catalog.MaxEntry)
	if err != nil {
		return addr, catalog.Addon{}, fmt.Errorf("addons: fetching the entry: %w", err)
	}
	// Plain http downloads only for an entry that itself came over plain http at the last hop, from the
	// owner's network: one an address there handed on to https came from wherever that is.
	a, err := catalog.ParseEntry(b, plain)
	if err != nil {
		return addr, a, fmt.Errorf("addons: refused: %w", err)
	}
	return addr, a, nil
}

// ownVersion is the version of an entry this device would install, the newest that is listed and runs
// here, or why there is none.
func (m *Manager) ownVersion(a catalog.Addon) (catalog.Version, error) {
	d := m.device()
	if v, ok := a.Newest(d); ok {
		return v, nil
	}
	if v, ok := a.Latest(); ok && a.Withdrawn == "" {
		_, why := v.RunsOn(d)
		return v, fmt.Errorf("addons: %s %s is %s", a.Name, v.Version, why)
	}
	if a.NeedsNewer() {
		return catalog.Version{}, fmt.Errorf("addons: %s needs a newer TECHO5", a.Name)
	}
	return catalog.Version{}, fmt.Errorf("addons: %s has no version that is listed", a.Name)
}

// ownAllowed is whether an add-on of the owner's own with this id can be installed here at all: on a
// device that runs add-ons as users of their own, under an id the catalog does not have, and not over
// what another add-on of that id kept when it was removed.
func (m *Manager) ownAllowed(id string) error {
	if !canDrop() {
		return fmt.Errorf("%w, and this device cannot run it as a user of its own", ErrOwnRoot)
	}
	if cat, ok := m.cat.get(); ok {
		if _, found := cat.Find(id); found {
			return ErrOwnInCatalog
		}
	}
	if m.keptByCatalog(id) {
		return ErrOwnKept
	}
	return nil
}

// ownKeptMark is the file a removal that keeps an add-on of the owner's own's state leaves beside it,
// so the next install of one of the owner's own under that id knows the state is its own.
const ownKeptMark = "kept-own"

// keptByCatalog is whether id's folder holds what a removed add-on that was not the owner's own kept,
// its state or its settings, for its next install (Remove). Those are a catalog add-on's, and may hold
// what it signed in with: an entry nobody looked over does not take them over by naming the same id,
// as a catalog listing could only by a reviewer's say. What an add-on of the owner's own kept is its
// own to take up again, as a developer removes and installs theirs over and over.
//
// It fails closed: only the mark, or a record that reads whole as this id's and says it is the owner's
// own, makes what is there the owner's. A record that is left over, cannot be read or is another add-on's
// (a removal cut off before it was gone, with the add-on's own files already removed, so it is not
// loaded at start) says nothing of whose the state is, and counts as a catalog add-on's.
func (m *Manager) keptByCatalog(id string) bool {
	dir := m.dir(id)
	if exists(filepath.Join(dir, ownKeptMark)) {
		return false
	}
	rec := filepath.Join(dir, "installed.json")
	if b, err := os.ReadFile(rec); err == nil {
		var r record
		if json.Unmarshal(b, &r) == nil && r.ID == id && r.Own {
			return false
		}
		return true
	} else if exists(rec) {
		return true
	}
	return exists(filepath.Join(dir, "state")) || exists(filepath.Join(dir, "settings.json"))
}

// LookOwn fetches the entry at the address the owner typed and keeps it for the setup page to show
// (OwnSeen), with the warning and the box. Nothing is installed. An entry that could not be installed
// here is refused now, with the reason, rather than shown with a box that leads nowhere.
func (m *Manager) LookOwn(ctx context.Context, rawURL string) error {
	addr, a, err := m.ownEntry(ctx, rawURL)
	if err != nil {
		return err
	}
	m.mu.Lock()
	_, have := m.addons[a.ID]
	m.mu.Unlock()
	if have {
		return fmt.Errorf("addons: %s is installed already; its row checks its entry for an update", a.ID)
	}
	if err := m.ownAllowed(a.ID); err != nil {
		return err
	}
	v, err := m.ownVersion(a)
	if err != nil {
		return err
	}
	// What would refuse the install is said now, as the card says it of a catalog add-on that cannot
	// run here (Available); memory is checked at the install, as it is for one from the catalog.
	if v.TmpMB > tmpCapMB() {
		return fmt.Errorf("addons: it needs %d MB of scratch memory, and this device allows at most %d MB", v.TmpMB, tmpCapMB())
	}
	if why := m.capProblem(v.Capabilities); why != "" {
		return errors.New("addons: it " + why)
	}
	seen := &OwnListing{URL: addr, From: update.MaskAddress(addr), Addon: a, Version: v, Files: v.FilesFor(m.device().Arch), Shown: ownShown(addr, a, v)}
	m.mu.Lock()
	m.ownSeen = seen
	m.mu.Unlock()
	slog.Info("addons: read the entry of an add-on of the owner's own", "id", a.ID, "version", v.Version)
	return nil
}

// OwnSeen is the entry of the owner's own the setup page is showing, if LookOwn fetched one.
func (m *Manager) OwnSeen() (OwnListing, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ownSeen == nil {
		return OwnListing{}, false
	}
	return *m.ownSeen, true
}

// ForgetOwn puts the entry the setup page is showing away, uninstalled.
func (m *Manager) ForgetOwn() {
	m.mu.Lock()
	m.ownSeen = nil
	m.mu.Unlock()
}

// InstallOwn installs the entry LookOwn fetched and the setup page showed, and starts it. agreed is
// the box under the warning, ticked, and shown what the page showed above it (OwnListing.Shown): what
// is installed is the entry as it was read then, never one fetched again since. Only the setup page
// calls it.
func (m *Manager) InstallOwn(ctx context.Context, shown string, agreed bool) (err error) {
	seen, ok := m.OwnSeen()
	if !ok || shown == "" || shown != seen.Shown {
		m.refused(ErrOwnNotSeen)
		return ErrOwnNotSeen
	}
	id, version := seen.Addon.ID, seen.Version.Version
	err = m.install(ctx, id, version, agreed, seen.URL, func() (catalog.Addon, catalog.Version, error) {
		// Checked again under the job: the catalog may have been fetched, and with it the id, since
		// the page was shown.
		if err := catalog.OwnAllowed(seen.Addon); err != nil {
			return seen.Addon, seen.Version, fmt.Errorf("addons: refused: %w", err)
		}
		if err := m.ownAllowed(id); err != nil {
			return seen.Addon, seen.Version, err
		}
		if ok, why := seen.Version.RunsOn(m.device()); !ok || !seen.Addon.Listed(seen.Version) {
			return seen.Addon, seen.Version, fmt.Errorf("addons: %s %s cannot be installed here: %s", seen.Addon.Name, version, why)
		}
		return seen.Addon, seen.Version, nil
	})
	if err == nil {
		m.mu.Lock()
		if m.ownSeen != nil && m.ownSeen.Shown == shown {
			m.ownSeen = nil
		}
		m.mu.Unlock()
	}
	return err
}

// CheckOwn fetches the entry of an installed add-on of the owner's own again, from the address it was
// installed from, and keeps it for the card: a newer version in it is offered as an update there
// (offer), which the owner installs with Update, from the setup page. It is how such an add-on is ever
// checked: nothing does it by itself.
func (m *Manager) CheckOwn(ctx context.Context, id string) error {
	m.mu.Lock()
	a, ok := m.addons[id]
	var rec record
	if ok {
		rec = a.rec
	}
	m.mu.Unlock()
	switch {
	case !ok:
		return fmt.Errorf("addons: %s is not installed", id)
	case !rec.Own || rec.OwnURL == "":
		return fmt.Errorf("addons: %s is from the catalog, which is where its updates come from", id)
	}
	_, entry, err := m.ownEntry(ctx, rec.OwnURL)
	if err == nil && entry.ID != id {
		err = fmt.Errorf("addons: the entry at its address is now %s's, not %s's", entry.ID, id)
	}
	m.mu.Lock()
	a.ownChecked = m.clock.Now()
	if err != nil {
		// The card shows this: the address in it goes without its query (a token may be in it).
		a.ownEntry, a.ownProblem = nil, strings.ReplaceAll(err.Error(), rec.OwnURL, update.MaskAddress(rec.OwnURL))
	} else {
		a.ownEntry, a.ownProblem = &entry, ""
	}
	m.mu.Unlock()
	m.changed(false)
	return err
}

// ownOffered is the entry CheckOwn last fetched for an installed add-on of the owner's own.
func (m *Manager) ownOffered(id string) (catalog.Addon, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a := m.addons[id]; a != nil && a.ownEntry != nil {
		return *a.ownEntry, true
	}
	return catalog.Addon{}, false
}

// ownNote is what an add-on's own log says beside its start, when it is the owner's own.
const ownNote = " (your own add-on, not from the catalog)"

// OwnWait is how long the setup page waits for an entry before it comes back.
const OwnWait = 40 * time.Second
