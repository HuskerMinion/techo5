package libraries

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/safename"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

const (
	defaultMaxCacheBytes int64 = 4 << 30
	defaultMinFreeBytes  int64 = 500 << 20
	cacheCopyChunk             = 256 << 10
)

// dailyWriteBudget caps what keeping files writes to flash in a day. Past it, files are read
// straight from the share instead: an add-on that keeps everything it opens, or a library larger
// than the cache, would otherwise rewrite the cache every day.
var dailyWriteBudget int64 = DefaultDailyLimitMB << 20

// errCacheSkip tells Open to stream from the share without caching because the file does not fit
// within the cache limit or the 500 MB free-space floor, today's write budget is spent, or the file
// grew past its size while being kept.
var errCacheSkip = errors.New("libraries: file skipped by cache")

// CacheStats reports the cache's current size, its cap, and how many bytes it has written today,
// for the setup page's Storage view.
type CacheStats struct {
	BytesUsed         int64
	Limit             int64
	BytesWrittenToday int64
	DailyLimit        int64
}

// cacheMeta is the JSON sidecar kept beside each cached data file ("<hash>.meta") so the path
// index and change-detection metadata survive daemon restarts.
type cacheMeta struct {
	Path string `json:"path"`
	// Target is the file Path led to on the share (they differ when Path goes through a share
	// link): offline, a file is served only to an add-on whose folder holds its target.
	Target string `json:"target,omitempty"`
	Size   int64  `json:"size"`
	MTime  int64  `json:"mtime"`
}

// viewSpec describes the private read-only hard-link view to expose for a cached open.
type viewSpec struct {
	addonID string
	use     string
	rel     string
	gid     uint32
	ok      bool
}

type cacheEntry struct {
	key      string // "<libID>/<hash>"
	libID    string
	hash     string
	fullPath string
	target   string // the file fullPath led to on the share
	path     string
	size     int64
	mtime    int64 // Unix seconds
	usedAt   time.Time
	views    map[string]struct{}
	// opens counts the add-on's open handles on this file: eviction skips it while any is open, so
	// its view path stays for a core that reopens it (disk swaps). forgotten defers a Forget to the
	// last Close.
	opens     int
	forgotten bool
}

func (e *cacheEntry) metaPath() string {
	return e.path + ".meta"
}

type cacheFlight struct {
	done chan struct{}
	err  error
}

type cacheOptions struct {
	dir       string
	viewsDir  string
	maxCap    int64
	minFree   int64
	freeSpace func(string) (int64, error)
	now       func() time.Time
	chown     func(path string, uid, gid int) error
	chmod     func(path string, mode os.FileMode) error
}

type fileCache struct {
	dir       string
	viewsDir  string
	limit     int64
	minFree   int64
	freeSpace func(string) (int64, error)
	now       func() time.Time
	chown     func(path string, uid, gid int) error
	chmod     func(path string, mode os.FileMode) error

	mu        sync.Mutex
	lru       *list.List // front = most recently opened, back = least recently opened
	entries   map[string]*list.Element
	viewOwner map[string]string // absolute view path -> cacheEntry.key
	used      int64
	inflight  map[string]*cacheFlight
	clearGen  uint64
	maxCap    int64
	// reserved is what fetches in progress have made room for and not written yet: parallel keeps
	// of large files must not each see the same free space.
	reserved int64
	budget   int64 // the day's write limit (dailyWriteBudget, or the owner's choice)
	goneSeq  uint64

	libGen       map[string]uint64
	keyGen       map[string]uint64
	writeDay     string
	writtenToday int64
}

func newFileCache(opts cacheOptions) *fileCache {
	maxCap := opts.maxCap
	if maxCap <= 0 {
		maxCap = defaultMaxCacheBytes
	}
	minFree := opts.minFree
	if minFree <= 0 {
		minFree = defaultMinFreeBytes
	}
	freeFn := opts.freeSpace
	if freeFn == nil {
		freeFn = freeBytes
	}
	nowFn := opts.now
	if nowFn == nil {
		nowFn = time.Now
	}
	chownFn := opts.chown
	if chownFn == nil {
		chownFn = os.Chown
	}
	chmodFn := opts.chmod
	if chmodFn == nil {
		chmodFn = os.Chmod
	}
	viewsDir := opts.viewsDir
	if viewsDir != "" {
		if abs, err := filepath.Abs(viewsDir); err == nil {
			viewsDir = abs
		}
	}
	c := &fileCache{
		dir:       opts.dir,
		viewsDir:  viewsDir,
		maxCap:    maxCap,
		minFree:   minFree,
		freeSpace: freeFn,
		now:       nowFn,
		chown:     chownFn,
		chmod:     chmodFn,
		lru:       list.New(),
		entries:   map[string]*list.Element{},
		viewOwner: map[string]string{},
		inflight:  map[string]*cacheFlight{},
		libGen:    map[string]uint64{},
		keyGen:    map[string]uint64{},
		writeDay:  dayKey(nowFn()),
		budget:    dailyWriteBudget,
	}
	if free, err := c.measureFree(); err == nil {
		c.limit = computeCacheLimit(free, maxCap, minFree)
	}
	// Views are cheap hard links rebuilt as files are opened again; clear the whole views tree at
	// start so no stale links survive a restart.
	if c.viewsDir != "" {
		_ = os.RemoveAll(c.viewsDir)
	}
	c.scan()
	return c
}

