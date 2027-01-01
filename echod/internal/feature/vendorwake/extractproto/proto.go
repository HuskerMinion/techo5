// Package extractproto defines the bounded wire protocol between echod (the
// privileged parent) and the confined vendorwake-exec extract child process.
//
// It uses the Go standard library only and separates the two channels onto
// distinct file descriptors:
//   - Range channel (bidirectional socketpair): parent -> child Init frame,
//     then child -> parent length-prefixed RangeReq frames and parent -> child
//     RangeResp frames (max 4 MiB per request, max 8 outstanding).
//   - Output stream (unidirectional pipe): child -> parent Header record,
//     Entry records (validated relative paths, mode 0644/0755 only, bounded
//     sizes and counts), and a mandatory terminating End record.
package extractproto

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/keywords"
)

const (
	// Range channel limits.
	MaxRangeRequestBytes       = 4 << 20    // 4 MiB per range request
	MaxOutstanding             = 8          // maximum concurrent in-flight range requests
	DefaultMaxTotalRequests    = 65536      // maximum total range requests per extraction job
	DefaultMaxTotalServedBytes = 1024 << 20 // 1 GiB total bytes served per extraction job
	MaxInitBytes               = 64 << 10
	MaxErrMsgBytes             = 1024

	// Output stream caps (re-enforced independently by the parent).
	MaxTotalBytes     = 80 << 20  // 80 MiB total across all staged files
	MaxBuildPropBytes = 256 << 10 // 256 KiB cap on build.prop
	MaxLibs           = 64        // maximum libraries under lib/
	MaxModelFiles     = 400       // maximum model files under local/models/keyword/*/<word>/
	MaxModelDepth     = 8         // maximum subdirectory depth under a word's folder
	MaxPathLen        = 256       // maximum path length in bytes
	MaxDirEntries     = 512       // maximum directory entries created on disk
	MaxLocales        = 256       // maximum locales in Header/Init/End

	// Output stream read timeouts enforced by ReceiveAndStage when the underlying
	// reader supports SetReadDeadline.
	StreamIdleTimeout       = 60 * time.Second
	StreamTrailingTimeout   = 10 * time.Second
	StreamKeepaliveInterval = 20 * time.Second
	MaxKeepalives           = 96

	// Output stream metadata frame caps.
	MaxHeaderMetaBytes = 64 << 10
	MaxEntryMetaBytes  = 1 << 10
	MaxEndMetaBytes    = 64 << 10

	// Allowed file modes on the wire.
	ModeFile fs.FileMode = 0o644
	ModeDir  fs.FileMode = 0o755

	// Range channel frame types (fd 3).
	frameInit      uint8 = 1
	frameRangeReq  uint8 = 2
	frameRangeResp uint8 = 3

	// Output stream record types (fd 4).
	recHeader    uint8 = 1
	recEntry     uint8 = 2
	recEnd       uint8 = 3
	recKeepalive uint8 = 4

	// Range response status codes.
	rangeStatusOK  uint8 = 0
	rangeStatusEOF uint8 = 1
	rangeStatusErr uint8 = 2

	// Fixed binary payload sizes on the range channel.
	frameHeaderSize   = 5  // 1-byte type + 4-byte big-endian payload length
	rangeReqSize      = 20 // 8-byte id + 8-byte off + 4-byte len
	rangeRespHeadSize = 14 // 8-byte id + 1-byte status + 1-byte errCode + 4-byte dataLen
)

var (
	// ErrProtocol reports a malformed, out-of-order, truncated, or cap-violating
	// frame received from the peer.
	ErrProtocol = errors.New("extractproto: protocol violation")
	// ErrLimit reports a stream or request exceeding hard protocol bounds.
	ErrLimit = errors.New("extractproto: limit exceeded")
)

// ErrKind classifies child extraction failures without trusting free-form text.
type ErrKind string

const (
	ErrKindOK          ErrKind = ""
	ErrKindWrongBoard  ErrKind = "wrong_board"
	ErrKindIncremental ErrKind = "incremental"
	ErrKindEncrypted   ErrKind = "encrypted"
	ErrKindNoEngine    ErrKind = "no_engine"
	ErrKindLimit       ErrKind = "limit"
	ErrKindFormat      ErrKind = "format"
	ErrKindUnsupported ErrKind = "unsupported"
	ErrKindNotFound    ErrKind = "not_found"
	ErrKindCanceled    ErrKind = "canceled"
	ErrKindTimeout     ErrKind = "timeout"
	ErrKindInternal    ErrKind = "internal"
)

