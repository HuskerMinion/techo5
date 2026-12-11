package catalog

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

func wakeVersion(v string) Version {
	ver := plexVersion(v)
	ver.MinTECHO5 = map[string]string{"show": "v1.6.99", "spot": "v1.6.99", "dot": "v1.6.99"}
	ver.Ports = nil
	ver.API = addonapi.Version
	ver.Capabilities = []string{addonapi.CapMicListen, addonapi.CapWakeDetect}
	ver.Requires = []string{addonapi.LevelAPI1, addonapi.LevelMic1, addonapi.LevelWake1}
	return ver
}

// wake.detect requires mic.listen and the wake1 catalog feature, and runs on every Linux family.
func TestWakeDetectCatalogRules(t *testing.T) {
	if !slices.Contains(Features, addonapi.LevelWake1) {
		t.Fatalf("Features lacks %q", addonapi.LevelWake1)
	}

	// Valid catalog entry with mic.listen + wake.detect and api1 + mic1 + wake1 parses cleanly.
	a := plex()
	a.Versions = []Version{wakeVersion("0.2.0")}
	c := Catalog{Format: 2, Serial: 4, Addons: []Addon{a}}
	b, _ := json.Marshal(c)
	got, err := Parse(b)
	if err != nil {
		t.Fatalf("valid wake1 catalog refused: %v", err)
	}
	v := got.Addons[0].Versions[0]
	for _, dev := range []Device{
		{Family: "show", Board: "cronos", Running: "v1.6.99", Arch: "arm"},
		{Family: "spot", Board: "rook", Running: "v1.6.99", Arch: "arm"},
		{Family: "dot", Board: "biscuit", Running: "v1.6.99", Arch: "arm"},
	} {
		if ok, why := v.RunsOn(dev); !ok {
			t.Errorf("%s/%s: RunsOn refused: %s", dev.Family, dev.Board, why)
		}
	}

	// wake.detect without mic.listen is refused everywhere.
	if err := ValidCapabilities([]string{addonapi.CapWakeDetect}); err == nil || !strings.Contains(err.Error(), addonapi.CapMicListen) {
		t.Errorf("ValidCapabilities(wake.detect alone) = %v, want error naming mic.listen", err)
	}
	rawManifest := `{"id":"techo5-wake","version":"0.1.0","command":["techo5-wake"],"ports":[],"memory_mb":32,"api":1,"capabilities":["wake.detect"]}`
	if _, err := ParseManifest([]byte(rawManifest)); err == nil || !strings.Contains(err.Error(), addonapi.CapMicListen) {
		t.Errorf("ParseManifest(wake.detect alone) = %v, want error naming mic.listen", err)
	}

	// wake.detect without wake1 in requires is refused.
	bad := wakeVersion("0.2.0")
	bad.Requires = []string{addonapi.LevelAPI1, addonapi.LevelMic1}
	c.Addons[0].Versions = []Version{bad}
	b, _ = json.Marshal(c)
	if _, err := Parse(b); err == nil || !strings.Contains(err.Error(), addonapi.LevelWake1) {
		t.Errorf("missing wake1 in requires: %v, want error naming wake1", err)
	}

	// Requiring wake1 without wake.detect is refused.
	unused := wakeVersion("0.2.0")
	unused.Capabilities = []string{addonapi.CapMicListen}
	unused.Requires = []string{addonapi.LevelAPI1, addonapi.LevelMic1, addonapi.LevelWake1}
	c.Addons[0].Versions = []Version{unused}
	b, _ = json.Marshal(c)
	if _, err := Parse(b); err == nil || !strings.Contains(err.Error(), addonapi.LevelWake1) {
		t.Errorf("unused wake1 in requires: %v, want error naming wake1", err)
	}

	// An older build that does not know wake1 skips the wake1 version rather than refusing the catalog.
	older := plexVersion("0.1.0")
	c.Addons[0].Versions = []Version{wakeVersion("0.2.0"), older}
	b, _ = json.Marshal(c)
	saved := Features
	defer func() { Features = saved }()
	Features = slices.DeleteFunc(slices.Clone(saved), func(f string) bool { return f == addonapi.LevelWake1 })
	parsed, err := Parse(b)
	if err != nil {
		t.Fatalf("older build refused catalog with wake1 version: %v", err)
	}
	if len(parsed.Addons[0].Versions) != 1 || parsed.Addons[0].Versions[0].Version != "0.1.0" {
		t.Errorf("older build kept %+v, want only 0.1.0", parsed.Addons[0].Versions)
	}
	if !slices.Contains(parsed.Addons[0].Skipped, "0.2.0") {
		t.Errorf("older build skipped %v, want 0.2.0", parsed.Addons[0].Skipped)
	}
}

// wake.detect is pinned by Shown and triggers re-consent when added on an update.
func TestWakeDetectShownAndReconsent(t *testing.T) {
	a := plex()
	micOnly := wakeVersion("0.1.0")
	micOnly.Capabilities = []string{addonapi.CapMicListen}
	micOnly.Requires = []string{addonapi.LevelAPI1, addonapi.LevelMic1}

	withWake := wakeVersion("0.2.0")

	if Shown(a, micOnly) == Shown(a, withWake) {
		t.Fatal("Shown hash did not change when wake.detect was added")
	}

	more := withWake.Asks("arm").More(micOnly.Asks("arm"))
	want := "the " + addonapi.CapWakeDetect + " capability"
	if !slices.Contains(more, want) {
		t.Errorf("More = %v, want %q", more, want)
	}

	// Keeping wake.detect across an update asks for nothing new.
	if same := withWake.Asks("arm").More(withWake.Asks("arm")); len(same) != 0 {
		t.Errorf("unchanged update More = %v, want empty", same)
	}
}
