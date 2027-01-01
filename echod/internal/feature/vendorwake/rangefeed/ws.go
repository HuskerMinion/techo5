package rangefeed

import (
	"context"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gorilla/websocket"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/keywords"
)

const (
	// FrameHeaderSize is the 8-byte big-endian request ID prefix on browser->device binary frames.
	FrameHeaderSize = 8
	// MaxWSFrame is the largest accepted WebSocket message from the browser (4 MiB + 8 bytes).
	MaxWSFrame int64 = DefaultMaxCoalesce + FrameHeaderSize

	// maxControlFrame caps JSON text frames from the browser (hello and cancel).
	maxControlFrame int64 = 16 << 10
	// maxFileNameLen caps the declared filename length in Hello.
	maxFileNameLen = 1024
	// maxPendingReqs bounds simultaneously in-flight and recently canceled request IDs.
	maxPendingReqs = 64

	defaultWriteWait = 10 * time.Second
	defaultHelloWait = 10 * time.Second
	defaultCloseWait = 2 * time.Second
)

// Hello is the browser's first text frame after WebSocket upgrade. It authenticates
// the session and declares the size and display name of the selected file.
type Hello struct {
	Op    string `json:"op,omitempty"`
	Token string `json:"token"`
	Size  int64  `json:"size"`
	Name  string `json:"name,omitempty"`
	// Words is the words besides Alexa the owner ticked to copy (folder names such as COMPUTER).
	Words []string `json:"words,omitempty"`
}

// Progress is sent from the device to the browser as {"op":"progress",...}.
type Progress struct {
	Stage   string `json:"stage,omitempty"`
	Message string `json:"message,omitempty"`
	Read    int64  `json:"read,omitempty"`
	Total   int64  `json:"total,omitempty"`
	Pass    int    `json:"pass,omitempty"`
	Passes  int    `json:"passes,omitempty"`
}

// Done is sent from the device to the browser as {"op":"done",...} when a job succeeds.
type Done struct {
	Device       string   `json:"device,omitempty"`
	Build        string   `json:"build,omitempty"`
	PryonSHA256  string   `json:"pryon_sha256,omitempty"`
	LinkerSHA256 string   `json:"linker_sha256,omitempty"`
	UnseenBuild  bool     `json:"unseen_build,omitempty"`
	Locales      []string `json:"locales,omitempty"`
	Message      string   `json:"message,omitempty"`
	// Words is the words the file holds besides Alexa, for the owner to tick: each one's folder name,
	// how it is shown, and whether this device already holds it.
	Words []DoneWord `json:"words,omitempty"`
}

// DoneWord is one word a file holds, as Done offers it.
type DoneWord struct {
	Word  string `json:"word"`
	Label string `json:"label"`
	Held  bool   `json:"held,omitempty"`
	// Locales is the languages the file has it in, the one it is copied in first.
	Locales []string `json:"locales,omitempty"`
}

// ErrorMsg is sent from the device to the browser as {"op":"error",...} when a job fails.
type ErrorMsg struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

type readReqMsg struct {
	Op  string `json:"op"`
	ID  uint64 `json:"id"`
	Off int64  `json:"off"`
	Len int64  `json:"len"`
}

type progressWireMsg struct {
	Op string `json:"op"`
	Progress
}

type doneWireMsg struct {
	Op string `json:"op"`
	Done
}

type errorWireMsg struct {
	Op string `json:"op"`
	ErrorMsg
}

type clientControl struct {
	Op string `json:"op"`
}

