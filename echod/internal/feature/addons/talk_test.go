package addons

import (
	"slices"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// An add-on hears the room only under the words its owner agreed to for where the sound goes, and other
// words for that are agreed to on the setup page alone.
func TestTalkIsGrantedWithWhereTheSoundGoes(t *testing.T) {
	caps := []string{addonapi.CapSpeak, addonapi.CapTalk}
	g := APIGrant{Man: catalog.Manifest{Capabilities: caps, Talk: &addonapi.TalkTerms{Sends: "Nowhere"}},
		Agreed: catalog.Asks{Capabilities: caps, TalkSends: "Nowhere"}}
	if got := g.Capabilities(); !slices.Equal(got, caps) {
		t.Errorf("as agreed: %v", got)
	}
	was := g.Agreed
	g.Man.Talk = &addonapi.TalkTerms{Sends: "To Example AI"}
	if got := g.Capabilities(); !slices.Equal(got, caps[:1]) {
		t.Errorf("under other words: %v", got)
	}
	now := was
	now.TalkSends = "To Example AI"
	if now.OnlyOrdinary(was, OrdinaryCapability) {
		t.Error("other words can be agreed to from Home Assistant")
	}
	g.Agreed = merged(was, now)
	if got := g.Capabilities(); !slices.Equal(got, caps) {
		t.Errorf("agreed to again: %v", got)
	}
}
