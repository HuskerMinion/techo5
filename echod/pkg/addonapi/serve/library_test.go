package serve

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"net"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// testLibrary serves local temp directories for one add-on's uses and records calls, open files,
// and optional read hooks so tests can control ordering and concurrency deterministically.
type testLibrary struct {
	mu          sync.Mutex
	dirs        map[string]string // use -> local dir
	names       map[string]string // use -> display name
	unreachable map[string]bool
	listExtra   int // if > 0, List returns this many synthetic entries to test MaxLibraryList capping
	calls       int
	openFiles   atomic.Int32
	onRead      func(off int64, length int)
	forgot      []string
}

func newTestLibrary() *testLibrary {
	return &testLibrary{
		dirs:        map[string]string{},
		names:       map[string]string{},
		unreachable: map[string]bool{},
	}
}

func (l *testLibrary) Status(_ string, uses []addonapi.LibraryUse) []addonapi.LibraryStatus {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]addonapi.LibraryStatus, 0, len(uses))
	for _, u := range uses {
		if _, ok := l.dirs[u.ID]; !ok {
			out = append(out, addonapi.LibraryStatus{Use: u.ID, State: addonapi.LibraryNone})
			continue
		}
		state := addonapi.LibraryOK
		if l.unreachable[u.ID] {
			state = addonapi.LibraryUnreachable
		}
		out = append(out, addonapi.LibraryStatus{Use: u.ID, State: state, Name: l.names[u.ID]})
	}
	return out
}

func (l *testLibrary) resolve(use, p string) (string, error) {
	l.mu.Lock()
	l.calls++
	dir, ok := l.dirs[use]
	unreach := l.unreachable[use]
	l.mu.Unlock()
	if !ok {
		return "", ErrLibraryNone
	}
	if unreach {
		return "", ErrLibraryUnreachable
	}
	if p == "" {
		return dir, nil
	}
	return filepath.Join(dir, filepath.FromSlash(p)), nil
}

func (l *testLibrary) List(_ context.Context, _, use, p, cursor string, max int) ([]addonapi.LibraryEntry, string, error) {
	l.mu.Lock()
	extra := l.listExtra
	l.mu.Unlock()
	if extra > 0 {
		entries := make([]addonapi.LibraryEntry, extra)
		for i := range entries {
			entries[i] = addonapi.LibraryEntry{Name: "f"}
		}
		return entries, "more", nil
	}
	full, err := l.resolve(use, p)
	if err != nil {
		return nil, "", err
	}
	des, err := os.ReadDir(full)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", ErrLibraryNotFound
		}
		return nil, "", err
	}
	var entries []addonapi.LibraryEntry
	for _, de := range des {
		fi, err := de.Info()
		if err != nil {
			continue
		}
		var sz int64
		if !de.IsDir() {
			sz = fi.Size()
		}
		entries = append(entries, addonapi.LibraryEntry{
			Name:  de.Name(),
			Dir:   de.IsDir(),
			Size:  sz,
			MTime: fi.ModTime().Unix(),
		})
	}
	slices.SortFunc(entries, func(a, b addonapi.LibraryEntry) int { return cmp.Compare(a.Name, b.Name) })
	if cursor != "" {
		i := 0
		for i < len(entries) && entries[i].Name <= cursor {
			i++
		}
		entries = entries[i:]
	}
	var next string
	if max > 0 && len(entries) > max {
		entries = entries[:max]
		next = entries[len(entries)-1].Name
	}
	return entries, next, nil
}

func (l *testLibrary) Stat(_ context.Context, _, use, p string) (addonapi.LibraryEntry, error) {
	full, err := l.resolve(use, p)
	if err != nil {
		return addonapi.LibraryEntry{}, err
	}
	fi, err := os.Stat(full)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return addonapi.LibraryEntry{}, ErrLibraryNotFound
		}
		return addonapi.LibraryEntry{}, err
	}
	name := ""
	if p != "" {
		name = path.Base(p)
	}
	var sz int64
	if !fi.IsDir() {
		sz = fi.Size()
	}
	return addonapi.LibraryEntry{Name: name, Dir: fi.IsDir(), Size: sz, MTime: fi.ModTime().Unix()}, nil
}

