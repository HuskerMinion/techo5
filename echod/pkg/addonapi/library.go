package addonapi

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Libraries (library1, docs/libraries-plan.md): folders of the owner's network shares that an add-on
// may read, each one the owner chose for a use the add-on's addon.json names. The device does the
// network side; an add-on never sees the share's address, user or password, only paths inside its
// folder. Small answers (status, list, stat, open) go over the JSON socket; a file's bytes go over the
// add-on's data socket (LibrarySocketName, the binary protocol below), in reads of up to
// MaxLibraryRead, so a large file is read in ranges without base64 or the JSON rate.

// LevelLibrary1 is libraries, read only: library.status, library.list, library.stat, library.open,
// library.close and the data socket.
const LevelLibrary1 = "library1"

// CapLibraryRead lets the add-on read the folders the owner chooses for the uses its addon.json names
// (Manifest's Libraries). It is in bold: it reaches past the device.
const CapLibraryRead = "library.read"

// Ops, with library.read.
const (
	OpLibraryStatus = "library.status"
	OpLibraryList   = "library.list"
	OpLibraryStat   = "library.stat"
	OpLibraryOpen   = "library.open"
	OpLibraryClose  = "library.close"
	OpLibraryForget = "library.forget"
)

// EventLibraryState is a use's folder changing state: reachable again, gone unreachable, chosen,
// taken away (LibraryStatus).
const EventLibraryState = "library.state"

// LibrarySocketName is the Unix stream socket in an add-on's folder that serves its files' bytes,
// made while it is granted library.read.
const LibrarySocketName = "files.sock"

// Limits.
const (
	// MaxLibraryUses is how many uses (folders) an add-on may name.
	MaxLibraryUses = 2
	// MaxLibraryList is the most entries one library.list answers; a cursor gives the rest.
	MaxLibraryList = 500
	// MaxLibraryRead is the most one read on the data socket answers.
	MaxLibraryRead = 1 << 20
	// MaxLibraryHandles is how many files an add-on may have open at once.
	MaxLibraryHandles = 16
	// MaxLibraryInFlight is how many reads one data socket connection may have waiting at once.
	MaxLibraryInFlight = 8
	// MaxLibraryPath is the longest path an op may name, in bytes.
	MaxLibraryPath = 1024
)

// LibraryUse is one folder an add-on asks for in its addon.json: an id its ops name, what it is for
// (shown to the owner under the consent line and on the card), and whether it would write (stage 2;
// refused in library1).
type LibraryUse struct {
	ID    string `json:"id"`
	For   string `json:"for"`
	Write bool   `json:"write,omitempty"`
}

// States of a use's folder.
const (
	LibraryOK          = "ok"          // chosen, and reachable at the last look
	LibraryUnreachable = "unreachable" // chosen, but the share did not answer or refused
	LibraryNone        = "none"        // the owner has not chosen a folder for this use
)

// LibraryStatus is what library.status answers for each of the add-on's uses, and what a
// library.state event carries for one. Name is the library's name as the owner gave it ("NAS games"),
// "" for none; never its address.
type LibraryStatus struct {
	Use   string `json:"use"`
	State string `json:"state"`
	Name  string `json:"name,omitempty"`
}

// LibraryStatuses is library.status's answer: one per use the add-on names.
type LibraryStatuses struct {
	Uses []LibraryStatus `json:"uses"`
}

// LibraryPath names a path in one of the add-on's folders: Use is the use's id, Path is relative to
// the folder, "/"-separated, "" for the folder itself. Absolute paths, "..", and anything that would
// leave the folder are refused (bad_request).
type LibraryPath struct {
	Use  string `json:"use"`
	Path string `json:"path"`
}

// LibraryListArgs is library.list's: a folder, and the cursor the last answer gave, if any.
type LibraryListArgs struct {
	Use    string `json:"use"`
	Path   string `json:"path"`
	Cursor string `json:"cursor,omitempty"`
}

// LibraryEntry is one file or folder.
type LibraryEntry struct {
	Name  string `json:"name"`
	Dir   bool   `json:"dir,omitempty"`
	Size  int64  `json:"size"`
	MTime int64  `json:"mtime"` // Unix seconds
	// Kept is a file kept in the device's cache (library.open with keep): it opens without the share,
	// even while the share does not answer.
	Kept bool `json:"kept,omitempty"`
}

