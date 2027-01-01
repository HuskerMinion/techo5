package share

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// textRig is newRig with the assistant's text there too, and the log kept.
func textRig(t *testing.T, here string) (*rig, *bytes.Buffer) {
	t.Helper()
	r := newRig(t)
	own := entities // newRig's, put back by its own clean-up
	entities = func(id string) (esphome.Entity, bool) {
		if id == AssistantKnows {
			return AssistantText(), true
		}
		return own(id)
	}
	if err := config.Set().Brain().Set(config.Brain{LLM: "http://198.51.100.7/v1", Model: "m", Prompt: here}); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Brain().SetKey("a-key"); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(was) })
	return r, &log
}

func prompt() string { return config.Get().Brain.Prompt }

func TestTheAssistantsTextIsTakenAlone(t *testing.T) {
	r, log := textRig(t, "our old words")
	link(t, AssistantKnows, "Office")
	const text = "Call me Captain.\r\nThe <good> cups are upstairs & \"safe\". 說😀"
	if got := r.receive(t, "Office", set(AssistantKnows, text, 1, "Office")); got[AssistantKnows] != Applied {
		t.Fatal(got)
	}
	b := config.Get().Brain
	if b.Prompt != text || b.Key != "a-key" || b.LLM != "http://198.51.100.7/v1" || b.Model != "m" {
		t.Errorf("%+v", b)
	}
	if s := log.String(); strings.Contains(s, "Captain") || strings.Contains(s, "old words") || !strings.Contains(s, "characters") {
		t.Errorf("the log: %s", s)
	}
}

func TestATextNotTaken(t *testing.T) {
	r, log := textRig(t, "mine")
	link(t, AssistantKnows, "Office")
	full := strings.Repeat("說", config.PromptMost)
	for i, bad := range []string{full + "x", "a\x00b", "a\x1b[2Jb"} {
		if got := r.receive(t, "Office", set(AssistantKnows, bad, uint64(i+1), "Office")); got[AssistantKnows] != BadValue {
			t.Errorf("%d: %v", i, got)
		}
	}
	if got := r.receive(t, "Porch", set(AssistantKnows, "theirs", 1, "Porch")); got[AssistantKnows] != NotLinked {
		t.Error(got)
	}
	if prompt() != "mine" || strings.Contains(log.String(), "theirs") {
		t.Errorf("%q, %s", prompt(), log)
	}
	if got := r.receive(t, "Office", set(AssistantKnows, full, 1, "Office")); got[AssistantKnows] != Applied || prompt() != full {
		t.Errorf("a full text: %v", got)
	}
	if err := config.Set().Share().Update(func(s *config.Share) { s.Keep = []string{AssistantKnows} }); err != nil {
		t.Fatal(err)
	}
	if got := r.receive(t, "Office", message{Kind: "copy", Items: []item{{ID: AssistantKnows, Value: "x", N: 9}}}); got[AssistantKnows] != Kept || prompt() != full {
		t.Errorf("kept: %v", got)
	}
}

// Two devices linked with no change numbered yet: whichever has a text keeps it, whoever sends first and
// whatever their names; two texts settle by name, as any other setting does.
func TestLinkingNeverClearsAText(t *testing.T) {
	for _, tc := range []struct{ here, there, from, want, outcome string }{
		{"mine", "", "Office", "mine", Older}, // Office is after Kitchen
		{"mine", "", "Attic", "mine", Older},
		{"", "theirs", "Office", "theirs", Applied},
		{"", "theirs", "Attic", "theirs", Applied},
		{"mine", "theirs", "Office", "theirs", Applied},
	} {
		r, _ := textRig(t, tc.here)
		link(t, AssistantKnows, tc.from)
		if got := r.receive(t, tc.from, set(AssistantKnows, tc.there, 0, tc.from)); got[AssistantKnows] != tc.outcome || prompt() != tc.want {
			t.Errorf("%+v: %v, %q", tc, got, prompt())
		}
	}
	// Cleared on purpose, later: cleared everywhere.
	r, _ := textRig(t, "mine")
	link(t, AssistantKnows, "Office")
	if got := r.receive(t, "Office", set(AssistantKnows, "", 1, "Office")); got[AssistantKnows] != Applied || prompt() != "" {
		t.Errorf("cleared there: %v, %q", got, prompt())
	}
}

func TestAChangedTextGoesOut(t *testing.T) {
	r, _ := textRig(t, "one")
	link(t, AssistantKnows, "Office")
	r.f.watch(context.Background())
	if err := config.Set().Brain().SetPrompt("two"); err != nil {
		t.Fatal(err)
	}
	r.f.watch(context.Background())
	waitFor(t, func() bool { return len(r.sentTo("Office")) == 1 })
	if it := r.sentTo("Office")[0].Items; len(it) != 1 || it[0].Value != "two" || it[0].N != 1 {
		t.Errorf("%+v", it)
	}
}

// A device asked what it has does not say the text, and "all" does not send it: only its own name does.
func TestATextGoesOnlyWhereItIsPicked(t *testing.T) {
	r, _ := textRig(t, "ours")
	body, _ := json.Marshal(message{Kind: "get", Items: []item{{ID: AssistantKnows}, {ID: "bass"}}})
	raw, err := r.f.receive("Office", body)
	if err != nil || strings.Contains(string(raw), "ours") || !strings.Contains(string(raw), "bass") {
		t.Errorf("%s, %v", raw, err)
	}
	if all := pickIDs("all"); slices.Contains(all, AssistantKnows) || !slices.Contains(all, "bass") {
		t.Error("all has the text, or not the rest")
	}
	if got := pickIDs("bass, " + AssistantKnows); !slices.Contains(got, AssistantKnows) {
		t.Errorf("by name: %v", got)
	}
}