type testLibraryFile struct {
	l      *testLibrary
	f      *os.File
	size   int64
	closed atomic.Bool
}

func (f *testLibraryFile) ReadAt(p []byte, off int64) (int, error) {
	f.l.mu.Lock()
	hook := f.l.onRead
	f.l.mu.Unlock()
	if hook != nil {
		hook(off, len(p))
	}
	return f.f.ReadAt(p, off)
}

func (f *testLibraryFile) Size() int64 { return f.size }

func (f *testLibraryFile) Close() error {
	if f.closed.CompareAndSwap(false, true) {
		f.l.openFiles.Add(-1)
	}
	return f.f.Close()
}

func (l *testLibrary) Open(_ context.Context, _, use, p string, keep bool) (LibraryFile, error) {
	full, err := l.resolve(use, p)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(full)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrLibraryNotFound
		}
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if fi.IsDir() {
		_ = f.Close()
		return nil, addonapi.Errorf(addonapi.CodeBadRequest, "%q is a folder", p)
	}
	l.openFiles.Add(1)
	if keep {
		return &testViewFile{testLibraryFile{l: l, f: f, size: fi.Size()}, full}, nil
	}
	return &testLibraryFile{l: l, f: f, size: fi.Size()}, nil
}

// testViewFile is a kept file with a read-only path, as the device's cache gives one.
type testViewFile struct {
	testLibraryFile
	view string
}

func (f *testViewFile) ViewPath() string { return f.view }

// UseFolder names the use's folder by its local directory (LibraryFolders).
func (l *testLibrary) UseFolder(_, use string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.dirs[use]
}

func (l *testLibrary) callCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.calls
}

func libraryGrant(dir string) Grant {
	g := everything(dir)
	g.Caps = append(slices.Clone(g.Caps), addonapi.CapLibraryRead)
	g.Libraries = []addonapi.LibraryUse{
		{ID: "roms", For: "Your game collection"},
		{ID: "bios", For: "System firmware"},
	}
	return g
}

func libraryRig(t *testing.T) (*rig, *testLibrary, string) {
	t.Helper()
	r := newRig(t, libraryGrant)
	lib := newTestLibrary()
	romsDir := t.TempDir()
	lib.dirs["roms"] = romsDir
	lib.names["roms"] = "NAS games"
	r.s.SetLibrary(lib)
	return r, lib, romsDir
}

func librarySockPath(r *rig) string {
	return filepath.Join(filepath.Dir(r.path), addonapi.LibrarySocketName)
}

func writeRawRead(t *testing.T, nc net.Conn, tag, handle uint32, off uint64, length uint32) {
	t.Helper()
	var req [addonapi.LibraryRequestSize]byte
	binary.BigEndian.PutUint32(req[0:4], tag)
	binary.BigEndian.PutUint32(req[4:8], handle)
	binary.BigEndian.PutUint64(req[8:16], off)
	binary.BigEndian.PutUint32(req[16:20], length)
	if _, err := nc.Write(req[:]); err != nil {
		t.Fatalf("write raw read: %v", err)
	}
}

func readRawAnswer(t *testing.T, nc net.Conn) (tag, status uint32, data []byte) {
	t.Helper()
	_ = nc.SetReadDeadline(time.Now().Add(5 * time.Second))
	var hdr [addonapi.LibraryAnswerSize]byte
	if _, err := io.ReadFull(nc, hdr[:]); err != nil {
		t.Fatalf("read answer header: %v", err)
	}
	tag = binary.BigEndian.Uint32(hdr[0:4])
	status = binary.BigEndian.Uint32(hdr[4:8])
	length := binary.BigEndian.Uint32(hdr[8:12])
	if length > 0 {
		data = make([]byte, length)
		if _, err := io.ReadFull(nc, data); err != nil {
			t.Fatalf("read answer body: %v", err)
		}
	}
	return tag, status, data
}

