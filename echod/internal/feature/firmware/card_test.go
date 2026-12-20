package firmware

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/ygelfand/go-esphome-device/api"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/update"
)

// A manifest as the release build writes it (cmd/mkmanifest, from release.ps1's -Notes): the notes are
// Markdown of a couple of thousand characters, with a heading, a list and non-ASCII text.
const releasedManifest = `{
  "version": "v9.8.7",
  "binaries": {},
  "title": "TECHO5 v9.8.7",
  "notes": "## What's new\n\n- **Wake words from add-ons.** They appear as \"<word> (<add-on>)\" in the lists (#866).\n- A quick answer keeps its first word: \"ausschalten\" is no longer heard as \"Schalte\" — thanks.\n",
  "release_url": "https://github.com/HuskerMinion/techo5/releases/tag/v9.8.7"
}`

// What a release says about itself reaches the update entity whole: the notes as written, and the
// release's own page. Home Assistant reads the notes from this field when the card is opened.
func TestStateCarriesTheReleaseNotesAndLink(t *testing.T) {
	var found update.Manifest
	if err := json.Unmarshal([]byte(releasedManifest), &found); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(found.Notes, "## What's new\n\n- **Wake words") || !strings.HasSuffix(found.Notes, "— thanks.\n") {
		t.Fatalf("the manifest's notes were not read whole: %q", found.Notes)
	}

	u := Get()
	u.publish(found)
	t.Cleanup(func() { u.publish(update.Manifest{Version: layout.Version}) })

	got := u.entity.Get()
	if got.ReleaseSummary != found.Notes {
		t.Errorf("ReleaseSummary = %q, want the manifest's notes %q", got.ReleaseSummary, found.Notes)
	}
	if want := "https://github.com/HuskerMinion/techo5/releases/tag/v9.8.7"; got.ReleaseURL != want {
		t.Errorf("ReleaseURL = %q, want %q", got.ReleaseURL, want)
	}
	if !strings.HasPrefix(got.Title, "TECHO5 (") {
		t.Errorf("Title = %q, want the channel's", got.Title)
	}
}

// Until a manifest has been read (just after a boot, or with the channel out of reach) the card still
// has a link: the latest release's page, on a build that has releases at all.
func TestStateLinksTheLatestReleaseWithoutAManifest(t *testing.T) {
	u := Get()
	got := u.state(update.Manifest{Version: layout.Version})
	if got.ReleaseSummary != "" {
		t.Errorf("ReleaseSummary = %q with no manifest read, want none", got.ReleaseSummary)
	}
	if !update.Published() {
		if got.ReleaseURL != "" {
			t.Errorf("ReleaseURL = %q on a build that publishes no releases, want none", got.ReleaseURL)
		}
		return
	}
	if !strings.HasPrefix(got.ReleaseURL, "https://github.com/HuskerMinion/techo5") || !strings.HasSuffix(got.ReleaseURL, "/releases/latest") {
		t.Errorf("ReleaseURL = %q, want this build's latest release page", got.ReleaseURL)
	}
	if got.ReleaseURL != update.ReleasesPage() {
		t.Errorf("ReleaseURL = %q, want %q", got.ReleaseURL, update.ReleasesPage())
	}
}

// The two fields travel as numbers 9 and 10 of ESPHome's UpdateStateResponse, which is where Home
// Assistant's client reads release_summary and release_url. A library update that moved them would
// blank the card on every device without failing anything else.
func TestUpdateStateWireFields(t *testing.T) {
	fields := (&api.UpdateStateResponse{}).ProtoReflect().Descriptor().Fields()
	for name, number := range map[string]int32{"title": 8, "release_summary": 9, "release_url": 10} {
		f := fields.ByName(protoreflect.Name(name))
		if f == nil {
			t.Errorf("UpdateStateResponse has no %s field", name)
			continue
		}
		if int32(f.Number()) != number {
			t.Errorf("%s is field %d, want %d", name, f.Number(), number)
		}
	}
}