// LibraryList is library.list's answer: entries, sorted by name, and a cursor when there are more.
type LibraryList struct {
	Entries []LibraryEntry `json:"entries"`
	Cursor  string         `json:"cursor,omitempty"`
}

// LibraryOpenArgs is library.open's. Keep asks for the file to be kept in the device's cache, for a
// file read again and again (a game): the first open reads it whole from the share, which may take a
// while, and later opens of the same file, unchanged, read from the cache.
type LibraryOpenArgs struct {
	Use  string `json:"use"`
	Path string `json:"path"`
	Keep bool   `json:"keep,omitempty"`
}

// LibraryHandle is library.open's answer: a handle the data socket reads by, and the file's size.
type LibraryHandle struct {
	Handle uint32 `json:"handle"`
	Size   int64  `json:"size"`
	// Path is, for a file opened with keep and served from the cache, a read-only path to it that the
	// add-on's own user can open, with the file's own name and extension, for a program that opens
	// files by path (an emulator). It stays until the file leaves the cache, the owner chooses another
	// folder, or the add-on library.forgets it; "" when there is none.
	Path string `json:"path,omitempty"`
}

// LibraryCloseArgs is library.close's.
type LibraryCloseArgs struct {
	Handle uint32 `json:"handle"`
}

// The data socket's protocol. The add-on connects to LibrarySocketName (the daemon checks it is the
// add-on's uid, as on the JSON socket) and sends requests, each 20 bytes, big-endian:
//
//	tag    uint32  the add-on's, echoed in the answer, so reads may be answered out of order
//	handle uint32  from library.open
//	offset uint64
//	length uint32  at most MaxLibraryRead
//
// Each answer is a header of 12 bytes, then the bytes:
//
//	tag    uint32
//	status uint32  0 ok; LibraryReadEOF the read reached the end (the bytes are what there was);
//	               LibraryReadBadHandle; LibraryReadTooLong; LibraryReadFailed (the share failed)
//	length uint32  of the bytes that follow
//
// At most MaxLibraryInFlight requests may wait for their answers; a connection that sends more, or a
// malformed request, is closed.
const (
	LibraryRequestSize = 20
	LibraryAnswerSize  = 12

	LibraryReadOK        = 0
	LibraryReadEOF       = 1
	LibraryReadBadHandle = 2
	LibraryReadTooLong   = 3
	LibraryReadFailed    = 4
)

// Errors returned by LibraryData.ReadAt for failure statuses on the data socket.
var (
	ErrLibraryBadHandle = Errorf(CodeBadRequest, "the library handle is not open")
	ErrLibraryTooLong   = Errorf(CodeTooLarge, "a library read is at most %d bytes", MaxLibraryRead)
	ErrLibraryFailed    = Errorf(CodeUnavailable, "the library read failed")
)

// ValidLibraryPath reports whether p is a valid relative path inside an add-on's library folder:
// "" for the folder itself, otherwise "/"-separated, cleaned, with no leading "/", no "..", no
// backslash, no NUL or control characters, valid UTF-8, and at most MaxLibraryPath bytes.
func ValidLibraryPath(p string) error {
	if p == "" {
		return nil
	}
	switch {
	case len(p) > MaxLibraryPath:
		return Errorf(CodeBadRequest, "a library path is at most %d bytes", MaxLibraryPath)
	case !utf8.ValidString(p):
		return Errorf(CodeBadRequest, "a library path must be valid UTF-8")
	case strings.HasPrefix(p, "/"):
		return Errorf(CodeBadRequest, "a library path is relative, without a leading \"/\"")
	case strings.ContainsRune(p, '\\'):
		return Errorf(CodeBadRequest, "a library path uses \"/\" and may not hold a backslash")
	case strings.ContainsRune(p, ':'):
		// On an SMB share "name:stream" opens a file's hidden alternate stream, not a file.
		return Errorf(CodeBadRequest, "a library path may not hold a colon")
	case strings.ContainsFunc(p, unicode.IsControl):
		return Errorf(CodeBadRequest, "a library path may not hold NUL or control characters")
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return Errorf(CodeBadRequest, "the library path %q is not cleaned or tries to leave its folder", p)
		}
	}
	if path.Clean(p) != p {
		return Errorf(CodeBadRequest, "the library path %q is not cleaned", p)
	}
	return nil
}

