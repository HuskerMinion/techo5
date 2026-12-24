package firmware

import (
	"errors"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/update"
)

// The press says what came free or why nothing went, whole within what Home Assistant shows, and has the
// entity list read again only when the prompts are gone.
func TestRemovingThePromptsSaysWhatCameOfIt(t *testing.T) {
	old := removePrompts
	t.Cleanup(func() { removePrompts = old })
	relists := 0
	t.Cleanup(component.Relist.Listen(func(struct{}) { relists++ }))
	for _, c := range []struct {
		name    string
		freed   int64
		err     error
		want    string
		relists int
	}{
		{"removed", 20<<20 + 600<<10, nil, "removed, 21 MB freed", 1},
		{"an update installs", 0, update.ErrInstalling, "not removed: an update is installing", 0},
		{"a move to 6.18", 0, update.ErrMoveInProgress, "not removed: a move to Linux 6.18 is in progress", 0},
		{"a failure", 0, errors.New("update: read-only"), "not removed: read-only", 0},
	} {
		relists = 0
		removePrompts = func() (int64, error) { return c.freed, c.err }
		u := Get()
		u.RemovePrompts()
		if got := u.status.Get(); !strings.Contains(got, c.want) || len(got) > 255 {
			t.Errorf("%s: status %q, want %q in it", c.name, got, c.want)
		}
		if relists != c.relists {
			t.Errorf("%s: %d relists, want %d", c.name, relists, c.relists)
		}
	}
}
