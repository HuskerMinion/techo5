package catalog

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/update"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// mealsVersion is a version that speaks the add-on API, as Meals (#720) would be listed.
func mealsVersion(v string) Version {
	m := bin("addon.json")
	return Version{
		Version:      v,
		Requires:     []string{"api1"},
		MinTECHO5:    map[string]string{"show": "v1.7.0"},
		Binaries:     map[string]update.Binary{"arm": bin("arm")},
		Manifest:     &m,
		Ports:        []Port{},
		MemoryMB:     20,
		DiskMB:       2,
		API:          1,
		Capabilities: []string{"commands", "speak", "timers", "settings", "entities"},
		Commands:     []string{"next", "start_cooking"},
		Entities:     []string{"sensor.step"},
	}
}

func meals() Addon {
	return Addon{ID: "meals", Name: "Meals", Author: "An Author", Summary: "Cooks along with Mealie.",
		Repo: "https://github.com/example/meals", Versions: []Version{mealsVersion("0.1.0")}}
}

const mealsManifest = `{"id":"meals","version":"0.1.0","command":["meals"],"ports":[],"root":false,"memory_mb":20,
 "api":1,"capabilities":["commands","speak","timers","settings","entities"],
 "commands":[{"name":"next"},{"name":"start_cooking","args":{"recipe":{"type":"string","max":64}}}],
 "settings":{"fields":[{"key":"address","label":"Mealie address","type":"string"},{"key":"token","label":"API token","type":"secret"}],"test":true},
 "entities":[{"domain":"sensor","id":"step","name":"Step","text":true}]}`

func TestAnAPIVersionIsTaken(t *testing.T) {
	c := valid()
	c.Addons = append(c.Addons, meals())
	b, _ := json.Marshal(c)
	got, err := ParseKnown(b)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := got.Find("meals")
	if v := a.Versions[0]; v.API != 1 || len(v.Capabilities) != 5 || v.Commands[1] != "start_cooking" {
		t.Errorf("read as %+v", v)
	}
	// A format 1 device is not given it.
	if _, ok := got.V1().Find("meals"); ok {
		t.Error("an API version is in the format 1 copy")
	}
}

// A device that does not speak api1 skips the version rather than refusing the catalog, as it skips
// any other feature it does not know.
func TestAnAPIVersionIsSkippedWhereAPI1IsUnknown(t *testing.T) {
	was := Features
	Features = []string{"files"}
	defer func() { Features = was }()
	c := valid()
	c.Addons = append(c.Addons, meals())
	b, _ := json.Marshal(c)
	got, err := Parse(b)
	if err != nil {
		t.Fatalf("refused: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read as %+v", a)
	}
}

