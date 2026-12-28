package catalog

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// talk (talk1) says where the sound goes, asks again for other words for that, never through Home
// Assistant, and is skipped by devices built before it rather than refusing the catalog.
func TestTalkVersion(t *testing.T) {
	talks := func(v *Version) {
		v.Capabilities = append(v.Capabilities, addonapi.CapTalk)
		v.Requires = append(v.Requires, addonapi.LevelTalk1)
		v.Talk = &addonapi.TalkTerms{Sends: "To Example AI"}
	}
	parse := func(change func(v *Version)) ([]byte, error) {
		c := valid()
		a := meals()
		talks(&a.Versions[0])
		change(&a.Versions[0])
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		_, err := ParseKnown(b)
		return b, err
	}
	b, err := parse(func(*Version) {})
	if err != nil {
		t.Fatal(err)
	}
	drop := func(s []string, x string) []string {
		return slices.DeleteFunc(s, func(c string) bool { return c == x })
	}
	for name, change := range map[string]func(v *Version){
		"no talk1":             func(v *Version) { v.Requires = drop(v.Requires, addonapi.LevelTalk1) },
		"no capability":        func(v *Version) { v.Capabilities = drop(v.Capabilities, addonapi.CapTalk) },
		"nothing on the sound": func(v *Version) { v.Talk = nil },
		"empty words":          func(v *Version) { v.Talk.Sends = " " },
		"hidden words":         func(v *Version) { v.Talk.Sends = "Nowhere\u202e" },
		"too many words":       func(v *Version) { v.Talk.Sends = strings.Repeat("a", addonapi.MaxAssistantSends+1) },
		"talk1 alone": func(v *Version) {
			v.Capabilities, v.Talk = drop(v.Capabilities, addonapi.CapTalk), nil
		},
	} {
		if _, err := parse(change); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	was := Features
	Features = drop(slices.Clone(Features), addonapi.LevelTalk1)
	got, err := Parse(b)
	Features = was
	if err != nil {
		t.Fatalf("refused where talk1 is unknown: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read where talk1 is unknown as %+v", a)
	}

	plain, v := mealsVersion("0.1.0"), mealsVersion("0.2.0")
	talks(&v)
	before := v.Asks("arm")
	if more := before.More(plain.Asks("arm")); !slices.Equal(more, []string{"the talk capability", "where the sound goes: To Example AI"}) {
		t.Errorf("more: %v", more)
	}
	other := v
	other.Talk = &addonapi.TalkTerms{Sends: "To another service"}
	other.HARead = []string{"light.example"}
	if more := other.Asks("arm").More(before); !slices.Contains(more, "where the sound goes: To another service") || other.Asks("arm").OnlyHARead(before) {
		t.Errorf("other words: %v", more)
	}
	other.HARead = v.HARead
	if Shown(meals(), other) == Shown(meals(), v) {
		t.Error("other words left the digest the same")
	}
	if more := v.Asks("arm").More(before); len(more) != 0 {
		t.Errorf("the same again: %v", more)
	}

	m, err := ParseManifest([]byte(strings.TrimSuffix(strings.Replace(mealsManifest, `"entities"],`, `"entities","talk"],`, 1), "}") + `,"talk":{"sends":"To Example AI"}}`))
	if err != nil {
		t.Fatal(err)
	}
	v = mealsVersion("0.1.0")
	talks(&v)
	if err := m.Matches("meals", v, "arm"); err != nil {
		t.Error(err)
	}
	v.Talk.Sends = "Nowhere"
	if m.Matches("meals", v, "arm") == nil {
		t.Error("other words than the catalog's were taken")
	}
}