func TestLibraryDeniedWithoutCapability(t *testing.T) {
	r := newRig(t, func(dir string) Grant {
		g := everything(dir)
		g.Caps = []string{addonapi.CapTimers}
		g.Libraries = []addonapi.LibraryUse{{ID: "roms", For: "Games"}}
		return g
	})
	lib := newTestLibrary()
	r.s.SetLibrary(lib)
	if _, err := os.Stat(librarySockPath(r)); !os.IsNotExist(err) {
		t.Errorf("files.sock exists without library.read: %v", err)
	}
	c := r.dial()
	if _, err := c.LibraryStatus(ctx(t)); code(err) != addonapi.CodeDenied {
		t.Errorf("library.status: %v", err)
	}
	if _, err := c.LibraryList(ctx(t), "roms", "", ""); code(err) != addonapi.CodeDenied {
		t.Errorf("library.list: %v", err)
	}
	if _, err := c.LibraryStat(ctx(t), "roms", "a"); code(err) != addonapi.CodeDenied {
		t.Errorf("library.stat: %v", err)
	}
	if _, err := c.LibraryOpen(ctx(t), "roms", "a", false); code(err) != addonapi.CodeDenied {
		t.Errorf("library.open: %v", err)
	}
	if err := c.LibraryClose(ctx(t), 1); code(err) != addonapi.CodeDenied {
		t.Errorf("library.close: %v", err)
	}
}

func TestLibraryUnavailableWithoutLibrary(t *testing.T) {
	r := newRig(t, libraryGrant)
	c := r.dial()
	if _, err := c.LibraryStatus(ctx(t)); code(err) != addonapi.CodeUnavailable {
		t.Errorf("library.status: %v", err)
	}
	if _, err := c.LibraryList(ctx(t), "roms", "", ""); code(err) != addonapi.CodeUnavailable {
		t.Errorf("library.list: %v", err)
	}
	if _, err := c.LibraryStat(ctx(t), "roms", "a"); code(err) != addonapi.CodeUnavailable {
		t.Errorf("library.stat: %v", err)
	}
	if _, err := c.LibraryOpen(ctx(t), "roms", "a", false); code(err) != addonapi.CodeUnavailable {
		t.Errorf("library.open: %v", err)
	}
	if err := c.LibraryClose(ctx(t), 1); code(err) != addonapi.CodeUnavailable {
		t.Errorf("library.close: %v", err)
	}
}

