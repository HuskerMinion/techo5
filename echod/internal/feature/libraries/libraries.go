// Package libraries implements the device's side of TECHO5 libraries (library1,
// docs/libraries-plan.md): the owner's SMB 2/3 shares, per-add-on folder assignments, LAN-only
// pooled connections, path and symbolic-link confinement, and the bounded on-flash read cache.
//
// Credentials live only in /data/misc/techo5/libraries.json (root's, mode 0600) and never leave
// this package: views for the setup page report only whether a password is kept, logs name the
// library rather than its credentials or address, and add-ons only ever see paths inside their
// assigned folder.
package libraries

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/safename"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// Default paths and timeouts on the device; all are configurable through Options for tests.
const (
	DefaultConfigPath  = "/data/misc/techo5/libraries.json"
	DefaultCacheDir    = "/data/techo5-libraries/cache"
	DefaultViewsDir    = "/data/techo5-libraries/views"
	DefaultIdleTimeout = 60 * time.Second
	DefaultDialTimeout = 10 * time.Second
	// DefaultOpTimeout bounds a listing, a stat or a link check on a share: a NAS that drops off the
	// network without closing the connection would otherwise hold it until TCP gives up (minutes), and
	// a kept file would never be served from the cache. Reads of an open file are not bounded by it.
	DefaultOpTimeout = 15 * time.Second
)

