//go:build !dot && !spot && !panel

package update

import (
	"runtime"
	"testing"
)

// The Smart Clock and the Smart Display 7 name their board once in the key: the updater looked for
// "arm-sparrow-sparrow" (#1354).
func TestTheLenovoBoardsAreKeyedOnce(t *testing.T) {
	clearBoardRootfs(t)
	yes := func() bool { return true }
	for _, c := range []struct {
		board string
		on    *func() bool
		key   func()
	}{
		{"sparrow", &onSparrow, keySparrow},
		{"ivy", &onIvy, keyIvy},
	} {
		t.Run(c.board, func(t *testing.T) {
			wasArch, wasOn := arch, *c.on
			t.Cleanup(func() { arch, *c.on = wasArch, wasOn })
			*c.on = yes
			c.key()
			want := runtime.GOARCH + "-" + c.board
			if arch != want || rootfsArch() != want {
				t.Errorf("daemon %q, rootfs %q, want %q for both", arch, rootfsArch(), want)
			}
		})
	}
}