func TestLibraryStatusAndChanged(t *testing.T) {
	r, lib, _ := libraryRig(t)
	c1 := r.dial()
	c2 := r.dial()

	got, err := c1.LibraryStatus(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	want := []addonapi.LibraryStatus{
		{Use: "roms", State: addonapi.LibraryOK, Name: "NAS games"},
		{Use: "bios", State: addonapi.LibraryNone},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("status = %+v, want %+v", got, want)
	}

	lib.mu.Lock()
	lib.unreachable["roms"] = true
	lib.mu.Unlock()
	r.s.LibraryChanged("meals")

	for i, c := range []*addonapi.Client{c1, c2} {
		var evs []addonapi.LibraryStatus
		for range 2 {
			select {
			case ev := <-c.Events():
				st, ok := addonapi.LibraryStateOf(ev)
				if !ok {
					t.Fatalf("conn %d unexpected event %+v", i, ev)
				}
				evs = append(evs, st)
			case <-time.After(5 * time.Second):
				t.Fatalf("conn %d timed out waiting for library.state", i)
			}
		}
		wantEvs := []addonapi.LibraryStatus{
			{Use: "roms", State: addonapi.LibraryUnreachable, Name: "NAS games"},
			{Use: "bios", State: addonapi.LibraryNone},
		}
		if !slices.Equal(evs, wantEvs) {
			t.Errorf("conn %d events = %+v, want %+v", i, evs, wantEvs)
		}
	}
}

func TestLibraryPathEscapesUseChecksAndListCap(t *testing.T) {
	r, lib, romsDir := libraryRig(t)
	if err := os.MkdirAll(filepath.Join(romsDir, "snes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(romsDir, "snes", "zelda.sfc"), []byte("hyrule"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := r.dial()

	// Unknown use id is refused before calling the Library.
	if _, err := c.LibraryList(ctx(t), "other", "", ""); code(err) != addonapi.CodeBadRequest {
		t.Errorf("unknown use list: %v", err)
	}
	if _, err := c.LibraryStat(ctx(t), "other", "a"); code(err) != addonapi.CodeBadRequest {
		t.Errorf("unknown use stat: %v", err)
	}
	if _, err := c.LibraryOpen(ctx(t), "other", "a", false); code(err) != addonapi.CodeBadRequest {
		t.Errorf("unknown use open: %v", err)
	}

	// Path escape attempts and uncleaned paths are refused before calling the Library.
	for _, bad := range []string{
		"..",
		"../etc/passwd",
		"snes/../../etc/passwd",
		"/etc/passwd",
		"snes/",
		"snes//zelda.sfc",
		".",
		"./snes",
		`snes\zelda.sfc`,
		"snes\x00zelda",
	} {
		if _, err := c.LibraryList(ctx(t), "roms", bad, ""); code(err) != addonapi.CodeBadRequest {
			t.Errorf("list %q: %v", bad, err)
		}
		if _, err := c.LibraryStat(ctx(t), "roms", bad); code(err) != addonapi.CodeBadRequest {
			t.Errorf("stat %q: %v", bad, err)
		}
		if _, err := c.LibraryOpen(ctx(t), "roms", bad, false); code(err) != addonapi.CodeBadRequest {
			t.Errorf("open %q: %v", bad, err)
		}
	}
	if _, err := c.LibraryOpen(ctx(t), "roms", "", false); code(err) != addonapi.CodeBadRequest {
		t.Errorf("open root folder: %v", err)
	}
	if n := lib.callCount(); n != 0 {
		t.Errorf("invalid paths reached Library %d times", n)
	}

	// Valid list, stat, not_found, and unchosen use.
	list, err := c.LibraryList(ctx(t), "roms", "", "")
	if err != nil || len(list.Entries) != 1 || list.Entries[0].Name != "snes" || !list.Entries[0].Dir {
		t.Fatalf("root list = %+v %v", list, err)
	}
	st, err := c.LibraryStat(ctx(t), "roms", "snes/zelda.sfc")
	if err != nil || st.Name != "zelda.sfc" || st.Dir || st.Size != 6 {
		t.Fatalf("stat = %+v %v", st, err)
	}
	if _, err := c.LibraryStat(ctx(t), "roms", "snes/missing.sfc"); code(err) != addonapi.CodeNotFound {
		t.Errorf("missing stat: %v", err)
	}
	if _, err := c.LibraryList(ctx(t), "bios", "", ""); code(err) != addonapi.CodeUnavailable {
		t.Errorf("unchosen use: %v", err)
	}

	// List entries are capped at MaxLibraryList even if a Library returns more.
	lib.mu.Lock()
	lib.listExtra = addonapi.MaxLibraryList + 25
	lib.mu.Unlock()
	capped, err := c.LibraryList(ctx(t), "roms", "", "")
	if err != nil || len(capped.Entries) != addonapi.MaxLibraryList {
		t.Fatalf("capped list len = %d err = %v, want %d", len(capped.Entries), err, addonapi.MaxLibraryList)
	}
}

func TestLibraryHandlesLimitAndDropOnDisconnect(t *testing.T) {
	r, lib, romsDir := libraryRig(t)
	if err := os.WriteFile(filepath.Join(romsDir, "rom.bin"), []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := r.dial()

	var handles []uint32
	for i := range addonapi.MaxLibraryHandles {
		h, err := c.LibraryOpen(ctx(t), "roms", "rom.bin", false)
		if err != nil {
			t.Fatalf("open %d: %v", i+1, err)
		}
		if h.Handle != uint32(i+1) || h.Size != 10 {
			t.Fatalf("open %d = %+v, want handle %d size 10", i+1, h, i+1)
		}
		handles = append(handles, h.Handle)
	}
	if _, err := c.LibraryOpen(ctx(t), "roms", "rom.bin", false); code(err) != addonapi.CodeBusy {
		t.Fatalf("open past limit = %v, want busy", err)
	}

	// Closing one frees a slot; closing an unknown handle is bad_request.
	if err := c.LibraryClose(ctx(t), handles[0]); err != nil {
		t.Fatalf("close handle 1: %v", err)
	}
	if err := c.LibraryClose(ctx(t), handles[0]); code(err) != addonapi.CodeBadRequest {
		t.Errorf("double close = %v, want bad_request", err)
	}
	if _, err := c.LibraryOpen(ctx(t), "roms", "rom.bin", false); err != nil {
		t.Fatalf("reopen after close: %v", err)
	}

	// Keep a data socket open across the last JSON connection closing.
	ld, err := addonapi.DialLibraryData(ctx(t), librarySockPath(r))
	if err != nil {
		t.Fatal(err)
	}
	defer ld.Close()
	if got := lib.openFiles.Load(); got != addonapi.MaxLibraryHandles {
		t.Fatalf("openFiles = %d, want %d", got, addonapi.MaxLibraryHandles)
	}

	// Closing the last JSON connection closes and forgets every open handle.
	c.Close()
	eventually(t, "handles to be closed on disconnect", func() bool { return lib.openFiles.Load() == 0 })

	if _, err := ld.ReadAt(handles[1], make([]byte, 4), 0); !errors.Is(err, addonapi.ErrLibraryBadHandle) {
		t.Errorf("read after disconnect = %v, want ErrLibraryBadHandle", err)
	}

	// Stopping the add-on removes files.sock.
	r.s.Close("meals")
	if _, err := os.Stat(librarySockPath(r)); !os.IsNotExist(err) {
		t.Errorf("files.sock outlived Server.Close: %v", err)
	}
}

func TestLibraryDataReadsOutOfOrderEOFTooLongAndBadHandle(t *testing.T) {
	r, lib, romsDir := libraryRig(t)
	content := make([]byte, 4096)
	for i := range content {
		content[i] = byte(i*17 + 3)
	}
	if err := os.WriteFile(filepath.Join(romsDir, "disc.bin"), content, 0o644); err != nil {
		t.Fatal(err)
	}
	c := r.dial()
	h, err := c.LibraryOpen(ctx(t), "roms", "disc.bin", true)
	if err != nil {
		t.Fatal(err)
	}

	ld, err := addonapi.DialLibraryData(ctx(t), librarySockPath(r))
	if err != nil {
		t.Fatal(err)
	}
	defer ld.Close()

	// Range read in the middle.
	buf := make([]byte, 128)
	if n, err := ld.ReadAt(h.Handle, buf, 500); err != nil || n != 128 || !bytes.Equal(buf, content[500:628]) {
		t.Fatalf("range read: n=%d err=%v", n, err)
	}

	// Short read at EOF.
	tail := make([]byte, 64)
	if n, err := ld.ReadAt(h.Handle, tail, int64(len(content)-20)); !errors.Is(err, io.EOF) || n != 20 || !bytes.Equal(tail[:20], content[len(content)-20:]) {
		t.Fatalf("EOF read: n=%d err=%v", n, err)
	}

	// Out-of-order answers by tag: block offset 10 until offset 200 has been answered first.
	sawSlow := make(chan struct{})
	releaseSlow := make(chan struct{})
	lib.mu.Lock()
	lib.onRead = func(off int64, _ int) {
		if off == 10 {
			close(sawSlow)
			<-releaseSlow
		}
	}
	lib.mu.Unlock()

	rawConn, err := net.Dial("unix", librarySockPath(r))
	if err != nil {
		t.Fatal(err)
	}
	defer rawConn.Close()

	writeRawRead(t, rawConn, 101, h.Handle, 10, 16)
	<-sawSlow
	writeRawRead(t, rawConn, 202, h.Handle, 200, 16)

	// Tag 202 must arrive before tag 101 while tag 101 is still blocked.
	tag, status, data := readRawAnswer(t, rawConn)
	if tag != 202 || status != addonapi.LibraryReadOK || !bytes.Equal(data, content[200:216]) {
		t.Fatalf("first answer: tag=%d status=%d len=%d", tag, status, len(data))
	}
	close(releaseSlow)
	tag, status, data = readRawAnswer(t, rawConn)
	if tag != 101 || status != addonapi.LibraryReadOK || !bytes.Equal(data, content[10:26]) {
		t.Fatalf("second answer: tag=%d status=%d len=%d", tag, status, len(data))
	}

	lib.mu.Lock()
	lib.onRead = nil
	lib.mu.Unlock()

	// Read past MaxLibraryRead is answered LibraryReadTooLong.
	writeRawRead(t, rawConn, 303, h.Handle, 0, addonapi.MaxLibraryRead+1)
	tag, status, data = readRawAnswer(t, rawConn)
	if tag != 303 || status != addonapi.LibraryReadTooLong || len(data) != 0 {
		t.Fatalf("too long: tag=%d status=%d len=%d", tag, status, len(data))
	}

	// Unknown handle is answered LibraryReadBadHandle.
	writeRawRead(t, rawConn, 404, 999, 0, 16)
	tag, status, data = readRawAnswer(t, rawConn)
	if tag != 404 || status != addonapi.LibraryReadBadHandle || len(data) != 0 {
		t.Fatalf("bad handle: tag=%d status=%d len=%d", tag, status, len(data))
	}
}

func TestLibraryDataMalformedAndTooManyInFlightClosed(t *testing.T) {
	r, lib, romsDir := libraryRig(t)
	if err := os.WriteFile(filepath.Join(romsDir, "rom.bin"), []byte("0123456789abcdef"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := r.dial()
	h, err := c.LibraryOpen(ctx(t), "roms", "rom.bin", false)
	if err != nil {
		t.Fatal(err)
	}

	// Offset past math.MaxInt64 is malformed and closes the connection.
	nc, err := net.Dial("unix", librarySockPath(r))
	if err != nil {
		t.Fatal(err)
	}
	writeRawRead(t, nc, 1, h.Handle, math.MaxInt64+1, 4)
	_ = nc.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := nc.Read(make([]byte, 1)); n != 0 || err == nil {
		t.Fatalf("malformed offset was not closed: n=%d err=%v", n, err)
	}
	nc.Close()

	// More than MaxLibraryInFlight requests at once closes the connection immediately.
	var blocked atomic.Int32
	unblock := make(chan struct{})
	defer close(unblock)
	lib.mu.Lock()
	lib.onRead = func(int64, int) {
		blocked.Add(1)
		<-unblock
	}
	lib.mu.Unlock()

	nc, err = net.Dial("unix", librarySockPath(r))
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	for i := range addonapi.MaxLibraryInFlight {
		writeRawRead(t, nc, uint32(i+1), h.Handle, 0, 4)
	}
	eventually(t, "MaxLibraryInFlight reads to block", func() bool {
		return int(blocked.Load()) == addonapi.MaxLibraryInFlight
	})
	writeRawRead(t, nc, 999, h.Handle, 0, 4)
	_ = nc.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := nc.Read(make([]byte, 1)); n != 0 || err == nil {
		t.Fatalf("too many in flight was not closed: n=%d err=%v", n, err)
	}
}

func TestLibraryDataWrongUIDRefused(t *testing.T) {
	r, _, romsDir := libraryRig(t)
	if err := os.WriteFile(filepath.Join(romsDir, "rom.bin"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := r.dial()
	h, err := c.LibraryOpen(ctx(t), "roms", "rom.bin", false)
	if err != nil {
		t.Fatal(err)
	}

	for name, uid := range map[string]uint32{"other user": uint32(os.Getuid()) + 1, "root": 0} {
		r.setPeer(func(net.Conn) (uint32, error) { return uid, nil })
		nc, err := net.Dial("unix", librarySockPath(r))
		if err != nil {
			t.Fatal(err)
		}
		// The server closes the connection before reading; a write error here is fine.
		var req [addonapi.LibraryRequestSize]byte
		binary.BigEndian.PutUint32(req[0:4], 1)
		binary.BigEndian.PutUint32(req[4:8], h.Handle)
		binary.BigEndian.PutUint32(req[16:20], 4)
		_, _ = nc.Write(req[:])
		_ = nc.SetReadDeadline(time.Now().Add(5 * time.Second))
		if n, err := nc.Read(make([]byte, 1)); n != 0 || err == nil {
			t.Errorf("%s: connection was not refused (n=%d err=%v)", name, n, err)
		}
		nc.Close()
	}
}

func (l *testLibrary) Forget(_, use, p string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.forgot = append(l.forgot, use+"/"+p)
	return nil
}

// A kept file's read-only path comes with its handle, an unkept file has none, and library.forget
// reaches the Library for a use the add-on declares, and only then.
func TestLibraryViewPathAndForget(t *testing.T) {
	r, lib, dir := libraryRig(t)
	name := "zelda.sfc"
	if err := os.WriteFile(filepath.Join(dir, name), []byte("rom"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := r.dial()
	h, err := c.LibraryOpen(ctx(t), "roms", name, true)
	if err != nil || h.Path == "" || filepath.Base(h.Path) != name {
		t.Fatalf("a kept open: %+v %v", h, err)
	}
	h2, err := c.LibraryOpen(ctx(t), "roms", name, false)
	if err != nil || h2.Path != "" {
		t.Errorf("an unkept open: %+v %v", h2, err)
	}
	if err := c.LibraryForget(ctx(t), "roms", name); err != nil {
		t.Fatal(err)
	}
	if err := c.LibraryForget(ctx(t), "saves", name); code(err) != addonapi.CodeBadRequest {
		t.Errorf("forget for a use not declared: %v", err)
	}
	if err := c.LibraryForget(ctx(t), "roms", "../x"); code(err) != addonapi.CodeBadRequest {
		t.Errorf("forget of a path out of the folder: %v", err)
	}
	lib.mu.Lock()
	defer lib.mu.Unlock()
	if !slices.Equal(lib.forgot, []string{"roms/" + name}) {
		t.Errorf("forgot %v", lib.forgot)
	}
}

// A client that keeps exactly MaxLibraryInFlight reads waiting, sending the next as soon as an answer
// arrives (as addonapi.LibraryData does), is never cut off, even when the server is slow to finish a
// read after its answer has gone out.
func TestLibraryDataFullPipelineNeverClosed(t *testing.T) {
	r, _, romsDir := libraryRig(t)
	if err := os.WriteFile(filepath.Join(romsDir, "rom.bin"), []byte("0123456789abcdef"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := r.dial()
	h, err := c.LibraryOpen(ctx(t), "roms", "rom.bin", false)
	if err != nil {
		t.Fatal(err)
	}
	hook := func() { time.Sleep(2 * time.Millisecond) }
	libraryAnswered.Store(&hook)
	t.Cleanup(func() { libraryAnswered.Store(nil) })

	nc, err := net.Dial("unix", librarySockPath(r))
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	tag := uint32(0)
	for range addonapi.MaxLibraryInFlight {
		tag++
		writeRawRead(t, nc, tag, h.Handle, 0, 4)
	}
	for range 200 {
		_, status, data := readRawAnswer(t, nc)
		if status != addonapi.LibraryReadOK || string(data) != "0123" {
			t.Fatalf("answer: status=%d data=%q", status, data)
		}
		tag++
		writeRawRead(t, nc, tag, h.Handle, 0, 4)
	}
	for range addonapi.MaxLibraryInFlight {
		if _, status, _ := readRawAnswer(t, nc); status != addonapi.LibraryReadOK {
			t.Fatalf("last answers: status=%d", status)
		}
	}
}

// A data connection that ends on a protocol error keeps its slot until its running reads are done,
// so dropping and redialing cannot pile up reads.
func TestLibraryDataErrorWaitsForReads(t *testing.T) {
	r, lib, romsDir := libraryRig(t)
	if err := os.WriteFile(filepath.Join(romsDir, "rom.bin"), []byte("0123456789abcdef"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := r.dial()
	h, err := c.LibraryOpen(ctx(t), "roms", "rom.bin", false)
	if err != nil {
		t.Fatal(err)
	}
	var blocked atomic.Int32
	unblock := make(chan struct{})
	lib.mu.Lock()
	lib.onRead = func(int64, int) {
		blocked.Add(1)
		<-unblock
	}
	lib.mu.Unlock()

	nc, err := net.Dial("unix", librarySockPath(r))
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	for i := range addonapi.MaxLibraryInFlight {
		writeRawRead(t, nc, uint32(i+1), h.Handle, 0, 4)
	}
	eventually(t, "reads to block", func() bool { return int(blocked.Load()) == addonapi.MaxLibraryInFlight })
	writeRawRead(t, nc, 99, h.Handle, math.MaxInt64+1, 4)
	_ = nc.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := nc.Read(make([]byte, 1)); n != 0 || err == nil {
		t.Fatalf("malformed offset was not closed: n=%d err=%v", n, err)
	}
	conns := func() int {
		r.s.mu.Lock()
		defer r.s.mu.Unlock()
		return len(r.s.addons["meals"].lib.conns)
	}
	time.Sleep(50 * time.Millisecond)
	if got := conns(); got != 1 {
		t.Fatalf("data connections while its reads run = %d, want 1", got)
	}
	close(unblock)
	eventually(t, "the connection's slot to be given back", func() bool { return conns() == 0 })
}

// When the owner takes a use away or points it at another folder, the add-on's open handles of that
// use are closed and answer bad handle; a share going unreachable keeps them.
func TestLibraryChangedRevokesHandles(t *testing.T) {
	r, lib, romsDir := libraryRig(t)
	if err := os.WriteFile(filepath.Join(romsDir, "rom.bin"), []byte("0123456789abcdef"), 0o644); err != nil {
		t.Fatal(err)
	}
	biosDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(biosDir, "bios.bin"), []byte("bios"), 0o644); err != nil {
		t.Fatal(err)
	}
	lib.mu.Lock()
	lib.dirs["bios"] = biosDir
	lib.mu.Unlock()
	c := r.dial()
	open := func(use, p string) uint32 {
		t.Helper()
		h, err := c.LibraryOpen(ctx(t), use, p, false)
		if err != nil {
			t.Fatal(err)
		}
		return h.Handle
	}
	rom, bios := open("roms", "rom.bin"), open("bios", "bios.bin")
	ld, err := addonapi.DialLibraryData(ctx(t), librarySockPath(r))
	if err != nil {
		t.Fatal(err)
	}
	defer ld.Close()
	readOK := func(h uint32) error {
		_, err := ld.ReadAt(h, make([]byte, 4), 0)
		return err
	}

	// Unreachable is not a revocation.
	lib.mu.Lock()
	lib.unreachable["roms"] = true
	lib.mu.Unlock()
	r.s.LibraryChanged("meals")
	if err := readOK(rom); err != nil {
		t.Fatalf("read after unreachable: %v", err)
	}

	// Another folder for roms closes roms' handle, not bios'.
	lib.mu.Lock()
	lib.unreachable["roms"] = false
	lib.dirs["roms"] = t.TempDir()
	lib.mu.Unlock()
	r.s.LibraryChanged("meals")
	if err := readOK(rom); !errors.Is(err, addonapi.ErrLibraryBadHandle) {
		t.Fatalf("read after the folder changed = %v, want bad handle", err)
	}
	if err := readOK(bios); err != nil {
		t.Fatalf("other use's read: %v", err)
	}

	// Taking bios away closes its handle.
	lib.mu.Lock()
	delete(lib.dirs, "bios")
	lib.mu.Unlock()
	r.s.LibraryChanged("meals")
	if err := readOK(bios); !errors.Is(err, addonapi.ErrLibraryBadHandle) {
		t.Fatalf("read after the use was taken away = %v, want bad handle", err)
	}
	if got := lib.openFiles.Load(); got != 0 {
		t.Errorf("open files after revocation = %d, want 0", got)
	}
}
