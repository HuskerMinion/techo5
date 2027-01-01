package setup

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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
	offerPart(w, "tok", handover{offer: houseword.Ask{ID: "abc", From: "<b>Kitchen</b>", Address: "192.0.2.7", Code: "042 917"}})
	got := w.Body.String()
	for _, want := range []string{"<strong>&lt;b&gt;Kitchen&lt;/b&gt;</strong>, at 192.0.2.7, offers this device its house word",
		`margin:.2em 0">042 917</p>`, "If nobody pressed Add to this house there just now",
		`name="what" value="house-decline"`, `name="id" value="abc"`} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %s", want, got)
		}
	}
	if strings.Contains(got, "<b>Kitchen") {
		t.Error("the name put markup on the page")
	}
	w = httptest.NewRecorder()
	offerPart(w, "tok", handover{offer: houseword.Ask{ID: "abc", From: "Kitchen", Code: "042 917", Allowed: true}})
	if !strings.Contains(w.Body.String(), "Waiting for Kitchen to send the word") {
		t.Errorf("allowed: %s", w.Body.String())
	}
	w = httptest.NewRecorder()
	offerPart(w, "tok", handover{})
	if !strings.Contains(w.Body.String(), "Add to this house") || !strings.Contains(w.Body.String(), `value="house-join"`) ||
		!strings.Contains(w.Body.String(), "type the house word above instead") {
		t.Errorf("no offer: %s", w.Body.String())
	}
	w = httptest.NewRecorder()
	offerPart(w, "tok", handover{joinOpen: "3:04 PM"})
	if !strings.Contains(w.Body.String(), "until 3:04 PM") || !strings.Contains(w.Body.String(), "type the house word above instead") {
		t.Errorf("open to join: %s", w.Body.String())
	}
}

// Decline names an offer that is not there: the page says so.
func TestDecliningNothing(t *testing.T) {
	if got := saveHandover(t.Context(), "house-decline", "", "", "nothing"); got == "" {
		t.Error("declined an offer that is not there")
	}
	if got := saveHandover(t.Context(), "house-send", "", "", ""); !strings.Contains(got, "ended") {
		t.Errorf("send with nothing being added: %q", got)
	}
}

// An offer from somewhere the device of that name is not is flagged on the page, and the way to answer
// it is the device's own: a tap on a screen, or the button while the ring pulses green.
func TestAnOfferFromElsewhereIsFlagged(t *testing.T) {
	w := httptest.NewRecorder()
	offerPart(w, "tok", handover{offer: houseword.Ask{ID: "abc", From: "Kitchen", Address: "192.0.2.99", Code: "042 917", Elsewhere: true}})
	got := w.Body.String()
	if !strings.Contains(got, "<strong>Kitchen is not at 192.0.2.99 on the network</strong>") {
		t.Errorf("not flagged: %s", got)
	}
	w = httptest.NewRecorder()
	offerPart(w, "tok", handover{offer: houseword.Ask{ID: "abc", From: "Kitchen", Address: "192.0.2.99", Code: "042 917", Elsewhere: true, Doubled: true}})
	if d := w.Body.String(); !strings.Contains(d, "Another device on the network answers to Kitchen too") || strings.Contains(d, "is not at") {
		t.Errorf("two devices on the name: %s", d)
	}
	how := "while its ring pulses green"
	if hasScreen {
		how = "Tap <strong>Allow</strong> on this device's screen"
	}
	if !strings.Contains(got, how) {
		t.Errorf("no %q in %s", how, got)
	}
}

// Send is on the house's page only once the new device has allowed it; before that the page says it has
// not, and the address of the device being added is said either way.
func TestSendOnlyOnceAllowed(t *testing.T) {
	g := houseword.Giving{Device: "Den", Address: "192.0.2.5", Code: "042 917", Until: time.Now().Add(time.Minute)}
	w := httptest.NewRecorder()
	givingPart(w, "tok", handover{word: true, giving: g})
	got := w.Body.String()
	if strings.Contains(got, `value="house-send"`) || !strings.Contains(got, "Den has not allowed it yet") ||
		!strings.Contains(got, "<strong>Adding Den</strong>, at 192.0.2.5") || !strings.Contains(got, `value="house-cancel"`) {
		t.Errorf("not allowed yet: %s", got)
	}
	g.Allowed = true
	w = httptest.NewRecorder()
	givingPart(w, "tok", handover{word: true, giving: g})
	if got := w.Body.String(); !strings.Contains(got, `value="house-send"`) || !strings.Contains(got, "If nobody allowed it on Den just now") {
		t.Errorf("allowed: %s", got)
	}
}

// A device nearby is listed with its address, which Add carries, and with what the network says that is
// not right about it.
func TestNearbyWithAddressAndWarnings(t *testing.T) {
	w := httptest.NewRecorder()
	givingPart(w, "tok", handover{word: true, nearby: []houseword.Near{
		{Name: "Den", Address: "192.0.2.5", Others: []string{"192.0.2.66"}, Was: "192.0.2.4"},
		{Name: "Attic", Address: "192.0.2.8"},
	}})
	got := w.Body.String()
	for _, want := range []string{`name="at" value="192.0.2.5"`, "<strong>Den</strong>, at 192.0.2.5",
		"Another device on the network answers to Den too</strong>, at 192.0.2.66", "Den was at 192.0.2.4 a few minutes ago",
		`name="at" value="192.0.2.8"`} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %s", want, got)
		}
	}
	if strings.Count(got, `class="banner bad"`) != 2 {
		t.Errorf("warned of a device with nothing to warn of: %s", got)
	}
}

// The card looks again by itself while something can move, and only says so to a browser let in; what it
// asks for is not the page being used.
func TestTheHouseCardLooksAgain(t *testing.T) {
	f, c := in(t)
	if w := get(f, "/setup/house/state", nil); w.Code != http.StatusForbidden {
		t.Errorf("with no session: %d", w.Code)
	}
	w := get(f, "/setup/house/state", c)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"key":"`) {
		t.Fatalf("let in: %d %s", w.Code, w.Body.String())
	}
	if !watching["/setup/house/state"] {
		t.Error("asking counts as using the page")
	}
	// Nothing can move with no word and the device not open to join: no script.
	rec := httptest.NewRecorder()
	handoverPart(rec, "tok", "")
	if strings.Contains(rec.Body.String(), "/setup/house/state") {
		t.Error("looks again with nothing to wait for")
	}
	// A device with the word waits for a device to be listed even with none yet, and the key the page
	// has is the one asked for until what it shows changes.
	if !(handover{word: true}).waits() {
		t.Error("a house card with nothing listed yet does not look again")
	}
	if (handover{word: true}).key() != handoverNow("w").key() {
		t.Error("the key of a card with nothing listed is not the one asked for")
	}
	s := handover{word: true, nearby: []houseword.Near{{Name: "Den", Address: "192.0.2.5"}}}
	if !s.waits() || s.key() != (handover{word: true, nearby: []houseword.Near{{Name: "Den", Address: "192.0.2.5"}}}).key() ||
		s.key() == (handover{word: true}).key() {
		t.Error("keys")
	}
	rec = httptest.NewRecorder()
	lookAgain(rec, s.key())
	if !strings.Contains(rec.Body.String(), s.key()) || !strings.Contains(rec.Body.String(), "#sec-house") {
		t.Errorf("script %s", rec.Body.String())
	}
}