// ValidLibraryUses checks the library uses an addon.json declares: at most MaxLibraryUses, each
// with a valid unique name, a non-empty description of at most MaxLabel characters with no control
// or hidden characters, and Write false (refused in library1).
func ValidLibraryUses(uses []LibraryUse) error {
	if len(uses) > MaxLibraryUses {
		return fmt.Errorf("it names %d library uses, more than %d", len(uses), MaxLibraryUses)
	}
	seen := map[string]bool{}
	for _, u := range uses {
		switch {
		case !ValidName(u.ID):
			return fmt.Errorf("the library use %q is not a name (lowercase letters, digits and underscores, starting with a letter)", u.ID)
		case seen[u.ID]:
			return fmt.Errorf("the library use %s is declared twice", u.ID)
		case strings.TrimSpace(u.For) == "":
			return fmt.Errorf("the library use %s says nothing about what it is for", u.ID)
		case !utf8.ValidString(u.For):
			return fmt.Errorf("the library use %s's description is not valid UTF-8", u.ID)
		case utf8.RuneCountInString(u.For) > MaxLabel:
			return fmt.Errorf("the library use %s's description is longer than %d characters", u.ID, MaxLabel)
		case HasHidden(u.For):
			return fmt.Errorf("the library use %s's description holds a control or hidden character", u.ID)
		case u.Write:
			return fmt.Errorf("the library use %s asks for write access, which %s does not allow", u.ID, LevelLibrary1)
		}
		seen[u.ID] = true
	}
	return nil
}

// LibraryStateOf is an event's LibraryStatus, when it is a library.state event.
func LibraryStateOf(e Event) (LibraryStatus, bool) {
	if e.Event != EventLibraryState {
		return LibraryStatus{}, false
	}
	var st LibraryStatus
	if err := json.Unmarshal(e.Data, &st); err != nil {
		return LibraryStatus{}, false
	}
	return st, true
}

// LibraryData is an add-on's connection to its library data socket (LibrarySocketName). It is safe
// for concurrent use from several goroutines, pipelining up to MaxLibraryInFlight reads at once by
// tag and matching out-of-order answers.
type LibraryData struct {
	conn net.Conn

	wmu   sync.Mutex
	slots chan struct{}

	mu      sync.Mutex
	next    uint32
	pending map[uint32]chan libraryAnswer
	err     error

	done chan struct{}
}

type libraryAnswer struct {
	status uint32
	data   []byte
}

// DialLibraryData connects to the library data socket at path, or beside TECHO5_ADDON_API
// (LibrarySocketName) when path is empty.
func DialLibraryData(ctx context.Context, path string) (*LibraryData, error) {
	if path == "" {
		if api := os.Getenv(EnvSocket); api != "" {
			path = filepath.Join(filepath.Dir(api), LibrarySocketName)
		}
	}
	if path == "" {
		return nil, fmt.Errorf("addonapi: %s is not set and no data socket path was given", EnvSocket)
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	ld := &LibraryData{
		conn:    conn,
		slots:   make(chan struct{}, MaxLibraryInFlight),
		pending: map[uint32]chan libraryAnswer{},
		done:    make(chan struct{}),
	}
	go ld.read()
	return ld, nil
}

// Close ends the data socket connection.
func (d *LibraryData) Close() error { return d.conn.Close() }

// Done is closed when the data socket connection has ended; Err then says why.
func (d *LibraryData) Done() <-chan struct{} { return d.done }

// Err is why the data socket connection ended, or nil while it is up.
func (d *LibraryData) Err() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.err
}

