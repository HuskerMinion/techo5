//go:build !panel

package setup

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
)

// What the consent screen of an add-on of the owner's own says above the warning, word for word as
// the plan on #966 has it: not from the catalog, and not looked over. Changing it is a decision.
func TestTheOwnAddonWarningSaysItPlainly(t *testing.T) {
	text := strings.Join(strings.Fields(addonWarningFor(true)), " ")
	want := "<p><strong>This add-on is not from TECHO5's catalog and has not been looked over.</strong> It comes from " +
		"the address you gave, and nobody but you vouches for it.</p>"
	if !strings.HasPrefix(text, want) {
		t.Errorf("the warning starts\n%s\nnot\n%s", text, want)
	}
	if !strings.Contains(text, "Add-ons run on this device with access to its microphones") {
		t.Errorf("the warning every install shows is not below it:\n%s", text)
	}
	if addonWarningFor(false) != addonWarning() {
		t.Error("a catalog add-on's warning changed")
	}
}

func ownSeen() addons.OwnListing {
	return addons.OwnListing{
		URL: "https://example.net/mine/entry.json?token=s3cret", From: "https://example.net/mine/<b>/entry.json?…",
		Addon: catalog.Addon{ID: "mine", Name: "Mine <b>", Author: "Me & <i>", Summary: "Does <script>.",
			Repo: "https://github.com/example/mine"},
		Version: catalog.Version{Version: "0.1.0", MinTECHO5: map[string]string{"show": "v1.6.73"},
			Ports:    []catalog.Port{{Proto: "tcp", Port: 32500, Why: "control <x>"}},
			MemoryMB: 40, DiskMB: 12, API: 1, Capabilities: []string{"speak"}},
		Shown: "abc123",
	}
}

