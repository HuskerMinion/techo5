package libraries

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/lib/safename"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// configFile is the on-disk shape of /data/misc/techo5/libraries.json. It holds credentials, so it
// is written whole with mode 0600 through a temporary file renamed into place.
type configFile struct {
	Libraries   []Library                           `json:"libraries"`
	Assignments map[string]map[string]UseAssignment `json:"assignments,omitempty"`
	// DailyLimitMB is the owner's daily limit for writing kept files, in MB; 0 is the default.
	DailyLimitMB int `json:"daily_limit_mb,omitempty"`
}

func (m *Manager) loadConfig() error {
	b, err := os.ReadFile(m.configPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var cfg configFile
	if err := json.Unmarshal(b, &cfg); err != nil {
		return fmt.Errorf("libraries: reading %s: %w", m.configPath, err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, lib := range cfg.Libraries {
		if lib.ID == "" || !safename.OK(lib.ID) {
			continue
		}
		m.libs[lib.ID] = lib
		m.states[lib.ID] = addonapi.LibraryOK
	}
	if slices.Contains(DailyLimitChoicesMB, cfg.DailyLimitMB) {
		m.dailyMB = cfg.DailyLimitMB
		m.cache.setBudget(int64(cfg.DailyLimitMB) << 20)
	}
	for addonID, uses := range cfg.Assignments {
		for use, a := range uses {
			if _, ok := m.libs[a.LibraryID]; !ok {
				continue
			}
			if m.assigns[addonID] == nil {
				m.assigns[addonID] = map[string]UseAssignment{}
			}
			m.assigns[addonID][use] = a
		}
	}
	return nil
}

// snapshotConfigLocked builds a deterministic configFile for marshaling while m.mu is held.
func (m *Manager) snapshotConfigLocked() configFile {
	libs := make([]Library, 0, len(m.libs))
	for _, lib := range m.libs {
		libs = append(libs, lib)
	}
	slices.SortFunc(libs, func(a, b Library) int { return strings.Compare(a.ID, b.ID) })

	var assigns map[string]map[string]UseAssignment
	if len(m.assigns) > 0 {
		assigns = make(map[string]map[string]UseAssignment, len(m.assigns))
		for addonID, uses := range m.assigns {
			if len(uses) == 0 {
				continue
			}
			cp := make(map[string]UseAssignment, len(uses))
			for use, a := range uses {
				cp[use] = a
			}
			assigns[addonID] = cp
		}
	}
	return configFile{Libraries: libs, Assignments: assigns, DailyLimitMB: m.dailyMB}
}

// saveConfig writes the current configuration to m.configPath whole through a temporary file renamed into place, mode
// 0600, skipping the write when the file already holds the same bytes.
func (m *Manager) saveConfig() error {
	m.fileMu.Lock()
	defer m.fileMu.Unlock()
	// Two changes can reach here out of order: whichever writes, writes the state as it is now, so
	// an older snapshot never lands over a newer one.
	m.mu.Lock()
	cfg := m.snapshotConfigLocked()
	m.mu.Unlock()
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')

	if old, err := os.ReadFile(m.configPath); err == nil && bytes.Equal(old, b) {
		return nil
	}
	dir := filepath.Dir(m.configPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := m.configPath + ".new"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
	serr := f.Sync()
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	// Mode 0600 regardless of umask, owned by root: this file holds share passwords.
	_ = os.Chmod(tmp, 0o600)
	if err := os.Rename(tmp, m.configPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func newLibraryID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// normalizeLibrary trims and validates lib's fields before testing or saving.
func normalizeLibrary(lib Library) (Library, error) {
	lib.Name = strings.TrimSpace(lib.Name)
	lib.Host = strings.TrimSpace(lib.Host)
	lib.Host = strings.TrimPrefix(lib.Host, "[")
	lib.Host = strings.TrimSuffix(lib.Host, "]")
	lib.Share = strings.TrimSpace(lib.Share)
	lib.User = strings.TrimSpace(lib.User)

	switch {
	case lib.Name == "":
		return Library{}, errors.New("a library needs a name")
	case len(lib.Name) > 80:
		return Library{}, errors.New("the library name is too long")
	case addonapi.HasHidden(lib.Name):
		return Library{}, errors.New("the library name holds a disallowed character")
	case lib.Host == "":
		return Library{}, errors.New("a library needs a host name or address")
	case strings.ContainsAny(lib.Host, "/\\ \t\r\n"):
		return Library{}, errors.New("the host name holds an invalid character")
	case lib.Share == "":
		return Library{}, errors.New("a library needs a share name")
	case !safename.OK(lib.Share):
		return Library{}, errors.New("the share name is not valid")
	}
	folder, err := cleanFolder(lib.Folder)
	if err != nil {
		return Library{}, fmt.Errorf("the folder is not valid: %w", err)
	}
	lib.Folder = folder
	return lib, nil
}

// Add tests lib and saves it when the test passes, returning its password-free View.
func (m *Manager) Add(ctx context.Context, lib Library) (View, error) {
	lib, err := normalizeLibrary(lib)
	if err != nil {
		return View{}, err
	}
	if err := m.Test(ctx, lib); err != nil {
		return View{}, err
	}
	id, err := newLibraryID()
	if err != nil {
		return View{}, err
	}
	lib.ID = id

	m.mu.Lock()
	m.libs[lib.ID] = lib
	m.states[lib.ID] = addonapi.LibraryOK
	view := m.viewLocked(lib)
	m.mu.Unlock()

	if err := m.saveConfig(); err != nil {
		m.mu.Lock()
		delete(m.libs, lib.ID)
		delete(m.states, lib.ID)
		m.mu.Unlock()
		return View{}, err
	}
	slog.Info("libraries: added", "id", lib.ID)
	return view, nil
}

// ErrPasswordAgain refuses an edit that moves a library with a saved password to another host or
// share without the password typed again.
var ErrPasswordAgain = errors.New("libraries: type the password again for a new server or share")

// Edit updates an existing library after a passing Test. A blank Password keeps the saved password,
// on the same host and share only.
func (m *Manager) Edit(ctx context.Context, lib Library) (View, error) {
	if lib.ID == "" {
		return View{}, errors.New("libraries: missing library id")
	}
	m.mu.Lock()
	old, ok := m.libs[lib.ID]
	m.mu.Unlock()
	if !ok {
		return View{}, errors.New("libraries: library not found")
	}
	lib, err := normalizeLibrary(lib)
	if err != nil {
		return View{}, err
	}
	if lib.Password == "" && old.Password != "" && lib.User != "" {
		// A blank user is a guest sign-in, which keeps no password.
		// The saved password signs in only where it was given for: a new host or share needs it
		// typed again, or anyone who can edit the library could point it at their own server and
		// collect the sign-in.
		if lib.Host != old.Host || lib.Share != old.Share {
			return View{}, ErrPasswordAgain
		}
		lib.Password = old.Password
	}
	if err := m.Test(ctx, lib); err != nil {
		return View{}, err
	}

	moved := lib.Host != old.Host || lib.Share != old.Share || lib.Folder != old.Folder || lib.User != old.User
	if moved {
		// Before the new settings are seen: an open under them must not find a file kept from the
		// old place (and again below, for any an old open kept in between).
		_ = m.cache.removeLibrary(lib.ID)
	}
	m.mu.Lock()
	if _, stillThere := m.libs[lib.ID]; !stillThere {
		m.mu.Unlock()
		return View{}, errors.New("libraries: library not found")
	}
	m.libs[lib.ID] = lib
	m.mu.Unlock()
	// Only after the new settings are in: a connection dialed with the old ones in between is
	// dropped here, not pooled.
	failed := m.pool.drop(lib.ID)
	// Only after the drop: a failure recorded before it has no look waiting any more.
	m.mu.Lock()
	prevState := m.states[lib.ID]
	m.states[lib.ID] = addonapi.LibraryOK
	view := m.viewLocked(lib)
	m.mu.Unlock()
	if moved {
		// Kept files and their view links came from the old place: a narrower folder must not
		// leave files from outside it readable. Before the save, so no open in between finds them.
		_ = m.cache.removeLibrary(lib.ID)
	}

	if err := m.saveConfig(); err != nil {
		m.mu.Lock()
		m.libs[lib.ID] = old
		m.mu.Unlock()
		m.pool.drop(lib.ID) // nothing dialed with the settings that did not stay
		m.mu.Lock()
		away := prevState != addonapi.LibraryOK || m.states[lib.ID] != addonapi.LibraryOK
		if away {
			m.states[lib.ID] = addonapi.LibraryUnreachable
		}
		m.mu.Unlock()
		if away {
			m.pool.unreachable(lib.ID, failed) // drop stopped the looks; a refused sign-in stays refused
		}
		return View{}, err
	}
	if moved || prevState != addonapi.LibraryOK {
		// The add-ons using it close what they opened under the old settings (serve re-checks
		// UseFolder), and hear that it is back when it was unreachable (a new password).
		m.notifyLibraryUsers(lib.ID)
	}
	slog.Info("libraries: updated", "id", lib.ID)
	return view, nil
}

// Remove deletes a library, removes every add-on assignment pointing to it, closes its connection,
// and deletes its cache folder.
func (m *Manager) Remove(id string) error {
	m.mu.Lock()
	lib, ok := m.libs[id]
	if !ok {
		m.mu.Unlock()
		return errors.New("libraries: library not found")
	}
	var affected []struct {
		addonID string
		use     string
	}
	delete(m.libs, id)
	delete(m.states, id)
	for addonID, uses := range m.assigns {
		for use, a := range uses {
			if a.LibraryID == id {
				delete(uses, use)
				affected = append(affected, struct {
					addonID string
					use     string
				}{addonID: addonID, use: use})
			}
		}
		if len(uses) == 0 {
			delete(m.assigns, addonID)
		}
	}
	m.mu.Unlock()

	m.pool.drop(id)
	saveErr := m.saveConfig()
	cacheErr := m.cache.removeLibrary(id)

	slog.Info("libraries: removed", "id", lib.ID)
	if notify := m.stateNotifier(); notify != nil {
		for _, item := range affected {
			notify(item.addonID, addonapi.LibraryStatus{
				Use:   item.use,
				State: addonapi.LibraryNone,
			})
		}
	}
	return errors.Join(saveErr, cacheErr)
}

// Views returns every configured library as a password-free View, sorted by name.
func (m *Manager) Views() []View {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]View, 0, len(m.libs))
	for _, lib := range m.libs {
		out = append(out, m.viewLocked(lib))
	}
	slices.SortFunc(out, func(a, b View) int {
		if cmp := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); cmp != 0 {
			return cmp
		}
		if cmp := strings.Compare(a.Name, b.Name); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// ViewByID returns the password-free View for id when it exists.
func (m *Manager) ViewByID(id string) (View, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	lib, ok := m.libs[id]
	if !ok {
		return View{}, false
	}
	return m.viewLocked(lib), true
}

func (m *Manager) viewLocked(lib Library) View {
	state := m.states[lib.ID]
	if state == "" {
		state = addonapi.LibraryOK
	}
	var addons []string
	for addonID, uses := range m.assigns {
		for _, a := range uses {
			if a.LibraryID == lib.ID {
				addons = append(addons, addonID)
				break
			}
		}
	}
	slices.Sort(addons)
	return View{
		ID:          lib.ID,
		Name:        lib.Name,
		Host:        lib.Host,
		Share:       lib.Share,
		Folder:      lib.Folder,
		User:        lib.User,
		HasPassword: lib.Password != "",
		State:       state,
		Addons:      addons,
	}
}

// Assign gives an add-on's use a library and optional subfolder inside it.
func (m *Manager) Assign(addonID, use, libraryID, folder string) error {
	if addonID == "" || use == "" {
		return errors.New("libraries: add-on id and use are required")
	}
	cleaned, err := cleanFolder(folder)
	if err != nil {
		return fmt.Errorf("the folder is not valid: %w", err)
	}
	m.mu.Lock()
	lib, ok := m.libs[libraryID]
	if !ok {
		m.mu.Unlock()
		return errors.New("libraries: library not found")
	}
	if m.assigns[addonID] == nil {
		m.assigns[addonID] = map[string]UseAssignment{}
	}
	prev, hadPrev := m.assigns[addonID][use]
	next := UseAssignment{LibraryID: libraryID, Folder: cleaned}
	m.assigns[addonID][use] = next
	state := m.states[libraryID]
	if state == "" {
		state = addonapi.LibraryOK
	}
	m.mu.Unlock()

	if err := m.saveConfig(); err != nil {
		return err
	}
	if hadPrev && prev != next {
		_ = m.cache.dropUseViews(addonID, use)
	}
	slog.Info("libraries: assigned", "addon", addonID, "use", use, "id", lib.ID)
	if notify := m.stateNotifier(); notify != nil {
		notify(addonID, addonapi.LibraryStatus{
			Use:   use,
			State: state,
			Name:  lib.Name,
		})
	}
	return nil
}

// Unassign removes the library assignment for an add-on's use and drops its view folder.
func (m *Manager) Unassign(addonID, use string) error {
	m.mu.Lock()
	uses := m.assigns[addonID]
	if _, ok := uses[use]; !ok {
		m.mu.Unlock()
		return nil
	}
	delete(uses, use)
	remaining := len(uses)
	if remaining == 0 {
		delete(m.assigns, addonID)
	}
	m.mu.Unlock()

	if err := m.saveConfig(); err != nil {
		return err
	}
	if remaining == 0 {
		_ = m.cache.dropViews(addonID)
	} else {
		_ = m.cache.dropUseViews(addonID, use)
	}
	slog.Info("libraries: unassigned", "addon", addonID, "use", use)
	if notify := m.stateNotifier(); notify != nil {
		notify(addonID, addonapi.LibraryStatus{
			Use:   use,
			State: addonapi.LibraryNone,
		})
	}
	return nil
}

// UnassignAddon removes every library assignment for addonID and deletes its view folders, called
// when an add-on is removed.
func (m *Manager) UnassignAddon(addonID string) error {
	m.mu.Lock()
	_, existed := m.assigns[addonID]
	if existed {
		delete(m.assigns, addonID)
	}
	m.mu.Unlock()

	var dropErr error
	if safename.OK(addonID) {
		dropErr = m.cache.dropViews(addonID)
	}
	if !existed {
		return dropErr
	}
	return errors.Join(m.saveConfig(), dropErr)
}

// Assignment returns the library assignment for an add-on's use when one is set.
func (m *Manager) Assignment(addonID, use string) (UseAssignment, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.assigns[addonID][use]
	return a, ok
}

// Assignments returns a copy of all use assignments for addonID.
func (m *Manager) Assignments(addonID string) map[string]UseAssignment {
	m.mu.Lock()
	defer m.mu.Unlock()
	uses := m.assigns[addonID]
	if len(uses) == 0 {
		return nil
	}
	out := make(map[string]UseAssignment, len(uses))
	for k, v := range uses {
		out[k] = v
	}
	return out
}

// stateNotifier is the current state-change callback, read under m.mu (SetOnStateChange writes it).
func (m *Manager) stateNotifier() func(string, addonapi.LibraryStatus) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.onStateChange
}

// UseFolder names where an add-on's use points (its library and folder), "" when it has none: the
// add-on server closes files opened under an older answer (serve.LibraryFolders).
func (m *Manager) UseFolder(id, use string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.useFolderLocked(id, use)
}

// useFolderLocked is UseFolder's answer: the assignment and the library's own place and sign-in, so
// an edit of the library (another host, share, folder or account) counts as another folder too.
func (m *Manager) useFolderLocked(id, use string) string {
	a, ok := m.assigns[id][use]
	if !ok {
		return ""
	}
	lib, ok := m.libs[a.LibraryID]
	if !ok {
		return ""
	}
	return strings.Join([]string{a.LibraryID, a.Folder, lib.Host, lib.Share, lib.Folder, lib.User}, "\x00")
}

// notifyLibraryUsers tells every add-on using libID that its libraries changed.
func (m *Manager) notifyLibraryUsers(libID string) {
	notify := m.stateNotifier()
	if notify == nil {
		return
	}
	type item struct{ addonID, use string }
	var items []item
	m.mu.Lock()
	state := m.states[libID]
	for addonID, uses := range m.assigns {
		for use, a := range uses {
			if a.LibraryID == libID {
				items = append(items, item{addonID, use})
			}
		}
	}
	m.mu.Unlock()
	for _, it := range items {
		notify(it.addonID, addonapi.LibraryStatus{Use: it.use, State: state})
	}
}

// DailyLimitChoicesMB are the daily limits the owner can choose for writing kept files, in MB.
// DefaultDailyLimitMB is the one used until they choose: about seven times the device's usual daily
// flash writes; the higher ones wear the flash faster on a busy day.
var DailyLimitChoicesMB = []int{100, DefaultDailyLimitMB, 1024, 4096}

// DefaultDailyLimitMB is the daily limit for writing kept files until the owner chooses another.
const DefaultDailyLimitMB = 256

// DailyLimitMB is the daily limit for writing kept files in effect, in MB.
func (m *Manager) DailyLimitMB() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.dailyMB == 0 {
		return DefaultDailyLimitMB
	}
	return m.dailyMB
}

// SetDailyLimitMB saves the owner's daily limit for writing kept files, one of DailyLimitChoicesMB.
func (m *Manager) SetDailyLimitMB(mb int) error {
	if !slices.Contains(DailyLimitChoicesMB, mb) {
		return errors.New("libraries: not one of the daily limits offered")
	}
	// Held to the end: two choices saved at once could otherwise leave the cache on the older one,
	// or a failed save put back a limit over the newer choice that came after it.
	m.limitMu.Lock()
	defer m.limitMu.Unlock()
	m.mu.Lock()
	old := m.dailyMB
	m.dailyMB = mb
	if mb == DefaultDailyLimitMB {
		m.dailyMB = 0 // the default is not written down, so a later default applies
	}
	m.mu.Unlock()
	if err := m.saveConfig(); err != nil {
		m.mu.Lock()
		m.dailyMB = old
		m.mu.Unlock()
		return err
	}
	m.cache.setBudget(int64(mb) << 20)
	slog.Info("libraries: daily limit for kept files set", "mb", mb)
	return nil
}
