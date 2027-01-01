//go:build !panel

package addons

import (
	"os"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
)

// On an Echo the dev folder is not read at all. A dev add-on is given the daemon's own uid, which
// on an Echo is root's, and keep() kills every process of the add-on's uid before each start and
// after each exit: a loaded dev add-on would have the daemon kill sshd, itself and the rest until
// the folder was gone (dev.go). This uses the real pidsOf — the real /proc, and a killPID that
// reports what it was asked to kill — because the whole point is what would have been killed.
func TestDevFolderIsIgnoredOffPanel(t *testing.T) {
	r := newRig(t)
	procDir = "/proc"
	killed := make(chan int, 4096)
	killPID = func(pid int) error {
		select {
		case killed <- pid:
		default:
		}
		return nil
	}
	dir := devDir(t)
	devAddon(t, dir, "meals", catalog.Manifest{Version: "0.1.0", MemoryMB: 8})
	r.run()
	// A dev add-on that loaded would be cleaned up (killed around) the moment its keep loop
	// starts; give that loop its moment before calling it nothing.
	time.Sleep(300 * time.Millisecond)
	if got := r.state("meals"); got.ID != "" {
		t.Errorf("the dev folder was read on a device that must not read it: %+v", got)
	}
	select {
	case pid := <-killed:
		t.Fatalf("a process was killed (pid %d): the dev folder was read, or the kill guard is gone", pid)
	default:
	}
	// The real pidsOf sees this very process: had the add-on loaded, its uid would have been
	// this one and this process would have been on the kill list.
	if !slices.Contains(pidsOf(uint32(os.Getuid())), os.Getpid()) {
		t.Fatal("pidsOf does not see this process; the test proves nothing")
	}
}
