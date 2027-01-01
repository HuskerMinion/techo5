//go:build !dot && !spot && !panel

package update

import (
	"context"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/update/kernel"
)

// The 1st gen Show 5 on 6.18 is a pair board of its own: its own rootfs key and kernel paths, and it
// takes no other board's rootfs, nor theirs its own.
func TestAPair618InstallOnCheckersTakesTheCheckers618Rootfs(t *testing.T) {
	if checkersPair.key != "arm-checkers618" || checkersPair.kernel.Board != kernel.Checkers || checkersPair.kernel.Board.Partition() != "boot" {
		t.Fatalf("pair board: %+v", checkersPair)
	}
	r := newPairRig(t, "618", map[string]string{"618": "good"}, "618", "")
	onPair618 = func() (pair618Board, bool) { return checkersPair, true }
	boardRootfs = checkers618Rootfs
	r.m.Rootfs = map[string]Binary{"arm-checkers618": r.m.Rootfs["arm-cronos618"]}
	for _, key := range []string{"arm-cronos618", "arm-rook618", "arm-spot", "arm"} {
		if err := pairInstallOK("618", key); err == nil || !strings.Contains(err.Error(), "takes the arm-checkers618 rootfs") {
			t.Fatalf("a 6.18 checkers offered %s: %v", key, err)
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
	for _, other := range []pair618Board{cronosPair, rookPair} {
		onPair618 = func() (pair618Board, bool) { return other, true }
		if err := pairInstallOK("618", "arm-checkers618"); err == nil {
			t.Fatalf("%s took arm-checkers618", other.key)
		}
	}
}