// computeCacheLimit is the smaller of maxCap (4 GB) and a third of free space, capped so at least
// minFree (500 MB) stays free.
func computeCacheLimit(free, maxCap, minFree int64) int64 {
	if free <= minFree {
		return 0
	}
	limit := min(maxCap, free/3)
	if free-limit < minFree {
		limit = free - minFree
	}
	if limit < 0 {
		return 0
	}
	return limit
}

// existingAncestor walks up from dir until it finds a directory that exists, so measuring free
// space at start does not have to create the cache directory on flash before anything uses it.
func existingAncestor(dir string) string {
	cur := filepath.Clean(dir)
	for {
		if _, err := os.Stat(cur); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return cur
		}
		cur = parent
	}
}

func (c *fileCache) measureFree() (int64, error) {
	return c.freeSpace(existingAncestor(c.dir))
}

func dayKey(t time.Time) string {
	return t.Format("2006-01-02")
}

// cacheKey hashes the library id and canonical path on the share so each file keeps a stable cache
// filename across restarts and updates.
func cacheKey(libID, fullPath string) string {
	h := sha256.New()
	_, _ = io.WriteString(h, libID)
	_, _ = h.Write([]byte{0})
	_, _ = io.WriteString(h, fullPath)
	return hex.EncodeToString(h.Sum(nil))
}

func entryKey(libID, fullPath string) (hash, key string) {
	hash = cacheKey(libID, fullPath)
	return hash, libID + "/" + hash
}

func readCacheMeta(metaPath, libID, hash string, dataSize int64) (cacheMeta, bool) {
	b, err := os.ReadFile(metaPath)
	if err != nil {
		return cacheMeta{}, false
	}
	var meta cacheMeta
	if err := json.Unmarshal(b, &meta); err != nil {
		return cacheMeta{}, false
	}
	if meta.Path == "" || meta.Size != dataSize {
		return cacheMeta{}, false
	}
	if cacheKey(libID, meta.Path) != hash {
		return cacheMeta{}, false
	}
	return meta, true
}

// scan rebuilds the in-memory path index and recency list from files and sidecars already on disk,
// ordered by data-file modification time without touching any file. Stale temp files, data files
// without a valid sidecar, and sidecars without a data file are deleted.
func (c *fileCache) scan() {
	libDirs, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	var found []*cacheEntry
	for _, ld := range libDirs {
		if strings.HasPrefix(ld.Name(), goneDirPrefix) {
			_ = os.RemoveAll(filepath.Join(c.dir, ld.Name()))
			continue
		}
		if !ld.IsDir() || strings.HasPrefix(ld.Name(), ".") {
			continue
		}
		libID := ld.Name()
		dirPath := filepath.Join(c.dir, libID)
		files, err := os.ReadDir(dirPath)
		if err != nil {
			continue
		}
		dataFiles := map[string]os.FileInfo{}
		metaFiles := map[string]bool{}
		for _, f := range files {
			if f.IsDir() {
				continue
			}
			name := f.Name()
			full := filepath.Join(dirPath, name)
			if strings.HasPrefix(name, ".") {
				_ = os.Remove(full)
				continue
			}
			info, err := f.Info()
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			if hash, ok := strings.CutSuffix(name, ".meta"); ok {
				metaFiles[hash] = true
				continue
			}
			dataFiles[name] = info
		}
		for hash, info := range dataFiles {
			dataPath := filepath.Join(dirPath, hash)
			metaPath := filepath.Join(dirPath, hash+".meta")
			if !metaFiles[hash] {
				_ = os.Remove(dataPath)
				continue
			}
			delete(metaFiles, hash)
			meta, ok := readCacheMeta(metaPath, libID, hash, info.Size())
			if !ok {
				_ = os.Remove(dataPath)
				_ = os.Remove(metaPath)
				continue
			}
			found = append(found, &cacheEntry{
				key:      libID + "/" + hash,
				libID:    libID,
				hash:     hash,
				fullPath: meta.Path,
				target:   metaTarget(meta),
				path:     dataPath,
				size:     info.Size(),
				mtime:    meta.MTime,
				usedAt:   info.ModTime(),
			})
		}
		for hash := range metaFiles {
			_ = os.Remove(filepath.Join(dirPath, hash+".meta"))
		}
	}
	// Oldest first so PushFront places the newest at the front and the oldest at the back for LRU
	// eviction.
	slices.SortFunc(found, func(a, b *cacheEntry) int {
		if cmp := a.usedAt.Compare(b.usedAt); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.key, b.key)
	})
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range found {
		elem := c.lru.PushFront(e)
		c.entries[e.key] = elem
		c.used += e.size
	}
	// The limit was measured with the kept files already taking space: count them as free here, or
	// every restart would shrink the limit by the cache's own size and evict what it keeps.
	if free, err := c.measureFree(); err == nil {
		c.limit = computeCacheLimit(free+c.used, c.maxCap, c.minFree)
	}
	for c.used > c.limit {
		if _, ok := c.evictOldestLocked(); !ok {
			break
		}
	}
}

