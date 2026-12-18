// Package sandbox implements the minimal, zero-echod-dependency runtime for
// spawning and sandboxing the 32-bit ARM bionic pryon_stream wake-word helper.
//
// This package imports ONLY the Go standard library and golang.org/x/sys/unix.
// cmd/vendorwake-exec adds only this package and vendorwake, elfread, extract
// and extractproto; of those, extract alone brings in modules from outside
// (brotli, xz, zstd and protowire, for reading Fire OS update files). So
// vendorwake-exec never pulls in echod's component, hardware, feature, config
// or layout packages, nor triggers their init() functions. imports_test.go
// enforces this per package.
package sandbox

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	// DirName is the subdirectory under Store that holds the adopted mini root.
	DirName = "vendor-wake"

	// DefaultUID and DefaultGID are the dedicated unprivileged numeric IDs the
	// sandboxed pryon_stream helper runs under.
	DefaultUID = 1990
	DefaultGID = 1990

	// ExtractUID and ExtractGID are the dedicated unprivileged numeric IDs the
	// sandboxed vendorwake-exec extract parser runs under (distinct from the
	// bionic helper's 1990 within the reserved 1990-1999 range).
	ExtractUID = 1991
	ExtractGID = 1991

	// ReservedUIDMin and ReservedUIDMax bound the dedicated unprivileged UID/GID
	// range reserved for sandboxed vendor-wake helpers. Zero (root) and any ID
	// outside this range are rejected.
	ReservedUIDMin = 1990
	ReservedUIDMax = 1999

	// DefaultHelperPath is where TECHO5 Linux images install the bionic helper.
	DefaultHelperPath = "/usr/local/lib/techo5/pryon_stream"

	// DefaultExecPath is where TECHO5 Linux images install the tiny standalone
	// sandbox launcher binary, beside pryon_stream.
	DefaultExecPath = "/usr/local/lib/techo5/vendorwake-exec"

	// DefaultRootDir is the fixed mount point where the child mounts its private
	// tmpfs root inside its mount namespace.
	DefaultRootDir = "/run/techo5/vw-root"

	// DefaultExtractRootDir is the empty 0555 directory into which the parser
	// child chroots before parsing untrusted upload bytes.
	DefaultExtractRootDir = "/run/techo5/vw-extract-root"

	// ExtractRangeFD and ExtractOutFD are the two protocol file descriptors
	// inherited by vendorwake-exec extract (ExtraFiles[0] and ExtraFiles[1]).
	ExtractRangeFD = 3
	ExtractOutFD   = 4

	// ExtractNofileLimit caps open file descriptors in the confined parser child.
	ExtractNofileLimit uint64 = 8

	// ExtractMemoryLimitBytes is the parser child's memory cap when the job does
	// not pass its own (the upload passes its budget's ChildMemoryBytes: 192 MiB
	// under 1 GiB of RAM, else this 512 MiB). What enforces it depends on the
	// kernel: where a memory cgroup is mounted, the cgroup's limit caps the
	// memory the child really uses. Where none is, nothing in the kernel caps
	// memory in use: RLIMIT_AS caps address space (ExtractAddressSpaceFactor
	// times this), and the cap on memory in use is kept by echod watching the
	// child's resident size while it runs (upload/memwatch.go). Inside the child,
	// Go is given 3/4 of the cap as a soft limit (debug.SetMemoryLimit), which
	// makes it collect harder before then but does not stop it going over.
	ExtractMemoryLimitBytes uint64 = 512 * 1024 * 1024

	// ExtractAddressSpaceFactor is how much more address space than the memory
	// cap the child gets in RLIMIT_AS where no memory cgroup is mounted: a 32-bit
	// Go program reserves far more address space than it touches (heap arenas,
	// stacks, the readahead cache's mappings). On the Echo Show 5 1st gen's 4.9
	// kernel, with no memory cgroup and under 1 GiB of RAM (the upload's small
	// budget, a 192 MiB cap), an RLIMIT_AS equal to the cap ran out before a file
	// was read (2026-12-17). RLIMIT_AS bounds address space only, so it is not
	// what keeps memory in use to the cap (see ExtractMemoryLimitBytes).
	ExtractAddressSpaceFactor uint64 = 3

	// DefaultMemoryLimitBytes caps RLIMIT_AS for the helper process (applied by
	// pryon_stream itself via -A before dlopen, never by the Go launcher).
	// Dots have 512 MiB of RAM; 512 MiB of virtual address space accommodates
	// the 32-bit bionic linker and libc (which reserve more VA than they
	// commit), libpryon.so, model mappings, and worker stacks without allowing
	// runaway allocations.
	DefaultMemoryLimitBytes uint64 = 512 * 1024 * 1024

	// MaxMemoryLimitBytes bounds RLIMIT_AS passed to the 32-bit ARM
	// pryon_stream helper so it stays strictly below 32-bit RLIM_INFINITY.
	MaxMemoryLimitBytes uint64 = 4095 * 1024 * 1024

	// DefaultCPULimitSeconds is 0 (no RLIMIT_CPU) by default. Because the helper
	// runs as a long-lived audio stream daemon, a cumulative CPU time cap would
	// eventually kill a healthy helper after days of uptime while doing nothing
	// to prevent short-term CPU spikes; the child runs at nice 10 instead so it
	// yields to real-time audio and UI work. Callers that want a hard CPU time
	// cap (for example, bounded offline tests) can still set CPULimitSeconds > 0.
	DefaultCPULimitSeconds uint64 = 0

	// DefaultNofileLimit caps open file descriptors in the sandboxed helper.
	DefaultNofileLimit uint64 = 32

	// DefaultNprocLimit caps the total threads/processes for the helper's UID.
	// Seccomp denies fork, vfork, and non-thread clone, so only the main thread
	// and libpryon.so's internal worker threads count toward this ceiling.
	DefaultNprocLimit uint64 = 8

	// SampleRate is the PCM sample rate Pryon expects (16 kHz mono s16le).
	SampleRate = 16000

	// FrameSamples is one 20 ms frame at 16 kHz.
	FrameSamples = SampleRate / 50

	requiredLocale = "en-US"
	keywordWord    = "ALEXA"

	// MaxModelSets is how many model sets one helper runs at once (pryon_stream's MAXSETS): one
	// engine with a decoder per set on the same audio, so two words cost one engine, not two.
	MaxModelSets        = 4
	maxChildConfigBytes = 16 * 1024
	maxPropNameLen      = 31
	maxKeywordLen       = 32
)

