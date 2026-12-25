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
	u.promptsAsked, u.promptsUntil = "", time.Time{}
	says := func(step string, wants ...string) {
		t.Helper()
		got := u.status.Get()
		for _, want := range wants {
			if !strings.Contains(got, want) {
				t.Errorf("%s: %q is not in %q", step, want, got)
			}
		}
		if removed != 0 {
			t.Fatalf("%s: removed", step)
		}
	}
	told := []string{"up to 21 MB", "Wake words and settings stay", "can't put them back", "save a copy", update.ButtonRemovePromptsYes + `" within 10 minutes.`}
	for _, step := range []string{"a yes nobody was asked for", "and a second tap"} {
		u.RemovePrompts()
		says(step, promptsAskFirst)
	}
	u.AskPrompts()
	says("asked", told...)
	u.AskPrompts()
	says("asked twice", told...)
	now = now.Add(promptsWait)
	for _, step := range []string{"a yes too late", "and a second tap"} {
		u.RemovePrompts()
		says(step, promptsAskFirst)
	}
	u.AskPrompts()
	u.promptsAsked = "other"
	for _, step := range []string{"the prompts changed", "and a second tap"} {
		u.RemovePrompts()
		says(step, promptsAskFirst)
	}
	u.AskPrompts()
	u.RemovePrompts()
	if removed != 1 || !strings.Contains(u.status.Get(), "removed, 1 MB freed") {
		t.Fatalf("removed %d times: %q", removed, u.status.Get())
	}
	offerPrompts = func() (update.PromptsOffer, bool) { return update.PromptsOffer{}, false }
	u.RemovePrompts()
	if removed != 1 || !strings.Contains(u.status.Get(), "removed, 1 MB freed") {
		t.Errorf("a second tap after the removal: removed %d times, %q", removed, u.status.Get())
	}
	u.AskPrompts()
	u.RemovePrompts()
	if removed != 1 || !strings.Contains(u.status.Get(), "no Fire OS voice prompts") {
		t.Errorf("nothing to remove: %q", u.status.Get())
	}
}

// A yes counts only once the owner has been told, and no press gets in the way of a removal.
func TestThePromptsButtonsWaitForEachOther(t *testing.T) {
	promptsHooks(t)
	u := Get()
	u.promptsAsked, u.promptsUntil = "", time.Time{}
	offer := offerPrompts
	removed := 0
	removePrompts = func(string) (int64, error) { removed++; return 1 << 20, nil }

	at, on, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	offerPrompts = func() (update.PromptsOffer, bool) { close(at); <-on; return offer() }
	go func() { u.AskPrompts(); close(done) }()
	<-at
	u.RemovePrompts() // not told yet
	close(on)
	<-done
	if removed != 0 {
		t.Fatal("removed before the owner was told")
	}

	offerPrompts = offer
	at, on, done = make(chan struct{}), make(chan struct{}), make(chan struct{})
	removePrompts = func(string) (int64, error) { removed++; close(at); <-on; return 1 << 20, nil }
	go func() { u.RemovePrompts(); close(done) }()
	<-at
	u.AskPrompts()
	u.RemovePrompts()
	close(on)
	<-done
	if removed != 1 || u.promptsAsked != "" || !strings.Contains(u.status.Get(), "removed, 1 MB freed") {
		t.Errorf("removed %d times, a yes still open: %v, status %q", removed, u.promptsAsked != "", u.status.Get())
	}
}

// Home Assistant cuts a state, and the end says how to go ahead.
func TestThePromptsTextIsShownWhole(t *testing.T) {
	for _, size := range []int64{0, 21 << 20, 999 << 20} {
		if text := promptsText(size); component.Fit(text) != text {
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