// removeEntryLocked drops elem from the in-memory index, unlinks all view links pointing to it,
// and deletes its data file and sidecar. It counts the file's bytes as freed only once every link
// to the data file is gone.
func (c *fileCache) removeEntryLocked(elem *list.Element) (int64, error) {
	e := elem.Value.(*cacheEntry)
	c.lru.Remove(elem)
	delete(c.entries, e.key)

	var errs []error
	allGone := true
	for vp := range e.views {
		if err := os.Remove(vp); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
			allGone = false
		}
		if c.viewOwner[vp] == e.key {
			delete(c.viewOwner, vp)
		}
		delete(e.views, vp)
		c.pruneEmptyViewDirsLocked(filepath.Dir(vp))
	}
	if err := os.Remove(e.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, err)
		allGone = false
	}
	if err := os.Remove(e.metaPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, err)
	}
	if allGone {
		c.used -= e.size
		return e.size, errors.Join(errs...)
	}
	return 0, errors.Join(errs...)
}

// pruneEmptyViewDirsLocked removes empty subdirectories below views/<addonID> after a view link is
// unlinked, leaving views/<addonID> itself to DropViews and UnassignAddon.
func (c *fileCache) pruneEmptyViewDirsLocked(dir string) {
	if c.viewsDir == "" {
		return
	}
	root := filepath.Clean(c.viewsDir)
	prefix := root + string(os.PathSeparator)
	cur := filepath.Clean(dir)
	for strings.HasPrefix(cur, prefix) {
		parent := filepath.Dir(cur)
		if parent == root {
			return
		}
		if err := os.Remove(cur); err != nil {
			return
		}
		cur = parent
	}
}

// evictOldestLocked removes the least recently used entry that no handle holds open, and reports
// false when every entry is open (or there are none).
func (c *fileCache) evictOldestLocked() (int64, bool) {
	for elem := c.lru.Back(); elem != nil; elem = elem.Prev() {
		if elem.Value.(*cacheEntry).opens > 0 {
			continue
		}
		freed, _ := c.removeEntryLocked(elem)
		return freed, true
	}
	return 0, false
}

// handleLocked wraps an open data file as the add-on's handle, counting it on e until Close.
func (c *fileCache) handleLocked(e *cacheEntry, f *os.File, viewPath string) *cachedFile {
	e.opens++
	cf := &cachedFile{file: f, size: e.size, key: e.key, viewPath: viewPath}
	cf.release = func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		e.opens--
		if e.opens > 0 || !e.forgotten {
			return
		}
		if elem, ok := c.entries[e.key]; ok && elem.Value.(*cacheEntry) == e {
			_, _ = c.removeEntryLocked(elem)
		}
	}
	return cf
}

func (c *fileCache) recordWrite(n int64) {
	if n <= 0 {
		return
	}
	c.mu.Lock()
	today := dayKey(c.now())
	if today != c.writeDay {
		c.writeDay = today
		c.writtenToday = 0
	}
	c.writtenToday += n
	c.mu.Unlock()
}

