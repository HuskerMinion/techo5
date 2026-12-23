package boot

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTheRingDarkFileExistsOnlyWithoutRingEffects(t *testing.T) {
	was := ringDarkFile
	ringDarkFile = filepath.Join(t.TempDir(), "ring-dark")
	t.Cleanup(func() { ringDarkFile = was })

	for _, dark := range []bool{false, true, true, false} {
		writeRingDarkFile(dark)
		if _, err := os.Stat(ringDarkFile); (err == nil) != dark {
			t.Errorf("every effect None: %v, file exists: %v", dark, err == nil)
		}
	}
}
