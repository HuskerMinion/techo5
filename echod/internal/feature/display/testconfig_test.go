package display

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// useConfig points the process-wide settings store at path for this test alone, and puts back the
// store that was there before when the test ends, so no test leaves its settings (a language, a
// dashboard mode, a look) to whichever runs after it.
func useConfig(tb testing.TB, path string) {
	tb.Helper()
	tb.Cleanup(config.UseWithRestore(path))
}