// ErrHelperStalled is Helper.Write's answer when the helper did not take a frame in time.
var ErrHelperStalled = errors.New("vendor-wake helper is not reading audio; frame dropped")

// ErrInvalidKeyword reports a KW line whose keyword token is outside [A-Z0-9_]{1,32}.
var ErrInvalidKeyword = errors.New("invalid KW keyword")

// Config describes how Spawn launches and sandboxes the pryon_stream helper.
type Config struct {
	// Store is the device store directory containing vendor-wake/system/.
	Store string
	// HelperPath is the shipped bionic pryon_stream binary on the host rootfs.
	HelperPath string
	// ExecPath is the standalone vendorwake-exec binary on the host rootfs.
	// Defaults to DefaultExecPath when empty.
	ExecPath string
	// Manifest is the model manifest path inside the chroot, such as
	// /system/local/models/keyword/en-US/ALEXA/pryon.manifest.
	Manifest string
	// ExtraManifests are further model sets the same helper runs beside Manifest (at most
	// MaxModelSets-1). With any, each KW line says which set it came from (Detection.Set: 0 for
	// Manifest, 1.. for these in order).
	ExtraManifests []string
	// RootDir is the directory where the child mounts its private tmpfs root.
	// Defaults to DefaultRootDir when empty.
	RootDir string
	// UID and GID are the unprivileged numeric IDs the child drops to before
	// exec. Both must fall within ReservedUIDMin..ReservedUIDMax (1990-1999);
	// zero and any other value are rejected.
	UID int
	GID int
	// MemoryLimitBytes sets RLIMIT_AS in bytes (applied by pryon_stream via -A
	// before dlopen). Zero selects DefaultMemoryLimitBytes unless NoMemoryLimit
	// is true.
	MemoryLimitBytes uint64
	// NoMemoryLimit disables RLIMIT_AS (omits -A). Diagnostic option for
	// vendorwake-exec test --as-limit-mb=0; must not be enabled in production.
	NoMemoryLimit bool
	// CPULimitSeconds optionally sets an RLIMIT_CPU soft limit in seconds.
	// Zero leaves RLIMIT_CPU unset because the helper is a long-running stream
	// and relies on nice 10 instead of a cumulative CPU time cap.
	CPULimitSeconds uint64
	// Properties are optional "name=integer" client properties passed via -p.
	Properties []string
	// Verbose passes -v to pryon_stream to forward all library logs to stderr.
	Verbose bool
	// Trace enables step-by-step stderr tracing in vendorwake-exec and
	// pryon_stream (also enabled when VENDORWAKE_TRACE=1 is set in the
	// environment). Trace mode never weakens the sandbox.
	Trace bool
	// SeccompLog switches the seccomp default action from SECCOMP_RET_ERRNO|EPERM
	// to SECCOMP_RET_LOG so missing syscalls can be discovered in dmesg. This is
	// a debug option for the root-only vendorwake-exec test tool only and must
	// never be enabled by the daemon.
	SeccompLog bool
	// Logger receives helper stderr lines and protocol debug logs. Defaults to slog.Default().
	Logger *slog.Logger
}