func isValidErrKind(k ErrKind) bool {
	switch k {
	case ErrKindOK,
		ErrKindWrongBoard,
		ErrKindIncremental,
		ErrKindEncrypted,
		ErrKindNoEngine,
		ErrKindLimit,
		ErrKindFormat,
		ErrKindUnsupported,
		ErrKindNotFound,
		ErrKindCanceled,
		ErrKindTimeout,
		ErrKindInternal:
		return true
	default:
		return false
	}
}

// Compact numeric error codes used inside binary RangeResp frames.
const (
	rangeErrNone     uint8 = 0
	rangeErrCanceled uint8 = 1
	rangeErrTimeout  uint8 = 2
	rangeErrLimit    uint8 = 3
	rangeErrIO       uint8 = 4
)

// Init is the first frame sent by the parent on the range channel before the
// child enters its sandbox and begins parsing untrusted bytes.
type Init struct {
	FileSize         int64    `json:"file_size"`
	Board            string   `json:"board"`
	Locales          []string `json:"locales,omitempty"`
	Words            []string `json:"words,omitempty"`             // words besides Alexa to stage (keywords.Words)
	OtherModelWords  bool     `json:"other_model_words,omitempty"` // a file for another Echo model is taken for its words only
	RootDir          string   `json:"root_dir,omitempty"`
	UID              int      `json:"uid,omitempty"`
	GID              int      `json:"gid,omitempty"`
	ParentPID        int      `json:"parent_pid,omitempty"`
	MemoryLimitBytes int64    `json:"memory_limit_bytes,omitempty"`
	MaxRangeBytes    int      `json:"max_range_bytes,omitempty"`
	MaxOutstanding   int      `json:"max_outstanding,omitempty"`
	Trace            bool     `json:"trace,omitempty"`
}

// Validate checks that Init fields are well-formed.
func (m Init) Validate() error {
	if m.FileSize < 0 {
		return fmt.Errorf("%w: negative file size %d", ErrProtocol, m.FileSize)
	}
	if len(m.Board) > MaxPathLen || strings.ContainsRune(m.Board, 0) {
		return fmt.Errorf("%w: invalid board", ErrProtocol)
	}
	if len(m.Locales) > MaxLocales {
		return fmt.Errorf("%w: too many locales (%d)", ErrLimit, len(m.Locales))
	}
	for _, loc := range m.Locales {
		// The same rule as Header and End: one path segment, no separators or control characters.
		if !isSafePathSegment(loc) || len(loc) > 64 {
			return fmt.Errorf("%w: invalid locale %q", ErrProtocol, loc)
		}
	}
	if _, ok := keywords.Words(m.Words); !ok {
		return fmt.Errorf("%w: invalid words", ErrProtocol)
	}
	if len(m.RootDir) > MaxPathLen || strings.ContainsRune(m.RootDir, 0) {
		return fmt.Errorf("%w: invalid root_dir", ErrProtocol)
	}
	if m.MemoryLimitBytes < 0 {
		return fmt.Errorf("%w: negative memory limit", ErrProtocol)
	}
	if m.MaxRangeBytes < 0 || m.MaxRangeBytes > MaxRangeRequestBytes {
		return fmt.Errorf("%w: invalid max_range_bytes %d", ErrLimit, m.MaxRangeBytes)
	}
	if m.MaxOutstanding < 0 || m.MaxOutstanding > MaxOutstanding {
		return fmt.Errorf("%w: invalid max_outstanding %d", ErrLimit, m.MaxOutstanding)
	}
	return nil
}

// WriteInit sends an Init frame on w.
func WriteInit(w io.Writer, msg Init) error {
	if err := msg.Validate(); err != nil {
		return err
	}
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if len(data) > MaxInitBytes {
		return fmt.Errorf("%w: init frame size %d exceeds %d", ErrLimit, len(data), MaxInitBytes)
	}
	return writeFrame(w, frameInit, data)
}