// CheckOrigin enforces that the WebSocket upgrade request carries exactly one Origin
// header whose scheme and host:port match the request's own Host and transport security.
// Missing, multiple, or malformed Origin headers are rejected.
func CheckOrigin(r *http.Request) bool {
	if r == nil || r.Host == "" {
		return false
	}
	origins := r.Header.Values("Origin")
	if len(origins) != 1 || origins[0] == "" {
		return false
	}
	u, err := url.Parse(origins[0])
	if err != nil {
		return false
	}
	if u.User != nil || u.Path != "" || u.RawPath != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}

	originScheme := strings.ToLower(u.Scheme)
	reqScheme := "http"
	if r.TLS != nil {
		reqScheme = "https"
	}
	if originScheme != reqScheme {
		return false
	}

	originHost, originPort, ok := splitHostPortDefault(u.Host, originScheme)
	if !ok {
		return false
	}
	reqHost, reqPort, ok := splitHostPortDefault(r.Host, reqScheme)
	if !ok {
		return false
	}
	return originHost == reqHost && originPort == reqPort
}

func splitHostPortDefault(hostport, scheme string) (host, port string, ok bool) {
	if hostport == "" {
		return "", "", false
	}
	for i := 0; i < len(hostport); i++ {
		c := hostport[i]
		if c <= 0x20 || c >= 0x7f || c == '/' || c == '\\' || c == '?' || c == '#' || c == '@' {
			return "", "", false
		}
	}

	defaultPort := "80"
	if scheme == "https" {
		defaultPort = "443"
	}

	if strings.HasPrefix(hostport, "[") {
		if strings.HasSuffix(hostport, "]") {
			host = hostport[1 : len(hostport)-1]
			port = defaultPort
		} else {
			var err error
			host, port, err = net.SplitHostPort(hostport)
			if err != nil {
				return "", "", false
			}
		}
		if strings.ContainsAny(host, "[]") {
			return "", "", false
		}
	} else if strings.Contains(hostport, ":") {
		var err error
		host, port, err = net.SplitHostPort(hostport)
		if err != nil {
			return "", "", false
		}
	} else {
		host = hostport
		port = defaultPort
	}

	if host == "" || !validPort(port) {
		return "", "", false
	}
	return strings.ToLower(host), port, true
}

func validPort(s string) bool {
	if s == "" || len(s) > 5 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	p, err := strconv.Atoi(s)
	return err == nil && p >= 1 && p <= 65535
}

// NewUpgrader returns a gorilla/websocket Upgrader configured with CheckOrigin
// and bounded read/write buffers for the range channel.
func NewUpgrader() websocket.Upgrader {
	return websocket.Upgrader{
		ReadBufferSize:  64 << 10,
		WriteBufferSize: 16 << 10,
		CheckOrigin:     CheckOrigin,
	}
}

type pendingReq struct {
	wantLen int64
	ch      chan reqResult
}

type reqResult struct {
	data []byte
	err  error
}

// WSTransport implements Transport over a gorilla/websocket connection.
// A single background goroutine reads incoming frames while Request, SendProgress,
// SendDone, and SendError serialize outgoing frames. Call Close to release resources.
type WSTransport struct {
	conn      *websocket.Conn
	writeWait time.Duration
	onAbort   func()

	writeMu sync.Mutex

	mu        sync.Mutex
	nextID    uint64
	pending   map[uint64]*pendingReq
	canceled  map[uint64]int64
	closed    bool
	closeErr  error
	closeOnce sync.Once
	readDone  chan struct{}
}

// NewWSTransport wraps an already-authenticated websocket.Conn in a WSTransport
// and starts its reader loop with the 4 MiB + 8 frame limit.
func NewWSTransport(conn *websocket.Conn) *WSTransport {
	return newWSTransport(conn, defaultWriteWait, nil)
}

func newWSTransport(conn *websocket.Conn, writeWait time.Duration, onAbort func()) *WSTransport {
	if writeWait <= 0 {
		writeWait = defaultWriteWait
	}
	t := &WSTransport{
		conn:      conn,
		writeWait: writeWait,
		onAbort:   onAbort,
		pending:   make(map[uint64]*pendingReq),
		canceled:  make(map[uint64]int64),
		readDone:  make(chan struct{}),
	}
	if conn == nil {
		t.closed = true
		t.closeErr = fmt.Errorf("%w: nil websocket connection", ErrFormat)
		close(t.readDone)
		return t
	}
	conn.SetReadLimit(MaxWSFrame)
	_ = conn.SetReadDeadline(time.Time{})
	go t.readLoop()
	return t
}

