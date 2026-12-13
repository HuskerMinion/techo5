package vendorwake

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
	// DefaultUID and DefaultGID are the dedicated unprivileged numeric IDs the
	// sandboxed pryon_stream helper runs under.
	DefaultUID = 1990
	DefaultGID = 1990

	// DefaultHelperPath is where TECHO5 Linux images install the bionic helper.
	DefaultHelperPath = "/usr/local/lib/techo5/pryon_stream"

	// DefaultRootDir is the fixed mount point where the child mounts its private
	// tmpfs root inside its mount namespace.
	DefaultRootDir = "/run/techo5/vw-root"

	// DefaultMemoryLimitBytes caps RLIMIT_AS for the helper process.
	// Dots have 512 MiB of RAM; 256 MiB of virtual address space covers
	// libpryon.so, the bionic linker, model mappings, and worker stacks without
	// allowing runaway allocations.
	DefaultMemoryLimitBytes uint64 = 256 * 1024 * 1024

	// DefaultCPULimitSeconds sets a generous RLIMIT_CPU soft limit (24 CPU-hours).
	// The hard limit is set 60 seconds above the soft limit.
	DefaultCPULimitSeconds uint64 = 86400

	// DefaultNofileLimit caps open file descriptors in the sandboxed helper.
	DefaultNofileLimit uint64 = 32

	// DefaultNprocLimit caps the total threads/processes for the helper's UID.
	// libpryon.so spawns internal worker threads, so a small non-zero ceiling
	// permits normal operation while preventing fork bombs.
	DefaultNprocLimit uint64 = 16

	// SampleRate is the PCM sample rate Pryon expects (16 kHz mono s16le).
	SampleRate = 16000

	// FrameSamples is one 20 ms frame at 16 kHz.
	FrameSamples = SampleRate / 50

	maxChildConfigBytes = 16 * 1024
	maxPropNameLen      = 31
)

// Config describes how Spawn launches and sandboxes the pryon_stream helper.
type Config struct {
	// Store is the device store directory containing vendor-wake/system/.
	Store string
	// HelperPath is the shipped bionic pryon_stream binary on the host rootfs.
	HelperPath string
	// Manifest is the model manifest path inside the chroot, such as
	// /system/local/models/keyword/en-US/ALEXA/pryon.manifest.
	Manifest string
	// RootDir is the directory where the child mounts its private tmpfs root.
	// Defaults to DefaultRootDir when empty.
	RootDir string
	// UID and GID are the unprivileged numeric IDs the child drops to before
	// exec. Zero selects DefaultUID/DefaultGID (1990); negative values are
	// rejected so the helper can never run as root.
	UID int
	GID int
	// MemoryLimitBytes sets RLIMIT_AS in bytes. Zero selects DefaultMemoryLimitBytes.
	MemoryLimitBytes uint64
	// CPULimitSeconds sets the generous RLIMIT_CPU soft limit in seconds.
	// Zero selects DefaultCPULimitSeconds.
	CPULimitSeconds uint64
	// Properties are optional "name=integer" client properties passed via -p.
	Properties []string
	// Verbose passes -v to pryon_stream to forward all library logs to stderr.
	Verbose bool
	// Logger receives helper stderr lines and protocol debug logs. Defaults to slog.Default().
	Logger *slog.Logger
}

// Detection is one keyword result written by pryon_stream on stdout.
// Type 2 is an accepted detection; type 0 is a candidate rejected by the
// classifier (near miss). Begin and End are sample offsets from stream start.
type Detection struct {
	Keyword string
	Type    int
	Begin   uint64
	End     uint64
}

// DefaultManifest returns the in-chroot Pryon manifest path for the given
// locale's ALEXA keyword model set.
func DefaultManifest(locale string) (string, error) {
	loc := strings.TrimSpace(locale)
	if !isSafeBaseName(loc) {
		return "", fmt.Errorf("invalid locale %q", locale)
	}
	return path.Join("/system/local/models/keyword", loc, keywordWord, "pryon.manifest"), nil
}