// ReadInit reads and validates the initial Init frame from r.
func ReadInit(r io.Reader) (Init, error) {
	typ, payload, err := readFrame(r, MaxInitBytes)
	if err != nil {
		return Init{}, err
	}
	if typ != frameInit {
		return Init{}, fmt.Errorf("%w: expected init frame %d, got %d", ErrProtocol, frameInit, typ)
	}
	var msg Init
	if err := json.Unmarshal(payload, &msg); err != nil {
		return Init{}, fmt.Errorf("%w: decode init: %v", ErrProtocol, err)
	}
	if err := msg.Validate(); err != nil {
		return Init{}, err
	}
	return msg, nil
}

// Header is the first record on the child -> parent output stream once the
// uploaded image has been identified.
type Header struct {
	Kind        string `json:"kind"`
	Device      string `json:"device"`
	OTADevice   string `json:"ota_device,omitempty"`
	Build       string `json:"build"`
	DisplayID   string `json:"display_id,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	SystemRoot  bool   `json:"system_root,omitempty"`
	Incremental bool   `json:"incremental,omitempty"`

	// Optional declared staged counts. The parent never trusts these values and
	// always enforces caps on the actual entries streamed.
	Files      int      `json:"files,omitempty"`
	Libs       int      `json:"libs,omitempty"`
	ModelFiles int      `json:"model_files,omitempty"`
	Bytes      int64    `json:"bytes,omitempty"`
	Locales    []string `json:"locales,omitempty"`
}

func validateHeaderString(name, val string, maxLen int) error {
	if len(val) > maxLen || strings.ContainsRune(val, 0) {
		return fmt.Errorf("%w: invalid header field %s", ErrProtocol, name)
	}
	return nil
}

// Validate checks bounds on all Header fields.
func (h Header) Validate() error {
	if err := validateHeaderString("kind", h.Kind, 64); err != nil {
		return err
	}
	if err := validateHeaderString("device", h.Device, 128); err != nil {
		return err
	}
	if err := validateHeaderString("ota_device", h.OTADevice, 128); err != nil {
		return err
	}
	if err := validateHeaderString("build", h.Build, 128); err != nil {
		return err
	}
	if err := validateHeaderString("display_id", h.DisplayID, 256); err != nil {
		return err
	}
	if err := validateHeaderString("fingerprint", h.Fingerprint, 512); err != nil {
		return err
	}
	if h.Files < 0 || h.Libs < 0 || h.ModelFiles < 0 || h.Bytes < 0 {
		return fmt.Errorf("%w: negative header count", ErrProtocol)
	}
	if h.Libs > MaxLibs {
		return fmt.Errorf("%w: header libs %d exceeds %d", ErrLimit, h.Libs, MaxLibs)
	}
	if h.ModelFiles > MaxModelFiles {
		return fmt.Errorf("%w: header model files %d exceeds %d", ErrLimit, h.ModelFiles, MaxModelFiles)
	}
	if h.Bytes > MaxTotalBytes {
		return fmt.Errorf("%w: header bytes %d exceeds %d", ErrLimit, h.Bytes, MaxTotalBytes)
	}
	if len(h.Locales) > MaxLocales {
		return fmt.Errorf("%w: header locales %d exceeds %d", ErrLimit, len(h.Locales), MaxLocales)
	}
	for _, loc := range h.Locales {
		if !isSafePathSegment(loc) || len(loc) > 64 {
			return fmt.Errorf("%w: invalid header locale %q", ErrProtocol, loc)
		}
	}
	return nil
}

// EntryMeta is the metadata header for each directory or regular file on the
// output stream. Regular files are followed immediately by Size raw bytes.
type EntryMeta struct {
	Path string      `json:"path"`
	Mode fs.FileMode `json:"mode"`
	Size int64       `json:"size"`
}

// End is the mandatory terminating record on the child -> parent output stream.
type End struct {
	ErrKind    ErrKind        `json:"err_kind,omitempty"`
	ErrMsg     string         `json:"err_msg,omitempty"`
	GotBoard   string         `json:"got_board,omitempty"`
	WantBoard  string         `json:"want_board,omitempty"`
	Files      int            `json:"files,omitempty"`
	Libs       int            `json:"libs,omitempty"`
	ModelFiles int            `json:"model_files,omitempty"`
	Bytes      int64          `json:"bytes,omitempty"`
	Locales    []string       `json:"locales,omitempty"`
	Words      []string       `json:"words,omitempty"`      // words besides Alexa staged
	WordsOnly  bool           `json:"words_only,omitempty"` // the file is another model's: only words were staged
	Found      keywords.Found `json:"found,omitempty"`      // words besides Alexa the file holds, with their languages: what the owner may choose
}

// MaxFoundWords bounds each of End's word lists.
const MaxFoundWords = 64

// Validate checks bounds on all End fields.
func (e End) Validate() error {
	if !isValidErrKind(e.ErrKind) {
		return fmt.Errorf("%w: unknown error kind %q", ErrProtocol, e.ErrKind)
	}
	if len(e.ErrMsg) > MaxErrMsgBytes || strings.ContainsRune(e.ErrMsg, 0) {
		return fmt.Errorf("%w: invalid err_msg", ErrProtocol)
	}
	if len(e.GotBoard) > 128 || strings.ContainsRune(e.GotBoard, 0) {
		return fmt.Errorf("%w: invalid got_board", ErrProtocol)
	}
	if len(e.WantBoard) > 128 || strings.ContainsRune(e.WantBoard, 0) {
		return fmt.Errorf("%w: invalid want_board", ErrProtocol)
	}
	if e.Files < 0 || e.Libs < 0 || e.ModelFiles < 0 || e.Bytes < 0 {
		return fmt.Errorf("%w: negative end count", ErrProtocol)
	}
	if e.Libs > MaxLibs {
		return fmt.Errorf("%w: end libs %d exceeds %d", ErrLimit, e.Libs, MaxLibs)
	}
	if e.ModelFiles > MaxModelFiles {
		return fmt.Errorf("%w: end model files %d exceeds %d", ErrLimit, e.ModelFiles, MaxModelFiles)
	}
	if e.Bytes > MaxTotalBytes {
		return fmt.Errorf("%w: end bytes %d exceeds %d", ErrLimit, e.Bytes, MaxTotalBytes)
	}
	if len(e.Locales) > MaxLocales {
		return fmt.Errorf("%w: end locales %d exceeds %d", ErrLimit, len(e.Locales), MaxLocales)
	}
	for _, loc := range e.Locales {
		if !isSafePathSegment(loc) || len(loc) > 64 {
			return fmt.Errorf("%w: invalid end locale %q", ErrProtocol, loc)
		}
	}
	for w, locales := range e.Found {
		if len(locales) == 0 || len(locales) > keywords.MaxLocales {
			return fmt.Errorf("%w: end word %q in %d languages", ErrProtocol, w, len(locales))
		}
		for _, l := range locales {
			if !keywords.ValidLocale(l) {
				return fmt.Errorf("%w: invalid end word language %q", ErrProtocol, l)
			}
		}
	}
	for _, list := range [][]string{e.Words, e.Found.Words()} {
		if len(list) > MaxFoundWords {
			return fmt.Errorf("%w: end words %d exceed %d", ErrLimit, len(list), MaxFoundWords)
		}
		for _, w := range list {
			if !keywords.ValidWord(w) {
				return fmt.Errorf("%w: invalid end word %q", ErrProtocol, w)
			}
		}
	}
	return nil
}

// isModelFolder is whether a keyword folder under a locale may be staged: Alexa, or a word.
func isModelFolder(name string) bool { return name == keywords.Alexa || keywords.ValidWord(name) }

// EntryCategory classifies a validated staging entry path.
type EntryCategory int

const (
	CatDir EntryCategory = iota + 1
	CatBuildProp
	CatLinker
	CatLib
	CatModelFile
)

// ValidateEntryPath verifies that rel is a safe relative path within the
// allowed staging tree and enforces path length and directory depth caps.
func ValidateEntryPath(rel string, isDir bool) (EntryCategory, string, error) {
	if rel == "" {
		return 0, "", fmt.Errorf("%w: empty entry path", ErrProtocol)
	}
	if len(rel) > MaxPathLen {
		return 0, "", fmt.Errorf("%w: path length %d exceeds %d", ErrLimit, len(rel), MaxPathLen)
	}
	if strings.HasPrefix(rel, "/") || strings.HasSuffix(rel, "/") {
		return 0, "", fmt.Errorf("%w: non-relative or trailing-slash path %q", ErrProtocol, rel)
	}
	if !utf8.ValidString(rel) {
		return 0, "", fmt.Errorf("%w: non-UTF-8 path %q", ErrProtocol, rel)
	}
	for _, r := range rel {
		if r == '\\' || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return 0, "", fmt.Errorf("%w: forbidden character in path %q", ErrProtocol, rel)
		}
	}
	parts := strings.Split(rel, "/")
	for _, seg := range parts {
		if !isSafePathSegment(seg) {
			return 0, "", fmt.Errorf("%w: invalid path segment %q in %q", ErrProtocol, seg, rel)
		}
	}

	if isDir {
		if len(parts) == 1 && (parts[0] == "bin" || parts[0] == "lib" || parts[0] == "local") {
			return CatDir, "", nil
		}
		if len(parts) == 2 && parts[0] == "local" && parts[1] == "models" {
			return CatDir, "", nil
		}
		if len(parts) == 3 && parts[0] == "local" && parts[1] == "models" && parts[2] == "keyword" {
			return CatDir, "", nil
		}
		if len(parts) == 4 && parts[0] == "local" && parts[1] == "models" && parts[2] == "keyword" {
			return CatDir, parts[3], nil
		}
		if len(parts) >= 5 && parts[0] == "local" && parts[1] == "models" && parts[2] == "keyword" && isModelFolder(parts[4]) {
			subDepth := len(parts) - 5
			if subDepth > MaxModelDepth {
				return 0, "", fmt.Errorf("%w: model directory depth %d exceeds %d", ErrLimit, subDepth, MaxModelDepth)
			}
			return CatDir, parts[3], nil
		}
		return 0, "", fmt.Errorf("%w: disallowed directory path %q", ErrProtocol, rel)
	}

	// Regular files:
	if len(parts) == 1 && parts[0] == "build.prop" {
		return CatBuildProp, "", nil
	}
	if len(parts) == 2 && parts[0] == "bin" && parts[1] == "linker" {
		return CatLinker, "", nil
	}
	if len(parts) == 2 && parts[0] == "lib" {
		return CatLib, "", nil
	}
	if len(parts) >= 6 && parts[0] == "local" && parts[1] == "models" && parts[2] == "keyword" && isModelFolder(parts[4]) {
		subDepth := len(parts) - 6
		if subDepth > MaxModelDepth {
			return 0, "", fmt.Errorf("%w: model file directory depth %d exceeds %d", ErrLimit, subDepth, MaxModelDepth)
		}
		return CatModelFile, parts[3], nil
	}
	return 0, "", fmt.Errorf("%w: disallowed file path %q", ErrProtocol, rel)
}

func isSafePathSegment(seg string) bool {
	if seg == "" || seg == "." || seg == ".." || !utf8.ValidString(seg) {
		return false
	}
	for _, r := range seg {
		if r == '/' || r == '\\' || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return false
		}
	}
	return true
}

func writeFrameHeader(w io.Writer, typ uint8, length uint32) error {
	var hdr [frameHeaderSize]byte
	hdr[0] = typ
	binary.BigEndian.PutUint32(hdr[1:5], length)
	return writeFull(w, hdr[:])
}

func writeFrame(w io.Writer, typ uint8, payload []byte) error {
	if err := writeFrameHeader(w, typ, uint32(len(payload))); err != nil {
		return err
	}
	if len(payload) == 0 {
		return nil
	}
	return writeFull(w, payload)
}

func readFrameHeader(r io.Reader) (uint8, uint32, error) {
	var hdr [frameHeaderSize]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, 0, err
	}
	return hdr[0], binary.BigEndian.Uint32(hdr[1:5]), nil
}

func readFrame(r io.Reader, maxLen uint32) (uint8, []byte, error) {
	typ, length, err := readFrameHeader(r)
	if err != nil {
		return 0, nil, err
	}
	if length > maxLen {
		return 0, nil, fmt.Errorf("%w: frame length %d exceeds %d", ErrLimit, length, maxLen)
	}
	payload := make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(r, payload); err != nil {
			return 0, nil, fmt.Errorf("%w: truncated frame payload: %v", ErrProtocol, err)
		}
	}
	return typ, payload, nil
}

func writeFull(w io.Writer, buf []byte) error {
	for len(buf) > 0 {
		n, err := w.Write(buf)
		if err != nil {
			return err
		}
		if n <= 0 {
			return io.ErrShortWrite
		}
		buf = buf[n:]
	}
	return nil
}