func TestABadAPIVersionRefusesTheCatalog(t *testing.T) {
	for name, change := range map[string]func(v *Version){
		"no requires":       func(v *Version) { v.Requires = nil },
		"level 2":           func(v *Version) { v.API = 2 },
		"no level":          func(v *Version) { v.API = 0 },
		"unknown cap":       func(v *Version) { v.Capabilities = append(v.Capabilities, "ha.call") },
		"cap twice":         func(v *Version) { v.Capabilities = append(v.Capabilities, "speak") },
		"no caps":           func(v *Version) { v.Capabilities = nil; v.Commands = nil; v.Entities = nil },
		"commands, no cap":  func(v *Version) { v.Capabilities = []string{"speak", "entities"} },
		"cap, no commands":  func(v *Version) { v.Commands = nil },
		"entities, no cap":  func(v *Version) { v.Capabilities = []string{"commands"} },
		"bad entity domain": func(v *Version) { v.Entities = []string{"light.x"} },
		"bad entity":        func(v *Version) { v.Entities = []string{"sensor"} },
		"bad command":       func(v *Version) { v.Commands = []string{"Next"} },
		"root":              func(v *Version) { v.Root = true },
	} {
		c := valid()
		a := meals()
		change(&a.Versions[0])
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		if _, err := ParseKnown(b); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
}

// The screen is stage 2: a version with the screen capability requires screen1, so a device before it
// skips the version, and names no Dot, which has no screen to draw it on.
func TestAScreenVersion(t *testing.T) {
	screen := func(v *Version) {
		v.Capabilities = append(v.Capabilities, "screen")
		v.Requires = append(v.Requires, "screen1")
		v.MinTECHO5["spot"] = "v1.7.0"
	}
	c := valid()
	a := meals()
	screen(&a.Versions[0])
	c.Addons = append(c.Addons, a)
	b, _ := json.Marshal(c)
	if _, err := ParseKnown(b); err != nil {
		t.Fatalf("a screen version: %v", err)
	}
	for name, change := range map[string]func(v *Version){
		"no screen1": func(v *Version) { v.Requires = []string{"api1"} },
		"screen1, no screen": func(v *Version) {
			v.Capabilities = slices.DeleteFunc(v.Capabilities, func(c string) bool { return c == "screen" })
		},
		"the dot":              func(v *Version) { v.MinTECHO5["dot"] = "v1.7.0" },
		"screen1 without api1": func(v *Version) { v.Requires = []string{"screen1"} },
	} {
		c := valid()
		a := meals()
		screen(&a.Versions[0])
		change(&a.Versions[0])
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		if _, err := ParseKnown(b); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	// A device before stage 2 skips it, rather than refusing the catalog.
	was := Features
	Features = []string{"files", "api1"}
	defer func() { Features = was }()
	got, err := Parse(b)
	if err != nil {
		t.Fatalf("refused where screen1 is unknown: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read where screen1 is unknown as %+v", a)
	}
}

// Libraries are served only on screen devices, so a version with library.read may not name the Dot;
// turn.style stays allowed on the Dot because it supplies the ring look there.
func TestALibraryVersionRefusesDot(t *testing.T) {
	lib := func(v *Version) {
		v.Capabilities = append(v.Capabilities, addonapi.CapLibraryRead)
		v.Requires = append(v.Requires, addonapi.LevelLibrary1)
		v.Libraries = []addonapi.LibraryUse{{ID: "photos", For: "photo frame"}}
		v.MinTECHO5["spot"] = "v1.7.0"
	}
	c := valid()
	a := meals()
	lib(&a.Versions[0])
	c.Addons = append(c.Addons, a)
	b, _ := json.Marshal(c)
	if _, err := ParseKnown(b); err != nil {
		t.Fatalf("library.read on show and spot: %v", err)
	}

	cDot := valid()
	aDot := meals()
	lib(&aDot.Versions[0])
	aDot.Versions[0].MinTECHO5["dot"] = "v1.7.0"
	cDot.Addons = append(cDot.Addons, aDot)
	bDot, _ := json.Marshal(cDot)
	if _, err := ParseKnown(bDot); err == nil {
		t.Error("library.read naming dot: taken")
	}

	cTurn := valid()
	aTurn := meals()
	aTurn.Versions[0].Capabilities = append(aTurn.Versions[0].Capabilities, addonapi.CapTurnStyle)
	aTurn.Versions[0].Requires = append(aTurn.Versions[0].Requires, addonapi.LevelTurn1)
	aTurn.Versions[0].MinTECHO5["dot"] = "v1.7.0"
	cTurn.Addons = append(cTurn.Addons, aTurn)
	bTurn, _ := json.Marshal(cTurn)
	if _, err := ParseKnown(bTurn); err != nil {
		t.Errorf("turn.style on dot: %v", err)
	}

	cSkin := valid()
	aSkin := meals()
	aSkin.Versions[0].Capabilities = append(aSkin.Versions[0].Capabilities, addonapi.CapScreenSkin)
	aSkin.Versions[0].Requires = append(aSkin.Versions[0].Requires, addonapi.LevelSkin1)
	aSkin.Versions[0].MinTECHO5["dot"] = "v1.7.0"
	cSkin.Addons = append(cSkin.Addons, aSkin)
	bSkin, _ := json.Marshal(cSkin)
	if _, err := ParseKnown(bSkin); err == nil {
		t.Error("screen.skin naming dot: taken")
	}
	delete(aSkin.Versions[0].MinTECHO5, "dot")
	cSkin.Addons[len(cSkin.Addons)-1] = aSkin
	bSkin, _ = json.Marshal(cSkin)
	if _, err := ParseKnown(bSkin); err != nil {
		t.Errorf("screen.skin without the dot: %v", err)
	}
}

func TestAnAPIManifest(t *testing.T) {
	m, err := ParseManifest([]byte(mealsManifest))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Matches("meals", mealsVersion("0.1.0"), "arm"); err != nil {
		t.Errorf("matches its entry: %v", err)
	}
	for name, change := range map[string]func(v *Version){
		"another cap":     func(v *Version) { v.Capabilities = append(v.Capabilities, "sound") },
		"another command": func(v *Version) { v.Commands = append(v.Commands, "back") },
		"another entity":  func(v *Version) { v.Entities = append(v.Entities, "switch.cooking") },
		"no api":          func(v *Version) { v.API = 0 },
	} {
		v := mealsVersion("0.1.0")
		change(&v)
		if err := m.Matches("meals", v, "arm"); err == nil {
			t.Errorf("%s: matched", name)
		}
	}
	for name, bad := range map[string]string{
		"no api":           strings.Replace(mealsManifest, `"api":1,`, ``, 1),
		"api 2":            strings.Replace(mealsManifest, `"api":1`, `"api":2`, 1),
		"root":             strings.Replace(mealsManifest, `"root":false`, `"root":true`, 1),
		"unknown cap":      strings.Replace(mealsManifest, `"commands","speak"`, `"commands","telepathy"`, 1),
		"settings, no cap": strings.Replace(mealsManifest, `"settings","entities"]`, `"entities"]`, 1),
		"bad arg":          strings.Replace(mealsManifest, `"type":"string","max":64`, `"type":"list"`, 1),
		"unknown key":      strings.Replace(mealsManifest, `"text":true`, `"text":true,"color":"red"`, 1),
		"bad setting":      strings.Replace(mealsManifest, `"type":"secret"`, `"type":"password"`, 1),
		"name both":        strings.Replace(mealsManifest, `{"name":"next"}`, `{"name":"step"}`, 1),
	} {
		if _, err := ParseManifest([]byte(bad)); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
}

// A category is a new manifest field, so the version must require category1, which is taken only
// with entities.
func TestCategory1(t *testing.T) {
	m, err := ParseManifest([]byte(strings.Replace(mealsManifest, `"text":true`, `"text":true,"category":"diagnostic"`, 1)))
	if err != nil {
		t.Fatal(err)
	}
	v := mealsVersion("0.1.0")
	if err := m.Matches("meals", v, "arm"); err == nil {
		t.Error("a category without category1: matched")
	}
	v.Requires = append(v.Requires, addonapi.LevelCategory1)
	if err := m.Matches("meals", v, "arm"); err != nil {
		t.Errorf("with category1: %v", err)
	}

	for name, entities := range map[string]bool{"with entities": true, "without": false} {
		c := valid()
		a := meals()
		a.Versions[0].Requires = append(a.Versions[0].Requires, addonapi.LevelCategory1)
		if !entities {
			a.Versions[0].Entities = nil
		}
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		if _, err := ParseKnown(b); (err == nil) != entities {
			t.Errorf("category1 %s: %v", name, err)
		}
	}
}

// Every way of writing the key: only "config" and "diagnostic" are read, and only where Home
// Assistant takes them.
func TestCategoryAsWritten(t *testing.T) {
	for written, ok := range map[string]bool{
		`"category":"diagnostic"`:  true,
		`"category":""`:            false,
		`"category":null`:          false,
		`"category": ""`:           false,
		`"category":1`:             false,
		`"category":true`:          false,
		`"category":[]`:            false,
		`"category":{}`:            false,
		`"category":"Config"`:      false,
		`"category":"diagnostic "`: false,
		`"category":"config"`:      false, // the entity is a sensor
		`"Category":"diagnostic"`:  false,
		`"category":"diagnostic","category":"diagnostic"`: false,
	} {
		_, err := ParseManifest([]byte(strings.Replace(mealsManifest, `"text":true`, `"text":true,`+written, 1)))
		if (err == nil) != ok {
			t.Errorf("%s: %v", written, err)
		}
	}
}

// A page of the device (place1): the catalog names one there is, for a version with entities or
// commands, addon.json says the same, and a device from before place1 skips the version.
func TestPlace1(t *testing.T) {
	encode := func(change func(v *Version)) []byte {
		c := valid()
		a := meals()
		v := &a.Versions[0]
		v.Place = addonapi.PagePlayback
		v.Requires = append(v.Requires, addonapi.LevelPlace1)
		change(v)
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		return b
	}
	for name, tc := range map[string]struct {
		ok     bool
		change func(v *Version)
	}{
		"each page": {true, func(v *Version) { v.Place = addonapi.PageRing }},
		"commands only": {true, func(v *Version) {
			v.Entities = nil
			v.Capabilities = slices.DeleteFunc(slices.Clone(v.Capabilities), func(c string) bool { return c == addonapi.CapEntities })
		}},
		"not a page": {false, func(v *Version) { v.Place = "assistant 1" }},
		"nothing to place": {false, func(v *Version) {
			v.Entities, v.Commands = nil, nil
			v.Capabilities = slices.DeleteFunc(slices.Clone(v.Capabilities), func(c string) bool { return c == addonapi.CapEntities || c == addonapi.CapCommands })
		}},
		"place1 not required": {false, func(v *Version) {
			v.Requires = slices.DeleteFunc(v.Requires, func(f string) bool { return f == addonapi.LevelPlace1 })
		}},
		"place1 without a place": {false, func(v *Version) { v.Place = "" }},
	} {
		if _, err := ParseKnown(encode(tc.change)); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, written := range []string{`"place":""`, `"place":null`} {
		b := strings.Replace(string(encode(func(*Version) {})), `"place":"playback"`, written, 1)
		if _, err := Parse([]byte(b)); err == nil {
			t.Errorf("%s: taken", written)
		}
	}

	was := Features
	Features = slices.DeleteFunc(slices.Clone(Features), func(f string) bool { return f == addonapi.LevelPlace1 })
	got, err := Parse(encode(func(*Version) {}))
	Features = was
	if err != nil {
		t.Fatalf("refused where place1 is unknown: %v", err)
	}
	if found, _ := got.Find("meals"); !found.NeedsNewer() {
		t.Errorf("read where place1 is unknown as %+v", found)
	}

	placed := func(written string) (Manifest, error) {
		return ParseManifest([]byte(strings.Replace(mealsManifest, `"entities"]`, `"entities"],`+written, 1)))
	}
	for written, ok := range map[string]bool{
		`"place":"playback"`: true,
		`"place":""`:         false,
		`"place":null`:       false,
		`"Place":""`:         false,
		`"place":1`:          false,
		`"place":"Playback"`: false,
		`"place":"device"`:   false,
	} {
		if _, err := placed(written); (err == nil) != ok {
			t.Errorf("addon.json %s: %v", written, err)
		}
	}
	man, err := placed(`"place":"playback"`)
	if err != nil {
		t.Fatal(err)
	}
	v := mealsVersion("0.1.0")
	if err := man.Matches("meals", v, "arm"); err == nil {
		t.Error("a place matched a version without")
	}
	v.Place = addonapi.PagePlayback
	if err := man.Matches("meals", v, "arm"); err != nil {
		t.Errorf("the same place: %v", err)
	}
	v.Place = addonapi.PageRing
	if err := man.Matches("meals", v, "arm"); err == nil {
		t.Error("another place matched")
	}
}

// An update that adds a capability, a command or an entity asks again; one that adds none does not.
func TestMoreCoversTheAPI(t *testing.T) {
	before := mealsVersion("0.1.0").Asks("arm")
	if more := before.More(before); len(more) != 0 {
		t.Errorf("the same: %v", more)
	}
	v := mealsVersion("0.2.0")
	v.Capabilities = append(v.Capabilities, "media")
	v.Commands = append(v.Commands, "back")
	v.Entities = append(v.Entities, "switch.cooking")
	more := v.Asks("arm").More(before)
	if !slices.Equal(more, []string{"the media capability", "the command back", "the entity switch.cooking"}) {
		t.Errorf("more: %v", more)
	}
	fewer := mealsVersion("0.2.0")
	fewer.Commands = fewer.Commands[:1]
	if more := fewer.Asks("arm").More(before); len(more) != 0 {
		t.Errorf("fewer: %v", more)
	}
	// One installed before the API asks for every capability of an update that brings it.
	if more := mealsVersion("0.2.0").Asks("arm").More(Asks{}); len(more) != 8 {
		t.Errorf("from nothing: %v", more)
	}
}

// The digest the box agrees to covers what a version uses of the API, and a listing without any keeps
// the digest it had before the API.
func TestShownCoversTheAPI(t *testing.T) {
	a, v := meals(), mealsVersion("0.1.0")
	base := Shown(a, v)
	for name, change := range map[string]func(v *Version){
		"cap":     func(v *Version) { v.Capabilities = append(v.Capabilities, "sound") },
		"command": func(v *Version) { v.Commands = append(v.Commands, "back") },
		"entity":  func(v *Version) { v.Entities = append(v.Entities, "switch.x") },
		"library": func(v *Version) { v.Libraries = append(v.Libraries, addonapi.LibraryUse{ID: "books", For: "reading"}) },
	} {
		w := mealsVersion("0.1.0")
		change(&w)
		if Shown(a, w) == base {
			t.Errorf("a change of %s left the digest the same", name)
		}
	}
	// Without any of it, the digest is the one this version had before the API's fields were added.
	p := plexVersion("0.1.0")
	b, _ := json.Marshal(struct {
		ID, Name, Author, Version string
		Ports                     []Port
		Root                      bool
		MemoryMB, DiskMB          int
		Files                     map[string][]FilePin `json:",omitempty"`
	}{plex().ID, plex().Name, plex().Author, p.Version, p.Ports, p.Root, p.MemoryMB, p.DiskMB, nil})
	sum := sha256.Sum256(b)
	if want := hex.EncodeToString(sum[:16]); Shown(plex(), p) != want {
		t.Errorf("a listing without the API changed digest: %s, was %s", Shown(plex(), p), want)
	}
}

// A screen version may carry an icon the reviewer chose: mdi: and an icon this build draws. Without one
// it reads as before; a wrong one, or one on a version with no page to mark, refuses the catalog. A device
// before stage 2 skips such a version as it does any screen version, a format 1 device is never given it,
// and the icon is a version's, never the add-on's, where every older device would refuse the key.
func TestAnIcon(t *testing.T) {
	withIcon := func(icon string) Catalog {
		c := valid()
		a := meals()
		v := &a.Versions[0]
		v.Capabilities = append(v.Capabilities, "screen")
		v.Requires = append(v.Requires, "screen1")
		v.MinTECHO5["spot"] = "v1.7.0"
		v.Icon = icon
		c.Addons = append(c.Addons, a)
		return c
	}
	for _, icon := range []string{"", "mdi:chef-hat", "mdi:silverware-fork-knife"} {
		b, _ := json.Marshal(withIcon(icon))
		got, err := ParseKnown(b)
		if err != nil {
			t.Fatalf("%q: %v", icon, err)
		}
		a, _ := got.Find("meals")
		if a.Versions[0].Icon != icon {
			t.Errorf("%q read as %q", icon, a.Versions[0].Icon)
		}
		if icon == "" && strings.Contains(string(b), `"icon"`) {
			t.Error("no icon is written as one")
		}
	}
	// An icon this build's font does not have is not one to refuse the catalog for: a device reads it, and
	// draws the initials; mkcatalog, which signs it, refuses it (Publishable).
	unknown, _ := json.Marshal(withIcon("mdi:no-such-icon-at-all"))
	if got, err := ParseKnown(unknown); err != nil {
		t.Errorf("a catalog with an icon the font does not have is refused: %v", err)
	} else if err := got.Publishable(); err == nil || !strings.Contains(err.Error(), "icon") {
		t.Errorf("an icon the font does not have is publishable: %v", err)
	} else if ValidIcon("mdi:no-such-icon-at-all") {
		t.Error("an icon the font does not have is drawn")
	}
	for _, icon := range []string{"chef-hat", "hass:chef-hat", "mdi:", "mdi:Chef-Hat",
		"mdi: chef-hat", "mdi:hass:chef-hat", "mdi:chef-hat ", "https://example.com/icon.png", "mdi:lock\u200b"} {
		b, _ := json.Marshal(withIcon(icon))
		if _, err := ParseKnown(b); err == nil {
			t.Errorf("%q: taken", icon)
		}
	}
	if got, _ := ParseKnown(func() []byte { b, _ := json.Marshal(withIcon("mdi:chef-hat")); return b }()); got.Publishable() != nil {
		t.Errorf("a known icon is not publishable: %v", got.Publishable())
	}
	// Only on a version with the screen: anything else has no tile or page for it.
	c := valid()
	a := meals()
	a.Versions[0].Icon = "mdi:chef-hat"
	a.Versions[0].Requires = append(a.Versions[0].Requires, "screen1")
	c.Addons = append(c.Addons, a)
	if b, _ := json.Marshal(c); func() bool { _, err := ParseKnown(b); return err == nil }() {
		t.Error("an icon without the screen is taken")
	}
	// An icon with the screen still requires screen1, as the screen does.
	c = withIcon("mdi:chef-hat")
	c.Addons[1].Versions[0].Requires = []string{"api1"}
	if b, _ := json.Marshal(c); func() bool { _, err := ParseKnown(b); return err == nil }() {
		t.Error("an icon is taken without screen1")
	}
	// Format 1 cannot carry it, and its copy leaves the version out.
	c = withIcon("mdi:chef-hat")
	if v1 := c.V1(); len(v1.Addons) != 1 || v1.Addons[0].ID == "meals" {
		t.Errorf("the format 1 copy has %+v", v1.Addons)
	}
	b, _ := json.Marshal(c.V1())
	if strings.Contains(string(b), "chef-hat") {
		t.Error("the format 1 copy carries the icon")
	}
	// A device before stage 2 skips the version, icon and all, rather than refusing the catalog.
	b, _ = json.Marshal(withIcon("mdi:chef-hat"))
	was := Features
	Features = []string{"files", "api1"}
	got, err := Parse(b)
	Features = was
	if err != nil {
		t.Fatalf("refused where screen1 is unknown: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read where screen1 is unknown as %+v", a)
	}
	// Beside the add-on's name, where nothing requires it, the key is refused: there every device before
	// it would refuse the whole catalog.
	var raw map[string]any
	_ = json.Unmarshal(b, &raw)
	raw["addons"].([]any)[1].(map[string]any)["icon"] = "mdi:chef-hat"
	b, _ = json.Marshal(raw)
	if _, err := ParseKnown(b); err == nil {
		t.Error("an icon on the add-on, not its version, is taken")
	}
}

// An add-on's name, drawn beside its page and card, is held to words that hide and reorder nothing before
// the catalog is signed; a device reads a catalog with one, and draws the name without them.
func TestANameIsPublishable(t *testing.T) {
	for _, name := range []string{"Meals", "Crème brûlée", "Plex Remote"} {
		c := valid()
		c.Addons[0].Name = name
		if err := c.Publishable(); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
	for _, name := range []string{"Me\u202eals", "Pay\u200bpal", "Settings\u2028", "Lock\x07", "A\u0085B", "\ufeffMeals"} {
		c := valid()
		c.Addons[0].Name = name
		b, _ := json.Marshal(c)
		if _, err := ParseKnown(b); err != nil {
			t.Errorf("%q: a device refuses the catalog: %v", name, err)
		}
		if err := c.Publishable(); err == nil {
			t.Errorf("%q is publishable", name)
		}
	}
}

// The entities an answer is about come with the voice events, and a version told of them requires answer1
// beside voice1.
func TestAnAnswerVersion(t *testing.T) {
	for _, c := range []struct {
		caps, requires []string
		want           bool
	}{
		{[]string{"voice.events", "answer.entities"}, []string{"voice1", "answer1"}, true},
		{[]string{"voice.events", "answer.entities"}, []string{"voice1"}, false},
		{[]string{"voice.events"}, []string{"voice1", "answer1"}, false},
		{[]string{"answer.entities"}, []string{"answer1"}, false},
	} {
		cat := valid()
		a := meals()
		v := &a.Versions[0]
		v.Capabilities = append(v.Capabilities, c.caps...)
		v.Requires = append(v.Requires, c.requires...)
		cat.Addons = append(cat.Addons, a)
		b, _ := json.Marshal(cat)
		if _, err := ParseKnown(b); (err == nil) != c.want {
			t.Errorf("%v requiring %v: %v", c.caps, c.requires, err)
		}
	}
}

// The voice is stage 3: a version with voice.events, or voice.transcripts beside it, requires voice1, so
// a device before it skips the version; transcripts never come without the voice events; and a Dot,
// which has a voice, may have it.
func TestAVoiceVersion(t *testing.T) {
	voice := func(caps ...string) func(v *Version) {
		return func(v *Version) {
			v.Capabilities = append(v.Capabilities, caps...)
			v.Requires = append(v.Requires, "voice1")
			v.MinTECHO5["dot"] = "v1.7.0"
		}
	}
	for _, caps := range [][]string{{"voice.events"}, {"voice.events", "voice.transcripts"}} {
		c := valid()
		a := meals()
		voice(caps...)(&a.Versions[0])
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		if _, err := ParseKnown(b); err != nil {
			t.Fatalf("%v: %v", caps, err)
		}
		// A device before stage 3 skips it, rather than refusing the catalog.
		was := Features
		Features = []string{"files", "api1", "screen1"}
		got, err := Parse(b)
		Features = was
		if err != nil {
			t.Fatalf("%v: refused where voice1 is unknown: %v", caps, err)
		}
		if a, _ := got.Find("meals"); !a.NeedsNewer() {
			t.Errorf("%v: read where voice1 is unknown as %+v", caps, a)
		}
	}
	for name, change := range map[string]func(v *Version){
		"no voice1":           func(v *Version) { v.Requires = []string{"api1"} },
		"voice1, no voice":    func(v *Version) { v.Capabilities = v.Capabilities[:len(v.Capabilities)-1] },
		"transcripts alone":   func(v *Version) { v.Capabilities[len(v.Capabilities)-1] = "voice.transcripts" },
		"voice1 without api1": func(v *Version) { v.Requires = []string{"voice1"} },
		"transcripts twice":   func(v *Version) { v.Capabilities = append(v.Capabilities, "voice.transcripts", "voice.transcripts") },
	} {
		c := valid()
		a := meals()
		voice("voice.events")(&a.Versions[0])
		change(&a.Versions[0])
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		if _, err := ParseKnown(b); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	// A manifest is held to the same.
	m := strings.Replace(mealsManifest, `"entities"],`, `"entities","voice.transcripts"],`, 1)
	if _, err := ParseManifest([]byte(m)); err == nil || !strings.Contains(err.Error(), "voice.events") {
		t.Errorf("a manifest with transcripts alone: %v", err)
	}
	m = strings.Replace(mealsManifest, `"entities"],`, `"entities","voice.events","voice.transcripts"],`, 1)
	if _, err := ParseManifest([]byte(m)); err != nil {
		t.Errorf("a manifest with the voice: %v", err)
	}
}

// Holding the screen requires hold1 alongside screen1 and api1, is skipped by older builds, is refused
// on a Dot, and requires screen plus a command or a switch entity so Home Assistant can turn it on and off.
func TestAScreenHoldVersion(t *testing.T) {
	hold := func(v *Version) {
		v.Capabilities = append(v.Capabilities, "screen", "screen.hold")
		v.Requires = append(v.Requires, "screen1", "hold1")
		v.MinTECHO5["spot"] = "v1.7.0"
	}
	c := valid()
	a := meals()
	hold(&a.Versions[0])
	c.Addons = append(c.Addons, a)
	b, _ := json.Marshal(c)
	if _, err := ParseKnown(b); err != nil {
		t.Fatalf("valid hold version: %v", err)
	}
	// A version with a switch entity and no commands is also accepted.
	cSw := valid()
	aSw := meals()
	hold(&aSw.Versions[0])
	aSw.Versions[0].Capabilities = []string{"entities", "screen", "screen.hold"}
	aSw.Versions[0].Commands = nil
	aSw.Versions[0].Entities = []string{"switch.locked"}
	cSw.Addons = append(cSw.Addons, aSw)
	bSw, _ := json.Marshal(cSw)
	if _, err := ParseKnown(bSw); err != nil {
		t.Fatalf("switch-controlled hold version: %v", err)
	}
	// A device before hold1 skips it rather than refusing the catalog.
	was := Features
	Features = []string{"files", "api1", "screen1", "voice1"}
	got, err := Parse(b)
	Features = was
	if err != nil {
		t.Fatalf("refused where hold1 is unknown: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read where hold1 is unknown as %+v", a)
	}

	for name, change := range map[string]func(v *Version){
		"no hold1": func(v *Version) { v.Requires = []string{"api1", "screen1"} },
		"hold1, no cap": func(v *Version) {
			v.Capabilities = []string{"commands", "speak", "timers", "settings", "entities", "screen"}
		},
		"hold without screen": func(v *Version) {
			v.Capabilities = []string{"commands", "screen.hold"}
			v.Entities = nil
			v.Requires = []string{"api1", "hold1"}
		},
		"dot": func(v *Version) { v.MinTECHO5["dot"] = "v1.7.0" },
		"sensor only": func(v *Version) {
			v.Capabilities = []string{"entities", "screen", "screen.hold"}
			v.Commands = nil
			v.Entities = []string{"sensor.step"}
		},
		"button only": func(v *Version) {
			v.Capabilities = []string{"entities", "screen", "screen.hold"}
			v.Commands = nil
			v.Entities = []string{"button.arm"}
		},
	} {
		c := valid()
		a := meals()
		hold(&a.Versions[0])
		change(&a.Versions[0])
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		if _, err := ParseKnown(b); err == nil {
			t.Errorf("%s: taken", name)
		}
	}

	// Manifest checks match.
	m := strings.Replace(mealsManifest, `"entities"],`, `"entities","screen.hold"],`, 1)
	if _, err := ParseManifest([]byte(m)); err == nil || !strings.Contains(err.Error(), "screen") {
		t.Errorf("manifest without screen: %v", err)
	}
	m = `{"id":"meals","version":"0.1.0","command":["meals"],"ports":[],"root":false,"memory_mb":20,
	 "api":1,"capabilities":["entities","screen","screen.hold"],
	 "entities":[{"domain":"sensor","id":"step","name":"Step","text":true}]}`
	if _, err := ParseManifest([]byte(m)); err == nil || !strings.Contains(err.Error(), "switch") {
		t.Errorf("manifest with sensor only: %v", err)
	}
	m = strings.Replace(mealsManifest, `"entities"],`, `"entities","screen","screen.hold"],`, 1)
	if _, err := ParseManifest([]byte(m)); err != nil {
		t.Errorf("valid hold manifest: %v", err)
	}
}

// Stage 4: a version with buttons, device.state or alarms.read requires device1; one with voice.events
// may require it for the turn and near_miss events; any other may not; and a device that does not know
// device1 skips the version.
func TestADevice1Version(t *testing.T) {
	parse := func(change func(v *Version)) error {
		c := valid()
		a := meals()
		change(&a.Versions[0])
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		_, err := ParseKnown(b)
		return err
	}
	for _, cap := range []string{addonapi.CapButtons, addonapi.CapDeviceState, addonapi.CapAlarmsRead} {
		if err := parse(func(v *Version) {
			v.Capabilities = append(v.Capabilities, cap)
			v.Requires = append(v.Requires, addonapi.LevelDevice1)
		}); err != nil {
			t.Errorf("%s with device1: %v", cap, err)
		}
		if err := parse(func(v *Version) { v.Capabilities = append(v.Capabilities, cap) }); err == nil {
			t.Errorf("%s without device1: taken", cap)
		}
	}
	if err := parse(func(v *Version) {
		v.Capabilities = append(v.Capabilities, addonapi.CapVoiceEvents)
		v.Requires = append(v.Requires, addonapi.LevelVoice1, addonapi.LevelDevice1)
	}); err != nil {
		t.Errorf("voice.events requiring device1 for its turn events: %v", err)
	}
	if err := parse(func(v *Version) { v.Requires = append(v.Requires, addonapi.LevelDevice1) }); err == nil {
		t.Error("device1 required by a version that uses none of it: taken")
	}

	c := valid()
	a := meals()
	a.Versions[0].Capabilities = append(a.Versions[0].Capabilities, addonapi.CapButtons)
	a.Versions[0].Requires = append(a.Versions[0].Requires, addonapi.LevelDevice1)
	c.Addons = append(c.Addons, a)
	b, _ := json.Marshal(c)
	was := Features
	Features = slices.DeleteFunc(slices.Clone(Features), func(f string) bool { return f == addonapi.LevelDevice1 })
	defer func() { Features = was }()
	got, err := Parse(b)
	if err != nil {
		t.Fatalf("refused where device1 is unknown: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read where device1 is unknown as %+v", a)
	}
}

// A version with turn.style may require turn2 for a pack that relies on turn2 fields; a version
// without turn.style may not; and a device that does not know turn2 skips the version.
func TestATurn2Version(t *testing.T) {
	parse := func(change func(v *Version)) error {
		c := valid()
		a := meals()
		change(&a.Versions[0])
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		_, err := ParseKnown(b)
		return err
	}
	if err := parse(func(v *Version) {
		v.Capabilities = append(v.Capabilities, addonapi.CapTurnStyle)
		v.Requires = append(v.Requires, addonapi.LevelTurn1, addonapi.LevelTurn2)
	}); err != nil {
		t.Errorf("turn.style requiring turn2: %v", err)
	}
	if err := parse(func(v *Version) {
		v.Requires = append(v.Requires, addonapi.LevelTurn2)
	}); err == nil {
		t.Error("turn2 required without turn.style: taken")
	}

	c := valid()
	a := meals()
	a.Versions[0].Capabilities = append(a.Versions[0].Capabilities, addonapi.CapTurnStyle)
	a.Versions[0].Requires = append(a.Versions[0].Requires, addonapi.LevelTurn1, addonapi.LevelTurn2)
	c.Addons = append(c.Addons, a)
	b, _ := json.Marshal(c)
	was := Features
	Features = slices.DeleteFunc(slices.Clone(Features), func(f string) bool { return f == addonapi.LevelTurn2 })
	defer func() { Features = was }()
	got, err := Parse(b)
	if err != nil {
		t.Fatalf("refused where turn2 is unknown: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read where turn2 is unknown as %+v", a)
	}
}

// A version with the screen may require card1 for an add-on that sets its card in a form (a line card),
// which is sent at run time and so not inferred; a version without the screen may not; and a device that
// does not know card1 skips the version.
func TestACard1Version(t *testing.T) {
	parse := func(change func(v *Version)) error {
		c := valid()
		a := meals()
		change(&a.Versions[0])
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		_, err := ParseKnown(b)
		return err
	}
	if err := parse(func(v *Version) {
		v.Capabilities = append(v.Capabilities, addonapi.CapScreen)
		v.Requires = append(v.Requires, addonapi.LevelScreen1, addonapi.LevelCard1)
	}); err != nil {
		t.Errorf("the screen requiring card1: %v", err)
	}
	if err := parse(func(v *Version) {
		v.Requires = append(v.Requires, addonapi.LevelCard1)
	}); err == nil {
		t.Error("card1 required without the screen: taken")
	}

	c := valid()
	a := meals()
	a.Versions[0].Capabilities = append(a.Versions[0].Capabilities, addonapi.CapScreen)
	a.Versions[0].Requires = append(a.Versions[0].Requires, addonapi.LevelScreen1, addonapi.LevelCard1)
	c.Addons = append(c.Addons, a)
	b, _ := json.Marshal(c)
	was := Features
	Features = slices.DeleteFunc(slices.Clone(Features), func(f string) bool { return f == addonapi.LevelCard1 })
	defer func() { Features = was }()
	got, err := Parse(b)
	if err != nil {
		t.Fatalf("refused where card1 is unknown: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read where card1 is unknown as %+v", a)
	}
}

// media.play's referer (fetch1) goes with the media capability only: it is sent at run time, so the
// version has to say it needs it.
func TestAFetch1Version(t *testing.T) {
	parse := func(caps ...string) error {
		c := valid()
		a := meals()
		v := &a.Versions[0]
		v.Capabilities = append(v.Capabilities, caps...)
		v.Requires = append(v.Requires, addonapi.LevelFetch1)
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		_, err := ParseKnown(b)
		return err
	}
	if err := parse(addonapi.CapMedia); err != nil {
		t.Errorf("with media: %v", err)
	}
	if parse() == nil {
		t.Error("without media: taken")
	}
}

// The page's options (page1): a version with screen.full, or with "drawer": false, requires page1 beside
// screen1; neither goes without the screen capability; a device before page1 skips the version; and its
// addon.json says the same as its catalog entry.
func TestAPage1Version(t *testing.T) {
	no := false
	parse := func(change func(v *Version)) error {
		c := valid()
		a := meals()
		v := &a.Versions[0]
		v.Capabilities = append(v.Capabilities, addonapi.CapScreen)
		v.Requires = append(v.Requires, addonapi.LevelScreen1)
		change(v)
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		_, err := ParseKnown(b)
		return err
	}
	full := func(v *Version) { v.Capabilities = append(v.Capabilities, addonapi.CapScreenFull) }
	hidden := func(v *Version) { v.Drawer = &no }
	for name, change := range map[string]func(*Version){"screen.full": full, "drawer false": hidden} {
		if err := parse(func(v *Version) { change(v); v.Requires = append(v.Requires, addonapi.LevelPage1) }); err != nil {
			t.Errorf("%s with page1: %v", name, err)
		}
		if err := parse(change); err == nil {
			t.Errorf("%s without page1: taken", name)
		}
	}
	if err := parse(func(v *Version) { v.Requires = append(v.Requires, addonapi.LevelPage1) }); err == nil {
		t.Error("page1 required by a version that uses none of it: taken")
	}
	yes := true
	if err := parse(func(v *Version) { v.Drawer = &yes }); err != nil {
		t.Errorf(`"drawer": true, the default, needing nothing: %v`, err)
	}
	if err := parse(func(v *Version) {
		v.Capabilities = slices.DeleteFunc(v.Capabilities, func(c string) bool { return c == addonapi.CapScreen })
		v.Requires = []string{addonapi.LevelAPI1, addonapi.LevelPage1}
		v.Drawer = &no
	}); err == nil || !strings.Contains(err.Error(), "drawer") {
		t.Errorf(`"drawer": false without a page: %v`, err)
	}
	if err := ValidCapabilities([]string{addonapi.CapCommands, addonapi.CapScreenFull}); err == nil {
		t.Error("screen.full without screen: taken")
	}
	if err := ValidCapabilities([]string{addonapi.CapCommands, addonapi.CapScreen, addonapi.CapScreenFull, addonapi.CapScreenHold}); err == nil {
		t.Error("screen.full with screen.hold, a page with no way out: taken")
	}
	if err := ValidCapabilities([]string{addonapi.CapScreen, addonapi.CapPanel, addonapi.CapAudioPlay}); err == nil {
		t.Error("audio.play with panel, two audio.sock: taken")
	}

	// A device before page1 skips it rather than refusing the catalog.
	c := valid()
	a := meals()
	v := &a.Versions[0]
	v.Capabilities = append(v.Capabilities, addonapi.CapScreen, addonapi.CapScreenFull)
	v.Requires = append(v.Requires, addonapi.LevelScreen1, addonapi.LevelPage1)
	c.Addons = append(c.Addons, a)
	b, _ := json.Marshal(c)
	was := Features
	Features = slices.DeleteFunc(slices.Clone(Features), func(f string) bool { return f == addonapi.LevelPage1 })
	got, err := Parse(b)
	Features = was
	if err != nil {
		t.Fatalf("refused where page1 is unknown: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read where page1 is unknown as %+v", a)
	}

	// addon.json: "drawer": false only with a page, and as the catalog entry says.
	m := strings.Replace(mealsManifest, `"entities"],`, `"entities"],"drawer":false,`, 1)
	if _, err := ParseManifest([]byte(m)); err == nil || !strings.Contains(err.Error(), "drawer") {
		t.Errorf(`manifest "drawer": false without a page: %v`, err)
	}
	m = strings.Replace(mealsManifest, `"entities"],`, `"entities","screen"],"drawer":false,`, 1)
	man, err := ParseManifest([]byte(m))
	if err != nil {
		t.Fatalf(`manifest "drawer": false with a page: %v`, err)
	}
	mv := mealsVersion("0.1.0")
	mv.Capabilities = append(mv.Capabilities, addonapi.CapScreen)
	if err := man.Matches("meals", mv, "arm"); err == nil || !strings.Contains(err.Error(), "drawer") {
		t.Errorf("manifest hiding its tile against an entry that does not: %v", err)
	}
	mv.Drawer = &no
	if err := man.Matches("meals", mv, "arm"); err != nil && strings.Contains(err.Error(), "drawer") {
		t.Errorf("manifest and entry agreeing on the drawer: %v", err)
	}
}

// sound.tone (sound1, #927) runs on every device family (Shows, Spot and Dots), requires both api1
// and sound1, and is skipped by devices built before sound1 rather than refusing the catalog.
func TestSoundToneVersion(t *testing.T) {
	sound := func(v *Version) {
		v.Capabilities = append(v.Capabilities, addonapi.CapSoundTone)
		v.Requires = append(v.Requires, addonapi.LevelSound1)
		v.MinTECHO5["spot"] = "v1.7.0"
		v.MinTECHO5["dot"] = "v1.7.0"
	}
	c := valid()
	a := meals()
	sound(&a.Versions[0])
	c.Addons = append(c.Addons, a)
	b, _ := json.Marshal(c)
	if _, err := ParseKnown(b); err != nil {
		t.Fatalf("a sound.tone version on show, spot and dot: %v", err)
	}
	for name, change := range map[string]func(v *Version){
		"no sound1": func(v *Version) { v.Requires = []string{addonapi.LevelAPI1} },
		"sound1 without sound.tone": func(v *Version) {
			v.Capabilities = slices.DeleteFunc(v.Capabilities, func(c string) bool { return c == addonapi.CapSoundTone })
		},
		"sound1 without api1": func(v *Version) { v.Requires = []string{addonapi.LevelSound1} },
	} {
		c := valid()
		a := meals()
		sound(&a.Versions[0])
		change(&a.Versions[0])
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		if _, err := ParseKnown(b); err == nil {
			t.Errorf("%s: taken", name)
		}
	}

	// A device before sound1 skips the version rather than refusing the catalog.
	was := Features
	Features = slices.DeleteFunc(slices.Clone(Features), func(f string) bool { return f == addonapi.LevelSound1 })
	got, err := Parse(b)
	Features = was
	if err != nil {
		t.Fatalf("refused where sound1 is unknown: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read where sound1 is unknown as %+v", a)
	}

	// addon.json with sound.tone parses and matches the catalog entry.
	m := strings.Replace(mealsManifest, `"entities"]`, `"entities","sound.tone"]`, 1)
	man, err := ParseManifest([]byte(m))
	if err != nil {
		t.Fatalf("manifest with sound.tone: %v", err)
	}
	mv := mealsVersion("0.1.0")
	mv.Capabilities = append(mv.Capabilities, addonapi.CapSoundTone)
	if err := man.Matches("meals", mv, "arm"); err != nil {
		t.Errorf("manifest matching sound.tone entry: %v", err)
	}
}

// volume.set (volume1) runs on every device family, requires both api1 and volume1, and is skipped by
// devices built before volume1 rather than refusing the catalog.
func TestVolumeSetVersion(t *testing.T) {
	volume := func(v *Version) {
		v.Capabilities = append(v.Capabilities, addonapi.CapVolumeSet)
		v.Requires = append(v.Requires, addonapi.LevelVolume1)
		v.MinTECHO5["spot"] = "v1.7.0"
		v.MinTECHO5["dot"] = "v1.7.0"
	}
	c := valid()
	a := meals()
	volume(&a.Versions[0])
	c.Addons = append(c.Addons, a)
	b, _ := json.Marshal(c)
	if _, err := ParseKnown(b); err != nil {
		t.Fatalf("a volume.set version on show, spot and dot: %v", err)
	}
	for name, change := range map[string]func(v *Version){
		"no volume1": func(v *Version) { v.Requires = []string{addonapi.LevelAPI1} },
		"volume1 without volume.set": func(v *Version) {
			v.Capabilities = slices.DeleteFunc(v.Capabilities, func(c string) bool { return c == addonapi.CapVolumeSet })
		},
		"volume1 without api1": func(v *Version) { v.Requires = []string{addonapi.LevelVolume1} },
	} {
		c := valid()
		a := meals()
		volume(&a.Versions[0])
		change(&a.Versions[0])
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		if _, err := ParseKnown(b); err == nil {
			t.Errorf("%s: taken", name)
		}
	}

	// A device before volume1 skips the version rather than refusing the catalog.
	was := Features
	Features = slices.DeleteFunc(slices.Clone(Features), func(f string) bool { return f == addonapi.LevelVolume1 })
	got, err := Parse(b)
	Features = was
	if err != nil {
		t.Fatalf("refused where volume1 is unknown: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read where volume1 is unknown as %+v", a)
	}
}

// weather.read (weather1) runs on every device family, requires both api1 and weather1, and is skipped by
// devices built before weather1 rather than refusing the catalog.
func TestWeatherReadVersion(t *testing.T) {
	weather := func(v *Version) {
		v.Capabilities = append(v.Capabilities, addonapi.CapWeatherRead)
		v.Requires = append(v.Requires, addonapi.LevelWeather1)
		v.MinTECHO5["spot"] = "v1.7.0"
		v.MinTECHO5["dot"] = "v1.7.0"
	}
	c := valid()
	a := meals()
	weather(&a.Versions[0])
	c.Addons = append(c.Addons, a)
	b, _ := json.Marshal(c)
	if _, err := ParseKnown(b); err != nil {
		t.Fatalf("a weather.read version on show, spot and dot: %v", err)
	}
	for name, change := range map[string]func(v *Version){
		"no weather1": func(v *Version) { v.Requires = []string{addonapi.LevelAPI1} },
		"weather1 without weather.read": func(v *Version) {
			v.Capabilities = slices.DeleteFunc(v.Capabilities, func(c string) bool { return c == addonapi.CapWeatherRead })
		},
		"weather1 without api1": func(v *Version) { v.Requires = []string{addonapi.LevelWeather1} },
	} {
		c := valid()
		a := meals()
		weather(&a.Versions[0])
		change(&a.Versions[0])
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		if _, err := ParseKnown(b); err == nil {
			t.Errorf("%s: taken", name)
		}
	}

	// A device before weather1 skips the version rather than refusing the catalog.
	was := Features
	Features = slices.DeleteFunc(slices.Clone(Features), func(f string) bool { return f == addonapi.LevelWeather1 })
	got, err := Parse(b)
	Features = was
	if err != nil {
		t.Fatalf("refused where weather1 is unknown: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read where weather1 is unknown as %+v", a)
	}
}

// calendar.read (calendar1) runs on every device family, requires both api1 and calendar1, and is
// skipped by devices built before calendar1 rather than refusing the catalog.
func TestCalendarReadVersion(t *testing.T) {
	cal := func(v *Version) {
		v.Capabilities = append(v.Capabilities, addonapi.CapCalendarRead)
		v.Requires = append(v.Requires, addonapi.LevelCalendar1)
		v.MinTECHO5["spot"] = "v1.7.0"
		v.MinTECHO5["dot"] = "v1.7.0"
	}
	c := valid()
	a := meals()
	cal(&a.Versions[0])
	c.Addons = append(c.Addons, a)
	b, _ := json.Marshal(c)
	if _, err := ParseKnown(b); err != nil {
		t.Fatalf("a calendar.read version on show, spot and dot: %v", err)
	}
	for name, change := range map[string]func(v *Version){
		"no calendar1": func(v *Version) { v.Requires = []string{addonapi.LevelAPI1} },
		"calendar1 without calendar.read": func(v *Version) {
			v.Capabilities = slices.DeleteFunc(v.Capabilities, func(c string) bool { return c == addonapi.CapCalendarRead })
		},
		"calendar1 without api1": func(v *Version) { v.Requires = []string{addonapi.LevelCalendar1} },
	} {
		c := valid()
		a := meals()
		cal(&a.Versions[0])
		change(&a.Versions[0])
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		if _, err := ParseKnown(b); err == nil {
			t.Errorf("%s: taken", name)
		}
	}

	// A device before calendar1 skips the version rather than refusing the catalog.
	was := Features
	Features = slices.DeleteFunc(slices.Clone(Features), func(f string) bool { return f == addonapi.LevelCalendar1 })
	got, err := Parse(b)
	Features = was
	if err != nil {
		t.Fatalf("refused where calendar1 is unknown: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read where calendar1 is unknown as %+v", a)
	}
}

// camera.view (camera1) runs on the Shows and the Spot, requires api1 and camera1, is refused on a Dot,
// and is skipped by devices built before camera1 rather than refusing the catalog.
func TestCameraViewVersion(t *testing.T) {
	list := func(change func(v *Version)) []byte {
		c := valid()
		a := meals()
		v := &a.Versions[0]
		v.Capabilities = append(v.Capabilities, addonapi.CapCameraView)
		v.Requires = append(v.Requires, addonapi.LevelCamera1)
		v.MinTECHO5["spot"] = "v1.7.0"
		if change != nil {
			change(v)
		}
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		return b
	}
	b := list(nil)
	if _, err := ParseKnown(b); err != nil {
		t.Fatalf("a camera.view version on show and spot: %v", err)
	}
	for name, change := range map[string]func(v *Version){
		"no camera1": func(v *Version) { v.Requires = []string{addonapi.LevelAPI1} },
		"camera1 without camera.view": func(v *Version) {
			v.Capabilities = slices.DeleteFunc(v.Capabilities, func(c string) bool { return c == addonapi.CapCameraView })
		},
		"a dot": func(v *Version) { v.MinTECHO5["dot"] = "v1.7.0" },
	} {
		if _, err := ParseKnown(list(change)); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	was := Features
	Features = slices.DeleteFunc(slices.Clone(Features), func(f string) bool { return f == addonapi.LevelCamera1 })
	got, err := Parse(b)
	Features = was
	if err != nil {
		t.Fatalf("refused where camera1 is unknown: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read where camera1 is unknown as %+v", a)
	}
}

// listen.longer (listen1) runs on every device family, needs assistant and listen1, and is skipped by
// devices built before listen1 rather than refusing the catalog.
func TestListenLongerVersion(t *testing.T) {
	list := func(change func(v *Version)) []byte {
		c := valid()
		a := meals()
		v := &a.Versions[0]
		v.Capabilities = append(v.Capabilities, addonapi.CapAssistant, addonapi.CapListenLonger)
		v.Requires = append(v.Requires, addonapi.LevelAssistant1, addonapi.LevelListen1)
		v.Assistant = &addonapi.Assistant{Commands: []addonapi.AssistantCommand{{Name: v.Commands[0], Description: "The next step."}}, Sends: "Nothing"}
		if change != nil {
			change(v)
		}
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		return b
	}
	b := list(nil)
	if _, err := ParseKnown(b); err != nil {
		t.Fatalf("a listen.longer version: %v", err)
	}
	drop := func(s []string, x string) []string {
		return slices.DeleteFunc(s, func(c string) bool { return c == x })
	}
	for name, change := range map[string]func(v *Version){
		"no listen1":                    func(v *Version) { v.Requires = drop(v.Requires, addonapi.LevelListen1) },
		"listen1 without listen.longer": func(v *Version) { v.Capabilities = drop(v.Capabilities, addonapi.CapListenLonger) },
		"no assistant": func(v *Version) {
			v.Capabilities, v.Requires, v.Assistant = drop(v.Capabilities, addonapi.CapAssistant), drop(v.Requires, addonapi.LevelAssistant1), nil
		},
	} {
		if _, err := ParseKnown(list(change)); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	was := Features
	Features = slices.DeleteFunc(slices.Clone(Features), func(f string) bool { return f == addonapi.LevelListen1 })
	got, err := Parse(b)
	Features = was
	if err != nil {
		t.Fatalf("refused where listen1 is unknown: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read where listen1 is unknown as %+v", a)
	}
}

// sound.upload (upload1) runs on every device family, requires api1 and upload1, needs sound beside it,
// and is skipped by devices built before upload1 rather than refusing the catalog.
func TestSoundUploadVersion(t *testing.T) {
	upload := func(v *Version) {
		v.Capabilities = append(v.Capabilities, addonapi.CapSound, addonapi.CapSoundUpload)
		v.Requires = append(v.Requires, addonapi.LevelUpload1)
		v.MinTECHO5["spot"] = "v1.7.0"
		v.MinTECHO5["dot"] = "v1.7.0"
	}
	c := valid()
	a := meals()
	upload(&a.Versions[0])
	c.Addons = append(c.Addons, a)
	b, _ := json.Marshal(c)
	if _, err := ParseKnown(b); err != nil {
		t.Fatalf("a sound.upload version on show, spot and dot: %v", err)
	}
	for name, change := range map[string]func(v *Version){
		"no upload1": func(v *Version) { v.Requires = []string{addonapi.LevelAPI1} },
		"upload1 without sound.upload": func(v *Version) {
			v.Capabilities = slices.DeleteFunc(v.Capabilities, func(c string) bool { return c == addonapi.CapSoundUpload })
		},
		"sound.upload without sound": func(v *Version) {
			v.Capabilities = slices.DeleteFunc(v.Capabilities, func(c string) bool { return c == addonapi.CapSound })
		},
		"upload1 without api1": func(v *Version) { v.Requires = []string{addonapi.LevelUpload1} },
	} {
		c := valid()
		a := meals()
		upload(&a.Versions[0])
		change(&a.Versions[0])
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		if _, err := ParseKnown(b); err == nil {
			t.Errorf("%s: taken", name)
		}
	}

	// A device before upload1 skips the version rather than refusing the catalog.
	was := Features
	Features = slices.DeleteFunc(slices.Clone(Features), func(f string) bool { return f == addonapi.LevelUpload1 })
	got, err := Parse(b)
	Features = was
	if err != nil {
		t.Fatalf("refused where upload1 is unknown: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read where upload1 is unknown as %+v", a)
	}

	// addon.json is held to the same: sound.upload only beside sound.
	if err := ValidCapabilities([]string{addonapi.CapSoundUpload}); err == nil {
		t.Error("sound.upload alone was taken")
	}
	if err := ValidCapabilities([]string{addonapi.CapSound, addonapi.CapSoundUpload}); err != nil {
		t.Errorf("sound and sound.upload: %v", err)
	}
}

// screen.face (face1) requires api1, screen1 and face1, runs on Shows and Spot only (refused on
// Dots), requires screen, and never goes with screen.hold or panel. addon.json's optional "face"
// object is accepted only with screen.face.
func TestScreenFaceVersion(t *testing.T) {
	if !slices.Contains(Features, addonapi.LevelFace1) {
		t.Fatalf("Features does not include %q", addonapi.LevelFace1)
	}
	face := func(v *Version) {
		v.Capabilities = append(v.Capabilities, addonapi.CapScreen, addonapi.CapScreenFace)
		v.Requires = append(v.Requires, addonapi.LevelScreen1, addonapi.LevelFace1)
		v.MinTECHO5["spot"] = "v1.7.0"
	}
	c := valid()
	a := meals()
	face(&a.Versions[0])
	c.Addons = append(c.Addons, a)
	b, _ := json.Marshal(c)
	if _, err := ParseKnown(b); err != nil {
		t.Fatalf("a screen.face version on show and spot: %v", err)
	}
	for name, change := range map[string]func(v *Version){
		"names dot": func(v *Version) { v.MinTECHO5["dot"] = "v1.7.0" },
		"without screen": func(v *Version) {
			v.Capabilities = slices.DeleteFunc(v.Capabilities, func(c string) bool { return c == addonapi.CapScreen })
			v.Requires = []string{addonapi.LevelAPI1, addonapi.LevelFace1}
		},
		"with screen.hold": func(v *Version) {
			v.Capabilities = append(v.Capabilities, addonapi.CapScreenHold)
			v.Requires = append(v.Requires, addonapi.LevelHold1)
		},
		"with panel": func(v *Version) {
			v.Capabilities = append(v.Capabilities, addonapi.CapPanel)
			v.Requires = append(v.Requires, addonapi.LevelPanel1)
		},
		"no face1 in requires": func(v *Version) {
			v.Requires = []string{addonapi.LevelAPI1, addonapi.LevelScreen1}
		},
		"face1 without screen.face": func(v *Version) {
			v.Capabilities = slices.DeleteFunc(v.Capabilities, func(c string) bool { return c == addonapi.CapScreenFace })
		},
	} {
		c := valid()
		a := meals()
		face(&a.Versions[0])
		change(&a.Versions[0])
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		if _, err := ParseKnown(b); err == nil {
			t.Errorf("%s: taken", name)
		}
	}

	// A device built before face1 skips the version rather than refusing the catalog.
	was := Features
	Features = slices.DeleteFunc(slices.Clone(Features), func(f string) bool { return f == addonapi.LevelFace1 })
	got, err := Parse(b)
	Features = was
	if err != nil {
		t.Fatalf("refused where face1 is unknown: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read where face1 is unknown as %+v", a)
	}

	// addon.json: "face": {"time": true} is accepted with screen.face and refused without it.
	noFaceCap := strings.Replace(mealsManifest, `"entities"]`, `"entities","screen"],"face":{"time":true}`, 1)
	if _, err := ParseManifest([]byte(noFaceCap)); err == nil || !strings.Contains(err.Error(), "face") {
		t.Errorf(`manifest "face" without screen.face: %v`, err)
	}
	withFace := strings.Replace(mealsManifest, `"entities"]`, `"entities","screen","screen.face"],"face":{"time":true}`, 1)
	man, err := ParseManifest([]byte(withFace))
	if err != nil {
		t.Fatalf(`manifest with "face": {"time": true}: %v`, err)
	}
	if man.Face == nil || !man.Face.Time {
		t.Fatalf("manifest.Face = %+v, want Time=true", man.Face)
	}
	// "timers" (face2) needs alarms.read beside screen.face.
	noAlarms := strings.Replace(withFace, `{"time":true}`, `{"timers":true}`, 1)
	if _, err := ParseManifest([]byte(noAlarms)); err == nil || !strings.Contains(err.Error(), "alarms.read") {
		t.Errorf(`"face": {"timers": true} without alarms.read: %v`, err)
	}
	withAlarms := strings.Replace(noAlarms, `"screen.face"]`, `"screen.face","alarms.read"]`, 1)
	if m, err := ParseManifest([]byte(withAlarms)); err != nil || m.Face == nil || !m.Face.Timers {
		t.Errorf(`"face": {"timers": true} with alarms.read: %v`, err)
	}
	both := Version{Capabilities: []string{addonapi.CapScreen, addonapi.CapScreenFace, addonapi.CapAlarmsRead}}
	if !both.mayRequire(addonapi.LevelFace2) || (Version{Capabilities: both.Capabilities[:2]}).mayRequire(addonapi.LevelFace2) {
		t.Error("face2 is for a version with screen.face and alarms.read")
	}
	// "music" (face3) needs nothing beside screen.face.
	withMusic := strings.Replace(withFace, `{"time":true}`, `{"music":true}`, 1)
	if m, err := ParseManifest([]byte(withMusic)); err != nil || m.Face == nil || !m.Face.Music {
		t.Errorf(`"face": {"music": true}: %v`, err)
	}
	if !(Version{Capabilities: both.Capabilities[:2]}).mayRequire(addonapi.LevelFace3) || (Version{Capabilities: both.Capabilities[:1]}).mayRequire(addonapi.LevelFace3) {
		t.Error("face3 is for a version with screen.face")
	}

	mv := mealsVersion("0.1.0")
	mv.Capabilities = append(mv.Capabilities, addonapi.CapScreen, addonapi.CapScreenFace)
	if err := man.Matches("meals", mv, "arm"); err != nil {
		t.Errorf("manifest matching screen.face entry: %v", err)
	}
}

// radio.control (radio1) requires api1 and radio1, runs on Shows and Spot only (refused on Dots,
// which have no Radio page), and is skipped on devices built before radio1.
func TestRadioControlVersion(t *testing.T) {
	if !slices.Contains(Features, addonapi.LevelRadio1) {
		t.Fatalf("Features does not include %q", addonapi.LevelRadio1)
	}
	radio := func(v *Version) {
		v.Capabilities = append(v.Capabilities, addonapi.CapRadioControl)
		v.Requires = append(v.Requires, addonapi.LevelRadio1)
		v.MinTECHO5["spot"] = "v1.7.0"
	}
	c := valid()
	a := meals()
	radio(&a.Versions[0])
	c.Addons = append(c.Addons, a)
	b, _ := json.Marshal(c)
	if _, err := ParseKnown(b); err != nil {
		t.Fatalf("a radio.control version on show and spot: %v", err)
	}
	for name, change := range map[string]func(v *Version){
		"names dot": func(v *Version) { v.MinTECHO5["dot"] = "v1.7.0" },
		"no radio1 in requires": func(v *Version) {
			v.Requires = []string{addonapi.LevelAPI1}
		},
		"radio1 without radio.control": func(v *Version) {
			v.Capabilities = slices.DeleteFunc(v.Capabilities, func(c string) bool { return c == addonapi.CapRadioControl })
		},
	} {
		c := valid()
		a := meals()
		radio(&a.Versions[0])
		change(&a.Versions[0])
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		if _, err := ParseKnown(b); err == nil {
			t.Errorf("%s: taken", name)
		}
	}

	// A device built before radio1 skips the version rather than refusing the catalog.
	was := Features
	Features = slices.DeleteFunc(slices.Clone(Features), func(f string) bool { return f == addonapi.LevelRadio1 })
	got, err := Parse(b)
	Features = was
	if err != nil {
		t.Fatalf("refused where radio1 is unknown: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read where radio1 is unknown as %+v", a)
	}

	// addon.json with radio.control parses and matches the catalog entry.
	m := strings.Replace(mealsManifest, `"entities"]`, `"entities","radio.control"]`, 1)
	man, err := ParseManifest([]byte(m))
	if err != nil {
		t.Fatalf("manifest with radio.control: %v", err)
	}
	mv := mealsVersion("0.1.0")
	mv.Capabilities = append(mv.Capabilities, addonapi.CapRadioControl)
	if err := man.Matches("meals", mv, "arm"); err != nil {
		t.Errorf("manifest matching radio.control entry: %v", err)
	}
}

// Picture layouts (look1): a version that sets "looks": true infers "look1" in Version.uses,
// requires screen.face or screen.full (so Dot is also refused), matches addon.json's "looks", and
// is skipped on devices built before look1.
func TestLook1Version(t *testing.T) {
	if !slices.Contains(Features, addonapi.LevelLook1) {
		t.Fatalf("Features does not include %q", addonapi.LevelLook1)
	}
	withFaceLook := func(v *Version) {
		v.Capabilities = append(v.Capabilities, addonapi.CapScreen, addonapi.CapScreenFace)
		v.Looks = true
		v.Requires = append(v.Requires, addonapi.LevelScreen1, addonapi.LevelFace1, addonapi.LevelLook1)
		v.MinTECHO5["spot"] = "v1.7.0"
	}
	withFullLook := func(v *Version) {
		v.Capabilities = append(v.Capabilities, addonapi.CapScreen, addonapi.CapScreenFull)
		v.Looks = true
		v.Requires = append(v.Requires, addonapi.LevelScreen1, addonapi.LevelPage1, addonapi.LevelLook1)
		v.MinTECHO5["spot"] = "v1.7.0"
	}

	for name, setup := range map[string]func(*Version){
		"screen.face with looks": withFaceLook,
		"screen.full with looks": withFullLook,
	} {
		c := valid()
		a := meals()
		setup(&a.Versions[0])
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		if _, err := ParseKnown(b); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}

	for name, change := range map[string]func(v *Version){
		"missing look1 in requires": func(v *Version) {
			v.Requires = slices.DeleteFunc(v.Requires, func(f string) bool { return f == addonapi.LevelLook1 })
		},
		"look1 without looks": func(v *Version) {
			v.Looks = false
		},
		"looks without face or full": func(v *Version) {
			v.Capabilities = slices.DeleteFunc(v.Capabilities, func(c string) bool { return c == addonapi.CapScreenFace })
			v.Requires = slices.DeleteFunc(v.Requires, func(f string) bool { return f == addonapi.LevelFace1 })
		},
		"names dot": func(v *Version) {
			v.MinTECHO5["dot"] = "v1.7.0"
		},
	} {
		c := valid()
		a := meals()
		withFaceLook(&a.Versions[0])
		change(&a.Versions[0])
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		if _, err := ParseKnown(b); err == nil {
			t.Errorf("%s: taken", name)
		}
	}

	// A device built before look1 skips the version rather than refusing the catalog.
	c := valid()
	a := meals()
	withFaceLook(&a.Versions[0])
	c.Addons = append(c.Addons, a)
	b, _ := json.Marshal(c)
	was := Features
	Features = slices.DeleteFunc(slices.Clone(Features), func(f string) bool { return f == addonapi.LevelLook1 })
	got, err := Parse(b)
	Features = was
	if err != nil {
		t.Fatalf("refused where look1 is unknown: %v", err)
	}
	if found, _ := got.Find("meals"); !found.NeedsNewer() {
		t.Errorf("read where look1 is unknown as %+v", found)
	}

	// addon.json: "looks": true requires screen.face or screen.full and must match the catalog entry.
	noCap := strings.Replace(mealsManifest, `"entities"]`, `"entities","screen"],"looks":true`, 1)
	if _, err := ParseManifest([]byte(noCap)); err == nil || !strings.Contains(err.Error(), "looks") {
		t.Errorf(`manifest "looks": true without face/full: %v`, err)
	}
	withCap := strings.Replace(mealsManifest, `"entities"]`, `"entities","screen","screen.face"],"looks":true`, 1)
	man, err := ParseManifest([]byte(withCap))
	if err != nil {
		t.Fatalf(`manifest with "looks": true: %v`, err)
	}
	if !man.Looks {
		t.Fatal("manifest.Looks = false, want true")
	}
	mv := mealsVersion("0.1.0")
	mv.Capabilities = append(mv.Capabilities, addonapi.CapScreen, addonapi.CapScreenFace)
	if err := man.Matches("meals", mv, "arm"); err == nil {
		t.Error("manifest with looks=true matched version with looks=false")
	}
	mv.Looks = true
	if err := man.Matches("meals", mv, "arm"); err != nil {
		t.Errorf("manifest matching looks=true entry: %v", err)
	}
}

// built before it skips the version rather than refusing the domain.
func TestText1Version(t *testing.T) {
	text := func(v *Version) {
		v.Entities = append(v.Entities, "text.server")
		v.Requires = append(v.Requires, addonapi.LevelText1)
	}
	c := valid()
	a := meals()
	text(&a.Versions[0])
	c.Addons = append(c.Addons, a)
	b, _ := json.Marshal(c)
	if _, err := ParseKnown(b); err != nil {
		t.Fatalf("a text entity: %v", err)
	}
	c = valid()
	a = meals()
	text(&a.Versions[0])
	a.Versions[0].Requires = slices.DeleteFunc(a.Versions[0].Requires, func(f string) bool { return f == addonapi.LevelText1 })
	c.Addons = append(c.Addons, a)
	if nb, _ := json.Marshal(c); true {
		if _, err := ParseKnown(nb); err == nil {
			t.Error("text without text1 required: taken")
		}
	}
	was := Features
	Features = slices.DeleteFunc(slices.Clone(Features), func(f string) bool { return f == addonapi.LevelText1 })
	got, err := Parse(b)
	Features = was
	if err != nil {
		t.Fatalf("refused where text1 is unknown: %v", err)
	}
	if found, _ := got.Find("meals"); !found.NeedsNewer() {
		t.Errorf("read where text1 is unknown as %+v", found)
	}
}

// mic.listen (mic1) runs on every device family (Shows, Spot and Dots), requires both api1 and
// mic1, and is skipped by devices built before mic1 rather than refusing the catalog.
func TestMicListenVersion(t *testing.T) {
	mic := func(v *Version) {
		v.Capabilities = append(v.Capabilities, addonapi.CapMicListen)
		v.Requires = append(v.Requires, addonapi.LevelMic1)
		v.MinTECHO5["spot"] = "v1.7.0"
		v.MinTECHO5["dot"] = "v1.7.0"
	}
	c := valid()
	a := meals()
	mic(&a.Versions[0])
	c.Addons = append(c.Addons, a)
	b, _ := json.Marshal(c)
	if _, err := ParseKnown(b); err != nil {
		t.Fatalf("a mic.listen version on show, spot and dot: %v", err)
	}
	for name, change := range map[string]func(v *Version){
		"no mic1": func(v *Version) { v.Requires = []string{addonapi.LevelAPI1} },
		"mic1 without mic.listen": func(v *Version) {
			v.Capabilities = slices.DeleteFunc(v.Capabilities, func(c string) bool { return c == addonapi.CapMicListen })
		},
		"mic1 without api1": func(v *Version) { v.Requires = []string{addonapi.LevelMic1} },
	} {
		c := valid()
		a := meals()
		mic(&a.Versions[0])
		change(&a.Versions[0])
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		if _, err := ParseKnown(b); err == nil {
			t.Errorf("%s: taken", name)
		}
	}

	// A device before mic1 skips the version rather than refusing the catalog.
	was := Features
	Features = slices.DeleteFunc(slices.Clone(Features), func(f string) bool { return f == addonapi.LevelMic1 })
	got, err := Parse(b)
	Features = was
	if err != nil {
		t.Fatalf("refused where mic1 is unknown: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read where mic1 is unknown as %+v", a)
	}

	// addon.json with mic.listen parses and matches the catalog entry.
	m := strings.Replace(mealsManifest, `"entities"]`, `"entities","mic.listen"]`, 1)
	man, err := ParseManifest([]byte(m))
	if err != nil {
		t.Fatalf("manifest with mic.listen: %v", err)
	}
	mv := mealsVersion("0.1.0")
	mv.Capabilities = append(mv.Capabilities, addonapi.CapMicListen)
	if err := man.Matches("meals", mv, "arm"); err != nil {
		t.Errorf("manifest matching mic.listen entry: %v", err)
	}
}

// audio.play (audio1) runs on every device family, requires both api1 and audio1, and is skipped by
// devices built before audio1 rather than refusing the catalog.
func TestAudioPlayVersion(t *testing.T) {
	play := func(v *Version) {
		v.Capabilities = append(v.Capabilities, addonapi.CapAudioPlay)
		v.Requires = append(v.Requires, addonapi.LevelAudio1)
		v.MinTECHO5["spot"] = "v1.7.0"
		v.MinTECHO5["dot"] = "v1.7.0"
	}
	c := valid()
	a := meals()
	play(&a.Versions[0])
	c.Addons = append(c.Addons, a)
	b, _ := json.Marshal(c)
	if _, err := ParseKnown(b); err != nil {
		t.Fatalf("an audio.play version on show, spot and dot: %v", err)
	}
	for name, change := range map[string]func(v *Version){
		"no audio1": func(v *Version) { v.Requires = []string{addonapi.LevelAPI1} },
		"audio1 without audio.play": func(v *Version) {
			v.Capabilities = slices.DeleteFunc(v.Capabilities, func(c string) bool { return c == addonapi.CapAudioPlay })
		},
		"audio1 without api1": func(v *Version) { v.Requires = []string{addonapi.LevelAudio1} },
	} {
		c := valid()
		a := meals()
		play(&a.Versions[0])
		change(&a.Versions[0])
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		if _, err := ParseKnown(b); err == nil {
			t.Errorf("%s: taken", name)
		}
	}

	// A device before audio1 skips the version rather than refusing the catalog.
	was := Features
	Features = slices.DeleteFunc(slices.Clone(Features), func(f string) bool { return f == addonapi.LevelAudio1 })
	got, err := Parse(b)
	Features = was
	if err != nil {
		t.Fatalf("refused where audio1 is unknown: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read where audio1 is unknown as %+v", a)
	}
}

// nowplaying (nowplaying1) goes only with audio.play, requires api1, audio1 and nowplaying1, and is
// skipped by devices built before nowplaying1 rather than refusing the catalog.
func TestNowPlayingVersion(t *testing.T) {
	playing := func(v *Version) {
		v.Capabilities = append(v.Capabilities, addonapi.CapAudioPlay, addonapi.CapNowPlaying)
		v.Requires = append(v.Requires, addonapi.LevelAudio1, addonapi.LevelNowPlaying1)
		v.MinTECHO5["spot"] = "v1.7.0"
		v.MinTECHO5["dot"] = "v1.7.0"
	}
	c := valid()
	a := meals()
	playing(&a.Versions[0])
	c.Addons = append(c.Addons, a)
	b, _ := json.Marshal(c)
	if _, err := ParseKnown(b); err != nil {
		t.Fatalf("a nowplaying version on show, spot and dot: %v", err)
	}
	for name, change := range map[string]func(v *Version){
		"no nowplaying1": func(v *Version) { v.Requires = []string{addonapi.LevelAPI1, addonapi.LevelAudio1} },
		"nowplaying1 without nowplaying": func(v *Version) {
			v.Capabilities = slices.DeleteFunc(v.Capabilities, func(c string) bool { return c == addonapi.CapNowPlaying })
		},
		"nowplaying without audio.play": func(v *Version) {
			v.Capabilities = slices.DeleteFunc(v.Capabilities, func(c string) bool { return c == addonapi.CapAudioPlay })
			v.Requires = []string{addonapi.LevelAPI1, addonapi.LevelNowPlaying1}
		},
	} {
		c := valid()
		a := meals()
		playing(&a.Versions[0])
		change(&a.Versions[0])
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		if _, err := ParseKnown(b); err == nil {
			t.Errorf("%s: taken", name)
		}
	}

	// A device before nowplaying1 skips the version rather than refusing the catalog.
	was := Features
	Features = slices.DeleteFunc(slices.Clone(Features), func(f string) bool { return f == addonapi.LevelNowPlaying1 })
	got, err := Parse(b)
	Features = was
	if err != nil {
		t.Fatalf("refused where nowplaying1 is unknown: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read where nowplaying1 is unknown as %+v", a)
	}
}

// assistant (assistant1) goes only with commands, lists commands the version has, asks again for a command
// more or other words for what is sent out, never through Home Assistant, and is skipped by older devices.
func TestAssistantVersion(t *testing.T) {
	gives := func(v *Version) {
		v.Capabilities = append(v.Capabilities, addonapi.CapAssistant)
		v.Requires = append(v.Requires, addonapi.LevelAssistant1)
		v.Assistant = &addonapi.Assistant{Commands: []addonapi.AssistantCommand{{Name: "next", Description: "Reads the next step."}},
			Sends: "Sends nothing"}
	}
	parse := func(change func(v *Version)) ([]byte, error) {
		c := valid()
		a := meals()
		gives(&a.Versions[0])
		change(&a.Versions[0])
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		_, err := ParseKnown(b)
		return b, err
	}
	b, err := parse(func(*Version) {})
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(v *Version){
		"no assistant1":        func(v *Version) { v.Requires = []string{addonapi.LevelAPI1} },
		"no capability":        func(v *Version) { v.Capabilities = v.Capabilities[:len(v.Capabilities)-1] },
		"nothing listed":       func(v *Version) { v.Assistant = nil },
		"no command":           func(v *Version) { v.Assistant.Commands = nil },
		"a command not listed": func(v *Version) { v.Assistant.Commands[0].Name = "dance" },
		"a command twice":      func(v *Version) { v.Assistant.Commands = append(v.Assistant.Commands, v.Assistant.Commands[0]) },
		"no description":       func(v *Version) { v.Assistant.Commands[0].Description = " " },
		"nothing on what goes": func(v *Version) { v.Assistant.Sends = "" },
		"hidden words":         func(v *Version) { v.Assistant.Sends = "Sends nothing\u202e" },
		"without commands": func(v *Version) {
			v.Capabilities = slices.DeleteFunc(v.Capabilities, func(c string) bool { return c == addonapi.CapCommands })
			v.Commands = nil
		},
	} {
		if _, err := parse(change); err == nil {
			t.Errorf("%s: taken", name)
		}
	}

	// The name the model calls a command by holds the add-on's id too, and the AI services take 64 characters.
	named := meals().Versions[0]
	gives(&named)
	if err := named.valid(strings.Repeat("a", 53), Format); err != nil {
		t.Errorf("a name of 64 characters: %v", err)
	}
	if err := named.valid(strings.Repeat("a", 54), Format); err == nil {
		t.Error("a name of 65 characters: taken")
	}

	was := Features
	Features = slices.DeleteFunc(slices.Clone(Features), func(f string) bool { return f == addonapi.LevelAssistant1 })
	got, err := Parse(b)
	Features = was
	if err != nil {
		t.Fatalf("refused where assistant1 is unknown: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read where assistant1 is unknown as %+v", a)
	}

	plain, v := mealsVersion("0.1.0"), mealsVersion("0.2.0")
	gives(&v)
	before := v.Asks("arm")
	if more := before.More(plain.Asks("arm")); !slices.Equal(more, []string{"the assistant capability", "the assistant running next", "what it sends out: Sends nothing"}) {
		t.Errorf("more: %v", more)
	}
	for want, change := range map[string]func(v *Version){
		"the assistant running start_cooking": func(v *Version) {
			v.Assistant.Commands = append(v.Assistant.Commands, addonapi.AssistantCommand{Name: "start_cooking", Description: "Starts."})
		},
		"what it sends out: Sends pictures to Example AI": func(v *Version) { v.Assistant.Sends = "Sends pictures to Example AI" },
	} {
		w := mealsVersion("0.3.0")
		gives(&w)
		change(&w)
		w.HARead = []string{"light.example"} // the one thing Home Assistant's Install may agree to
		asks := w.Asks("arm")
		if more := asks.More(before); !slices.Contains(more, want) {
			t.Errorf("more: %v, want %q", more, want)
		}
		if asks.OnlyHARead(before) {
			t.Errorf("%s could be agreed to from Home Assistant", want)
		}
		same := v
		if Shown(meals(), w) == Shown(meals(), same) {
			t.Errorf("%s left the digest the same", want)
		}
	}
	if more := v.Asks("arm").More(before); len(more) != 0 {
		t.Errorf("the same again: %v", more)
	}
}

// A manifest's assistant is its catalog entry's, and each command's name for the model is short enough.
func TestAssistantManifest(t *testing.T) {
	with := func(id, command, sends string) string {
		s := strings.Replace(mealsManifest, `"entities"],`, `"entities","assistant"],`, 1)
		s = strings.Replace(s, `{"name":"next"}`, `{"name":"`+command+`"}`, 1)
		s = strings.Replace(s, `"id":"meals"`, `"id":"`+id+`"`, 1)
		return strings.TrimSuffix(s, "}") + `,"assistant":{"commands":[{"name":"` + command + `","description":"Reads it."}],"sends":"` + sends + `"}}`
	}
	m, err := ParseManifest([]byte(with("meals", "next", "Sends nothing")))
	if err != nil {
		t.Fatal(err)
	}
	v := mealsVersion("0.1.0")
	v.Capabilities = append(v.Capabilities, addonapi.CapAssistant)
	v.Requires = append(v.Requires, addonapi.LevelAssistant1)
	v.Assistant = &addonapi.Assistant{Commands: []addonapi.AssistantCommand{{Name: "next", Description: "Reads it."}}, Sends: "Sends nothing"}
	if err := m.Matches("meals", v, "arm"); err != nil {
		t.Error(err)
	}
	v.Assistant.Sends = "Sends pictures to Example AI"
	if err := m.Matches("meals", v, "arm"); err == nil {
		t.Error("other words for what it sends than the catalog's were taken")
	}
	if _, err := ParseManifest([]byte(with(strings.Repeat("a", 40), strings.Repeat("b", 30), "Sends nothing"))); err == nil {
		t.Error("a name too long for the AI services was taken")
	}
}

// video.stream (videostream1) requires screen, panel and video.stream (with api1, screen1, panel1
// and videostream1), is refused without panel, and is skipped by devices built before videostream1.
func TestVideoStreamVersion(t *testing.T) {
	stream := func(v *Version) {
		v.Capabilities = append(v.Capabilities, addonapi.CapScreen, addonapi.CapPanel, addonapi.CapVideoStream)
		v.Requires = append(v.Requires, addonapi.LevelScreen1, addonapi.LevelPanel1, addonapi.LevelVideoStream1)
	}
	c := valid()
	a := meals()
	stream(&a.Versions[0])
	c.Addons = append(c.Addons, a)
	b, _ := json.Marshal(c)
	if _, err := ParseKnown(b); err != nil {
		t.Fatalf("a video.stream version on show: %v", err)
	}
	for name, change := range map[string]func(v *Version){
		"no videostream1": func(v *Version) {
			v.Requires = slices.DeleteFunc(v.Requires, func(r string) bool { return r == addonapi.LevelVideoStream1 })
		},
		"videostream1 without video.stream": func(v *Version) {
			v.Capabilities = slices.DeleteFunc(v.Capabilities, func(c string) bool { return c == addonapi.CapVideoStream })
		},
		"video.stream without panel": func(v *Version) {
			v.Capabilities = slices.DeleteFunc(v.Capabilities, func(c string) bool { return c == addonapi.CapPanel })
			v.Requires = slices.DeleteFunc(v.Requires, func(r string) bool { return r == addonapi.LevelPanel1 })
		},
	} {
		c := valid()
		a := meals()
		stream(&a.Versions[0])
		change(&a.Versions[0])
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		if _, err := ParseKnown(b); err == nil {
			t.Errorf("%s: taken", name)
		}
	}

	// A device before videostream1 skips the version rather than refusing the catalog.
	was := Features
	Features = slices.DeleteFunc(slices.Clone(Features), func(f string) bool { return f == addonapi.LevelVideoStream1 })
	got, err := Parse(b)
	Features = was
	if err != nil {
		t.Fatalf("refused where videostream1 is unknown: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read where videostream1 is unknown as %+v", a)
	}
}

// screen.standin (standin1) requires api1, screen1 and standin1, needs screen, is not for a Dot, and
// goes with "stands_in", which names only pages an add-on can stand in for ("weather"); addon.json
// says the same, and its stands_in matches the catalog's.
func TestScreenStandInVersion(t *testing.T) {
	if !slices.Contains(Features, addonapi.LevelStandin1) {
		t.Fatalf("Features does not include %q", addonapi.LevelStandin1)
	}
	standin := func(v *Version) {
		v.Capabilities = append(v.Capabilities, addonapi.CapScreen, addonapi.CapScreenStandIn)
		v.Requires = append(v.Requires, addonapi.LevelScreen1, addonapi.LevelStandin1)
		v.StandsIn = []string{addonapi.StandInWeather}
		v.MinTECHO5["spot"] = "v1.7.0"
	}
	c := valid()
	a := meals()
	standin(&a.Versions[0])
	c.Addons = append(c.Addons, a)
	b, _ := json.Marshal(c)
	if _, err := ParseKnown(b); err != nil {
		t.Fatalf("a screen.standin version: %v", err)
	}
	for name, change := range map[string]func(v *Version){
		"names dot": func(v *Version) { v.MinTECHO5["dot"] = "v1.7.0" },
		"without screen": func(v *Version) {
			v.Capabilities = slices.DeleteFunc(v.Capabilities, func(c string) bool { return c == addonapi.CapScreen })
			v.Requires = []string{addonapi.LevelAPI1, addonapi.LevelStandin1}
		},
		"no standin1 in requires": func(v *Version) {
			v.Requires = []string{addonapi.LevelAPI1, addonapi.LevelScreen1}
		},
		"no stands_in":        func(v *Version) { v.StandsIn = nil },
		"stands in for clock": func(v *Version) { v.StandsIn = []string{"clock"} },
		"weather twice":       func(v *Version) { v.StandsIn = []string{"weather", "weather"} },
		"stands_in without screen.standin": func(v *Version) {
			v.Capabilities = slices.DeleteFunc(v.Capabilities, func(c string) bool { return c == addonapi.CapScreenStandIn })
		},
	} {
		c := valid()
		a := meals()
		standin(&a.Versions[0])
		change(&a.Versions[0])
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		if _, err := ParseKnown(b); err == nil {
			t.Errorf("%s: taken", name)
		}
	}

	// A device built before standin1 skips the version rather than refusing the catalog.
	was := Features
	Features = slices.DeleteFunc(slices.Clone(Features), func(f string) bool { return f == addonapi.LevelStandin1 })
	got, err := Parse(b)
	Features = was
	if err != nil {
		t.Fatalf("refused where standin1 is unknown: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read where standin1 is unknown as %+v", a)
	}

	// addon.json.
	for name, m := range map[string]string{
		"stands_in without screen.standin": strings.Replace(mealsManifest, `"entities"]`, `"entities","screen"],"stands_in":["weather"]`, 1),
		"screen.standin without stands_in": strings.Replace(mealsManifest, `"entities"]`, `"entities","screen","screen.standin"]`, 1),
		"stands in for clock":              strings.Replace(mealsManifest, `"entities"]`, `"entities","screen","screen.standin"],"stands_in":["clock"]`, 1),
		"screen.standin without screen":    strings.Replace(mealsManifest, `"entities"]`, `"entities","screen.standin"],"stands_in":["weather"]`, 1),
	} {
		if _, err := ParseManifest([]byte(m)); err == nil {
			t.Errorf("manifest %s: taken", name)
		}
	}
	with := strings.Replace(mealsManifest, `"entities"]`, `"entities","screen","screen.standin"],"stands_in":["weather"]`, 1)
	man, err := ParseManifest([]byte(with))
	if err != nil {
		t.Fatalf("manifest with stands_in: %v", err)
	}
	mv := mealsVersion("0.1.0")
	mv.Capabilities = append(mv.Capabilities, addonapi.CapScreen, addonapi.CapScreenStandIn)
	if err := man.Matches("meals", mv, "arm"); err == nil {
		t.Error("a manifest standing in for weather matched an entry with no stands_in")
	}
	mv.StandsIn = []string{addonapi.StandInWeather}
	if err := man.Matches("meals", mv, "arm"); err != nil {
		t.Errorf("manifest matching screen.standin entry: %v", err)
	}
}

// look2 (a canvas picture that takes a tap) is in a scene the catalog never sees, so a version may
// require it when it sends canvas scenes (looks), and not otherwise.
func TestLook2Required(t *testing.T) {
	if !(Version{Looks: true}).mayRequire(addonapi.LevelLook2) {
		t.Error("a version with looks may not require look2")
	}
	if (Version{}).mayRequire(addonapi.LevelLook2) {
		t.Error("a version without looks may require look2")
	}
}

// buttons.claim (claim1) requires both api1 and claim1, and is skipped by devices built before claim1
// rather than refusing the catalog.
func TestButtonsClaimVersion(t *testing.T) {
	claim := func(v *Version) {
		v.Capabilities = append(v.Capabilities, addonapi.CapButtonsClaim)
		v.Requires = append(v.Requires, addonapi.LevelClaim1)
		v.MinTECHO5["dot"] = "v1.7.0"
	}
	c := valid()
	a := meals()
	claim(&a.Versions[0])
	c.Addons = append(c.Addons, a)
	b, _ := json.Marshal(c)
	if _, err := ParseKnown(b); err != nil {
		t.Fatalf("a buttons.claim version: %v", err)
	}
	for name, change := range map[string]func(v *Version){
		"no claim1": func(v *Version) { v.Requires = []string{addonapi.LevelAPI1} },
		"claim1 without buttons.claim": func(v *Version) {
			v.Capabilities = slices.DeleteFunc(v.Capabilities, func(c string) bool { return c == addonapi.CapButtonsClaim })
		},
		"claim1 without api1": func(v *Version) { v.Requires = []string{addonapi.LevelClaim1} },
	} {
		c := valid()
		a := meals()
		claim(&a.Versions[0])
		change(&a.Versions[0])
		c.Addons = append(c.Addons, a)
		b, _ := json.Marshal(c)
		if _, err := ParseKnown(b); err == nil {
			t.Errorf("%s: taken", name)
		}
	}

	was := Features
	Features = slices.DeleteFunc(slices.Clone(Features), func(f string) bool { return f == addonapi.LevelClaim1 })
	got, err := Parse(b)
	Features = was
	if err != nil {
		t.Fatalf("refused where claim1 is unknown: %v", err)
	}
	if a, _ := got.Find("meals"); !a.NeedsNewer() {
		t.Errorf("read where claim1 is unknown as %+v", a)
	}
}