// Library is one SMB share the owner added. Passwords stay in this struct inside libraries.json
// and are never returned in View or written to logs.
type Library struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Host     string `json:"host"`
	Share    string `json:"share"`
	Folder   string `json:"folder,omitempty"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
}

// LogValue keeps credentials, user names, share addresses and the owner's name for the library
// (which may be a person's) out of slog output even if a Library value is passed to a logger.
func (l Library) LogValue() slog.Value {
	return slog.GroupValue(slog.String("id", l.ID))
}

// UseAssignment records which library and optional subfolder inside it are given to one add-on use.
type UseAssignment struct {
	LibraryID string `json:"library_id"`
	Folder    string `json:"folder,omitempty"`
}

// View is a library as shown on the setup page: everything the owner needs to see, with a bool
// telling whether a password is kept and never the password itself.
type View struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Host        string   `json:"host"`
	Share       string   `json:"share"`
	Folder      string   `json:"folder,omitempty"`
	User        string   `json:"user,omitempty"`
	HasPassword bool     `json:"has_password"`
	State       string   `json:"state"`
	Addons      []string `json:"addons,omitempty"`
}

// Options configures a Manager. Zero values select the device defaults.
type Options struct {
	ConfigPath    string
	CacheDir      string
	ViewsDir      string
	Connector     Connector
	IdleTimeout   time.Duration
	DialTimeout   time.Duration
	OpTimeout     time.Duration
	MaxCacheBytes int64
	MinFreeBytes  int64
	FreeSpace     func(dir string) (int64, error)
	Now           func() time.Time
	OnStateChange func(addonID string, status addonapi.LibraryStatus)
	GIDOf         func(addonID string) (uint32, bool)
	Chown         func(path string, uid, gid int) error
	Chmod         func(path string, mode os.FileMode) error
}

// Manager holds the owner's libraries, add-on assignments, pooled share connections, and read
// cache, and implements serve.Library.
type Manager struct {
	configPath    string
	connector     Connector
	pool          *connPool
	cache         *fileCache
	onStateChange func(addonID string, status addonapi.LibraryStatus)
	gidOf         func(addonID string) (uint32, bool)
	opTimeout     time.Duration

	fileMu  sync.Mutex // serializes libraries.json writes
	limitMu sync.Mutex // serializes SetDailyLimitMB, so its save, undo and cache budget all go by one choice

	mu      sync.Mutex
	libs    map[string]Library
	assigns map[string]map[string]UseAssignment // addonID -> use -> assignment
	states  map[string]string                   // libraryID -> LibraryOK or LibraryUnreachable
	dailyMB int                                 // the owner's daily limit for kept files (MB); 0 = DefaultDailyLimitMB
}

var _ serve.Library = (*Manager)(nil)

var (
	sharedOnce sync.Once
	sharedMgr  *Manager
)

// Get returns the device's shared library Manager.
func Get() *Manager {
	sharedOnce.Do(func() {
		m, err := New(Options{})
		if err != nil {
			slog.Warn("libraries: loading saved libraries failed; starting empty", "err", err)
			m = newEmptyManager(Options{})
		}
		sharedMgr = m
	})
	return sharedMgr
}

// New creates a Manager with opts, loading saved libraries from ConfigPath if it exists and
// scanning CacheDir to rebuild in-memory recency.
func New(opts Options) (*Manager, error) {
	m := newEmptyManager(opts)
	if err := m.loadConfig(); err != nil {
		return nil, err
	}
	return m, nil
}

func newEmptyManager(opts Options) *Manager {
	cfgPath := opts.ConfigPath
	if cfgPath == "" {
		cfgPath = DefaultConfigPath
	}
	cacheDir := opts.CacheDir
	if cacheDir == "" {
		cacheDir = DefaultCacheDir
	}
	viewsDir := opts.ViewsDir
	if viewsDir == "" {
		if opts.CacheDir == "" || filepath.Clean(opts.CacheDir) == filepath.Clean(DefaultCacheDir) {
			viewsDir = DefaultViewsDir
		} else {
			viewsDir = filepath.Join(filepath.Dir(filepath.Clean(cacheDir)), "views")
		}
	}
	idle := opts.IdleTimeout
	if idle <= 0 {
		idle = DefaultIdleTimeout
	}
	opTimeout := opts.OpTimeout
	if opTimeout <= 0 {
		opTimeout = DefaultOpTimeout
	}
	conn := opts.Connector
	if conn == nil {
		conn = &smbConnector{dialTimeout: opts.DialTimeout}
	}
	m := &Manager{
		configPath:    cfgPath,
		connector:     conn,
		onStateChange: opts.OnStateChange,
		gidOf:         opts.GIDOf,
		opTimeout:     opTimeout,
		libs:          map[string]Library{},
		assigns:       map[string]map[string]UseAssignment{},
		states:        map[string]string{},
	}
	m.pool = newConnPool(conn, idle, m.recordState)
	m.pool.current = func(id string) (Library, bool) {
		m.mu.Lock()
		defer m.mu.Unlock()
		lib, ok := m.libs[id]
		return lib, ok
	}
	m.pool.look = m.lookAgain
	m.cache = newFileCache(cacheOptions{
		dir:       cacheDir,
		viewsDir:  viewsDir,
		maxCap:    opts.MaxCacheBytes,
		minFree:   opts.MinFreeBytes,
		freeSpace: opts.FreeSpace,
		now:       opts.Now,
		chown:     opts.Chown,
		chmod:     opts.Chmod,
	})
	return m
}

// lookAgain asks an unreachable library's share for its folder; the pool records what comes of it.
func (m *Manager) lookAgain(id string) {
	lib, ok := m.pool.current(id)
	if !ok {
		return // removed
	}
	ctx, cancel := context.WithTimeout(context.Background(), m.opTimeout)
	defer cancel()
	_ = m.pool.do(ctx, lib, func(e *poolEntry) error {
		_, err := e.share.Stat(ctx, lib.Folder)
		return err
	})
}

// Close closes all pooled share connections.
func (m *Manager) Close() error {
	return m.pool.closeAll()
}

// Clear empties the library read cache (the setup page's Free up space action).
func (m *Manager) Clear() error {
	return m.cache.clear()
}

// CacheStats returns the cache's bytes used, size cap, and bytes written today.
func (m *Manager) CacheStats() CacheStats {
	return m.cache.stats()
}

// BytesUsed returns how many bytes the cache currently holds on disk.
func (m *Manager) BytesUsed() int64 {
	return m.cache.stats().BytesUsed
}

// BytesWrittenToday returns how many bytes the cache has written today.
func (m *Manager) BytesWrittenToday() int64 {
	return m.cache.stats().BytesWrittenToday
}

// ParseShare parses a share address entered by the owner as "\\host\share", "\\host\share\folder",
// "smb://host/share", or "smb://host/share/folder". Embedded credentials and non-445 ports are
// refused so passwords stay in their own field and connections stay on SMB port 445.
func ParseShare(raw string) (host, share, folder string, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", "", errors.New("enter a share address such as \\\\host\\share or smb://host/share")
	}
	if strings.HasPrefix(s, "\\\\") {
		rest := strings.TrimPrefix(s, "\\\\")
		parts := strings.Split(rest, "\\")
		if len(parts) < 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
			return "", "", "", errors.New("enter the share as \\\\host\\share")
		}
		host = strings.TrimSpace(parts[0])
		share = strings.TrimSpace(parts[1])
		if len(parts) > 2 {
			folder, err = cleanFolder(strings.Join(parts[2:], "/"))
			if err != nil {
				return "", "", "", err
			}
		}
	} else if len(s) >= 6 && strings.EqualFold(s[:6], "smb://") {
		u, uerr := url.Parse("smb://" + s[6:])
		if uerr != nil || u.Hostname() == "" {
			return "", "", "", errors.New("enter the share as smb://host/share")
		}
		if u.User != nil {
			return "", "", "", errors.New("enter the user and password in their own fields")
		}
		if p := u.Port(); p != "" && p != smbPort {
			return "", "", "", errors.New("only SMB port 445 is supported")
		}
		host = u.Hostname()
		trimmed := strings.Trim(u.Path, "/")
		if trimmed == "" {
			return "", "", "", errors.New("enter the share name after the host")
		}
		sh, sub, _ := strings.Cut(trimmed, "/")
		share = sh
		folder, err = cleanFolder(sub)
		if err != nil {
			return "", "", "", err
		}
	} else {
		return "", "", "", errors.New("enter the share as \\\\host\\share or smb://host/share")
	}
	if strings.ContainsAny(host, "/\\ \t\r\n") {
		return "", "", "", errors.New("the host name holds an invalid character")
	}
	if !safename.OK(share) {
		return "", "", "", errors.New("the share name is not valid")
	}
	return host, share, folder, nil
}

// Test connects to lib's share, signs in, opens the share, and lists its folder, returning a plain
// sentence explaining what failed when any step does not succeed.
func (m *Manager) Test(ctx context.Context, lib Library) error {
	lib.Host = strings.TrimSpace(lib.Host)
	lib.Host = strings.TrimPrefix(lib.Host, "[")
	lib.Host = strings.TrimSuffix(lib.Host, "]")
	lib.Share = strings.TrimSpace(lib.Share)
	lib.User = strings.TrimSpace(lib.User)

	switch {
	case lib.Host == "":
		return errors.New("a library needs a host name or address")
	case strings.ContainsAny(lib.Host, "/\\ \t\r\n"):
		return errors.New("the host name holds an invalid character")
	case lib.Share == "" || !safename.OK(lib.Share):
		return errors.New("a library needs a valid share name")
	}
	folder, err := cleanFolder(lib.Folder)
	if err != nil {
		return fmt.Errorf("the folder is not valid: %w", err)
	}
	lib.Folder = folder

	sh, err := m.connector.Connect(ctx, lib)
	if err != nil {
		return classifyTestError(stageConnect, lib, err)
	}
	defer sh.Close()

	if _, err := sh.ReadDir(ctx, lib.Folder); err != nil {
		return classifyTestError(stageList, lib, err)
	}
	return nil
}

// Status reports the state of each of an add-on's uses in the order uses lists them: none when
// unassigned, or ok / unreachable from the last connection attempt.
func (m *Manager) Status(id string, uses []addonapi.LibraryUse) []addonapi.LibraryStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]addonapi.LibraryStatus, len(uses))
	addonAssigns := m.assigns[id]
	for i, u := range uses {
		a, ok := addonAssigns[u.ID]
		if !ok {
			out[i] = addonapi.LibraryStatus{Use: u.ID, State: addonapi.LibraryNone}
			continue
		}
		lib, exists := m.libs[a.LibraryID]
		if !exists {
			out[i] = addonapi.LibraryStatus{Use: u.ID, State: addonapi.LibraryNone}
			continue
		}
		state := m.states[lib.ID]
		if state == "" {
			state = addonapi.LibraryOK
		}
		out[i] = addonapi.LibraryStatus{
			Use:   u.ID,
			State: state,
			Name:  lib.Name,
		}
	}
	return out
}

// List returns up to max entries of the folder at reqPath sorted by name, starting from cursor,
// leaving out names starting with "." and files marked hidden or system by SMB attributes.
func (m *Manager) List(ctx context.Context, id, use, reqPath, cursor string, max int) ([]addonapi.LibraryEntry, string, error) {
	lib, assignRoot, err := m.resolveUse(id, use)
	if err != nil {
		return nil, "", err
	}
	rel, err := cleanRelPath(reqPath)
	if err != nil {
		return nil, "", err
	}
	offset := 0
	if cursor != "" {
		n, perr := strconv.Atoi(cursor)
		if perr != nil || n < 0 {
			return nil, "", addonapi.Errorf(addonapi.CodeBadRequest, "the cursor is not valid")
		}
		offset = n
	}
	if max <= 0 || max > addonapi.MaxLibraryList {
		max = addonapi.MaxLibraryList
	}

	var raw []Entry
	mctx, cancel := context.WithTimeout(ctx, m.opTimeout)
	defer cancel()
	err = m.pool.do(mctx, lib, func(e *poolEntry) error {
		target, err := checkLinks(mctx, e.share, assignRoot, rel)
		if err != nil {
			return err
		}
		raw, err = e.share.ReadDir(mctx, target)
		return err
	})
	if err != nil {
		return nil, "", mapAPIError(err)
	}

	entries := make([]addonapi.LibraryEntry, 0, len(raw))
	for _, item := range raw {
		if item.Name == "" || item.Name == "." || item.Name == ".." || strings.HasPrefix(item.Name, ".") || item.Hidden {
			continue
		}
		size := item.Size
		if item.Dir {
			size = 0
		}
		entries = append(entries, addonapi.LibraryEntry{
			Name:  item.Name,
			Dir:   item.Dir,
			Size:  size,
			MTime: item.MTime.Unix(),
		})
	}
	if kept := m.KeptNames(id, use, rel); len(kept) > 0 {
		for i := range entries {
			entries[i].Kept = !entries[i].Dir && kept[entries[i].Name]
		}
	}
	slices.SortFunc(entries, func(a, b addonapi.LibraryEntry) int {
		return strings.Compare(a.Name, b.Name)
	})

	if offset >= len(entries) {
		return []addonapi.LibraryEntry{}, "", nil
	}
	end := min(offset+max, len(entries))
	next := ""
	if end < len(entries) {
		next = strconv.Itoa(end)
	}
	return entries[offset:end], next, nil
}

// Stat returns metadata for one file or folder inside the add-on's assigned folder.
func (m *Manager) Stat(ctx context.Context, id, use, reqPath string) (addonapi.LibraryEntry, error) {
	lib, assignRoot, err := m.resolveUse(id, use)
	if err != nil {
		return addonapi.LibraryEntry{}, err
	}
	rel, err := cleanRelPath(reqPath)
	if err != nil {
		return addonapi.LibraryEntry{}, err
	}

	var entry Entry
	mctx, cancel := context.WithTimeout(ctx, m.opTimeout)
	defer cancel()
	err = m.pool.do(mctx, lib, func(e *poolEntry) error {
		target, err := checkLinks(mctx, e.share, assignRoot, rel)
		if err != nil {
			return err
		}
		entry, err = e.share.Stat(mctx, target)
		if err == nil && entry.Hidden {
			err = serve.ErrLibraryNotFound // hidden on the share, as List hides it
		}
		return err
	})
	if err != nil {
		return addonapi.LibraryEntry{}, mapAPIError(err)
	}

	name := entry.Name
	if rel == "" {
		// Do not reveal the owner's underlying folder name on the share.
		name = ""
	}
	size := entry.Size
	if entry.Dir {
		size = 0
	}
	return addonapi.LibraryEntry{
		Name:  name,
		Dir:   entry.Dir,
		Size:  size,
		MTime: entry.MTime.Unix(),
		Kept:  !entry.Dir && rel != "" && m.Kept(id, use, rel),
	}, nil
}

// Open opens a file inside the add-on's assigned folder for random-access reading. When keep is
// true, the file is fetched once into the local cache and served from flash on later opens until
// its size or modification time changes; if the share cannot be reached and a cached copy exists,
// Open serves the cached copy as it is. When served from the cache and GIDOf provides a group id,
// Open hard-links the file into a private read-only view whose path is returned by ViewPath. If
// the file does not fit in the cache, Open falls back to reading directly from the share.
func (m *Manager) Open(ctx context.Context, id, use, reqPath string, keep bool) (serve.LibraryFile, error) {
	m.mu.Lock()
	place := m.useFolderLocked(id, use)
	m.mu.Unlock()
	f, err := m.open(ctx, id, use, reqPath, keep)
	if err != nil {
		return nil, err
	}
	// The owner may have taken the folder back, moved it, or edited or removed the library while the
	// file was being fetched: a file opened under the old settings is not handed out, and the view
	// link it made (only that one) goes again.
	m.mu.Lock()
	now := m.useFolderLocked(id, use)
	m.mu.Unlock()
	if now == "" || now != place {
		if cf, ok := f.(*cachedFile); ok && cf.viewPath != "" {
			m.cache.dropView(cf.viewPath, cf.key)
		}
		_ = f.Close()
		return nil, serve.ErrLibraryNone
	}
	return f, nil
}

func (m *Manager) open(ctx context.Context, id, use, reqPath string, keep bool) (serve.LibraryFile, error) {
	lib, assignRoot, err := m.resolveUse(id, use)
	if err != nil {
		return nil, err
	}
	rel, err := cleanRelPath(reqPath)
	if err != nil {
		return nil, err
	}
	if rel == "" {
		return nil, addonapi.Errorf(addonapi.CodeBadRequest, "cannot open a folder as a file")
	}

	// Connecting, metadata and the open itself are bounded by opTimeout. An open file reads with a
	// context of its own (smbShare.Open), since ctx ends with the open's answer.
	mctx, cancel := context.WithTimeout(ctx, m.opTimeout)
	defer cancel()
	if !keep {
		var out serve.LibraryFile
		err = m.pool.do(mctx, lib, func(e *poolEntry) error {
			target, err := checkLinks(mctx, e.share, assignRoot, rel)
			if err != nil {
				return err
			}
			info, err := e.share.Stat(mctx, target)
			if err != nil {
				return err
			}
			if info.Hidden {
				return serve.ErrLibraryNotFound
			}
			if info.Dir {
				return addonapi.Errorf(addonapi.CodeBadRequest, "cannot open a folder as a file")
			}
			f, err := m.openFile(mctx, e, target, info.Size)
			if err != nil {
				return err
			}
			out = f
			return nil
		})
		if err != nil {
			return nil, mapAPIError(err)
		}
		return out, nil
	}

	view := m.viewFor(id, use, rel)

	var (
		target string
		info   Entry
	)
	err = m.pool.do(mctx, lib, func(e *poolEntry) error {
		var err error
		target, err = checkLinks(mctx, e.share, assignRoot, rel)
		if err != nil {
			return err
		}
		info, err = e.share.Stat(mctx, target)
		if err != nil {
			return err
		}
		if info.Hidden {
			return serve.ErrLibraryNotFound
		}
		if info.Dir {
			return addonapi.Errorf(addonapi.CodeBadRequest, "cannot open a folder as a file")
		}
		return nil
	})
	if err != nil {
		if isShareUnreachable(err) {
			fullPath := joinRel(assignRoot, rel)
			if cf, ok := m.cache.openCached(lib.ID, fullPath, assignRoot, view); ok {
				slog.Debug("libraries: serving cached file while share is unreachable", "id", lib.ID, "addon", id, "use", use)
				return cf, nil
			}
		}
		return nil, mapAPIError(err)
	}

	openRemote := func(ctx context.Context) (ShareFile, error) {
		ctx, cancel := context.WithTimeout(ctx, m.opTimeout)
		defer cancel()
		var sf ShareFile
		err := m.pool.do(ctx, lib, func(e *poolEntry) error {
			f, err := m.openFile(ctx, e, target, info.Size)
			if err != nil {
				return err
			}
			sf = f
			return nil
		})
		return sf, err
	}

	// Key the cache by the path the add-on asked for, not the link-resolved target, so Kept,
	// KeptNames, Forget and the offline fallback find a file reached through a share link.
	cf, err := m.cache.open(ctx, lib.ID, joinRel(assignRoot, rel), target, info.Size, info.MTime, view, openRemote)
	if err == nil {
		return cf, nil
	}
	if errors.Is(err, errCacheSkip) {
		slog.Debug("libraries: skipping cache for oversized or low-space file", "id", lib.ID)
		return m.openDirect(ctx, lib, target, info.Size)
	}
	return nil, mapAPIError(err)
}

func (m *Manager) viewFor(addonID, use, rel string) viewSpec {
	m.mu.Lock()
	fn := m.gidOf
	m.mu.Unlock()
	if fn == nil {
		return viewSpec{}
	}
	gid, ok := fn(addonID)
	if !ok {
		return viewSpec{}
	}
	return viewSpec{
		addonID: addonID,
		use:     use,
		rel:     rel,
		gid:     gid,
		ok:      true,
	}
}

// Kept reports whether the file at reqPath inside the add-on's assigned folder currently has a
// cache entry, without touching the network.
func (m *Manager) Kept(addonID, use, reqPath string) bool {
	lib, assignRoot, err := m.resolveUse(addonID, use)
	if err != nil {
		return false
	}
	rel, err := cleanRelPath(reqPath)
	if err != nil || rel == "" {
		return false
	}
	return m.cache.has(lib.ID, joinRel(assignRoot, rel))
}

// KeptNames returns the set of file names directly inside dirPath of the add-on's assigned folder
// that currently have cache entries, without touching the network.
func (m *Manager) KeptNames(addonID, use, dirPath string) map[string]bool {
	lib, assignRoot, err := m.resolveUse(addonID, use)
	if err != nil {
		return map[string]bool{}
	}
	rel, err := cleanRelPath(dirPath)
	if err != nil {
		return map[string]bool{}
	}
	return m.cache.keptNames(lib.ID, joinRel(assignRoot, rel))
}

// Forget removes the cached copy of reqPath (and any read-only view links pointing to it) without
// touching the network. A file that is not in the cache is not an error.
func (m *Manager) Forget(addonID, use, reqPath string) error {
	lib, assignRoot, err := m.resolveUse(addonID, use)
	if err != nil {
		return err
	}
	rel, err := cleanRelPath(reqPath)
	if err != nil {
		return err
	}
	if rel == "" {
		return addonapi.Errorf(addonapi.CodeBadRequest, "cannot forget a folder")
	}
	return m.cache.forget(lib.ID, joinRel(assignRoot, rel))
}

// DropViews removes every read-only view folder created for addonID without evicting the
// underlying cached files.
func (m *Manager) DropViews(addonID string) error {
	if !safename.OK(addonID) {
		return addonapi.Errorf(addonapi.CodeBadRequest, "the add-on id is not valid")
	}
	return m.cache.dropViews(addonID)
}

// openFile opens target on e's share for reads that outlive ctx. A share file may keep the context
// it was opened with for its later reads and its close (go-smb2's does), and ctx ends with the
// open's answer, so the file gets a context of its own; ctx bounds only the open itself.
func (m *Manager) openFile(ctx context.Context, e *poolEntry, target string, size int64) (*pooledFile, error) {
	fctx, cancel := context.WithCancel(context.Background())
	stop := context.AfterFunc(ctx, cancel)
	sf, err := e.share.Open(fctx, target)
	if !stop() && err == nil {
		// ctx ended as the open answered and fctx is being cancelled: the file cannot read.
		_ = sf.Close()
		err = ctx.Err()
	} else if err == nil && fctx.Err() != nil {
		// ctx ended just as the open answered: the file can no longer read.
		_ = sf.Close()
		err = ctx.Err()
	}
	if err != nil {
		cancel()
		return nil, err
	}
	m.pool.holdFile(e)
	return &pooledFile{pool: m.pool, entry: e, file: sf, size: size, cancel: cancel}, nil
}

func (m *Manager) openDirect(ctx context.Context, lib Library, target string, size int64) (serve.LibraryFile, error) {
	ctx, cancel := context.WithTimeout(ctx, m.opTimeout)
	defer cancel()
	var out serve.LibraryFile
	err := m.pool.do(ctx, lib, func(e *poolEntry) error {
		f, err := m.openFile(ctx, e, target, size)
		if err != nil {
			return err
		}
		out = f
		return nil
	})
	if err != nil {
		return nil, mapAPIError(err)
	}
	return out, nil
}

func (m *Manager) resolveUse(addonID, use string) (Library, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.assigns[addonID][use]
	if !ok {
		return Library{}, "", serve.ErrLibraryNone
	}
	lib, ok := m.libs[a.LibraryID]
	if !ok {
		return Library{}, "", serve.ErrLibraryNone
	}
	return lib, joinRel(lib.Folder, a.Folder), nil
}

func (m *Manager) recordState(libID, state string) {
	m.mu.Lock()
	lib, ok := m.libs[libID]
	if !ok || m.states[libID] == state {
		m.mu.Unlock()
		return
	}
	m.states[libID] = state
	onStateChange := m.onStateChange
	var notify []struct {
		addonID string
		use     string
	}
	if onStateChange != nil {
		for addonID, uses := range m.assigns {
			for use, a := range uses {
				if a.LibraryID == libID {
					notify = append(notify, struct {
						addonID string
						use     string
					}{addonID: addonID, use: use})
				}
			}
		}
	}
	m.mu.Unlock()
	for _, n := range notify {
		onStateChange(n.addonID, addonapi.LibraryStatus{
			Use:   n.use,
			State: state,
			Name:  lib.Name,
		})
	}
}

// SetOnStateChange sets what is told when one of an add-on's uses changes state (chosen, taken away,
// reachable or not): the add-on host, which tells the add-on.
func (m *Manager) SetOnStateChange(f func(addonID string, status addonapi.LibraryStatus)) {
	m.mu.Lock()
	m.onStateChange = f
	m.mu.Unlock()
}

// SetGIDOf sets the lookup that maps an add-on id to its group id for private read-only view
// folders. When nil or answering false, Open serves cached files without a view.
func (m *Manager) SetGIDOf(f func(addonID string) (uint32, bool)) {
	m.mu.Lock()
	m.gidOf = f
	m.mu.Unlock()
}
