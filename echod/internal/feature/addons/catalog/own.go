package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// An entry of the owner's own (#966) is one add-on as the catalog lists one, the same object with the
// same fields, served on its own from an address the owner gives on the setup page (feature/addons).
// It is read exactly as a catalog's entry is, by the same strict reading and the same checks, so an
// add-on tried this way is described by the entry its listing would have, and what a catalog add-on
// may not ask for this one may not either. Nothing signs it and nobody looked it over, so it is held to
// more: it never runs as root, and nothing in it passes for something that is not shown.

// MaxEntry is how much of an entry is read: a catalog of a dozen add-ons fits in this.
const MaxEntry = 64 << 10

// ParseEntry reads one add-on's entry, of the owner's own, and checks it as Parse checks a catalog's,
// then by OwnAllowed. A version that requires a feature this build does not know is left out, as it is
// from a catalog (Addon.Skipped).
//
// plain is whether the entry itself came over plain http, which is only ever from the owner's own
// network (update.FetchOwn). Its downloads may then be plain http links too, for an add-on tried from a
// laptop; whether each is on that network is checked as it is fetched. An entry that came over https
// names https downloads only, as the catalog's do: it could be served from anywhere, and it is not to
// have the device speaking plain http around the owner's network.
//
// Only plain http is held to the owner's network. An https download may be anywhere, a host on that
// network included (a private or a unique local address): a server there with a certificate from the
// owner's own certificate authority is a real way to keep an add-on, and https says who answered.
func ParseEntry(b []byte, plain bool) (Addon, error) {
	if len(b) > MaxEntry {
		return Addon{}, errors.New("entry: larger than any entry should be")
	}
	b = bytes.TrimSpace(b)
	// One JSON object, checked before it is put inside a catalog's braces below: text that only reads
	// as an entry once something is written around it is not one.
	if !json.Valid(b) || len(b) == 0 || b[0] != '{' {
		return Addon{}, errors.New("entry: not one JSON object")
	}
	if err := checkKeys(b); err != nil {
		return Addon{}, fmt.Errorf("entry: %w", err)
	}
	// As the only add-on of a format 2 catalog, so the reading is Parse's own to the letter: versions
	// for a newer TECHO5 dropped by their requires, and every key left held to a field.
	wrapped := append(append([]byte(`{"format":2,"serial":1,"addons":[`), b...), []byte(`]}`)...)
	wrapped, skipped, err := dropUnknown(wrapped, true)
	if err != nil {
		return Addon{}, entryErr(err)
	}
	var c Catalog
	if err := decodeStrict(wrapped, &c); err != nil {
		return Addon{}, fmt.Errorf("entry: %w", err)
	}
	if len(c.Addons) != 1 {
		return Addon{}, errors.New("entry: not one add-on")
	}
	a := c.Addons[0]
	a.Skipped = skipped[0]
	link := linkRule(webLink)
	if plain {
		link = plainLink
	}
	if err := a.validWith(Format, link); err != nil {
		return Addon{}, entryErr(err)
	}
	return a, OwnAllowed(a)
}

// entryErr is one of the catalog's refusals said of an entry.
func entryErr(err error) error {
	return errors.New("entry: " + strings.TrimPrefix(err.Error(), "catalog: "))
}

// plainLink is webLink for an entry fetched from the owner's own network: https, or plain http, with a
// host and no login in it.
func plainLink(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil
}

// ErrOwnRoot is an entry of the owner's own that asks to run as root.
var ErrOwnRoot = errors.New("entry: an add-on of your own never runs as root, and this one asks to")

// OwnAllowed holds an entry to what only an add-on of the owner's own is held to.
//
// No version of it runs as root, whichever one the device would install: root is the one thing a
// reviewer has to have looked at, and nobody looked at this. "root" is the only field of an entry that
// asks for it, the strict reading refuses a key it has no field for or one spelled another way, and a
// port below 1024 is refused for an add-on that is not root (ValidPorts), so there is no other way to
// ask. The manifest is held to the same when it is fetched (feature/addons).
//
// Its manifest is no larger than a manifest may be, by the size the entry gives for it.
//
// Its name, author and summary hold no character that is not seen or that reorders the words around
// it: a signed catalog is held to that before it is signed (Publishable), and here nobody signs.
func OwnAllowed(a Addon) error {
	for _, v := range a.Versions {
		if v.Root {
			return fmt.Errorf("%w (version %s)", ErrOwnRoot, v.Version)
		}
		// The manifest is downloaded before it is read, to the size its entry gives: one given as
		// gigabytes would be written to the storage before ParseManifest refused it for its size.
		if v.Manifest != nil && v.Manifest.Size > maxManifest {
			return fmt.Errorf("entry: %s %s gives its manifest as larger than any manifest should be", a.ID, v.Version)
		}
	}
	for what, s := range map[string]string{"name": a.Name, "author": a.Author, "summary": a.Summary} {
		if addonapi.HasHidden(s) {
			return fmt.Errorf("entry: its %s holds a control character, or one that is not seen or reorders the words around it", what)
		}
	}
	return nil
}
