package webtls

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

type spec struct {
	names     []string
	ips       []net.IP
	from, to  time.Time
	ca        bool
	noServing bool
}

// issue makes a certificate and its key in PEM.
func issue(t *testing.T, s spec) (certPEM, keyPEM string, key *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if s.from.IsZero() {
		s.from = now.Add(-time.Hour)
	}
	if s.to.IsZero() {
		s.to = now.Add(60 * 24 * time.Hour)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "kitchen.example.test"},
		NotBefore: s.from, NotAfter: s.to, DNSNames: s.names, IPAddresses: s.ips,
		BasicConstraintsValid: true, IsCA: s.ca, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if s.noServing {
		tpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), keyText(t, key), key
}

func keyText(t *testing.T, k crypto.PrivateKey) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func inDir(t *testing.T) {
	t.Helper()
	old := Dir
	Dir = filepath.Join(t.TempDir(), "web-tls")
	t.Cleanup(func() { Dir = old })
}

func why(err error) Refusal {
	var r *RefusedError
	if errors.As(err, &r) {
		return r.Why
	}
	return 0
}

func TestGoodPairIsKeptPrivateAndServed(t *testing.T) {
	inDir(t)
	c, k, _ := issue(t, spec{names: []string{"kitchen.example.test"}})
	info, changed, err := Save(c, k, now)
	if err != nil || !changed {
		t.Fatalf("Save: %v changed=%v", err, changed)
	}
	if info.NotAfter.IsZero() || len(info.Names) != 1 || info.SHA256 == "" {
		t.Errorf("info %+v", info)
	}
	st, err := os.Stat(filepath.Join(Dir, pairFile))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("pair file: %v mode %v", err, st)
	}
	if ds, _ := os.Stat(Dir); ds.Mode().Perm() != 0o700 {
		t.Errorf("folder mode %v", ds.Mode())
	}
	if _, changed, err := Save(c, k, now); err != nil || changed {
		t.Errorf("the same pair again: changed=%v err=%v", changed, err)
	}
	cert, state := Load(now)
	if state.State != StateOn || cert == nil || cert.Leaf == nil || cert.PrivateKey == nil {
		t.Fatalf("Load: %+v", state)
	}
	// Nothing that is shown or returned holds the key.
	for _, s := range []string{info.Subject, info.SHA256, strings.Join(info.Names, ","), state.Err} {
		if strings.Contains(s, "PRIVATE") {
			t.Errorf("a key in what is shown: %q", s)
		}
	}
}