// An entry fetched is shown with where it came from, everything it asks for, that it is not from the
// catalog, the warning and the box, all above the button that installs it; and nothing of the entry is
// written into the page unescaped.
func TestAnOwnEntryShowsTheConsentScreen(t *testing.T) {
	w := httptest.NewRecorder()
	addonsOwnSeen(w, "tok", ownSeen())
	body := strings.Join(strings.Fields(w.Body.String()), " ")
	for _, want := range []string{
		`name="what" value="addon-own-install"`, `name="shown" value="abc123"`, `name="token" value="tok"`,
		"Your own", "From <code>https://example.net/mine/&lt;b&gt;/entry.json?…</code>",
		"This add-on is not from TECHO5's catalog", "Add-ons run on this device",
		"I understand the risk and want to install <strong>Mine &lt;b&gt;</strong> by <strong>Me &amp; &lt;i&gt;</strong>.",
		`name="understood" value="yes" required`,
		"32500/tcp (control &lt;x&gt;)", "Runs as a user of its own, not as root.", "about 40 MB of memory and 12 MB of storage",
		`name="what" value="addon-own-forget"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("lacks %q:\n%s", want, body)
		}
	}
	for _, not := range []string{"<script>", "Mine <b>", "<i>", "control <x>", "Runs as root", "s3cret", "token="} {
		if strings.Contains(body, not) {
			t.Errorf("holds %q:\n%s", not, body)
		}
	}
	warn, catalogWarn, button := strings.Index(body, "not from TECHO5"), strings.Index(body, "Add-ons run on this device"), strings.Index(body, "<button")
	if warn < 0 || catalogWarn < warn || button < catalogWarn {
		t.Error("the order is not: not from the catalog, the warning, the button")
	}
}

// An installed add-on of the owner's own says so on its closed row and in it, with where its entry is
// and the button that checks it; a catalog add-on's row has none of it.
func TestAnInstalledOwnAddonIsMarked(t *testing.T) {
	own := addons.Status{ID: "mine", Name: "Mine", Author: "Me", Version: "0.1.0", Enabled: true, State: addons.StateRunning,
		Own: true, OwnURL: "http://laptop.local:8000/<y>/entry.json?…"}
	w := httptest.NewRecorder()
	addonsInstalled(w, "tok", addons.Get(), []addons.Status{own})
	body := strings.Join(strings.Fields(w.Body.String()), " ")
	for _, want := range []string{
		`<span class="tags"><span class="tag">Your own</span></span>`,
		"Not from the catalog, and not looked over.",
		"<code>http://laptop.local:8000/&lt;y&gt;/entry.json?…</code>",
		`name="what" value="addon-own-check"`, `name="id" value="mine"`, "Check its entry for an update",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "The catalog now lists") || strings.Contains(body, "<y>") {
		t.Errorf("says the catalog lists it, or holds its address unescaped:\n%s", body)
	}

	// The catalog has come to list its id; the last check failed.
	own.InCatalog, own.OwnProblem = true, "addons: fetching the entry: <no>"
	w = httptest.NewRecorder()
	addonsInstalled(w, "tok", addons.Get(), []addons.Status{own})
	body = w.Body.String()
	if !strings.Contains(body, "The catalog now lists an add-on with this ID.") || !strings.Contains(body, "never updated or replaced from the catalog") {
		t.Errorf("does not say what happens now the catalog lists it:\n%s", body)
	}
	if !strings.Contains(body, "Its entry could not be checked: fetching the entry: &lt;no&gt;") {
		t.Errorf("does not say the check failed:\n%s", body)
	}

	// A check that found nothing newer says when.
	own.OwnProblem, own.OwnChecked = "", time.Date(2026, 12, 11, 9, 30, 0, 0, time.Local)
	w = httptest.NewRecorder()
	addonsInstalled(w, "tok", addons.Get(), []addons.Status{own})
	if !strings.Contains(w.Body.String(), "Its entry was checked at 09:30: nothing newer.") {
		t.Errorf("does not say when it was checked:\n%s", w.Body.String())
	}

	// An update that asks for more shows the consent screen again, not from the catalog first.
	// It says where the entry is and the start of the new program's hash, above the button.
	own.Update = &addons.Offer{Version: "0.2.0", More: []string{"port 32600/tcp"}, Shown: "def456",
		SHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}
	const says = "From its entry at <code>http://laptop.local:8000/&lt;y&gt;/entry.json?…</code>. The new program's SHA-256 starts <code>0123456789ab</code>."
	w = httptest.NewRecorder()
	addonsInstalled(w, "tok", addons.Get(), []addons.Status{own})
	body = w.Body.String()
	if !strings.Contains(body, "not from TECHO5's catalog") || !strings.Contains(body, `name="understood"`) || !strings.Contains(body, `value="addon-update"`) {
		t.Errorf("an update asking for more:\n%s", body)
	}
	if i, j := strings.Index(body, says), strings.LastIndex(body, ">Update<"); i < 0 || j < i || strings.Contains(body, "0123456789abc") {
		t.Errorf("an update asking for more does not say what it installs, above its button:\n%s", body)
	}
	// One that asks for nothing more is one press, and says the same above it.
	own.Update.More = nil
	w = httptest.NewRecorder()
	addonsInstalled(w, "tok", addons.Get(), []addons.Status{own})
	body = w.Body.String()
	if i, j := strings.Index(body, says), strings.LastIndex(body, ">Update<"); i < 0 || j < i {
		t.Errorf("an update asking for nothing more does not say what it installs, above its button:\n%s", body)
	}

	catalogs := addons.Status{ID: "techo5-plex", Name: "Plex player", Author: "HuskerMinion", Version: "0.1.0", Enabled: true, State: addons.StateRunning,
		Update: &addons.Offer{Version: "0.2.0", Shown: "def456"}}
	w = httptest.NewRecorder()
	addonsInstalled(w, "tok", addons.Get(), []addons.Status{catalogs})
	if body := w.Body.String(); strings.Contains(body, "Your own") || strings.Contains(body, "addon-own-check") || strings.Contains(body, "SHA-256") {
		t.Errorf("a catalog add-on's row is marked as the owner's own:\n%s", body)
	}
}

// A form sent without the box installs nothing, nor does one for an entry the card is not showing.
func TestAnOwnInstallWithoutTheBoxOrTheEntryIsRefused(t *testing.T) {
	post := func(v url.Values) string {
		r := httptest.NewRequest("POST", "/setup/save", strings.NewReader(v.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return saveAddonOwnInstall(r)
	}
	if problem := post(url.Values{"shown": {"abc123"}}); !strings.Contains(problem, "tick the box") {
		t.Errorf("an install without the box: %q", problem)
	}
	if problem := post(url.Values{"shown": {"abc123"}, "understood": {"yes"}}); !strings.Contains(problem, "not the one this page showed") {
		t.Errorf("an install of an entry nothing fetched: %q", problem)
	}
	if problem := post(url.Values{"understood": {"yes"}}); problem == "" {
		t.Error("an install that names nothing shown was taken")
	}
	r := httptest.NewRequest("POST", "/setup/save", strings.NewReader(url.Values{"id": {"../../etc"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if problem := saveAddonOwnCheck(r); problem == "" {
		t.Error("a check of something that cannot be an add-on was taken")
	}
	r = httptest.NewRequest("POST", "/setup/save", strings.NewReader(url.Values{"url": {"ftp://example.net/entry.json"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if problem := saveAddonOwnLook(r); !strings.Contains(problem, "https://") {
		t.Errorf("an address that is neither https nor http: %q", problem)
	}
}

// The forms are the page's own: each has a save behind the page's token and let-in like every other,
// comes back to the Add-ons card on System, and is not a card whose settings travel to other devices.
func TestTheOwnAddonFormsAreThePagesOwn(t *testing.T) {
	for _, what := range []string{"addon-own-look", "addon-own-install", "addon-own-forget", "addon-own-check"} {
		if sectionOf(what) != "addons" || tabFor[what] != "system" {
			t.Errorf("%s comes back to %s on %s", what, sectionOf(what), tabFor[what])
		}
		if _, ok := saves[what]; !ok {
			t.Errorf("%s has no save", what)
		}
		if _, travels := alsoOnCards[what]; travels {
			t.Errorf("%s is sent on to other devices", what)
		}
	}
}

// The address typed is not kept with a refused form to be written back into the page: it may hold a
// token, and the page never shows one.
func TestTheOwnEntryAddressIsNotStashed(t *testing.T) {
	var s rejectedForms
	s.keep("tok", "addon-own-look", url.Values{"url": {"https://example.net/entry.json?token=s3cret"}, "what": {"addon-own-look"}})
	if form, ok := s.take("tok", tabFor["addon-own-look"]); ok {
		if _, kept := form.fields["url"]; kept {
			t.Errorf("the address was kept: %v", form.fields)
		}
	}
}
