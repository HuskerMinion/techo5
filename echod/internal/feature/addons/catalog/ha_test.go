package catalog

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// haVersion is Meals reading a light and calling two of its actions, which is stage 3: it requires voice1.
func haVersion(v string) Version {
	ver := mealsVersion(v)
	ver.Capabilities = append(ver.Capabilities, "ha.read", "ha.call")
	ver.Requires = append(ver.Requires, "voice1")
	ver.HARead = []string{"light.example", "weather.example:temperature"}
	ver.HACall = []string{"light.turn_on", "light.turn_off"}
	return ver
}

const haManifest = `{"id":"meals","version":"0.1.0","command":["meals"],"ports":[],"root":false,"memory_mb":20,
 "api":1,"capabilities":["commands","speak","timers","settings","entities","ha.read","ha.call"],
 "commands":[{"name":"next"},{"name":"start_cooking"}],
 "settings":{"fields":[{"key":"token","label":"API token","type":"secret"}]},
 "entities":[{"domain":"sensor","id":"step","name":"Step","text":true}],
 "ha_read":["weather.example:temperature","light.example"],"ha_call":["light.turn_off","light.turn_on"]}`

func catalogWith(v Version) []byte {
	c := valid()
	a := meals()
	a.Versions = []Version{v}
	c.Addons = append(c.Addons, a)
	b, _ := json.Marshal(c)
	return b
}

func TestAHomeAssistantVersion(t *testing.T) {
	got, err := ParseKnown(catalogWith(haVersion("0.1.0")))
	if err != nil {
		t.Fatalf("a stage 3 version: %v", err)
	}
	if a, _ := got.Find("meals"); len(a.Versions[0].HARead) != 2 || len(a.Versions[0].HACall) != 2 {
		t.Errorf("read as %+v", a.Versions[0])
	}
	for name, change := range map[string]func(v *Version){
		"no voice1": func(v *Version) { v.Requires = []string{"api1"} },
		"ha_read, no cap": func(v *Version) {
			v.Capabilities = slices.DeleteFunc(v.Capabilities, func(c string) bool { return c == "ha.read" })
		},
		"ha.call, no list":     func(v *Version) { v.HACall = nil },
		"a wildcard":           func(v *Version) { v.HACall = []string{"light.*"} },
		"homeassistant":        func(v *Version) { v.HACall = []string{"homeassistant.turn_on"} },
		"an access token":      func(v *Version) { v.HARead = []string{"camera.example:access_token"} },
		"no api":               func(v *Version) { v.API = 0 },
		"voice1 without a use": func(v *Version) { *v = mealsVersion("0.1.0"); v.Requires = append(v.Requires, "voice1") },
	} {
		v := haVersion("0.1.0")
		change(&v)
		if _, err := ParseKnown(catalogWith(v)); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	// A device before stage 3 skips it, rather than refusing the catalog.
	was := Features
	Features = []string{"files", "api1", "screen1"}
	defer func() { Features = was }()
	got, err = Parse(catalogWith(haVersion("0.1.0")))
	if err != nil {
		t.Fatalf("refused where voice1 is unknown: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read where voice1 is unknown as %+v", a)
	}
}

func TestAHomeAssistantManifest(t *testing.T) {
	m, err := ParseManifest([]byte(haManifest))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Matches("meals", haVersion("0.1.0"), "arm"); err != nil {
		t.Errorf("matches its entry: %v", err)
	}
	for name, change := range map[string]func(v *Version){
		"another read":   func(v *Version) { v.HARead = append(v.HARead, "lock.example") },
		"another action": func(v *Version) { v.HACall = append(v.HACall, "lock.unlock") },
		"fewer reads":    func(v *Version) { v.HARead = v.HARead[:1] },
	} {
		v := haVersion("0.1.0")
		change(&v)
		if err := m.Matches("meals", v, "arm"); err == nil {
			t.Errorf("%s: matched", name)
		}
	}
	for name, bad := range map[string]string{
		"ha_read, no cap": strings.Replace(haManifest, `"ha.read",`, ``, 1),
		"ha.call, none":   strings.Replace(haManifest, `,"ha_call":["light.turn_off","light.turn_on"]`, ``, 1),
		"a domain":        strings.Replace(haManifest, `"light.example"]`, `"light"]`, 1),
		"uncallable":      strings.Replace(haManifest, `"light.turn_off",`, `"shell_command.example",`, 1),
		"twice":           strings.Replace(haManifest, `"light.turn_off",`, `"light.turn_on",`, 1),
	} {
		if _, err := ParseManifest([]byte(bad)); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
}

// What it reads and calls asks for the box again when an update adds to it, and is in the digest.
func TestMoreCoversHomeAssistant(t *testing.T) {
	before := haVersion("0.1.0").Asks("arm")
	v := haVersion("0.2.0")
	v.HARead = append(v.HARead, "lock.example")
	v.HACall = append(v.HACall, "lock.unlock")
	more := v.Asks("arm").More(before)
	if !slices.Equal(more, []string{"reading lock.example from Home Assistant", "the Home Assistant action lock.unlock"}) {
		t.Errorf("more: %v", more)
	}
	if more := haVersion("0.2.0").Asks("arm").More(before); len(more) != 0 {
		t.Errorf("the same: %v", more)
	}
	a := meals()
	if Shown(a, v) == Shown(a, haVersion("0.2.0")) {
		t.Error("what it reads and calls is not in the digest")
	}
}