func TestRefusals(t *testing.T) {
	inDir(t)
	good, key, k := issue(t, spec{names: []string{"a.example.test"}})
	_, otherKey, _ := issue(t, spec{names: []string{"a.example.test"}})
	expired, expiredKey, _ := issue(t, spec{names: []string{"a.example.test"}, from: now.Add(-48 * time.Hour), to: now.Add(-time.Hour)})
	future, futureKey, _ := issue(t, spec{names: []string{"a.example.test"}, from: now.Add(time.Hour), to: now.Add(48 * time.Hour)})
	ca, caKey, _ := issue(t, spec{names: []string{"a.example.test"}, ca: true})
	noNames, noNamesKey, _ := issue(t, spec{})
	client, clientKey, _ := issue(t, spec{names: []string{"a.example.test"}, noServing: true})
	pkcs1, _ := x509.MarshalECPrivateKey(k)
	ecKey := string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: pkcs1}))
	encrypted := "-----BEGIN ENCRYPTED PRIVATE KEY-----\nAAAA\n-----END ENCRYPTED PRIVATE KEY-----\n"
	for name, c := range map[string]struct {
		chain, key string
		now        time.Time
		want       Refusal
	}{
		"nothing":            {"", "", now, RefusedEmpty},
		"no key":             {good, "", now, RefusedNoKey},
		"no certificate":     {"", key, now, RefusedNotPEM},
		"garbage":            {"hello world", key, now, RefusedNotPEM},
		"garbage key":        {good, "hello world", now, RefusedNotPEM},
		"truncated pem":      {good[:len(good)/2], key, now, RefusedNotPEM},
		"a key in the chain": {good + key, key, now, RefusedKeyInChain},
		"key swapped":        {key, good, now, RefusedKeyInChain},
		"certificate as key": {good, good, now, RefusedKeyUnreadable},
		"mismatch":           {good, otherKey, now, RefusedMismatch},
		"expired":            {expired, expiredKey, now, RefusedExpired},
		"not yet valid":      {future, futureKey, now, RefusedNotYetValid},
		"clock not set":      {good, key, time.Unix(0, 0), RefusedClockNotSet},
		"a CA first":         {ca, caKey, now, RefusedIsCA},
		"no names":           {noNames, noNamesKey, now, RefusedNoNames},
		"not for serving":    {client, clientKey, now, RefusedNotServer},
		"encrypted key":      {good, encrypted, now, RefusedKeyEncrypted},
		"two keys":           {good, key + ecKey, now, RefusedMoreThanOneKey},
		"broken chain":       {good + good, key, now, RefusedChainBroken},
		"too long":           {strings.Repeat("A", MaxChain+1), key, now, RefusedTooLong},
	} {
		_, _, err := Save(c.chain, c.key, c.now)
		if got := why(err); got != c.want {
			t.Errorf("%s: refused for %d (%v), want %d", name, got, err, c.want)
		}
		if err != nil && strings.Contains(err.Error(), "MII") || strings.Contains(err.Error(), "BEGIN PRIVATE") {
			t.Errorf("%s: the error repeats what was pasted: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(Dir, pairFile)); err == nil {
		t.Error("a refused pair was saved")
	}
	// Both kinds of key in PEM, and CRLF line endings, as a browser sends them.
	if _, err := Check(strings.ReplaceAll(good, "\n", "\r\n"), ecKey, now); err != nil {
		t.Errorf("an EC key with CRLF: %v", err)
	}
}

func TestRenewalReplacesThePairAtomically(t *testing.T) {
	inDir(t)
	c1, k1, _ := issue(t, spec{names: []string{"a.example.test"}})
	if _, _, err := Save(c1, k1, now); err != nil {
		t.Fatal(err)
	}
	was, _ := os.ReadFile(filepath.Join(Dir, pairFile))

	// A renewal that is refused (the new certificate with the old key) leaves the old pair exactly.
	c2, k2, _ := issue(t, spec{names: []string{"a.example.test"}, to: now.Add(90 * 24 * time.Hour)})
	if _, _, err := Save(c2, k1, now); why(err) != RefusedMismatch {
		t.Fatalf("mismatched renewal: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(Dir, pairFile)); string(got) != string(was) {
		t.Error("a refused renewal changed the pair in use")
	}

	// A good one replaces both together: the file holds the new key and the new certificate, whole.
	info, changed, err := Save(c2, k2, now)
	if err != nil || !changed {
		t.Fatal(err, changed)
	}
	got, _ := os.ReadFile(filepath.Join(Dir, pairFile))
	if string(got) == string(was) || strings.Count(string(got), "PRIVATE KEY") != 2 /* BEGIN + END */ {
		t.Error("the renewal did not replace the pair as one file")
	}
	if cert, st := Load(now); cert == nil || st.State != StateOn || !st.Info.NotAfter.Equal(info.NotAfter) {
		t.Errorf("after renewal: %+v", st)
	}
	// Nothing is left beside it: no temporary file, no second copy.
	entries, _ := os.ReadDir(Dir)
	if len(entries) != 1 {
		t.Errorf("the folder holds %d files after a renewal", len(entries))
	}
}

func TestLoadStatesAndFallback(t *testing.T) {
	inDir(t)
	if cert, st := Load(now); cert != nil || st.State != StateNone {
		t.Fatalf("with nothing set: %+v", st)
	}
	c, k, _ := issue(t, spec{names: []string{"a.example.test"}})
	if _, _, err := Save(c, k, now); err != nil {
		t.Fatal(err)
	}
	// Expiry: nothing served, and the date says when.
	cert, st := Load(now.Add(61 * 24 * time.Hour))
	if cert != nil || st.State != StateExpired || st.Info.NotAfter.IsZero() {
		t.Errorf("expired: %+v", st)
	}
	if cert, st := Load(now.Add(-2 * time.Hour)); cert != nil || st.State != StateNotYetValid {
		t.Errorf("before it starts: %+v", st)
	}
	if cert, st := Load(time.Unix(0, 0)); cert != nil || st.State != StateClockNotSet {
		t.Errorf("clock not set: %+v", st)
	}
	// Switched off keeps the pair and serves nothing; on again serves it; a renewal switches it on.
	if err := SetEnabled(false); err != nil {
		t.Fatal(err)
	}
	if cert, st := Load(now); cert != nil || st.State != StateOff {
		t.Errorf("off: %+v", st)
	}
	if err := SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	if cert, st := Load(now); cert == nil || st.State != StateOn {
		t.Errorf("on again: %+v", st)
	}
	SetEnabled(false)
	c2, k2, _ := issue(t, spec{names: []string{"a.example.test"}})
	if _, changed, err := Save(c2, k2, now); err != nil || !changed || !Enabled() {
		t.Errorf("a new pair set while off: %v %v enabled=%v", err, changed, Enabled())
	}
	// A damaged file is unusable, never served, and off still works.
	os.WriteFile(filepath.Join(Dir, pairFile), []byte("garbage"), 0o600)
	if cert, st := Load(now); cert != nil || st.State != StateUnusable || st.Err == "" {
		t.Errorf("damaged: %+v", st)
	}
	// A key that no longer matches (the file edited) is unusable too.
	c3, _, _ := issue(t, spec{names: []string{"a.example.test"}})
	_, k4, _ := issue(t, spec{names: []string{"a.example.test"}})
	os.WriteFile(filepath.Join(Dir, pairFile), []byte(k4+c3), 0o600)
	if cert, st := Load(now); cert != nil || st.State != StateUnusable {
		t.Errorf("mismatched on disk: %+v", st)
	}
	// Removal returns to none, and removing again is not a fault.
	if changed, err := Remove(); err != nil || !changed {
		t.Errorf("Remove: %v %v", changed, err)
	}
	if changed, err := Remove(); err != nil || changed {
		t.Errorf("Remove again: %v %v", changed, err)
	}
	if _, st := Load(now); st.State != StateNone {
		t.Errorf("after removal: %+v", st)
	}
}

func TestSweepTemp(t *testing.T) {
	inDir(t)
	os.MkdirAll(Dir, 0o700)
	left := filepath.Join(Dir, pairFile+"-123.tmp")
	os.WriteFile(left, []byte("x"), 0o600)
	SweepTemp()
	if _, err := os.Stat(left); err == nil {
		t.Error("a half-written pair was kept")
	}
}

// The file is parsed once while it does not change; the dates are looked at each time; a renewal, a
// removal and an edit on disk are each picked up.
func TestLoadParsesOnlyWhenTheFileChanges(t *testing.T) {
	inDir(t)
	c, k, _ := issue(t, spec{names: []string{"a.example.test"}})
	if _, _, err := Save(c, k, now); err != nil {
		t.Fatal(err)
	}
	parses = 0
	for i := 0; i < 50; i++ {
		if cert, st := Load(now); cert == nil || st.State != StateOn {
			t.Fatalf("load %d: %+v", i, st)
		}
	}
	if parses != 1 {
		t.Errorf("parsed %d times for 50 loads", parses)
	}
	// Expiry is seen with no re-parse.
	if cert, st := Load(now.Add(70 * 24 * time.Hour)); cert != nil || st.State != StateExpired || parses != 1 {
		t.Errorf("expiry: %+v parses %d", st, parses)
	}
	// A renewal is picked up at once.
	c2, k2, _ := issue(t, spec{names: []string{"b.example.test"}, to: now.Add(90 * 24 * time.Hour)})
	if _, _, err := Save(c2, k2, now); err != nil {
		t.Fatal(err)
	}
	cert, st := Load(now)
	if cert == nil || st.Info.Names[0] != "b.example.test" || parses != 2 {
		t.Errorf("after renewal: %+v parses %d", st, parses)
	}
	// So is a file replaced behind its back, and a removal.
	os.WriteFile(filepath.Join(Dir, pairFile), []byte("garbage"), 0o600)
	if _, st := Load(now); st.State != StateUnusable {
		t.Errorf("replaced on disk: %+v", st)
	}
	Remove()
	if _, st := Load(now); st.State != StateNone {
		t.Errorf("removed: %+v", st)
	}
}