// Request sends {"op":"read","id":N,"off":off,"len":n} and awaits the matching
// binary reply frame [8-byte big-endian id][bytes].
func (t *WSTransport) Request(ctx context.Context, off, n int64) ([]byte, error) {
	if t == nil {
		return nil, fmt.Errorf("%w: nil transport", ErrFormat)
	}
	if off < 0 || n < 0 {
		return nil, fmt.Errorf("%w: negative range (%d, %d)", ErrFormat, off, n)
	}
	if n > DefaultMaxCoalesce {
		return nil, fmt.Errorf("%w: request length %d exceeds %d-byte limit", ErrLimit, n, DefaultMaxCoalesce)
	}
	if off > math.MaxInt64-n {
		return nil, fmt.Errorf("%w: range overflow (%d + %d)", ErrFormat, off, n)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	t.mu.Lock()
	if t.closed {
		err := t.closeErrLocked()
		t.mu.Unlock()
		return nil, err
	}
	if n == 0 {
		t.mu.Unlock()
		return []byte{}, nil
	}
	if len(t.pending)+len(t.canceled) >= maxPendingReqs {
		t.mu.Unlock()
		return nil, fmt.Errorf("%w: too many in-flight requests (%d)", ErrLimit, maxPendingReqs)
	}
	t.nextID++
	id := t.nextID
	pr := &pendingReq{
		wantLen: n,
		ch:      make(chan reqResult, 1),
	}
	t.pending[id] = pr
	t.mu.Unlock()

	if err := t.writeJSONCtx(ctx, readReqMsg{Op: "read", ID: id, Off: off, Len: n}); err != nil {
		t.mu.Lock()
		delete(t.pending, id)
		if t.closed {
			closeErr := t.closeErrLocked()
			t.mu.Unlock()
			return nil, closeErr
		}
		t.mu.Unlock()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		writeErr := fmt.Errorf("%w: write read request: %v", ErrClosed, err)
		t.fail(writeErr)
		return nil, writeErr
	}

	select {
	case res := <-pr.ch:
		return res.data, res.err
	case <-ctx.Done():
		t.mu.Lock()
		_, stillPending := t.pending[id]
		if stillPending {
			delete(t.pending, id)
			if !t.closed {
				t.canceled[id] = n
			}
		}
		if t.closed && t.closeErr != nil && !errors.Is(t.closeErr, ErrClosed) {
			err := t.closeErr
			t.mu.Unlock()
			return nil, err
		}
		t.mu.Unlock()
		if !stillPending {
			select {
			case res := <-pr.ch:
				if res.err != nil {
					return nil, res.err
				}
			default:
			}
		}
		return nil, ctx.Err()
	}
}

// SendProgress writes a {"op":"progress",...} text frame to the browser.
func (t *WSTransport) SendProgress(p Progress) error {
	if t == nil || t.conn == nil {
		return ErrClosed
	}
	return t.writeJSONCtx(context.Background(), progressWireMsg{Op: "progress", Progress: p})
}

// SendDone writes a {"op":"done",...} text frame to the browser.
func (t *WSTransport) SendDone(d Done) error {
	if t == nil || t.conn == nil {
		return ErrClosed
	}
	return t.writeJSONCtx(context.Background(), doneWireMsg{Op: "done", Done: d})
}

// SendError writes a {"op":"error",...} text frame to the browser.
func (t *WSTransport) SendError(m ErrorMsg) error {
	if t == nil || t.conn == nil {
		return ErrClosed
	}
	return t.writeJSONCtx(context.Background(), errorWireMsg{Op: "error", ErrorMsg: m})
}

// Close closes the underlying WebSocket connection, unblocks any pending requests,
// and waits for the reader goroutine to exit.
func (t *WSTransport) Close() error {
	if t == nil {
		return nil
	}
	var err error
	t.closeOnce.Do(func() {
		t.fail(ErrClosed)
		if t.conn != nil {
			err = t.conn.Close()
		}
		if t.readDone != nil {
			<-t.readDone
		}
	})
	return err
}

func (t *WSTransport) closeErrLocked() error {
	if t.closeErr != nil {
		return t.closeErr
	}
	return ErrClosed
}

func (t *WSTransport) writeJSONCtx(ctx context.Context, v any) error {
	deadline := time.Now().Add(t.writeWait)
	if ctx != nil {
		if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
			deadline = d
		}
	}
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	if err := t.conn.SetWriteDeadline(deadline); err != nil {
		return err
	}
	return t.conn.WriteJSON(v)
}

