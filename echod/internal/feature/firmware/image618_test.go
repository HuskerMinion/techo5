package firmware

import (
	"errors"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/update"
)

// A consent card is not a failure: it goes to the card and the notice, with no failure event.
func TestAConsentCardIsShownNotReportedAsAFailure(t *testing.T) {
	u := Get()
	restore := FailForTests("")
	defer restore()
	err := &update.ConsentNeededError{Offer: update.MigrationOffer{Mode: update.ModeUSBOnly, Text: "card text", ID: "x"}}
	if !u.consentNeeded(update.Manifest{Version: "9.9.9"}, err) {
		t.Fatal("not recognized")
	}
	if got := u.Failed(); got != "card text" {
		t.Errorf("card %q", got)
	}
	if got := u.image.notice.Get(); !strings.Contains(got, "card text") {
		t.Errorf("notice %q", got)
	}
	if u.consentNeeded(update.Manifest{}, errors.New("update: something else")) {
		t.Error("another error taken for a consent card")
	}
}

// Without an offer on the card a consent press does nothing but say so.
func TestAConsentWithoutAnOfferDoesNothing(t *testing.T) {
	u := Get()
	u.Consent(update.ModeUSBOnly)
	if got := u.image.notice.Get(); !strings.Contains(got, "nothing to consent to") {
		t.Errorf("notice %q", got)
	}
}

// Only a unit with image slots gets the extra actions.
func TestImageActionsOnlyOnAnImageUnit(t *testing.T) {
	if !update.ImageMode() && len(Get().imageEntityList()) != 0 {
		t.Error("image actions on a unit without image slots")
	}
}
