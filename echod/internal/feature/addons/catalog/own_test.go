package catalog

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/update"
)

// ownEntry is an entry as somebody would write one for an add-on of their own.
func ownEntry() Addon {
	pin := func(name string) update.Binary {
		return update.Binary{URL: "https://example.net/mine/" + name, SHA256: strings.Repeat("a", 64), Size: 100}
	}
	m := pin("addon.json")
	return Addon{ID: "mine", Name: "Mine", Author: "Me", Summary: "Does a thing.", Repo: "https://github.com/example/mine",
		Versions: []Version{{Version: "0.1.0", MinTECHO5: map[string]string{"show": "v1.6.73"},
			Binaries: map[string]update.Binary{"arm": pin("mine-arm")}, Manifest: &m,
			Ports: []Port{{Proto: "tcp", Port: 32500, Why: "control"}}, MemoryMB: 20, DiskMB: 5}}}
}

func entryJSON(t *testing.T, a Addon) []byte {
	t.Helper()
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// An entry is one add-on exactly as a catalog lists one, and reads back as it was written.
func TestParseEntryReadsOneCatalogEntry(t *testing.T) {
	a, err := ParseEntry(entryJSON(t, ownEntry()), false)
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != "mine" || len(a.Versions) != 1 || a.Versions[0].Version != "0.1.0" || a.Versions[0].Root {
		t.Errorf("read %+v", a)
	}
	// The same entry is one a catalog would hold: what is tried this way is what a listing would be.
	c := Catalog{Format: Format, Serial: 1, Addons: []Addon{ownEntry()}}
	if _, err := Parse(catalogJSON(t, c)); err != nil {
		t.Errorf("the entry is not one a catalog can hold: %v", err)
	}
}

func catalogJSON(t *testing.T, c Catalog) []byte {
	t.Helper()
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// It never asks for root: not in the version that would be installed, not in another, and not by a key
// spelled another way or one the entry has no field for.
func TestParseEntryRefusesRoot(t *testing.T) {
	a := ownEntry()
	a.Versions[0].Root = true
	if _, err := ParseEntry(entryJSON(t, a), false); !errors.Is(err, ErrOwnRoot) {
		t.Errorf("an entry asking for root: %v", err)
	}
	b := string(entryJSON(t, ownEntry()))
	for _, alt := range []string{`"Root":true`, `"ROOT":true`, `"root":true`, `"privileged":true`, `"run_as":"root"`} {
		if _, err := ParseEntry([]byte(strings.Replace(b, `"root":false`, `"root":false,`+alt, 1)), false); err == nil {
			t.Errorf("an entry with %s was read", alt)
		}
	}
	if _, err := ParseEntry([]byte(strings.Replace(b, `"root":false`, `"root":false,"root":true`, 1)), false); err == nil {
		t.Error("an entry giving root twice was read")
	}
	low := ownEntry()
	low.Versions[0].Ports = []Port{{Proto: "tcp", Port: 443, Why: "web"}}
	if _, err := ParseEntry(entryJSON(t, low), false); err == nil {
		t.Error("an entry asking for a port below 1024 was read")
	}
}

// Its downloads are https links, as a catalog's are, unless the entry itself came over plain http,
// which is only ever the owner's own network; a link with a login in it, or of another scheme, never.
func TestParseEntryLinks(t *testing.T) {
	plain := ownEntry()
	b := plain.Versions[0].Binaries["arm"]
	b.URL = "http://laptop.local:8000/mine-arm"
	plain.Versions[0].Binaries = map[string]update.Binary{"arm": b}
	if _, err := ParseEntry(entryJSON(t, plain), false); err == nil {
		t.Error("an entry fetched over https naming a plain http download was read")
	}
	if _, err := ParseEntry(entryJSON(t, plain), true); err != nil {
		t.Errorf("an entry fetched over plain http naming a plain http download: %v", err)
	}
	for _, link := range []string{"ftp://laptop.local/mine-arm", "file:///data/techo5-linux/state.json", "http://user:pw@laptop.local/mine-arm", "//laptop.local/mine-arm"} {
		b.URL = link
		plain.Versions[0].Binaries = map[string]update.Binary{"arm": b}
		if _, err := ParseEntry(entryJSON(t, plain), true); err == nil {
			t.Errorf("a download at %s was taken", link)
		}
	}
}

// What is read is one JSON object and nothing more, of a bounded size, with a manifest no larger than
// a manifest may be; and a version for a newer TECHO5 is left out rather than refusing the entry.
func TestParseEntryShape(t *testing.T) {
	good := entryJSON(t, ownEntry())
	for name, text := range map[string]string{
		"an array":                 "[" + string(good) + "]",
		"two objects":              string(good) + string(good),
		"text closing the wrapper": `{"id":"mine"}],"addons":[{"id":"other"}`,
		"nothing":                  "",
		"a catalog":                `{"format":2,"serial":1,"addons":[` + string(good) + `]}`,
		"more than the size bound": string(good) + strings.Repeat(" ", MaxEntry),
		"a hidden character":       strings.Replace(string(good), `"name":"Mine"`, `"name":"Mine\u202e"`, 1),
		"an id that is not one":    strings.Replace(string(good), `"id":"mine"`, `"id":"../mine"`, 1),
		"a manifest of a gigabyte": strings.Replace(string(good), `addon.json","sha256":"`+strings.Repeat("a", 64)+`","size":100`, `addon.json","sha256":"`+strings.Repeat("a", 64)+`","size":1073741824`, 1),
		"a withdrawn field's typo": strings.Replace(string(good), `"id":"mine"`, `"id":"mine","withdrawnn":"x"`, 1),
		"no versions":              strings.Replace(string(good), `"versions":[`, `"versions":[],"x":[`, 1),
	} {
		if _, err := ParseEntry([]byte(text), false); err == nil {
			t.Errorf("%s was read as an entry", name)
		}
	}
	newer := ownEntry()
	later := newer.Versions[0]
	later.Version = "9.0.0"
	newer.Versions = append(newer.Versions, later)
	text := strings.Replace(string(entryJSON(t, newer)), `{"version":"9.0.0"`, `{"version":"9.0.0","requires":["something-new"],"new_field":1`, 1)
	a, err := ParseEntry([]byte(text), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Versions) != 1 || len(a.Skipped) != 1 || a.Skipped[0] != "9.0.0" {
		t.Errorf("versions %d, skipped %v", len(a.Versions), a.Skipped)
	}
}
