//go:build linux && spot

package update

import (
	"context"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/update/kernel"
)

// The Echo Spot on 4.9 updates its slots a and b with the arm-spot rootfs as before: the 6.18 pair's
// checks and kernel are never in its way, and a 6.18 slot is not one it installs from.
func TestA49SpotInstallIsUnaffectedByThePair(t *testing.T) {
	r := newPairRig(t, "a", map[string]string{"a": "good"}, "", "")
	onPair618 = func() (pair618Board, bool) { return pair618Board{}, false } // 4.9
	arch, boardRootfs = "arm"+archSuffix, ""
	if got := rootfsArch(); got != "arm-spot" {
		t.Fatalf("4.9 Spot key %q", got)
	}
	old := kernel.Default.Dir
	kernel.Default.Dir = t.TempDir()
	t.Cleanup(func() { kernel.Default.Dir = old })
	r.m.Rootfs = map[string]Binary{"arm-spot": r.m.Rootfs["arm-cronos618"]}
	if err := installRootfs(context.Background(), r.m, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := r.calls(); !strings.HasPrefix(got, "install ") || strings.Count(got, "\n") != 0 {
		t.Fatalf("slotctl ran: %q; want one install", got)
	}
	if len(*r.kernel) != 0 {
		t.Fatalf("a kernel was prepared on a 4.9 Spot: %q", *r.kernel)
	}
	// From a 6.18 slot a 4.9 Spot installs nothing.
	if err := pairInstallOK("618", "arm-spot"); err == nil || !strings.Contains(err.Error(), "not a 2nd gen Show 5 or an Echo Spot") {
		t.Fatalf("pairInstallOK on a 4.9 Spot: %v", err)
	}
}
