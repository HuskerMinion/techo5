//go:build dot && cannoli && churro

package mic

import "testing"

// The Echo Pop names no direction, whatever the finder last said, and asking starts no work.
func TestThePopNamesNoDirection(t *testing.T) {
	s := &Source{}
	s.facing.Store(2)
	if at, ok := s.Facing(); ok {
		t.Errorf("facing %v, want not known", at)
	}
	if s.wantFacing.Load() {
		t.Error("asking started the finder")
	}
}
