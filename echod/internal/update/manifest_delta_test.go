package update

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const hashA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// A manifest from before deltas and expiry (the dot-v1.0.111 shape) reads as it did: no delta, no
// expiry, valid.
func TestAManifestFromBeforeDeltasIsUnaffected(t *testing.T) {
	raw := `{"version":"v1.0.111","url":"","sha256":"","size":0,
	  "binaries":{"arm-cannoli":{"url":"https://x/echod","sha256":"` + hashA + `","size":5}},
	  "rootfs":{"arm-cannoli":{"url":"https://x/r.tar.gz","sha256":"` + hashA + `","size":9}}}`
	var m Manifest
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	if err := m.Valid(); err != nil {
		t.Fatal(err)
	}
	if m.Rootfs["arm-cannoli"].Delta != nil || !m.Expires.IsZero() || m.Expired(time.Now()) {
		t.Errorf("an old manifest grew a delta or an expiry: %+v", m)
	}
}

// What an older daemon reads of a new manifest: the same rootfs entry, the delta and expiry ignored.
func TestAnOlderDaemonReadsANewManifest(t *testing.T) {
	m := Manifest{Version: "v1.0.112", Binaries: map[string]Binary{"arm-cannoli": {URL: "u", SHA256: hashA, Size: 1}},
		Rootfs: map[string]Binary{"arm-cannoli": {URL: "r", SHA256: hashA, Size: 9, Delta: &Delta{
			Index: Binary{URL: "i", SHA256: hashA, Size: 3}, Pack: Binary{URL: "p", SHA256: hashA, Size: 4}}}},
		Expires: time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC)}
	b, _ := json.Marshal(m)
	var old struct {
		Rootfs map[string]struct {
			URL    string `json:"url"`
			SHA256 string `json:"sha256"`
			Size   int64  `json:"size"`
		} `json:"rootfs"`
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	if err := dec.Decode(&old); err != nil {
		t.Fatal(err)
	}
	if r := old.Rootfs["arm-cannoli"]; r.URL != "r" || r.Size != 9 {
		t.Errorf("old reader: %+v", r)
	}
	if !strings.Contains(string(b), `"expires":"2027-06-01T00:00:00Z"`) || !strings.Contains(string(b), `"delta":{"index"`) {
		t.Errorf("encoded: %s", b)
	}
	var back Manifest
	json.Unmarshal(b, &back)
	if back.Rootfs["arm-cannoli"].Delta.Pack.Size != 4 || !back.Expires.Equal(m.Expires) {
		t.Errorf("round trip: %+v", back)
	}
}

func TestAHalfDeltaIsRefused(t *testing.T) {
	good := Binary{URL: "x", SHA256: hashA, Size: 1}
	for name, d := range map[string]*Delta{
		"no index":   {Pack: good},
		"no pack":    {Index: good},
		"bad hash":   {Index: good, Pack: Binary{URL: "x", SHA256: "nope", Size: 1}},
		"huge index": {Index: Binary{URL: "x", SHA256: hashA, Size: maxDeltaIndex + 1}, Pack: good},
		"nested":     {Index: Binary{URL: "x", SHA256: hashA, Size: 1, Delta: &Delta{}}, Pack: good},
	} {
		m := Manifest{Version: "v1.0.112", Binaries: map[string]Binary{"arm-cannoli": good},
			Rootfs: map[string]Binary{"arm-cannoli": {URL: "r", SHA256: hashA, Size: 9, Delta: d}}}
		if err := m.Valid(); err == nil {
			t.Errorf("%s: valid", name)
		}
	}
	m := Manifest{Version: "v1.0.112", Binaries: map[string]Binary{"arm-cannoli": {URL: "x", SHA256: hashA, Size: 1, Delta: &Delta{Index: good, Pack: good}}}}
	if err := m.Valid(); err == nil {
		t.Error("a binary with a delta is valid")
	}
}

// A signed manifest past its expiry is not believed; one before it, or with none, is.
func TestFetchRefusesAnExpiredManifest(t *testing.T) {
	seed, pub := testKey(t)
	set(t, &releaseKey, pub)
	set(t, &clockSet, func() bool { return true })
	set(t, &now, func() time.Time { return time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) })
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".sig") {
			sig, _ := Sign(body, seed)
			w.Write([]byte(sig))
			return
		}
		w.Write(body)
	}))
	defer srv.Close()
	set(t, &channelURL, func(Channel) string { return srv.URL + "/manifest.json" })
	for _, c := range []struct {
		expires string
		ok      bool
	}{{"", true}, {`,"expires":"2027-01-02T00:00:00Z"`, true}, {`,"expires":"2026-12-31T00:00:00Z"`, false}, {`,"expires":"2027-01-01T00:00:00Z"`, false}} {
		body = []byte(`{"version":"v1.0.112","binaries":{"arm":{"url":"u","sha256":"` + hashA + `","size":1}}` + c.expires + `}`)
		_, err := Fetch(t.Context(), Stable)
		if (err == nil) != c.ok {
			t.Errorf("expires %q: %v", c.expires, err)
		}
		if err != nil && !strings.Contains(err.Error(), "expired") {
			t.Errorf("expires %q: %v", c.expires, err)
		}
	}
}

// An expiry is not read against a clock that is not set.
func TestAnUnsetClockSaysNothingOfExpiry(t *testing.T) {
	m := Manifest{Expires: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)}
	set(t, &clockSet, func() bool { return false })
	if m.Expired(time.Now()) {
		t.Error("expired by a clock that is not set")
	}
	set(t, &clockSet, func() bool { return true })
	if !m.Expired(time.Now()) {
		t.Error("not expired")
	}
}