// Detection is one keyword result written by pryon_stream on stdout.
// Type 2 is an accepted detection; type 0 is a candidate rejected by the
// classifier (near miss). Begin and End are sample offsets from stream start.
// Set is the model set it came from: 0 for Config.Manifest, 1.. for
// Config.ExtraManifests in order (always 0 with a single set).
type Detection struct {
	Keyword string
	Type    int
	Begin   uint64
	End     uint64
	Set     int
}

// DefaultManifest returns the in-chroot Pryon manifest path for the given
// locale's ALEXA keyword model set.
func DefaultManifest(locale string) (string, error) {
	return WordManifest(locale, keywordWord)
}

// WordManifest returns the in-chroot Pryon manifest path for the given
// locale's model set of one word (the folder name in Fire OS, such as ALEXA
// or COMPUTER).
func WordManifest(locale, word string) (string, error) {
	loc := strings.TrimSpace(locale)
	if !isSafeBaseName(loc) {
		return "", fmt.Errorf("invalid locale %q", locale)
	}
	if !isValidKeyword(word) {
		return "", fmt.Errorf("invalid word %q", word)
	}
	return path.Join("/system/local/models/keyword", loc, word, "pryon.manifest"), nil
}

// ParseKWLine parses one line from pryon_stream's stdout protocol.
// It returns (det, true, nil) for a valid "KW <keyword> <type> <begin> <end>"
// line (with a sixth field, the model set, when the helper runs more than one),
// (Detection{}, false, nil) for non-KW lines (READY, RESTART, END, etc.),
// and an error for malformed KW lines. An end before begin is passed through: the accept still
// happened, and the Runner judges whether the engine's positions can be used (#866).
func ParseKWLine(line string) (Detection, bool, error) {
	trimmed := strings.TrimSpace(line)
	if trimmed != "KW" && !strings.HasPrefix(trimmed, "KW ") && !strings.HasPrefix(trimmed, "KW\t") {
		return Detection{}, false, nil
	}

	fields := strings.Fields(trimmed)
	if len(fields) != 5 && len(fields) != 6 {
		return Detection{}, false, fmt.Errorf("malformed KW line %q: expected 5 or 6 fields, got %d", trimmed, len(fields))
	}
	if !isValidKeyword(fields[1]) {
		return Detection{}, false, fmt.Errorf("%w %q: must match [A-Z0-9_]{1,%d}", ErrInvalidKeyword, fields[1], maxKeywordLen)
	}

	typ, err := strconv.Atoi(fields[2])
	if err != nil {
		return Detection{}, false, fmt.Errorf("malformed KW type in %q: %w", trimmed, err)
	}
	begin, err := strconv.ParseUint(fields[3], 10, 64)
	if err != nil {
		return Detection{}, false, fmt.Errorf("malformed KW begin in %q: %w", trimmed, err)
	}
	end, err := strconv.ParseUint(fields[4], 10, 64)
	if err != nil {
		return Detection{}, false, fmt.Errorf("malformed KW end in %q: %w", trimmed, err)
	}
	set := 0
	if len(fields) == 6 {
		set, err = strconv.Atoi(fields[5])
		if err != nil || set < 0 || set >= MaxModelSets {
			return Detection{}, false, fmt.Errorf("malformed KW model set in %q", trimmed)
		}
	}
	return Detection{
		Keyword: fields[1],
		Type:    typ,
		Begin:   begin,
		End:     end,
		Set:     set,
	}, true, nil
}

