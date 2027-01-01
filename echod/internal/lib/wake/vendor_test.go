package wake

import (
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"
)

// The unit's own Amazon engine's words are offered for the assistant slots and to Home Assistant,
// after ours and before add-ons, are never shadowed by an offer, and never count as disk models.
func TestVendorModelsInLibrary(t *testing.T) {
	lib := NewLibrary(t.TempDir())
	v0 := lib.Version()
	lib.SetVendorWords([]Model{{ID: "vendor_alexa", Phrase: "Alexa (Amazon's engine)", Languages: []string{"en"}}})
	if lib.Version() == v0 {
		t.Fatal("Version did not advance")
	}
	v1 := lib.Version()
	lib.SetVendorWords([]Model{{ID: "vendor_alexa", Phrase: "Alexa (Amazon's engine)", Languages: []string{"en"}}})
	if lib.Version() != v1 {
		t.Error("Version advanced for the same list")
	}
	if len(lib.Ours()) != 0 {
		t.Fatal("vendor words counted as disk models")
	}
	lib.SetAddonWords([]Model{{ID: "addon_x_alexa", Phrase: "Alexa (Amazon's engine)", Addon: "x"}, {ID: "addon_x_jarvis", Phrase: "Jarvis (X)", Addon: "x"}})
	got := lib.AssistantModels()
	if len(got) != 3 || got[0].ID != "vendor_alexa" || got[0].Kind != KindVendor {
		t.Fatalf("AssistantModels = %+v", got)
	}
	lib.Offered([]esphome.ExternalWakeWord{
		{ID: "vendor_alexa", Phrase: "Fake", TrainedLanguages: []string{"en"}},
		{ID: "ha_alexa", Phrase: "Alexa (Amazon's engine)", TrainedLanguages: []string{"en"}},
	})
	words, shadowed := lib.Advertise()
	phrases := map[string]string{}
	for _, w := range words {
		phrases[w.Phrase] = w.ID
	}
	if phrases["Alexa (Amazon's engine)"] != "vendor_alexa" || phrases["Jarvis (X)"] != "addon_x_jarvis" || shadowed != 1 {
		t.Fatalf("Advertise = %+v (shadowed %d)", words, shadowed)
	}
	if _, ok := phrases["Fake"]; ok {
		t.Error("an offer with the vendor prefix was advertised")
	}
	lib.SetVendorWords(nil)
	if m := lib.AssistantModels(); len(m) != 2 {
		t.Fatalf("after clearing: %+v", m)
	}
}

// Uploads and Home Assistant offers cannot take the vendor prefix.
func TestVendorPrefixReserved(t *testing.T) {
	if !reservedID("vendor_alexa") || !reservedID("addon_a_b") || reservedID("alexa") {
		t.Fatal("reservedID")
	}
}