func (t *WSTransport) writeClose(code int, reason string) {
	if t == nil || t.conn == nil {
		return
	}
	msg := websocket.FormatCloseMessage(code, truncateUTF8(reason, 123))
	t.writeMu.Lock()
	_ = t.conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(defaultCloseWait))
	t.writeMu.Unlock()
}

func (t *WSTransport) fail(err error) {
	if err == nil {
		err = ErrClosed
	}
	var onAbort func()
	t.mu.Lock()
	if !t.closed {
		t.closed = true
		t.closeErr = err
		for id, pr := range t.pending {
			pr.ch <- reqResult{err: err}
			delete(t.pending, id)
		}
		clear(t.canceled)
		onAbort = t.onAbort
	}
	t.mu.Unlock()

	if onAbort != nil {
		onAbort()
	}
}

func (t *WSTransport) readLoop() {
	defer close(t.readDone)
	for {
		msgType, payload, err := t.conn.ReadMessage()
		if err != nil {
			if errors.Is(err, websocket.ErrReadLimit) {
				t.fail(fmt.Errorf("%w: %w: frame exceeds %d-byte limit", ErrFormat, ErrLimit, MaxWSFrame))
				return
			}
			t.mu.Lock()
			alreadyClosed := t.closed
			t.mu.Unlock()
			if alreadyClosed {
				return
			}
			t.fail(fmt.Errorf("%w: %v", ErrClosed, err))
			return
		}

		switch msgType {
		case websocket.BinaryMessage:
			if err := t.handleBinary(payload); err != nil {
				t.fail(err)
				return
			}
		case websocket.TextMessage:
			if err := t.handleText(payload); err != nil {
				t.fail(err)
				return
			}
		default:
			t.fail(fmt.Errorf("%w: unexpected websocket message type %d", ErrFormat, msgType))
			return
		}
	}
}

func (t *WSTransport) handleBinary(payload []byte) error {
	if len(payload) < FrameHeaderSize {
		return fmt.Errorf("%w: binary frame too short (%d bytes)", ErrFormat, len(payload))
	}
	id := binary.BigEndian.Uint64(payload[:FrameHeaderSize])
	data := payload[FrameHeaderSize:]

	t.mu.Lock()
	if pr, ok := t.pending[id]; ok {
		delete(t.pending, id)
		if int64(len(data)) > pr.wantLen {
			err := fmt.Errorf("%w: reply for id %d has %d bytes, want at most %d", ErrFormat, id, len(data), pr.wantLen)
			pr.ch <- reqResult{err: err}
			t.mu.Unlock()
			return err
		}
		pr.ch <- reqResult{data: data}
		t.mu.Unlock()
		return nil
	}
	if wantLen, ok := t.canceled[id]; ok {
		delete(t.canceled, id)
		t.mu.Unlock()
		if int64(len(data)) > wantLen {
			return fmt.Errorf("%w: late reply for id %d has %d bytes, want at most %d", ErrFormat, id, len(data), wantLen)
		}
		return nil
	}
	t.mu.Unlock()
	return fmt.Errorf("%w: unexpected binary reply id %d", ErrFormat, id)
}

