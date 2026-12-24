//go:build !dot && !spot && !panel

package update

import (
	"context"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/update/kernel"
)

// A move to 6.18 that was cut off is the installer's to finish on these boards; the 2nd gen Show 5 has a
// command of its own, and no other board has a 6.18 to move to.
func TestMovedByInstaller(t *testing.T) {
	for board, want := range map[string]bool{"rook": true, "checkers": true, "crown": true, "cronos": false, "athena": false, "": false} {
		if got := movedByInstaller(board); got != want {
			t.Errorf("movedByInstaller(%q) = %v, want %v", board, got, want)
		}
	}
}

// The 1st gen Show 8 on 6.18 is a pair board of its own: its own rootfs key and kernel paths, and it
// takes no other board's rootfs, nor theirs its own.
func TestAPair618InstallOnCrownTakesTheCrown618Rootfs(t *testing.T) {
	if crownPair.key != "arm-crown618" || crownPair.kernel.Board != kernel.Crown || crownPair.kernel.Board.Partition() != "boot" {
		t.Fatalf("pair board: %+v", crownPair)
	}
	r := newPairRig(t, "618", map[string]string{"618": "good"}, "618", "")
	onPair618 = func() (pair618Board, bool) { return crownPair, true }
	boardRootfs = crown618Rootfs
	r.m.Rootfs = map[string]Binary{"arm-crown618": r.m.Rootfs["arm-cronos618"]}
	for _, key := range []string{"arm-cronos618", "arm-checkers618", "arm-rook618", "arm-spot", "arm"} {
		if err := pairInstallOK("618", key); err == nil || !strings.Contains(err.Error(), "takes the arm-crown618 rootfs") {
			t.Fatalf("a 6.18 crown offered %s: %v", key, err)
		}
	}
	if err := installRootfs(context.Background(), r.m, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := r.calls(); !strings.HasPrefix(got, "install ") || strings.Count(got, "\n") != 0 {
		t.Fatalf("slotctl ran: %q; want one install", got)
	}
	if len(*r.kernel) != 1 || !strings.HasSuffix((*r.kernel)[0], "/slots/618b 618") {
		t.Fatalf("kernel prepared as %q", *r.kernel)
	}
	for _, other := range []pair618Board{cronosPair, rookPair, checkersPair} {
		onPair618 = func() (pair618Board, bool) { return other, true }
		if err := pairInstallOK("618", "arm-crown618"); err == nil {
			t.Fatalf("%s took arm-crown618", other.key)
		}
	}
}
