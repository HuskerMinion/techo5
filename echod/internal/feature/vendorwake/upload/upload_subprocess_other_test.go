//go:build !linux

package upload

import "testing"

func setupTestExtractor(t *testing.T) {
	t.Helper()
	old := testInProcessExtract
	testInProcessExtract = true
	t.Cleanup(func() { testInProcessExtract = old })
}