func (t *WSTransport) handleText(payload []byte) error {
	if int64(len(payload)) > maxControlFrame {
		return fmt.Errorf("%w: %w: control frame exceeds %d-byte limit", ErrFormat, ErrLimit, maxControlFrame)
	}
	var ctrl clientControl
	if err := json.Unmarshal(payload, &ctrl); err != nil {
		return fmt.Errorf("%w: invalid control frame: %v", ErrFormat, err)
	}
	switch ctrl.Op {
	case "cancel":
		return context.Canceled
	default:
		return fmt.Errorf("%w: unexpected client op %q", ErrFormat, ctrl.Op)
	}
}

// ServeOptions configures ServeConn.
type ServeOptions struct {
	// ExpectedToken is the signed-in setup session token required in the browser's
	// first WebSocket message. An empty ExpectedToken is always rejected with ErrAuth.
	ExpectedToken string
	// JobTimeout bounds the entire job from Hello through completion. Zero uses
	// DefaultJobTimeout (20 minutes).
	JobTimeout time.Duration
	// JobMaxTimeout, when longer than JobTimeout, lets a job still reading the file go on past
	// JobTimeout while each JobProgressWindow brings more bytes, up to JobMaxTimeout (jobctx.go).
	// Zero keeps the job to JobTimeout.
	JobMaxTimeout time.Duration
	// JobProgressWindow is how long a job past JobTimeout may go without reading the file. Zero uses
	// DefaultJobProgressWindow.
	JobProgressWindow time.Duration
	// HelloTimeout bounds waiting for the browser's initial Hello message. Zero uses 10 s.
	HelloTimeout time.Duration
	// WriteTimeout bounds each outgoing WebSocket write. Zero uses 10 s.
	WriteTimeout time.Duration
	// Source configures the range Source created for the job.
	Source Options
	// FormatError, if non-nil, formats a job error into the ErrorMsg sent to the browser.
	// If nil or if it returns an empty Message, a safe default message is used.
	FormatError func(error) ErrorMsg
}

// Job holds the authenticated file metadata, range-backed Source, and progress
// channel passed to a ServeConn JobFunc.
type Job struct {
	Name   string
	Size   int64
	Words  []string // the words besides Alexa the owner ticked to copy, checked by readHello
	Source *Source

	tr *WSTransport
}

// Progress sends a {"op":"progress",...} message to the browser.
func (j *Job) Progress(p Progress) error {
	if j == nil || j.tr == nil {
		return ErrClosed
	}
	return j.tr.SendProgress(p)
}

// JobFunc runs the extraction/staging work over a range-fed Job.
type JobFunc func(ctx context.Context, job *Job) (Done, error)

