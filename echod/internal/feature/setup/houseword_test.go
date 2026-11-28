package setup

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/houseword"
)

// The handover's buttons come back to the house word's card, on its tab.
func TestHandoverFormsComeBackToTheHouseCard(t *testing.T) {
	for _, what := range []string{"house-add", "house-send", "house-cancel", "house-decline", "house-join", "house-join-stop"} {
		if got := back(what, "saved", "1"); !strings.Contains(got, "#sec-house") || !strings.Contains(got, "tab="+formTab("house")) {
			t.Errorf("%s comes back to %s", what, got)
		}
	}
}

// An offer made to this device is shown with its code and a way to decline it, and the name it came with
// puts no markup on the page; none, and the page says where to add the device from.
func TestAnOfferIsShown(t *testing.T) {
	w := httptest.NewRecorder()
	offerPart(w, "tok", houseword.Ask{ID: "abc", From: "<b>Kitchen</b>", Code: "042 917"})
	got := w.Body.String()
	for _, want := range []string{"&lt;b&gt;Kitchen&lt;/b&gt; offers this device its house word", "042 917",
		`name="what" value="house-decline"`, `name="id" value="abc"`} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %s", want, got)
		}
	}
	if strings.Contains(got, "<b>Kitchen") {
		t.Error("the name put markup on the page")
	}
	w = httptest.NewRecorder()
	offerPart(w, "tok", houseword.Ask{ID: "abc", From: "Kitchen", Code: "042 917", Allowed: true})
	if !strings.Contains(w.Body.String(), "Waiting for Kitchen to send the word") {
		t.Errorf("allowed: %s", w.Body.String())
	}
	w = httptest.NewRecorder()
	offerPart(w, "tok", houseword.Ask{})
	if !strings.Contains(w.Body.String(), "Add to this house") || !strings.Contains(w.Body.String(), `value="house-join"`) {
		t.Errorf("no offer: %s", w.Body.String())
	}
}

// Decline names an offer that is not there: the page says so.
func TestDecliningNothing(t *testing.T) {
	if got := saveHandover(t.Context(), "house-decline", "", "nothing"); got == "" {
		t.Error("declined an offer that is not there")
	}
	if got := saveHandover(t.Context(), "house-send", "", ""); !strings.Contains(got, "ended") {
		t.Errorf("send with nothing being added: %q", got)
	}
}