// ensureViewLocked creates a private read-only hard link for e at
// <viewsDir>/<addonID>/<use>/<rel>, setting root:0 0711 on the views root and root:<gid> 0750 on
// every folder under views/<addonID>. Any failure logs at Debug and returns "" so Open serves the
// file without a view.
func (c *fileCache) ensureViewLocked(e *cacheEntry, view viewSpec) string {
	if !view.ok || c.viewsDir == "" || !safename.OK(view.addonID) || !safename.OK(view.use) || view.rel == "" {
		return ""
	}
	root := filepath.Clean(c.viewsDir)
	addonDir := filepath.Join(root, view.addonID)
	useDir := filepath.Join(addonDir, view.use)
	linkPath := filepath.Join(useDir, filepath.FromSlash(view.rel))

	if err := os.MkdirAll(root, 0o711); err != nil {
		slog.Debug("libraries: creating views root failed; serving without view", "err", viewErr(err))
		return ""
	}
	if err := c.chown(root, 0, 0); err != nil {
		slog.Debug("libraries: setting views root owner failed; serving without view", "err", viewErr(err))
		return ""
	}
	if err := c.chmod(root, 0o711); err != nil {
		slog.Debug("libraries: setting views root mode failed; serving without view", "err", viewErr(err))
		return ""
	}

	dirs := []string{addonDir, useDir}
	if relDir := path.Dir(view.rel); relDir != "." && relDir != "" {
		cur := useDir
		for _, seg := range strings.Split(relDir, "/") {
			cur = filepath.Join(cur, seg)
			dirs = append(dirs, cur)
		}
	}
	for _, d := range dirs {
		if err := os.Mkdir(d, 0o750); err != nil && !errors.Is(err, os.ErrExist) {
			slog.Debug("libraries: creating view folder failed; serving without view", "err", viewErr(err))
			return ""
		}
		if fi, err := os.Lstat(d); err != nil || !fi.IsDir() {
			slog.Debug("libraries: view folder path is not a directory; serving without view", "err", viewErr(err))
			return ""
		}
		if err := c.chown(d, 0, int(view.gid)); err != nil {
			slog.Debug("libraries: setting view folder owner failed; serving without view", "err", viewErr(err))
			return ""
		}
		if err := c.chmod(d, 0o750); err != nil {
			slog.Debug("libraries: setting view folder mode failed; serving without view", "err", viewErr(err))
			return ""
		}
	}

	if err := os.Link(e.path, linkPath); err != nil {
		if !errors.Is(err, os.ErrExist) {
			slog.Debug("libraries: linking cached view failed; serving without view", "err", viewErr(err))
			return ""
		}
		fiData, err1 := os.Stat(e.path)
		fiLink, err2 := os.Lstat(linkPath)
		if err1 != nil || err2 != nil || !os.SameFile(fiData, fiLink) {
			_ = os.Remove(linkPath)
			if err := os.Link(e.path, linkPath); err != nil {
				slog.Debug("libraries: replacing cached view link failed; serving without view", "err", viewErr(err))
				return ""
			}
		}
	}

	if prevKey, had := c.viewOwner[linkPath]; had && prevKey != e.key {
		if prevElem, ok := c.entries[prevKey]; ok {
			delete(prevElem.Value.(*cacheEntry).views, linkPath)
		}
	}
	if e.views == nil {
		e.views = map[string]struct{}{}
	}
	e.views[linkPath] = struct{}{}
	c.viewOwner[linkPath] = e.key
	return linkPath
}