// ServeConn authenticates the browser's first WebSocket message against opts.ExpectedToken
// in constant time, constructs a bounded Source over WSTransport, runs fn under a
// job timeout context, and sends the terminal {"op":"done",...} or {"op":"error",...}
// frame before closing conn. ServeConn always closes conn before returning.
func ServeConn(ctx context.Context, conn *websocket.Conn, opts ServeOptions, fn JobFunc) error {
	if conn == nil {
		return fmt.Errorf("%w: nil websocket connection", ErrFormat)
	}
	defer conn.Close()

	if fn == nil {
		writeRawClose(conn, websocket.CloseInternalServerErr, "internal error")
		return fmt.Errorf("%w: nil job handler", ErrFormat)
	}
	if opts.ExpectedToken == "" {
		writeRawClose(conn, websocket.CloseInternalServerErr, "session unavailable")
		return fmt.Errorf("%w: empty expected token", ErrAuth)
	}
	if opts.JobTimeout < 0 || opts.JobMaxTimeout < 0 || opts.JobProgressWindow < 0 || opts.HelloTimeout < 0 || opts.WriteTimeout < 0 {
		writeRawClose(conn, websocket.CloseInternalServerErr, "invalid configuration")
		return fmt.Errorf("%w: negative serve timeout", ErrLimit)
	}

	jobTimeout := opts.JobTimeout
	if jobTimeout == 0 {
		jobTimeout = DefaultJobTimeout
	}
	helloTimeout := opts.HelloTimeout
	if helloTimeout == 0 {
		helloTimeout = defaultHelloWait
	}
	writeTimeout := opts.WriteTimeout
	if writeTimeout == 0 {
		writeTimeout = defaultWriteWait
	}

	if ctx == nil {
		ctx = context.Background()
	}
	window := opts.JobProgressWindow
	if window == 0 {
		window = DefaultJobProgressWindow
	}
	// The job's clock starts before the hello, so before there is a Source: until one is stored the
	// count is 0 (Fetched of a nil Source), and the waiting for the hello counts as not reading.
	var source atomic.Pointer[Source]
	jobCtx, jobCancel := newJobContext(ctx, jobTimeout, opts.JobMaxTimeout, window, func() int64 {
		return source.Load().Fetched()
	})
	defer jobCancel()

	hello, err := readHello(jobCtx, conn, opts.ExpectedToken, helloTimeout)
	if err != nil {
		if !errors.Is(err, ErrClosed) {
			sendRawError(conn, writeTimeout, formatError(opts.FormatError, err))
			code, reason := closeCodeForError(err)
			writeRawClose(conn, code, reason)
		}
		return err
	}

	tr := newWSTransport(conn, writeTimeout, jobCancel)
	defer tr.Close()

	src, err := NewSource(jobCtx, tr, hello.Size, opts.Source)
	if err != nil {
		_ = tr.SendError(formatError(opts.FormatError, err))
		code, reason := closeCodeForError(err)
		tr.writeClose(code, reason)
		return err
	}

	source.Store(src)

	job := &Job{
		Name:   hello.Name,
		Size:   hello.Size,
		Words:  hello.Words,
		Source: src,
		tr:     tr,
	}

	done, err := fn(jobCtx, job)
	if err != nil {
		if !errors.Is(err, ErrClosed) {
			_ = tr.SendError(formatError(opts.FormatError, err))
			code, reason := closeCodeForError(err)
			tr.writeClose(code, reason)
		}
		return err
	}

	if err := tr.SendDone(done); err != nil {
		return fmt.Errorf("%w: send done: %v", ErrClosed, err)
	}
	tr.writeClose(websocket.CloseNormalClosure, "done")
	return nil
}

func readHello(ctx context.Context, conn *websocket.Conn, expectedToken string, timeout time.Duration) (Hello, error) {
	if err := ctx.Err(); err != nil {
		return Hello{}, err
	}

	deadline := time.Now().Add(timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}

	conn.SetReadLimit(maxControlFrame)
	if err := conn.SetReadDeadline(deadline); err != nil {
		return Hello{}, fmt.Errorf("%w: set hello deadline: %v", ErrClosed, err)
	}

	stopCancel := context.AfterFunc(ctx, func() {
		_ = conn.SetReadDeadline(time.Now())
	})
	msgType, raw, err := conn.ReadMessage()
	stopped := stopCancel()

	if !stopped || ctx.Err() != nil {
		return Hello{}, ctx.Err()
	}
	if err != nil {
		if errors.Is(err, websocket.ErrReadLimit) {
			return Hello{}, fmt.Errorf("%w: %w: hello exceeds %d-byte limit", ErrFormat, ErrLimit, maxControlFrame)
		}
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return Hello{}, fmt.Errorf("%w: hello timed out", ErrTimeout)
		}
		return Hello{}, fmt.Errorf("%w: read hello: %v", ErrClosed, err)
	}
	if msgType != websocket.TextMessage {
		return Hello{}, fmt.Errorf("%w: hello must be a text frame", ErrFormat)
	}

	var h Hello
	if err := json.Unmarshal(raw, &h); err != nil {
		return Hello{}, fmt.Errorf("%w: invalid hello JSON: %v", ErrFormat, err)
	}
	if !sameToken(h.Token, expectedToken) {
		return Hello{}, ErrAuth
	}
	if h.Op != "" && h.Op != "hello" {
		return Hello{}, fmt.Errorf("%w: unexpected hello op %q", ErrFormat, h.Op)
	}
	if h.Size < 0 {
		return Hello{}, fmt.Errorf("%w: negative file size %d", ErrFormat, h.Size)
	}
	if h.Size > MaxFileSize {
		return Hello{}, fmt.Errorf("%w: file size %d exceeds %d-byte limit", ErrLimit, h.Size, MaxFileSize)
	}
	if err := validateFileName(h.Name); err != nil {
		return Hello{}, err
	}
	if _, ok := keywords.Words(h.Words); !ok {
		return Hello{}, fmt.Errorf("%w: invalid words", ErrFormat)
	}
	return h, nil
}

