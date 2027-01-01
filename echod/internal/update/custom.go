package update

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// A custom update server: a fleet controller, say, that hands its devices builds of its own, signed
// with a key of its own. Both halves are stamped in at build time and are empty in every published
// release, so a release device never asks anyone but its channel:
//
//	go build -ldflags "-X '.../internal/update.customKey=<base64 ed25519 public key>'
//	                   -X '.../internal/update.customURL=http://controller:8790'"
//
// The URL is compiled in for the reason Channel gives: nothing Home Assistant can set aims a device at
// another server. And what the server sends is believed only with the custom key's signature over
// CustomDomain and exactly the bytes served, as a release's is with the release key's; plain http is
// therefore enough on the owner's own network.
//
// The custom server is asked first. A manifest from it is the answer, whatever the channel holds: a
// device running the custom build is not offered the release it was built to replace. The server
// saying it has nothing for this device (404) hands the question to the channel as before. A server
// that cannot be reached, or answers with anything unsigned or malformed, is a failed check and not a
// reason to ask the channel: a controller being restarted must not let the release overwrite the
// custom build on a device installing updates on its own.
var (
	customKey string
	customURL string
)

// CustomDomain is what the custom key's signature is made over, ahead of the manifest's bytes, so a
// signature made by that key for anything else never verifies as a manifest.
const CustomDomain = "TECHO5 custom manifest v1\n"

// HasCustom is whether this build asks a custom server for updates before its channel.
func HasCustom() bool { return customKey != "" && customURL != "" }

// CustomManifestURL is where this device's manifest is on the custom server: one per architecture,
// as a release's binaries are keyed.
func CustomManifestURL() string {
	if !HasCustom() {
		return ""
	}
	return strings.TrimSuffix(customURL, "/") + "/fetch/firmware/" + arch + "/manifest.json"
}

// SignCustom is Sign for a custom server's manifest, over CustomDomain and the manifest (the tests; the
// controller signs the same way).
func SignCustom(manifest []byte, seed string) (string, error) {
	return Sign(append([]byte(CustomDomain), manifest...), seed)
}

// fetchCustom is Fetch from the custom server. errNoCustomBuild is its saying it has nothing for this
// device, the only answer that lets the channel be asked.
// That answer is not signed: over plain http somebody on the network can fake it, and the device is then
// offered the channel's own signed releases. A server that must not be bypassed so needs https.
func fetchCustom(ctx context.Context) (Manifest, error) {
	var m Manifest
	url := CustomManifestURL()
	body, err := get(ctx, url, maxManifest)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return m, errNoCustomBuild
		}
		return m, fmt.Errorf("update: the custom update server: %w", err)
	}
	sig, err := get(ctx, url+".sig", 1<<10)
	if err != nil {
		// Not wrapped: a manifest without its signature is a failure, never "nothing here".
		return m, fmt.Errorf("update: the custom server's manifest has no signature: %v", err)
	}
	if err := verifyBy(append([]byte(CustomDomain), body...), sig, customKey, "custom"); err != nil {
		return m, fmt.Errorf("update: the custom server's manifest: %w", err)
	}
	if err := decodeManifest(body, url, &m); err != nil {
		return m, err
	}
	if err := m.notExpired(); err != nil {
		return Manifest{}, err
	}
	return m, m.Valid()
}

var errNoCustomBuild = errors.New("update: the custom server has no build for this device")
