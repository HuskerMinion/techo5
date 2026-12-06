package component

import (
	"math"
	"testing"
)

// Call ids come from one counter, so no two questions waiting for an answer share one, and zero, a call
// that wants no answer, is never handed out.
func TestNextCallIDSkipsZero(t *testing.T) {
	was := callIDs.Load()
	t.Cleanup(func() { callIDs.Store(was) })
	callIDs.Store(math.MaxUint32 - 1)
	if a, b := NextCallID(), NextCallID(); a != math.MaxUint32 || b != 1 {
		t.Errorf("got %d then %d, want %d then 1", a, b, uint32(math.MaxUint32))
	}
}
