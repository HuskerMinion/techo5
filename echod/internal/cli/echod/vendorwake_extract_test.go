package echod

import (
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/upload"
)

// setupCLITestExtractor has the CLI's adoption parse in this process: this package's test binary is the
// whole daemon and cannot stand in for vendorwake-exec inside the sandbox. The confined child itself is
// tested in the upload and vendorwake-exec packages.
func setupCLITestExtractor(t *testing.T) {
	t.Helper()
	oldStaging := upload.StagingRoot
	upload.StagingRoot = filepath.Join(t.TempDir(), "vw-stage")
	restore := upload.SetTestInProcessExtract(true)
	t.Cleanup(func() {
		restore()
		upload.StagingRoot = oldStaging
	})
}
