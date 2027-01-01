package update

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A custom server, on a build that has one, is asked before the channel: its signed manifest is the
// answer; its 404 hands the question to the channel; anything else (unreachable, unsigned, signed by
// another key or for something else) fails the check rather than letting the release in.
func TestTheCustomServerIsAskedFirst(t *testing.T) {
	customSeed, customPub := testKey(t)
	releaseSeed, releasePub := testKey(t)
	hash := strings.Repeat("a", 64)
	manifest := func(v string) []byte {
		return fmt.Appendf(nil, `{"version":%q,"binaries":{%q:{"url":"http://x/echod","sha256":%q,"size":1}}}`, v, arch, hash)
	}

	customBody := manifest("1.0.105-custom.1")
	customSig, _ := SignCustom(customBody, customSeed)
	customStatus := http.StatusOK
	releaseBody := manifest("1.0.106")
	releaseSig, _ := Sign(releaseBody, releaseSeed)

	mux := http.NewServeMux()
	mux.HandleFunc("/fetch/firmware/"+arch+"/manifest.json", func(w http.ResponseWriter, _ *http.Request) {
		if customStatus != http.StatusOK {
			w.WriteHeader(customStatus)
			return
		}
		_, _ = w.Write(customBody)
	})
	mux.HandleFunc("/fetch/firmware/"+arch+"/manifest.json.sig", func(w http.ResponseWriter, _ *http.Request) {
		if customSig == "" {
			http.NotFound(w, nil)
			return
		}
		_, _ = w.Write([]byte(customSig))
	})
	mux.HandleFunc("/release/manifest.json", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(releaseBody) })
	mux.HandleFunc("/release/manifest.json.sig", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(releaseSig)) })
	srv := httptest.NewServer(mux)
	defer srv.Close()

	restore := []any{releaseKey, customKey, customURL, clockSet, channelURL}
	t.Cleanup(func() {
		releaseKey, customKey, customURL = restore[0].(string), restore[1].(string), restore[2].(string)
		clockSet, channelURL = restore[3].(func() bool), restore[4].(func(Channel) string)
	})
	releaseKey, customKey, customURL = releasePub, customPub, srv.URL+"/"
	clockSet = func() bool { return true }
	channelURL = func(Channel) string { return srv.URL + "/release/manifest.json" }

	fetch := func() (Manifest, error) { return Fetch(context.Background(), Stable) }

	if m, err := fetch(); err != nil || m.Version != "1.0.105-custom.1" {
		t.Fatalf("the custom build: %q, %v", m.Version, err)
	}

	customStatus = http.StatusNotFound
	if m, err := fetch(); err != nil || m.Version != "1.0.106" {
		t.Fatalf("nothing on the custom server should leave it to the channel: %q, %v", m.Version, err)
	}

	customStatus = http.StatusBadGateway
	if m, err := fetch(); err == nil {
		t.Errorf("a custom server that fails let %q in", m.Version)
	}

	customStatus = http.StatusOK
	customSig = ""
	if _, err := fetch(); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("an unsigned custom manifest: %v", err)
	}

	customSig, _ = Sign(customBody, customSeed) // the bare bytes, not over CustomDomain
	if _, err := fetch(); err == nil {
		t.Error("a custom signature made without its domain was taken")
	}

	customSig, _ = SignCustom(customBody, releaseSeed)
	if _, err := fetch(); err == nil || !strings.Contains(err.Error(), "not signed by the custom key") {
		t.Errorf("a custom manifest signed by another key: %v", err)
	}

	// The release's own manifest and signature, replayed at the custom URL, are not the custom
	// server's: the release key never stands in for the stamped one, nor the bare bytes for the domain.
	customBody, customSig = releaseBody, releaseSig
	if m, err := fetch(); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("a release manifest replayed at the custom URL: %q, %v", m.Version, err)
	}
	customBody, customSig = manifest("1.0.105-custom.1"), ""
	customSig, _ = SignCustom(customBody, customSeed)

	// A stamped key that is not an ed25519 public key fails the check, naming the custom key, rather
	// than leaving the device to the channel or taking an unchecked manifest.
	for _, bad := range []string{"not base64!", "AAAA"} {
		customKey = bad
		if m, err := fetch(); err == nil || !strings.Contains(err.Error(), "no usable custom key") {
			t.Errorf("stamped key %q: %q, %v", bad, m.Version, err)
		}
	}
	customKey = customPub

	// An expiry the custom server's signer stamped holds as a release's does, and an expired manifest is not a reason
	// to ask the channel either.
	set(t, &now, func() time.Time { return time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) })
	customBody = []byte(strings.TrimSuffix(string(manifest("1.0.105-custom.2")), "}") + `,"expires":"2026-12-31T00:00:00Z"}`)
	customSig, _ = SignCustom(customBody, customSeed)
	if m, err := fetch(); !errors.Is(err, ErrExpired) {
		t.Errorf("an expired custom manifest: %q, %v", m.Version, err)
	}

	// A build without a custom server never asks one.
	customKey = ""
	if m, err := fetch(); err != nil || m.Version != "1.0.106" {
		t.Fatalf("a build without a custom server: %q, %v", m.Version, err)
	}
	if CustomManifestURL() != "" {
		t.Error("a build without a custom server names a URL")
	}
}