func (d *LibraryData) read() {
	var err error
	defer func() {
		if err == nil {
			err = ErrClosed
		}
		d.mu.Lock()
		d.err = err
		for tag, ch := range d.pending {
			close(ch)
			delete(d.pending, tag)
		}
		d.mu.Unlock()
		_ = d.conn.Close()
		close(d.done)
	}()
	var hdr [LibraryAnswerSize]byte
	for {
		if _, err = io.ReadFull(d.conn, hdr[:]); err != nil {
			return
		}
		tag := binary.BigEndian.Uint32(hdr[0:4])
		status := binary.BigEndian.Uint32(hdr[4:8])
		length := binary.BigEndian.Uint32(hdr[8:12])
		if length > MaxLibraryRead {
			err = ErrLibraryTooLong
			return
		}
		var data []byte
		if length > 0 {
			data = make([]byte, length)
			if _, err = io.ReadFull(d.conn, data); err != nil {
				return
			}
		}
		d.mu.Lock()
		ch, ok := d.pending[tag]
		delete(d.pending, tag)
		d.mu.Unlock()
		if ok {
			<-d.slots
			ch <- libraryAnswer{status: status, data: data}
		}
	}
}

func (d *LibraryData) readOne(ctx context.Context, handle uint32, off uint64, length uint32) (libraryAnswer, error) {
	select {
	case d.slots <- struct{}{}:
	case <-d.done:
		return libraryAnswer{}, ErrClosed
	case <-ctx.Done():
		return libraryAnswer{}, ctx.Err()
	}

	ch := make(chan libraryAnswer, 1)
	d.mu.Lock()
	if d.err != nil {
		d.mu.Unlock()
		<-d.slots
		return libraryAnswer{}, ErrClosed
	}
	for {
		d.next++
		if _, used := d.pending[d.next]; !used {
			break
		}
	}
	tag := d.next
	d.pending[tag] = ch
	d.mu.Unlock()

	var req [LibraryRequestSize]byte
	binary.BigEndian.PutUint32(req[0:4], tag)
	binary.BigEndian.PutUint32(req[4:8], handle)
	binary.BigEndian.PutUint64(req[8:16], off)
	binary.BigEndian.PutUint32(req[16:20], length)

	d.wmu.Lock()
	_ = d.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := d.conn.Write(req[:])
	d.wmu.Unlock()
	if err != nil {
		d.mu.Lock()
		_, stillPending := d.pending[tag]
		delete(d.pending, tag)
		d.mu.Unlock()
		if stillPending {
			<-d.slots
		}
		_ = d.conn.Close()
		return libraryAnswer{}, err
	}

	select {
	case ans, ok := <-ch:
		if !ok {
			return libraryAnswer{}, ErrClosed
		}
		return ans, nil
	case <-ctx.Done():
		// Keep the in-flight slot until read() consumes the server's answer for tag so the
		// connection never exceeds MaxLibraryInFlight on the wire.
		return libraryAnswer{}, ctx.Err()
	}
}

// ReadAt reads len(p) bytes from the open library handle starting at byte offset off. Reads larger
// than MaxLibraryRead are split into sequential requests. It returns io.EOF when the read reaches
// the end of the file, or ErrLibraryBadHandle, ErrLibraryTooLong or ErrLibraryFailed on those
// protocol statuses.
func (d *LibraryData) ReadAt(handle uint32, p []byte, off int64) (int, error) {
	return d.ReadAtContext(context.Background(), handle, p, off)
}

// ReadAtContext is ReadAt bound to ctx.
func (d *LibraryData) ReadAtContext(ctx context.Context, handle uint32, p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, Errorf(CodeBadRequest, "a library read offset cannot be negative")
	}
	if len(p) == 0 {
		if d.Err() != nil {
			return 0, ErrClosed
		}
		return 0, nil
	}
	total := 0
	for total < len(p) {
		want := min(len(p)-total, MaxLibraryRead)
		ans, err := d.readOne(ctx, handle, uint64(off)+uint64(total), uint32(want))
		if err != nil {
			return total, err
		}
		if len(ans.data) > want {
			return total, fmt.Errorf("addonapi: library read answered %d bytes for a %d-byte request", len(ans.data), want)
		}
		n := copy(p[total:], ans.data)
		total += n
		switch ans.status {
		case LibraryReadOK:
			if n == 0 {
				return total, io.ErrUnexpectedEOF
			}
		case LibraryReadEOF:
			return total, io.EOF
		case LibraryReadBadHandle:
			return total, ErrLibraryBadHandle
		case LibraryReadTooLong:
			return total, ErrLibraryTooLong
		case LibraryReadFailed:
			return total, ErrLibraryFailed
		default:
			return total, fmt.Errorf("addonapi: unknown library read status %d", ans.status)
		}
	}
	return total, nil
}