func sameToken(got, want string) bool {
	if want == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func validateFileName(name string) error {
	if len(name) > maxFileNameLen {
		return fmt.Errorf("%w: file name exceeds %d-byte limit", ErrLimit, maxFileNameLen)
	}
	if !utf8.ValidString(name) {
		return fmt.Errorf("%w: file name is not valid UTF-8", ErrFormat)
	}
	for _, r := range name {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return fmt.Errorf("%w: file name contains control or format character", ErrFormat)
		}
	}
	return nil
}

func sendRawError(conn *websocket.Conn, writeWait time.Duration, msg ErrorMsg) {
	_ = conn.SetWriteDeadline(time.Now().Add(writeWait))
	_ = conn.WriteJSON(errorWireMsg{Op: "error", ErrorMsg: msg})
}

func writeRawClose(conn *websocket.Conn, code int, reason string) {
	msg := websocket.FormatCloseMessage(code, truncateUTF8(reason, 123))
	_ = conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(defaultCloseWait))
}

func formatError(fn func(error) ErrorMsg, err error) ErrorMsg {
	if fn != nil {
		if m := fn(err); m.Message != "" {
			return m
		}
	}
	return defaultErrorMsg(err)
}

func defaultErrorMsg(err error) ErrorMsg {
	switch {
	case errors.Is(err, ErrAuth):
		return ErrorMsg{Code: "auth", Message: "invalid session token"}
	case errors.Is(err, ErrLimit):
		return ErrorMsg{Code: "limit", Message: "file or transfer limit exceeded"}
	case errors.Is(err, ErrFormat):
		return ErrorMsg{Code: "format", Message: "invalid message or file format"}
	case errors.Is(err, ErrUnsupported):
		return ErrorMsg{Code: "unsupported", Message: "unsupported file or image"}
	case errors.Is(err, ErrNotFound):
		return ErrorMsg{Code: "not_found", Message: "required files not found"}
	case errors.Is(err, ErrTimeout):
		return ErrorMsg{Code: "timeout", Message: "timed out waiting for browser"}
	case errors.Is(err, context.DeadlineExceeded):
		return ErrorMsg{Code: "timeout", Message: "job timed out"}
	case errors.Is(err, context.Canceled):
		return ErrorMsg{Code: "canceled", Message: "canceled"}
	case errors.Is(err, ErrClosed):
		return ErrorMsg{Code: "closed", Message: "connection closed"}
	default:
		return ErrorMsg{Code: "error", Message: "processing failed"}
	}
}

func closeCodeForError(err error) (int, string) {
	switch {
	case errors.Is(err, ErrAuth):
		return websocket.ClosePolicyViolation, "invalid session token"
	case errors.Is(err, ErrLimit):
		return websocket.CloseMessageTooBig, "limit exceeded"
	case errors.Is(err, ErrFormat):
		return websocket.CloseProtocolError, "protocol error"
	case errors.Is(err, ErrUnsupported):
		return websocket.CloseUnsupportedData, "unsupported"
	case errors.Is(err, ErrNotFound):
		return websocket.CloseNormalClosure, "not found"
	case errors.Is(err, ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		return websocket.CloseGoingAway, "timed out"
	case errors.Is(err, context.Canceled):
		return websocket.CloseNormalClosure, "canceled"
	case errors.Is(err, ErrClosed):
		return websocket.CloseGoingAway, "closed"
	default:
		return websocket.CloseInternalServerErr, "failed"
	}
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
