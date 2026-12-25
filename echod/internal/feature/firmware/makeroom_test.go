package firmware

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/update"
)

func promptsHooks(t *testing.T) {
	t.Helper()
	remove, offer, now := removePrompts, offerPrompts, promptsNow
	t.Cleanup(func() { removePrompts, offerPrompts, promptsNow = remove, offer, now })
	offerPrompts = func() (update.PromptsOffer, bool) { return update.PromptsOffer{Size: 21 << 20, ID: "offer"}, true }
}

// Nothing goes before the owner has read what it means and then said yes, in time, once, to the same prompts.
func TestNoPromptsGoWithoutAYes(t *testing.T) {
	promptsHooks(t)
	now := time.Unix(1_800_000_000, 0)
	promptsNow = func() time.Time { return now }
	removed := 0
	removePrompts = func(id string) (int64, error) {
		if id != "offer" {
			return 0, update.ErrPromptsChanged
		}
		removed++
		return 1 << 20, nil
	}
	u := Get()
	u.mu.Lock()
	u.promptsAsked, u.promptsUntil = "", time.Time{}
	u.mu.Unlock()
	told := func(step string) {
		t.Helper()
		got := u.status.Get()
		for _, want := range []string{"up to 21 MB", "Wake words and settings stay", "can't put them back", "save a copy", update.ButtonRemovePromptsYes + `" within 10 minutes.`} {
			if !strings.Contains(got, want) {
				t.Errorf("%s: %q is not in %q", step, want, got)
			}
		}
		if removed != 0 {
			t.Fatalf("%s: removed", step)
		}
	}
	u.AskPrompts()
	told("asked")
	u.AskPrompts()
	told("asked twice")
	now = now.Add(promptsWait)
	u.RemovePrompts()
	told("a yes too late")
	u.mu.Lock()
	u.promptsAsked = ""
	u.mu.Unlock()
	u.RemovePrompts()
	told("a yes nobody was asked for")
	u.mu.Lock()
	u.promptsAsked = "other"
	u.mu.Unlock()
	u.RemovePrompts()
	told("the prompts changed")
	u.RemovePrompts()
	if removed != 1 || !strings.Contains(u.status.Get(), "removed, 1 MB freed") {
		t.Fatalf("removed %d times: %q", removed, u.status.Get())
	}
	u.RemovePrompts()
	if removed != 1 {
		t.Error("one yes was used twice")
	}
	offerPrompts = func() (update.PromptsOffer, bool) { return update.PromptsOffer{}, false }
	u.AskPrompts()
	u.RemovePrompts()
	if removed != 1 || !strings.Contains(u.status.Get(), "no Fire OS voice prompts") {
		t.Errorf("nothing to remove: %q", u.status.Get())
	}
}

// Home Assistant cuts a state, and the end says how to go ahead.
func TestThePromptsTextIsShownWhole(t *testing.T) {
	for _, size := range []int64{0, 21 << 20, 999 << 20} {
		if text := "Changed: " + promptsText(size); component.Fit(text) != text {
			t.Errorf("%d characters: %q", len(text), text)
		}
	}
}

// The press says what came free or why nothing went, whole within what Home Assistant shows, and has the
// entity list read again only when the prompts are gone.
func TestRemovingThePromptsSaysWhatCameOfIt(t *testing.T) {
	promptsHooks(t)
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
		removePrompts = func(id string) (int64, error) {
			if id != "offer" {
				t.Errorf("%s: a yes to %q", c.name, id)
			}
			return c.freed, c.err
		}
		u := Get()
		u.AskPrompts()
		u.RemovePrompts()
		if got := u.status.Get(); !strings.Contains(got, c.want) || len(got) > 255 {
			t.Errorf("%s: status %q, want %q in it", c.name, got, c.want)
		}
		if relists != c.relists {
			t.Errorf("%s: %d relists, want %d", c.name, relists, c.relists)
		}
	}
}
