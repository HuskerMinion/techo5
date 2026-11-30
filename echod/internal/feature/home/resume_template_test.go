package home

import (
	"strings"
	"testing"
)

func TestTheResumeTemplateQuotesWhatItIsGiven(t *testing.T) {
	got := maPlayerTemplate("media_player.kids_room", ` Kid's \ Room `, "")
	if !strings.Contains(got, `set own = 'media_player.kids_room'`) {
		t.Errorf("own player not set:\n%s", got)
	}
	if !strings.Contains(got, `set name = 'kid\'s \\ room'`) {
		t.Errorf("the name is not quoted, lowered and trimmed:\n%s", got)
	}
	if strings.Count(got, "{%-") != strings.Count(got, "-%}") {
		t.Error("the template's tags do not pair up")
	}
}

// The template searches every Music Assistant player, keeps own as the last resort rather than skipping
// it outright (#485: own can be Music Assistant's own player when Home Assistant gave it the clean entity
// id), and renders nothing found as 'none', which Home Assistant takes rather than rejecting the call.
func TestTheResumeTemplateKeepsOwnAsALastResort(t *testing.T) {
	got := maPlayerTemplate("media_player.show8", "Show8", "")
	if strings.Contains(got, "s.entity_id != own") {
		t.Errorf("own is still excluded outright from the search:\n%s", got)
	}
	if !strings.Contains(got, "ns.o") {
		t.Errorf("own is not kept as a last resort:\n%s", got)
	}
	if !strings.HasSuffix(got, "ns.q or ns.p or ns.ph or ns.n or ns.o or 'none' }}") {
		t.Errorf("an empty answer does not fall back to 'none':\n%s", got)
	}
}

// The template carries the HA device name and uses it as a fallback when no player matches the device's
// own name (#672: Music Assistant 2.10 renames its player after the HA device name).
func TestTheResumeTemplateCarriesHADeviceName(t *testing.T) {
	got := maPlayerTemplate("media_player.esszimmer_speaker", "Esszimmer", "Éсszimmer")
	if !strings.Contains(got, "set ha = ") {
		t.Errorf("HA device name not set in template:\n%s", got)
	}
	if !strings.Contains(got, "ns.ph") {
		t.Errorf("HA name fallback slot (ns.ph) missing in template:\n%s", got)
	}
	// name preferred: ns.p comes before ns.ph in the final expression.
	pIdx := strings.Index(got, "ns.p ")
	phIdx := strings.Index(got, "ns.ph")
	if pIdx < 0 || phIdx < 0 || pIdx > phIdx {
		t.Errorf("ns.p (device name match) should appear before ns.ph (HA name match):\n%s", got)
	}
}
