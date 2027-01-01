package addonapi

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestWakeConstantsAndHelpers(t *testing.T) {
	if !slices.Contains(Capabilities, CapWakeDetect) {
		t.Fatalf("Capabilities lacks %s", CapWakeDetect)
	}
	if got := WakeWordID("my-wake", "hey_jarvis"); got != "addon_my-wake:hey_jarvis" {
		t.Errorf("WakeWordID = %q, want addon_my-wake:hey_jarvis", got)
	}
	// Injectivity: distinct (addonID, localID) pairs never map to the same WakeWordID.
	for _, pair := range [][4]string{
		{"a-b", "c", "a", "b_c"},
		{"custom-wake", "alexa", "custom", "wake_alexa"},
		{"wake-a", "w_0", "wake_a", "w_0"},
	} {
		id1 := WakeWordID(pair[0], pair[1])
		id2 := WakeWordID(pair[2], pair[3])
		if id1 == id2 {
			t.Errorf("WakeWordID collision: (%q,%q) and (%q,%q) both gave %q", pair[0], pair[1], pair[2], pair[3], id1)
		}
	}
	if !ValidWakeLanguageTag("en") || !ValidWakeLanguageTag("en-US") || !ValidWakeLanguageTag("ca-valencia") {
		t.Error("valid language tag rejected")
	}
	for _, bad := range []string{"", "en_US", "en US", "this-language-tag-is-way-too-long"} {
		if ValidWakeLanguageTag(bad) {
			t.Errorf("invalid language tag %q accepted", bad)
		}
	}

	// WakeActiveOf decodes wake.active events and ignores others.
	payload, err := Marshal(WakeActive{Words: []WakeActiveWord{{ID: "jarvis", Slot: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	wa, ok := WakeActiveOf(Event{Event: EventWakeActive, Data: json.RawMessage(payload)})
	if !ok || len(wa.Words) != 1 || wa.Words[0].Slot != 1 || wa.Words[0].ID != "jarvis" {
		t.Fatalf("WakeActiveOf = %+v, %v", wa, ok)
	}
	if _, ok := WakeActiveOf(Event{Event: EventMicState, Data: json.RawMessage(payload)}); ok {
		t.Error("WakeActiveOf accepted non-wake.active event")
	}
}

func TestWakeWireRoundTrip(t *testing.T) {
	// WakeReport omits offset when nil, and keeps explicit zero when WakeOffset(0) is passed.
	b, err := Marshal(WakeReport{ID: "jarvis", Seq: 42, Score: 0.91, Cutoff: 0.85})
	if err != nil {
		t.Fatal(err)
	}
	var got WakeReport
	if err := Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Offset != nil {
		t.Fatalf("omitted offset decoded as %d, want nil", *got.Offset)
	}

	b, err = Marshal(WakeReport{ID: "jarvis", Seq: 42, Offset: WakeOffset(0), Score: 0.91, Cutoff: 0.85})
	if err != nil {
		t.Fatal(err)
	}
	got = WakeReport{}
	if err := Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Offset == nil || *got.Offset != 0 {
		t.Fatalf("explicit 0 offset decoded as %v, want 0", got.Offset)
	}
}
