//go:build !linux

package sandbox

import (
	"errors"
	"log/slog"
	"os"
)

var errExtractUnsupported = errors.New("vendor-wake extractor sandbox is only supported on Linux")

// ExtractStartConfig controls how StartExtractProcess launches vendorwake-exec extract.
type ExtractStartConfig struct {
	ExecPath       string
	Args           []string
	Logger         *slog.Logger
	TestSkipVerify bool
}

// ExtractProcess is a non-Linux stub.
type ExtractProcess struct{}

// PrepareExtractRoot returns an unsupported error on non-Linux hosts.
func PrepareExtractRoot(dir string) error {
	return errExtractUnsupported
}

// StartExtractProcess returns an unsupported error on non-Linux hosts.
func StartExtractProcess(cfg ExtractStartConfig) (*ExtractProcess, error) {
	return nil, errExtractUnsupported
}

// ConfineExtract returns an unsupported error on non-Linux hosts.
func ConfineExtract(cfg ExtractSandboxConfig) error {
	return errExtractUnsupported
}

func (p *ExtractProcess) Range() *os.File  { return nil }
func (p *ExtractProcess) Output() *os.File { return nil }
func (p *ExtractProcess) PID() int         { return 0 }
func (p *ExtractProcess) Kill()            {}
func (p *ExtractProcess) Wait() error      { return errExtractUnsupported }
func (p *ExtractProcess) StderrTail() string {
	return ""
}
