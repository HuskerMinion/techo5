package vendorwake

import (
	"context"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/sandbox"
)

const (
	// DefaultUID and DefaultGID are the dedicated unprivileged numeric IDs the
	// sandboxed pryon_stream helper runs under.
	DefaultUID = sandbox.DefaultUID
	DefaultGID = sandbox.DefaultGID

	// ReservedUIDMin and ReservedUIDMax bound the dedicated unprivileged UID/GID
	// range reserved for sandboxed vendor-wake helpers.
	ReservedUIDMin = sandbox.ReservedUIDMin
	ReservedUIDMax = sandbox.ReservedUIDMax

	// DefaultHelperPath is where TECHO5 Linux images install the bionic helper.
	DefaultHelperPath = sandbox.DefaultHelperPath

	// DefaultExecPath is where TECHO5 Linux images install the standalone
	// vendorwake-exec sandbox launcher, beside pryon_stream.
	DefaultExecPath = sandbox.DefaultExecPath

	// DefaultRootDir is the fixed mount point where the child mounts its private
	// tmpfs root inside its mount namespace.
	DefaultRootDir = sandbox.DefaultRootDir

	// DefaultMemoryLimitBytes caps RLIMIT_AS for the helper process.
	DefaultMemoryLimitBytes = sandbox.DefaultMemoryLimitBytes

	// DefaultCPULimitSeconds is 0 (no RLIMIT_CPU) by default.
	DefaultCPULimitSeconds = sandbox.DefaultCPULimitSeconds

	// DefaultNofileLimit caps open file descriptors in the sandboxed helper.
	DefaultNofileLimit = sandbox.DefaultNofileLimit

	// DefaultNprocLimit caps the total threads/processes for the helper's UID.
	DefaultNprocLimit = sandbox.DefaultNprocLimit

	// SampleRate is the PCM sample rate Pryon expects (16 kHz mono s16le).
	SampleRate = sandbox.SampleRate

	// FrameSamples is one 20 ms frame at 16 kHz.
	FrameSamples = sandbox.FrameSamples
)

// ErrInvalidKeyword reports a KW line whose keyword token is outside [A-Z0-9_]{1,32}.
var ErrInvalidKeyword = sandbox.ErrInvalidKeyword

// Config describes how Spawn launches and sandboxes the pryon_stream helper.
type Config = sandbox.Config

// Detection is one keyword result written by pryon_stream on stdout.
type Detection = sandbox.Detection

// Helper represents a running, sandboxed pryon_stream child process.
type Helper = sandbox.Helper

// Spawn validates cfg, prepares the sandbox mount point, and launches the
// standalone vendorwake-exec binary (default DefaultExecPath).
func Spawn(ctx context.Context, cfg Config) (*Helper, error) {
	return sandbox.Spawn(ctx, cfg)
}

// DefaultManifest returns the in-chroot Pryon manifest path for the given
// locale's ALEXA keyword model set.
func DefaultManifest(locale string) (string, error) {
	return sandbox.DefaultManifest(locale)
}

// ParseKWLine parses one line from pryon_stream's stdout protocol.
func ParseKWLine(line string) (Detection, bool, error) {
	return sandbox.ParseKWLine(line)
}

// ValidateReservedID ensures a UID or GID falls within ReservedUIDMin..ReservedUIDMax.
func ValidateReservedID(label string, id int) error {
	return sandbox.ValidateReservedID(label, id)
}

// ReadWAVPCM16 reads a WAV file from disk and validates that it is 16 kHz,
// mono, 16-bit PCM.
func ReadWAVPCM16(filePath string) ([]int16, error) {
	return sandbox.ReadWAVPCM16(filePath)
}

// ParseWAVPCM16 extracts 16-bit little-endian PCM samples from a RIFF/WAVE
// buffer, rejecting any format other than 16 kHz, mono, 16-bit PCM.
func ParseWAVPCM16(data []byte) ([]int16, error) {
	return sandbox.ParseWAVPCM16(data)
}