// ParseKWLine parses one line from pryon_stream's stdout protocol.
// It returns (det, true, nil) for a valid "KW <keyword> <type> <begin> <end>"
// line, (Detection{}, false, nil) for non-KW lines (READY, RESTART, END, etc.),
// and an error for malformed KW lines.
func ParseKWLine(line string) (Detection, bool, error) {
	trimmed := strings.TrimSpace(line)
	if trimmed != "KW" && !strings.HasPrefix(trimmed, "KW ") && !strings.HasPrefix(trimmed, "KW\t") {
		return Detection{}, false, nil
	}

	fields := strings.Fields(trimmed)
	if len(fields) != 5 {
		return Detection{}, false, fmt.Errorf("malformed KW line %q: expected 5 fields, got %d", trimmed, len(fields))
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
	if end < begin {
		return Detection{}, false, fmt.Errorf("malformed KW range in %q: end %d < begin %d", trimmed, end, begin)
	}

	return Detection{
		Keyword: fields[1],
		Type:    typ,
		Begin:   begin,
		End:     end,
	}, true, nil
}

// childConfig is the validated JSON payload passed from Spawn to the hidden
// vendor-wake-exec child over an inherited pipe (fd 3), avoiding any config
// file on disk.
type childConfig struct {
	StoreSystem      string   `json:"store_system"`
	HelperPath       string   `json:"helper_path"`
	Manifest         string   `json:"manifest"`
	RootDir          string   `json:"root_dir"`
	UID              int      `json:"uid"`
	GID              int      `json:"gid"`
	MemoryLimitBytes uint64   `json:"memory_limit_bytes"`
	CPULimitSeconds  uint64   `json:"cpu_limit_seconds"`
	Properties       []string `json:"properties,omitempty"`
	Verbose          bool     `json:"verbose,omitempty"`
}

func (c Config) toChildConfig() (childConfig, error) {
	if c.Store == "" {
		return childConfig{}, errors.New("store directory is required")
	}
	if c.HelperPath == "" {
		return childConfig{}, errors.New("helper binary path is required")
	}

	manifest := c.Manifest
	if manifest == "" {
		var err error
		manifest, err = DefaultManifest(requiredLocale)
		if err != nil {
			return childConfig{}, err
		}
	}

	rootDir := c.RootDir
	if rootDir == "" {
		rootDir = DefaultRootDir
	}

	uid := c.UID
	if uid == 0 {
		uid = DefaultUID
	}
	gid := c.GID
	if gid == 0 {
		gid = DefaultGID
	}

	memLimit := c.MemoryLimitBytes
	if memLimit == 0 {
		memLimit = DefaultMemoryLimitBytes
	}
	cpuLimit := c.CPULimitSeconds
	if cpuLimit == 0 {
		cpuLimit = DefaultCPULimitSeconds
	}

	cc := childConfig{
		StoreSystem:      filepath.Join(filepath.Clean(c.Store), DirName, "system"),
		HelperPath:       filepath.Clean(c.HelperPath),
		Manifest:         manifest,
		RootDir:          filepath.Clean(rootDir),
		UID:              uid,
		GID:              gid,
		MemoryLimitBytes: memLimit,
		CPULimitSeconds:  cpuLimit,
		Properties:       append([]string(nil), c.Properties...),
		Verbose:          c.Verbose,
	}
	if err := cc.validate(); err != nil {
		return childConfig{}, err
	}
	return cc, nil
}

func (c childConfig) validate() error {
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
	if strings.ContainsRune(c.Manifest, 0) {
		return errors.New("manifest contains NUL byte")
	}
	cleanManifest := path.Clean(c.Manifest)
	if cleanManifest != c.Manifest || !strings.HasPrefix(cleanManifest, "/system/") {
		return fmt.Errorf("manifest %q must be a clean path under /system/", c.Manifest)
	}
	if c.UID <= 0 {
		return fmt.Errorf("uid must be > 0, got %d", c.UID)
	}
	if c.GID <= 0 {
		return fmt.Errorf("gid must be > 0, got %d", c.GID)
	}
	if c.MemoryLimitBytes == 0 {
		return errors.New("memory_limit_bytes must be > 0")
	}
	if c.CPULimitSeconds == 0 {
		return errors.New("cpu_limit_seconds must be > 0")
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

func encodeChildConfig(c childConfig) ([]byte, error) {
	if err := c.validate(); err != nil {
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

func decodeChildConfig(r io.Reader) (childConfig, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxChildConfigBytes+1))
	if err != nil {
		return childConfig{}, fmt.Errorf("read child config: %w", err)
	}
	if len(data) == 0 {
		return childConfig{}, errors.New("empty child config")
	}
	if len(data) > maxChildConfigBytes {
		return childConfig{}, fmt.Errorf("child config exceeds %d-byte limit", maxChildConfigBytes)
	}

	var c childConfig
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return childConfig{}, fmt.Errorf("decode child config: %w", err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return childConfig{}, errors.New("trailing data after child config")
	}
	if err := c.validate(); err != nil {
		return childConfig{}, fmt.Errorf("invalid child config: %w", err)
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