// open returns a cached serve.LibraryFile for (libID, fullPath) matching size and mtime (Unix
// seconds), fetching it once via openRemote when not cached yet or changed on the share.
// Concurrent opens of the same key wait for the single in-flight fetch. Cache hits open the file
// read-only and update recency in memory without touching flash.
func (c *fileCache) open(ctx context.Context, libID, fullPath, target string, size int64, mtime time.Time, view viewSpec, openRemote func(context.Context) (ShareFile, error)) (serve.LibraryFile, error) {
	hash, key := entryKey(libID, fullPath)
	mtimeSec := mtime.Unix()
	for {
		c.mu.Lock()
		if elem, ok := c.entries[key]; ok {
			e := elem.Value.(*cacheEntry)
			if e.size == size && e.mtime == mtimeSec && e.target == target {
				f, ok := c.openElemLocked(elem, view)
				c.mu.Unlock()
				if ok {
					return f, nil
				}
				continue
			}
		}
		if c.limit <= 0 || size < 0 || size > c.limit {
			if elem, ok := c.entries[key]; ok {
				_, _ = c.removeEntryLocked(elem)
			}
			c.mu.Unlock()
			return nil, errCacheSkip
		}
		if fl, waiting := c.inflight[key]; waiting {
			c.mu.Unlock()
			select {
			case <-fl.done:
				if fl.err != nil {
					if errors.Is(fl.err, context.Canceled) && ctx.Err() == nil {
						continue
					}
					return nil, fl.err
				}
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		fl := &cacheFlight{done: make(chan struct{})}
		c.inflight[key] = fl
		clearGen := c.clearGen
		libGen := c.libGen[libID]
		keyGen := c.keyGen[key]
		c.mu.Unlock()

		f, err := c.fetchAndStore(ctx, libID, fullPath, target, hash, key, size, mtimeSec, clearGen, libGen, keyGen, view, openRemote)

		c.mu.Lock()
		if err != nil && !errors.Is(err, errCacheSkip) && (c.clearGen != clearGen || c.libGen[libID] != libGen) {
			// Free up space or a library change took the folder away mid-fetch: whatever failed
			// after that, the file is read from the share instead (the manager re-checks the
			// library before handing it out).
			err = errCacheSkip
		}
		fl.err = err
		delete(c.inflight, key)
		close(fl.done)
		c.mu.Unlock()
		return f, err
	}
}

// openCached serves an existing cache entry for (libID, fullPath) as it is without checking the
// share, used for offline play when the share cannot be reached. The entry may have been kept by
// another add-on through a share link, so it is served only when its target lies in root, the
// asking add-on's folder: online, the link check would refuse anything else.
func (c *fileCache) openCached(libID, fullPath, root string, view viewSpec) (serve.LibraryFile, bool) {
	_, key := entryKey(libID, fullPath)
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.entries[key]
	if !ok || !withinRoot(root, elem.Value.(*cacheEntry).target) {
		return nil, false
	}
	return c.openElemLocked(elem, view)
}

func (c *fileCache) openElemLocked(elem *list.Element, view viewSpec) (serve.LibraryFile, bool) {
	e := elem.Value.(*cacheEntry)
	f, err := os.Open(e.path)
	if err != nil {
		// File vanished from disk; drop its entry so it is fetched again.
		_, _ = c.removeEntryLocked(elem)
		return nil, false
	}
	viewPath := c.ensureViewLocked(e, view)
	e.forgotten = false // kept again
	c.lru.MoveToFront(elem)
	e.usedAt = c.now()
	return c.handleLocked(e, f, viewPath), true
}

func (c *fileCache) makeRoom(key string, need int64) error {
	curFree, freeErr := c.measureFree()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.limit <= 0 || need > c.limit {
		return errCacheSkip
	}
	today := c.writtenToday
	if dayKey(c.now()) != c.writeDay {
		today = 0
	}
	// Fetches in progress count as written, checked under the lock that reserves them: parallel
	// keeps must not all pass on the same total.
	if today+c.reserved+need > c.budget {
		return errCacheSkip
	}
	oldSize := func() int64 {
		if elem, ok := c.entries[key]; ok {
			return elem.Value.(*cacheEntry).size
		}
		return 0
	}
	// Evict only when that can make room: files held open stay, and space reserved by fetches in
	// progress is not freed by evicting, so a fit that is impossible even with every other file gone
	// is refused before anything is thrown away (and written again later).
	// pinned leaves key out, as the limit's sum takes its old size off (oldSize); the disk's free space
	// gets nothing back from key while it is open, so stays counts it in for that check.
	var pinned, stays int64
	for _, el := range c.entries {
		if e := el.Value.(*cacheEntry); e.opens > 0 {
			stays += e.size
			if e.key != key {
				pinned += e.size
			}
		}
	}
	if pinned+c.reserved+need > c.limit {
		return errCacheSkip
	}
	if freeErr == nil && curFree+(c.used-stays)-c.reserved-need < c.minFree {
		return errCacheSkip
	}
	var freed int64
	for c.used+c.reserved-oldSize()+need > c.limit || (freeErr == nil && curFree+freed-c.reserved-need < c.minFree) {
		n, ok := c.evictOldestLocked()
		if !ok {
			break
		}
		freed += n
	}
	if c.used+c.reserved-oldSize()+need > c.limit {
		return errCacheSkip
	}
	if freeErr == nil && curFree+freed-c.reserved-need < c.minFree {
		return errCacheSkip
	}
	c.reserved += need
	return nil
}

func (c *fileCache) writeTempMeta(libDir, hash string, meta cacheMeta) (string, error) {
	b, err := json.Marshal(meta)
	if err != nil {
		return "", err
	}
	tmp := filepath.Join(libDir, "."+hash+".meta.tmp")
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	_, werr := f.Write(b)
	serr := f.Sync()
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	_ = c.chmod(tmp, 0o600)
	return tmp, nil
}

func (c *fileCache) fetchAndStore(ctx context.Context, libID, fullPath, target, hash, key string, expectedSize, mtimeSec int64, clearGen, libGen, keyGen uint64, view viewSpec, openRemote func(context.Context) (ShareFile, error)) (serve.LibraryFile, error) {
	if err := c.makeRoom(key, expectedSize); err != nil {
		if errors.Is(err, errCacheSkip) {
			c.mu.Lock()
			if elem, ok := c.entries[key]; ok {
				_, _ = c.removeEntryLocked(elem)
			}
			c.mu.Unlock()
		}
		return nil, err
	}
	defer func() {
		c.mu.Lock()
		c.reserved -= expectedSize
		c.mu.Unlock()
	}()
	sf, err := openRemote(ctx)
	if err != nil {
		return nil, err
	}
	defer sf.Close()

	// Ensure the shared parent of cache and views is searchable if it does not exist yet so views
	// remain reachable by add-ons while the cache directory itself stays root-only 0700.
	if parent := filepath.Dir(filepath.Clean(c.dir)); parent != "" && parent != c.dir {
		_ = os.MkdirAll(parent, 0o711)
	}
	libDir := filepath.Join(c.dir, libID)
	if err := os.MkdirAll(libDir, 0o700); err != nil {
		return nil, err
	}
	_ = c.chown(c.dir, 0, 0)
	_ = c.chmod(c.dir, 0o700)
	_ = c.chown(libDir, 0, 0)
	_ = c.chmod(libDir, 0o700)

	tmpData := filepath.Join(libDir, "."+hash+".tmp")
	_ = os.Remove(tmpData)
	f, err := os.OpenFile(tmpData, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	written, copyErr := c.copyFromShare(ctx, f, sf, expectedSize)
	serr := f.Sync()
	cerr := f.Close()
	if err := errors.Join(copyErr, serr, cerr); err != nil {
		_ = os.Remove(tmpData)
		c.mu.Lock()
		cleared := c.clearGen != clearGen
		c.mu.Unlock()
		if cleared {
			// Free up space removed the file being written: read it from the share instead.
			return nil, errCacheSkip
		}
		return nil, err
	}
	_ = c.chown(tmpData, 0, 0)
	if err := c.chmod(tmpData, 0o444); err != nil {
		_ = os.Remove(tmpData)
		return nil, err
	}

	meta := cacheMeta{Path: fullPath, Size: written, MTime: mtimeSec}
	if target != fullPath {
		meta.Target = target
	}
	tmpMeta, err := c.writeTempMeta(libDir, hash, meta)
	if err != nil {
		_ = os.Remove(tmpData)
		return nil, err
	}

	finalPath := filepath.Join(libDir, hash)
	metaPath := finalPath + ".meta"

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.clearGen != clearGen || c.libGen[libID] != libGen || c.keyGen[key] != keyGen {
		_ = os.Remove(tmpData)
		_ = os.Remove(tmpMeta)
		return nil, errCacheSkip
	}
	if written > c.limit {
		_ = os.Remove(tmpData)
		_ = os.Remove(tmpMeta)
		if oldElem, ok := c.entries[key]; ok {
			_, _ = c.removeEntryLocked(oldElem)
		}
		return nil, errCacheSkip
	}
	if oldElem, ok := c.entries[key]; ok {
		_, _ = c.removeEntryLocked(oldElem)
	}
	for c.used+written > c.limit {
		if _, ok := c.evictOldestLocked(); !ok {
			break
		}
	}
	if c.used+written > c.limit {
		_ = os.Remove(tmpData)
		_ = os.Remove(tmpMeta)
		return nil, errCacheSkip
	}
	if err := os.Rename(tmpData, finalPath); err != nil {
		_ = os.Remove(tmpData)
		_ = os.Remove(tmpMeta)
		return nil, err
	}
	if err := os.Rename(tmpMeta, metaPath); err != nil {
		_ = os.Remove(tmpMeta)
		_ = os.Remove(finalPath)
		return nil, err
	}
	entry := &cacheEntry{
		key:      key,
		libID:    libID,
		hash:     hash,
		fullPath: fullPath,
		target:   target,
		path:     finalPath,
		size:     written,
		mtime:    mtimeSec,
		usedAt:   c.now(),
	}
	elem := c.lru.PushFront(entry)
	c.entries[key] = elem
	c.used += written

	// Open read-only and create the view while holding c.mu so a concurrent eviction cannot unlink
	// finalPath before this caller gets its descriptor and view link.
	rf, err := os.Open(finalPath)
	if err != nil {
		return nil, err
	}
	viewPath := c.ensureViewLocked(entry, view)
	return c.handleLocked(entry, rf, viewPath), nil
}

// copyFromShare copies src to dst, refusing more than size bytes: room was made for size, and a file
// still being written on the share (or a share that lies about sizes) must not fill the flash.
func (c *fileCache) copyFromShare(ctx context.Context, dst io.Writer, src io.ReaderAt, size int64) (int64, error) {
	buf := make([]byte, cacheCopyChunk)
	var off int64
	for {
		if err := ctx.Err(); err != nil {
			return off, err
		}
		if off > size {
			return off, errCacheSkip
		}
		want := buf
		if rest := size + 1 - off; rest < int64(len(want)) {
			want = buf[:rest] // one byte past size shows a file that grew
		}
		n, rerr := src.ReadAt(want, off)
		if n > 0 {
			wn, werr := dst.Write(buf[:n])
			c.recordWrite(int64(wn))
			off += int64(wn)
			if werr != nil {
				return off, werr
			}
			if wn != n {
				return off, io.ErrShortWrite
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				if off > size {
					return off, errCacheSkip // the last read brought the byte past size
				}
				return off, nil
			}
			return off, rerr
		}
	}
}

// has reports whether the cache holds an entry for (libID, fullPath).
func (c *fileCache) has(libID, fullPath string) bool {
	_, key := entryKey(libID, fullPath)
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.entries[key]
	return ok && !elem.Value.(*cacheEntry).forgotten
}

// keptNames returns the set of file names directly inside dirPath in libID that currently have
// cache entries.
func (c *fileCache) keptNames(libID, dirPath string) map[string]bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string]bool{}
	for _, elem := range c.entries {
		e := elem.Value.(*cacheEntry)
		if e.libID != libID || e.fullPath == "" || e.forgotten {
			continue
		}
		if parentRel(e.fullPath) == dirPath {
			out[path.Base(e.fullPath)] = true
		}
	}
	return out
}

// forget removes the cache entry for (libID, fullPath), its sidecar, and every view link pointing
// to it. A file not in the cache is not an error.
func (c *fileCache) forget(libID, fullPath string) error {
	_, key := entryKey(libID, fullPath)
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, inFlight := c.inflight[key]; inFlight {
		c.keyGen[key]++
	}
	elem, ok := c.entries[key]
	if !ok {
		return nil
	}
	if e := elem.Value.(*cacheEntry); e.opens > 0 {
		// Held open: it goes when the last handle closes, so the add-on's path stays whole until then.
		e.forgotten = true
		return nil
	}
	_, err := c.removeEntryLocked(elem)
	return err
}

// clear removes every cached file, sidecar, and view link and resets in-memory tracking.
func (c *fileCache) clear() error {
	c.mu.Lock()
	c.clearGen++
	c.lru.Init()
	c.entries = map[string]*list.Element{}
	c.viewOwner = map[string]string{}
	c.keyGen = map[string]uint64{}
	c.used = 0
	var errs []error
	if c.viewsDir != "" {
		if err := os.RemoveAll(c.viewsDir); err != nil {
			errs = append(errs, err)
		}
	}
	// Move the folders aside while still locked, so a fetch that starts after this writes into a
	// fresh folder that the removal below cannot reach.
	var gone []string
	entries, err := os.ReadDir(c.dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), goneDirPrefix) {
			gone = append(gone, filepath.Join(c.dir, e.Name()))
			continue
		}
		if p, err := c.moveAsideLocked(e.Name()); err != nil {
			errs = append(errs, err)
		} else if p != "" {
			gone = append(gone, p)
		}
	}
	c.mu.Unlock()
	for _, p := range gone {
		if err := os.RemoveAll(p); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// goneDirPrefix names cache folders moved aside to be removed; scan removes any a restart left.
const goneDirPrefix = ".gone-"

// moveAsideLocked renames c.dir/name out of the way and returns its new path ("" if it was not
// there).
func (c *fileCache) moveAsideLocked(name string) (string, error) {
	c.goneSeq++
	p := filepath.Join(c.dir, fmt.Sprintf("%s%d-%s", goneDirPrefix, c.goneSeq, name))
	if err := os.Rename(filepath.Join(c.dir, name), p); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	return p, nil
}

// removeLibrary drops all cached files belonging to libID, removes their view links, and deletes
// libID's cache folder.
func (c *fileCache) removeLibrary(libID string) error {
	c.mu.Lock()
	c.libGen[libID]++
	var errs []error
	var toRemove []*list.Element
	for _, elem := range c.entries {
		e := elem.Value.(*cacheEntry)
		if e.libID == libID {
			toRemove = append(toRemove, elem)
		}
	}
	for _, elem := range toRemove {
		if _, err := c.removeEntryLocked(elem); err != nil {
			errs = append(errs, err)
		}
	}
	p, err := c.moveAsideLocked(libID)
	if err != nil {
		errs = append(errs, err)
	}
	c.mu.Unlock()
	if p != "" {
		if err := os.RemoveAll(p); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// dropViews removes an add-on's views/<addonID> folder and forgets all view links under it without
// evicting the cached files themselves.
func (c *fileCache) dropViews(addonID string) error {
	if c.viewsDir == "" || !safename.OK(addonID) {
		return nil
	}
	return c.dropViewTree(filepath.Join(filepath.Clean(c.viewsDir), addonID))
}

// dropUseViews removes an add-on's views/<addonID>/<use> folder and forgets all view links under
// it without evicting the cached files themselves.
func (c *fileCache) dropUseViews(addonID, use string) error {
	if c.viewsDir == "" || !safename.OK(addonID) || !safename.OK(use) {
		return nil
	}
	return c.dropViewTree(filepath.Join(filepath.Clean(c.viewsDir), addonID, use))
}

func (c *fileCache) dropViewTree(dir string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	prefix := filepath.Clean(dir) + string(os.PathSeparator)
	for vp, key := range c.viewOwner {
		if strings.HasPrefix(vp, prefix) {
			delete(c.viewOwner, vp)
			if elem, ok := c.entries[key]; ok {
				delete(elem.Value.(*cacheEntry).views, vp)
			}
		}
	}
	return os.RemoveAll(dir)
}

func (c *fileCache) stats() CacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	today := dayKey(c.now())
	written := c.writtenToday
	if today != c.writeDay {
		written = 0
	}
	return CacheStats{
		BytesUsed:         c.used,
		Limit:             c.limit,
		BytesWrittenToday: written,
		DailyLimit:        c.budget,
	}
}

type cachedFile struct {
	file     *os.File
	size     int64
	key      string // the cache entry it was opened from
	viewPath string
	release  func()
	once     sync.Once
}

func (f *cachedFile) ReadAt(b []byte, off int64) (int, error) { return f.file.ReadAt(b, off) }
func (f *cachedFile) Size() int64                             { return f.size }
func (f *cachedFile) ViewPath() string                        { return f.viewPath }
func (f *cachedFile) Close() error {
	err := f.file.Close()
	f.once.Do(func() {
		if f.release != nil {
			f.release()
		}
	})
	return err
}

// metaTarget is the share file a cache entry holds: its link target, or its own path.
func metaTarget(m cacheMeta) string {
	if m.Target != "" {
		return m.Target
	}
	return m.Path
}

// viewErr is err without the paths it names: a view path holds the owner's folder and file names.
func viewErr(err error) string {
	var pe *os.PathError
	var le *os.LinkError
	switch {
	case errors.As(err, &pe):
		return pe.Op + ": " + pe.Err.Error()
	case errors.As(err, &le):
		return le.Op + ": " + le.Err.Error()
	case err == nil:
		return ""
	}
	return "failed"
}

// dropView removes one view link and forgets it, leaving the cached file and its other views.
// key is the cached file the caller's view was made for: a link another open has since pointed at its
// own file is left alone.
func (c *fileCache) dropView(vp, key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	owner, ok := c.viewOwner[vp]
	if !ok || owner != key {
		return
	}
	if elem, ok := c.entries[key]; ok {
		delete(elem.Value.(*cacheEntry).views, vp)
	}
	delete(c.viewOwner, vp)
	_ = os.Remove(vp)
	c.pruneEmptyViewDirsLocked(filepath.Dir(vp))
}

// setBudget sets the day's write limit for kept files.
func (c *fileCache) setBudget(n int64) {
	c.mu.Lock()
	c.budget = n
	c.mu.Unlock()
}