// An offer withdrawn (the channel's manifest expired) leaves the card with the running version as the
// latest, not the release it offered before.
func TestAWithdrawnOfferLeavesNoCard(t *testing.T) {
	u := Get()
	u.mu.Lock()
	u.found = update.Manifest{Version: "v99.0.0"}
	u.mu.Unlock()
	u.publish(update.Manifest{Version: "v99.0.0", Binaries: map[string]update.Binary{"arm": {URL: "u", SHA256: strings.Repeat("a", 64), Size: 1}}})
	u.withdraw()
	t.Cleanup(func() { u.publish(update.Manifest{Version: layout.Version}) })
	if got := u.entity.Get().LatestVersion; got != layout.Version {
		t.Errorf("LatestVersion %q after the offer was withdrawn, want the running %q", got, layout.Version)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.found.Version != "" {
		t.Errorf("the kept offer %q stayed", u.found.Version)
	}
}

// An expired manifest for a channel the device no longer follows leaves the newer channel's offer alone.
func TestAnExpiredAnswerForAChannelLeftKeepsTheOffer(t *testing.T) {
	u := Get()
	t.Cleanup(func() { u.publish(update.Manifest{Version: layout.Version}) })
	following := u.Channel()
	other := update.Dev
	if following == update.Dev {
		other = update.Stable
	}
	u.mu.Lock()
	u.found = update.Manifest{Version: "v99.0.0"}
	u.mu.Unlock()
	u.expiredOn(other)
	u.mu.Lock()
	kept := u.found.Version
	u.mu.Unlock()
	if kept != "v99.0.0" {
		t.Errorf("an expired answer for %s cleared %s's offer", other.Label(), following.Label())
	}
	u.expiredOn(following)
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.found.Version != "" {
		t.Error("an expired answer for the channel followed kept the offer")
	}
}

// Install's own fetch is guarded the same way: an expired answer that arrives after the channel was
// changed leaves the offer the new channel has.
func TestAnInstallsExpiredAnswerForAChannelLeftKeepsTheOffer(t *testing.T) {
	u := Get()
	following := u.Channel()
	other := update.Dev
	if following == update.Dev {
		other = update.Stable
	}
	t.Cleanup(func() {
		config.Set().Update().Channel(following.Label())
		u.publish(update.Manifest{Version: layout.Version})
	})
	saved := fetchManifest
	t.Cleanup(func() { fetchManifest = saved })
	fetchManifest = func(context.Context, update.Channel) (update.Manifest, error) {
		// The owner picks another channel while this fetch is slow; its answer is an expired manifest.
		config.Set().Update().Channel(other.Label())
		return update.Manifest{}, fmt.Errorf("%w: test", update.ErrExpired)
	}
	u.mu.Lock()
	u.found = update.Manifest{Version: "v99.0.0"}
	u.mu.Unlock()
	u.Install(context.Background())
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.found.Version != "v99.0.0" {
		t.Errorf("an expired answer for %s cleared the offer kept for %s", following.Label(), other.Label())
	}
}

// CheckNow says when a check got no answer, so the setup page's "Check now" reports the failure rather
// than "Nothing newer is waiting", and the answer from before stays offered.
func TestCheckNowReportsAFailedFetch(t *testing.T) {
	if !update.Published() {
		t.Skip("a build that publishes no releases never fetches")
	}
	u := Get()
	saved := fetchManifest
	t.Cleanup(func() {
		fetchManifest = saved
		u.publish(update.Manifest{Version: layout.Version})
	})
	fetchManifest = func(context.Context, update.Channel) (update.Manifest, error) {
		return update.Manifest{}, errors.New("test: no route to the channel")
	}
	u.mu.Lock()
	u.found = update.Manifest{Version: "v99.0.0"}
	u.mu.Unlock()
	if err := u.CheckNow(context.Background()); err == nil {
		t.Error("CheckNow = nil after a fetch that failed")
	}
	u.mu.Lock()
	kept := u.found.Version
	u.mu.Unlock()
	if kept != "v99.0.0" {
		t.Errorf("a failed check left %q offered, want the answer from before", kept)
	}
	fetchManifest = func(context.Context, update.Channel) (update.Manifest, error) {
		return update.Manifest{Version: layout.Version}, nil
	}
	if err := u.CheckNow(context.Background()); err != nil {
		t.Errorf("CheckNow = %v after a fetch that worked", err)
	}
}