// isValidKeyword reports whether s matches [A-Z0-9_]{1,32}.
func isValidKeyword(s string) bool {
	if len(s) == 0 || len(s) > maxKeywordLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
			continue
		}
		return false
	}
	return true
}

func isSafeBaseName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	return !strings.ContainsAny(name, `/\`)
}

// ChildConfig is the validated JSON payload passed from Spawn to the standalone
// vendorwake-exec child over an inherited pipe (fd 3), avoiding any config file
// on disk.
type ChildConfig struct {
	StoreSystem      string   `json:"store_system"`
	HelperPath       string   `json:"helper_path"`
	Manifest         string   `json:"manifest"`
	ExtraManifests   []string `json:"extra_manifests,omitempty"`
	RootDir          string   `json:"root_dir"`
	UID              int      `json:"uid"`
	GID              int      `json:"gid"`
	ParentPID        int      `json:"parent_pid"`
	MemoryLimitBytes uint64   `json:"memory_limit_bytes"`
	NoMemoryLimit    bool     `json:"no_memory_limit,omitempty"`
	CPULimitSeconds  uint64   `json:"cpu_limit_seconds,omitempty"`
	Properties       []string `json:"properties,omitempty"`
	Verbose          bool     `json:"verbose,omitempty"`
	Trace            bool     `json:"trace,omitempty"`
	SeccompLog       bool     `json:"seccomp_log,omitempty"`
}

func resolveExecPath(p string) (string, error) {
	if p == "" {
		p = DefaultExecPath
	}
	if strings.ContainsRune(p, 0) {
		return "", errors.New("exec_path contains NUL byte")
	}
	clean := filepath.Clean(p)
	if !filepath.IsAbs(clean) {
		return "", fmt.Errorf("exec_path %q must be an absolute path", p)
	}
	return clean, nil
}

// ToChildConfig validates Config and builds the ChildConfig sent over fd 3.
func (c Config) ToChildConfig() (ChildConfig, error) {
	if c.Store == "" {
		return ChildConfig{}, errors.New("store directory is required")
	}
	if c.HelperPath == "" {
		return ChildConfig{}, errors.New("helper binary path is required")
	}

	manifest := c.Manifest
	if manifest == "" {
		var err error
		manifest, err = DefaultManifest(requiredLocale)
		if err != nil {
			return ChildConfig{}, err
		}
	}

	rootDir := c.RootDir
	if rootDir == "" {
		rootDir = DefaultRootDir
	}

	memLimit := c.MemoryLimitBytes
	if c.NoMemoryLimit {
		if memLimit != 0 {
			return ChildConfig{}, errors.New("memory_limit_bytes must be 0 when no_memory_limit is set")
		}
	} else if memLimit == 0 {
		memLimit = DefaultMemoryLimitBytes
	}

	trace := c.Trace || os.Getenv("VENDORWAKE_TRACE") == "1"

	cc := ChildConfig{
		StoreSystem:      filepath.Join(filepath.Clean(c.Store), DirName, "system"),
		HelperPath:       filepath.Clean(c.HelperPath),
		Manifest:         manifest,
		ExtraManifests:   append([]string(nil), c.ExtraManifests...),
		RootDir:          filepath.Clean(rootDir),
		UID:              c.UID,
		GID:              c.GID,
		ParentPID:        os.Getpid(),
		MemoryLimitBytes: memLimit,
		NoMemoryLimit:    c.NoMemoryLimit,
		CPULimitSeconds:  c.CPULimitSeconds,
		Properties:       append([]string(nil), c.Properties...),
		Verbose:          c.Verbose,
		Trace:            trace,
		SeccompLog:       c.SeccompLog,
	}
	if err := cc.Validate(); err != nil {
		return ChildConfig{}, err
	}
	return cc, nil
}

// Validate checks every field of ChildConfig before encoding or executing.
func (c ChildConfig) Validate() error {
	if err := checkAbsCleanPath("store_system", c.StoreSystem); err != nil {
		return err
	}
	if err := checkAbsCleanPath("helper_path", c.HelperPath); err != nil {
		return err
	}
	if err := checkAbsCleanPath("root_dir", c.RootDir); err != nil {
		return err
	}
	if c.RootDir == "/" {
		return errors.New("root_dir must not be /")
	}
	if err := checkManifest(c.Manifest); err != nil {
		return err
	}
	if len(c.ExtraManifests) > MaxModelSets-1 {
		return fmt.Errorf("too many extra manifests (%d, max %d)", len(c.ExtraManifests), MaxModelSets-1)
	}
	seen := map[string]bool{c.Manifest: true}
	for _, m := range c.ExtraManifests {
		if err := checkManifest(m); err != nil {
			return err
		}
		if seen[m] {
			return fmt.Errorf("manifest %q given twice", m)
		}
		seen[m] = true
	}
	if err := ValidateReservedID("uid", c.UID); err != nil {
		return err
	}
	if err := ValidateReservedID("gid", c.GID); err != nil {
		return err
	}
	if c.ParentPID <= 0 {
		return fmt.Errorf("parent_pid must be > 0, got %d", c.ParentPID)
	}
	if c.NoMemoryLimit {
		if c.MemoryLimitBytes != 0 {
			return errors.New("memory_limit_bytes must be 0 when no_memory_limit is set")
		}
	} else {
		if c.MemoryLimitBytes == 0 {
			return errors.New("memory_limit_bytes must be > 0")
		}
		if c.MemoryLimitBytes > MaxMemoryLimitBytes {
			return fmt.Errorf("memory_limit_bytes %d exceeds maximum %d", c.MemoryLimitBytes, MaxMemoryLimitBytes)
		}
	}
	if len(c.Properties) > 8 {
		return fmt.Errorf("too many properties (%d, max 8)", len(c.Properties))
	}
	for _, prop := range c.Properties {
		if err := validateProperty(prop); err != nil {
			return err
		}
	}
	return nil
}

func checkManifest(m string) error {
	if strings.ContainsRune(m, 0) {
		return errors.New("manifest contains NUL byte")
	}
	if clean := path.Clean(m); clean != m || !strings.HasPrefix(clean, "/system/") {
		return fmt.Errorf("manifest %q must be a clean path under /system/", m)
	}
	return nil
}

// ValidateReservedID ensures a UID or GID falls within the dedicated
// unprivileged vendor-wake range (ReservedUIDMin..ReservedUIDMax).
func ValidateReservedID(label string, id int) error {
	if id < ReservedUIDMin || id > ReservedUIDMax {
		return fmt.Errorf("%s %d is outside reserved range %d-%d", label, id, ReservedUIDMin, ReservedUIDMax)
	}
	return nil
}

// ExtractSandboxConfig configures child-side confinement for vendorwake-exec extract.
type ExtractSandboxConfig struct {
	// RootDir is the empty 0555 directory prepared by the parent for chroot.
	RootDir string
	// UID and GID are the unprivileged IDs (within 1990-1999) the parser drops to.
	UID int
	GID int
	// ParentPID is echod's PID in the parent namespace for liveness verification.
	ParentPID int
	// MemoryLimitBytes caps memory (512 MiB default) via memcg where present,
	// falling back to RLIMIT_AS when no memory controller is mounted.
	MemoryLimitBytes uint64
	// Trace writes step-by-step confinement trace lines to stderr.
	Trace bool
	// TestUnprivileged skips root-only confinement steps (chroot, setresuid/gid,
	// namespaces, memcg, NPROC=0, seccomp) ONLY when running as non-root in tests.
	// Refused unconditionally if euid == 0.
	TestUnprivileged bool
}

// Validate checks ExtractSandboxConfig fields before confinement runs.
func (c ExtractSandboxConfig) Validate() error {
	if c.MemoryLimitBytes > MaxMemoryLimitBytes {
		return fmt.Errorf("memory_limit_bytes %d exceeds maximum %d", c.MemoryLimitBytes, MaxMemoryLimitBytes)
	}
	if c.TestUnprivileged {
		return nil
	}
	if err := checkAbsCleanPath("root_dir", c.RootDir); err != nil {
		return err
	}
	if c.RootDir == "/" {
		return errors.New("root_dir must not be /")
	}
	if err := ValidateReservedID("uid", c.UID); err != nil {
		return err
	}
	if err := ValidateReservedID("gid", c.GID); err != nil {
		return err
	}
	if c.ParentPID <= 0 {
		return fmt.Errorf("parent_pid must be > 0, got %d", c.ParentPID)
	}
	if c.MemoryLimitBytes == 0 {
		return errors.New("memory_limit_bytes must be > 0")
	}
	return nil
}

func checkAbsCleanPath(name, p string) error {
	if p == "" {
		return fmt.Errorf("%s is required", name)
	}
	if strings.ContainsRune(p, 0) {
		return fmt.Errorf("%s contains NUL byte", name)
	}
	if !filepath.IsAbs(p) {
		return fmt.Errorf("%s %q must be an absolute path", name, p)
	}
	if filepath.Clean(p) != p {
		return fmt.Errorf("%s %q must be a clean path", name, p)
	}
	return nil
}

func validateProperty(kv string) error {
	if strings.ContainsRune(kv, 0) || strings.ContainsAny(kv, "\r\n") {
		return fmt.Errorf("invalid property %q: control character not allowed", kv)
	}
	name, val, ok := strings.Cut(kv, "=")
	if !ok || name == "" || len(name) > maxPropNameLen {
		return fmt.Errorf("invalid property %q: want name=integer", kv)
	}
	if _, err := strconv.ParseInt(val, 10, 64); err != nil {
		return fmt.Errorf("invalid property %q: value must be an integer", kv)
	}
	return nil
}

// EncodeChildConfig validates and marshals a ChildConfig for the fd 3 pipe.
func EncodeChildConfig(c ChildConfig) ([]byte, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	data, err := json.Marshal(c)
	if err != nil {
		return nil, fmt.Errorf("marshal child config: %w", err)
	}
	if len(data) > maxChildConfigBytes {
		return nil, fmt.Errorf("child config too large (%d bytes, max %d)", len(data), maxChildConfigBytes)
	}
	return data, nil
}

// DecodeChildConfig reads, unmarshals, and validates a ChildConfig from the fd 3 pipe.
func DecodeChildConfig(r io.Reader) (ChildConfig, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxChildConfigBytes+1))
	if err != nil {
		return ChildConfig{}, fmt.Errorf("read child config: %w", err)
	}
	if len(data) == 0 {
		return ChildConfig{}, errors.New("empty child config")
	}
	if len(data) > maxChildConfigBytes {
		return ChildConfig{}, fmt.Errorf("child config exceeds %d-byte limit", maxChildConfigBytes)
	}

	var c ChildConfig
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return ChildConfig{}, fmt.Errorf("decode child config: %w", err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return ChildConfig{}, errors.New("trailing data after child config")
	}
	if err := c.Validate(); err != nil {
		return ChildConfig{}, fmt.Errorf("invalid child config: %w", err)
	}
	return c, nil
}

const (
	wavFormatPCM        = 1
	wavFormatFloat      = 3
	wavFormatExtensible = 0xFFFE
)

// ReadWAVPCM16 reads a WAV file from disk and validates that it is 16 kHz,
// mono, 16-bit PCM.
func ReadWAVPCM16(filePath string) ([]int16, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, err
	}
	samples, err := ParseWAVPCM16(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filePath, err)
	}
	return samples, nil
}

// ParseWAVPCM16 extracts 16-bit little-endian PCM samples from a RIFF/WAVE
// buffer, rejecting any format other than 16 kHz, mono, 16-bit PCM.
func ParseWAVPCM16(data []byte) ([]int16, error) {
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return nil, errors.New("not a WAV file: missing RIFF/WAVE header")
	}

	var (
		pcm      []byte
		haveFmt  bool
		haveData bool
	)
	for rest := data[12:]; len(rest) > 0 && (!haveFmt || !haveData); {
		if len(rest) < 8 {
			return nil, errors.New("truncated WAV file: ends inside chunk header")
		}
		id := string(rest[:4])
		size := uint64(binary.LittleEndian.Uint32(rest[4:8]))
		rest = rest[8:]
		if size > uint64(len(rest)) {
			return nil, fmt.Errorf("truncated WAV file: chunk %q claims %d bytes, only %d remain", id, size, len(rest))
		}
		body := rest[:size]
		step := size + (size & 1)
		if step > uint64(len(rest)) {
			step = uint64(len(rest))
		}
		rest = rest[step:]

		switch id {
		case "fmt ":
			if len(body) < 16 {
				return nil, fmt.Errorf("WAV fmt chunk is %d bytes, need at least 16", len(body))
			}
			format := binary.LittleEndian.Uint16(body[0:2])
			channels := binary.LittleEndian.Uint16(body[2:4])
			rate := binary.LittleEndian.Uint32(body[4:8])
			bits := binary.LittleEndian.Uint16(body[14:16])
			if format == wavFormatExtensible && len(body) >= 26 {
				format = binary.LittleEndian.Uint16(body[24:26])
			}
			if format != wavFormatPCM || channels != 1 || rate != SampleRate || bits != 16 {
				return nil, fmt.Errorf("unsupported WAV format (%s, %d Hz, %d ch, %d-bit); want PCM, %d Hz, mono, 16-bit",
					wavFormatLabel(format), rate, channels, bits, SampleRate)
			}
			haveFmt = true
		case "data":
			pcm = body
			haveData = true
		}
	}

	if !haveFmt {
		return nil, errors.New("WAV file has no fmt chunk")
	}
	if !haveData {
		return nil, errors.New("WAV file has no data chunk")
	}
	if len(pcm) == 0 {
		return nil, errors.New("WAV data chunk is empty")
	}
	if len(pcm)%2 != 0 {
		return nil, fmt.Errorf("WAV data chunk has odd length (%d bytes)", len(pcm))
	}

	samples := make([]int16, len(pcm)/2)
	for i := range samples {
		samples[i] = int16(binary.LittleEndian.Uint16(pcm[i*2 : i*2+2]))
	}
	return samples, nil
}

func wavFormatLabel(format uint16) string {
	switch format {
	case wavFormatPCM:
		return "PCM"
	case wavFormatFloat:
		return "IEEE float"
	default:
		return fmt.Sprintf("format 0x%x", format)
	}
}
