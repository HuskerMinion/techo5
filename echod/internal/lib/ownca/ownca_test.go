package ownca

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/rootonly"
)

// cert makes a certificate: a CA's when parent is nil or ca is set, signed by parent's key when there is
// one and by its own otherwise. It returns the certificate and its key.
func cert(t *testing.T, cn string, ca bool, from, to time.Time, parent *x509.Certificate, parentKey *ecdsa.PrivateKey) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: cn, Organization: []string{"Home"}},
		NotBefore:             from,
		NotAfter:              to,
		BasicConstraintsValid: true,
		IsCA:                  ca,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		DNSNames:              []string{"ha.home.arpa"},
	}
	if ca {
		tmpl.KeyUsage |= x509.KeyUsageCertSign
		tmpl.DNSNames = nil
	} else {
		tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	}
	if parent == nil {
		parent, parentKey = tmpl, key
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &key.PublicKey, parentKey)
	if err != nil {
		t.Fatal(err)
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return c, key
}

func pemOf(c *x509.Certificate) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw}))
}

func keyPEM(t *testing.T, k *ecdsa.PrivateKey) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

// useDir keeps the saved certificate, and the bundle made with it, in folders of the test's own. The
// test runs as somebody other than root: the bundle's folder it makes passes as root's would.
func useDir(t *testing.T) {
	t.Helper()
	was, wasBundle, wasOwner := Dir, BundleDir, rootonly.Owner
	Dir = filepath.Join(t.TempDir(), "own-ca")
	BundleDir = filepath.Join(t.TempDir(), "run")
	rootonly.Owner = os.Getuid()
	t.Cleanup(func() { Dir, BundleDir, rootonly.Owner = was, wasBundle, wasOwner })
}

// shippedBundleDir is BundleDir as the daemon has it, before a test points it elsewhere.
var shippedBundleDir = BundleDir

// The bundle is kept in a folder of its own that the video decoder's user can read: not in or under
// /run/techo5, which Tailscale keeps 0700 for its socket (feature/tailscale's sockPath), and made 0755
// even when it was there already with another mode, the bundle 0644. A folder that is not root's own is
// not used.
func TestTheBundleFolderIsItsOwnAndReadable(t *testing.T) {
	const tailscaleDir = "/run/techo5"
	if rel, err := filepath.Rel(tailscaleDir, shippedBundleDir); err == nil && !strings.HasPrefix(rel, "..") {
		t.Errorf("the bundle's folder %s is in Tailscale's %s, which is 0700", shippedBundleDir, tailscaleDir)
	}
	if shippedBundleDir == Dir || filepath.Dir(shippedBundleDir) != "/run" {
		t.Errorf("the bundle's folder %s is not a folder of its own in /run", shippedBundleDir)
	}

	useDir(t)
	own, _ := cert(t, "Home CA", true, now.AddDate(-1, 0, 0), now.AddDate(5, 0, 0), nil, nil)
	image := filepath.Join(t.TempDir(), "ca-certificates.crt")
	if err := os.WriteFile(image, []byte(pemOf(own)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Save(pemOf(own), now); err != nil {
		t.Fatal(err)
	}
	// There already, as root's but closed to others.
	if err := os.Mkdir(BundleDir, 0o700); err != nil {
		t.Fatal(err)
	}
	got := Bundle(image)
	if got != filepath.Join(BundleDir, bundleFile) {
		t.Fatalf("Bundle: %s, want one in %s", got, BundleDir)
	}
	for path, want := range map[string]os.FileMode{BundleDir: 0o755, got: 0o644} {
		if st, err := os.Stat(path); err != nil {
			t.Error(err)
		} else if st.Mode().Perm() != want {
			t.Errorf("%s is %v, want %v", path, st.Mode().Perm(), want)
		}
	}

	// Not root's own (here: anybody's to write in): the image's roots alone, and the folder left as it is.
	if err := os.Chmod(BundleDir, 0o777); err != nil {
		t.Fatal(err)
	}
	if got := Bundle(image); got != image {
		t.Errorf("with a folder others can write in: %s, want the image's", got)
	}
}

var now = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

func TestCheckRefusesWhatIsNotOneCertificateAuthority(t *testing.T) {
	ca, caKey := cert(t, "Home CA", true, now.AddDate(-1, 0, 0), now.AddDate(5, 0, 0), nil, nil)
	other, _ := cert(t, "Other CA", true, now.AddDate(-1, 0, 0), now.AddDate(5, 0, 0), nil, nil)
	leaf, _ := cert(t, "ha.home.arpa", false, now.AddDate(-1, 0, 0), now.AddDate(1, 0, 0), ca, caKey)
	expired, _ := cert(t, "Old CA", true, now.AddDate(-6, 0, 0), now.AddDate(-1, 0, 0), nil, nil)
	ahead, _ := cert(t, "New CA", true, now.AddDate(0, 0, 1), now.AddDate(5, 0, 0), nil, nil)

	for _, tc := range []struct {
		name, text, says string
		why              Refusal
	}{
		{"nothing", "  \n", "paste the certificate", RefusedEmpty},
		{"not PEM", "MIIBszCCAVmgAwIBAgIUQ", "not a PEM certificate", RefusedNotPEM},
		{"text before it", "Certificate:\n    Data:\n" + pemOf(ca), "not a PEM certificate", RefusedNotPEM},
		{"a broken certificate", "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n", "does not parse", RefusedUnparsable},
		{"a private key alone", keyPEM(t, caKey), "private key", RefusedPrivateKey},
		{"a certificate with its key", pemOf(ca) + keyPEM(t, caKey), "private key", RefusedPrivateKey},
		{"a key cut short", pemOf(ca) + "-----BEGIN EC PRIVATE KEY-----\nMHcCAQEE", "private key", RefusedPrivateKey},
		// Over MaxPEM, as a certificate with an RSA key usually is: the key is what it is refused for.
		{"a certificate with its key, too long", pemOf(ca) + keyPEM(t, caKey) + strings.Repeat("A", MaxPEM), "private key", RefusedPrivateKey},
		{"two certificates", pemOf(ca) + pemOf(other), "more than one certificate", RefusedMoreThanOne},
		{"a chain", pemOf(leaf) + pemOf(ca), "more than one certificate", RefusedMoreThanOne},
		{"something after it", pemOf(ca) + "and a note", "more than one certificate, or something after it", RefusedMoreThanOne},
		{"a public key", "-----BEGIN PUBLIC KEY-----\nAAAA\n-----END PUBLIC KEY-----\n", "PUBLIC KEY, not a certificate", RefusedNotCertificate},
		{"a server's certificate", pemOf(leaf), "not a certificate authority", RefusedNotCA},
		{"an expired authority", pemOf(expired), "expired on " + now.AddDate(-1, 0, 0).UTC().Format(time.DateOnly), RefusedExpired},
		{"an authority not yet valid", pemOf(ahead), "not valid until " + now.AddDate(0, 0, 1).UTC().Format(time.DateOnly), RefusedNotYetValid},
		{"too long", pemOf(ca) + strings.Repeat("A", MaxPEM), "longer than one certificate (8 KB at most)", RefusedTooLong},
		{"a broken certificate before a good one", "-----BEGIN CERTIFICATE-----\n!!!!\n-----END CERTIFICATE-----\n" + pemOf(ca), "more than one certificate", RefusedMoreThanOne},
		{"a good one after a note", pemOf(ca) + "\n-----BEGIN NOTE-----\n", "more than one certificate", RefusedMoreThanOne},
	} {
		c, err := Check(tc.text, now)
		if err == nil {
			t.Errorf("%s: taken (%v)", tc.name, c.Subject)
			continue
		}
		if !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: %q, want it to say %q", tc.name, err, tc.says)
		}
		// The page says it in its own language, by why it was refused.
		if !refusedAs(err, tc.why) {
			t.Errorf("%s: %#v, want refused as %d", tc.name, err, tc.why)
		}
		if strings.Contains(err.Error(), "MHcCAQEE") || strings.Contains(err.Error(), "BEGIN EC PRIVATE") {
			t.Errorf("%s: the refusal repeats the key: %q", tc.name, err)
		}
	}
}

func TestCheckTakesACertificateAuthority(t *testing.T) {
	ca, _ := cert(t, "Home CA", true, now.AddDate(-1, 0, 0), now.AddDate(5, 0, 0), nil, nil)
	for name, text := range map[string]string{
		"as it is":           pemOf(ca),
		"with Windows lines": strings.ReplaceAll(pemOf(ca), "\n", "\r\n"),
		"with space around":  "\n\n  " + pemOf(ca) + "\n\n",
	} {
		c, err := Check(text, now)
		if err != nil {
			t.Errorf("%s: refused: %v", name, err)
			continue
		}
		if !c.Equal(ca) {
			t.Errorf("%s: another certificate came back", name)
		}
	}
	// One made a minute ago is taken, and saved.
	useDir(t)
	fresh, _ := cert(t, "New CA", true, now.Add(-time.Minute), now.AddDate(5, 0, 0), nil, nil)
	if _, _, err := Save(pemOf(fresh), now); err != nil {
		t.Errorf("an authority valid from a minute ago was refused: %v", err)
	}
}

// versionOne is a self-signed version 1 certificate, as old OpenSSL made by default: no extensions at
// all, so no basic constraints. crypto/x509 only makes version 3 ones, so it is put together here.
func versionOne(t *testing.T, cn string) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	spki, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	name, err := asn1.Marshal(pkix.Name{CommonName: cn, Organization: []string{"Home"}}.ToRDNSequence())
	if err != nil {
		t.Fatal(err)
	}
	alg := pkix.AlgorithmIdentifier{Algorithm: asn1.ObjectIdentifier{1, 2, 840, 10045, 4, 3, 2}} // ecdsa-with-SHA256
	// No version field: version 1 is what is meant when there is none.
	tbs, err := asn1.Marshal(struct {
		Serial   *big.Int
		Alg      pkix.AlgorithmIdentifier
		Issuer   asn1.RawValue
		Validity struct{ NotBefore, NotAfter time.Time }
		Subject  asn1.RawValue
		Key      asn1.RawValue
	}{
		big.NewInt(time.Now().UnixNano()), alg, asn1.RawValue{FullBytes: name},
		struct{ NotBefore, NotAfter time.Time }{now.AddDate(-1, 0, 0).UTC(), now.AddDate(5, 0, 0).UTC()},
		asn1.RawValue{FullBytes: name}, asn1.RawValue{FullBytes: spki},
	})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(tbs)
	sig, err := ecdsa.SignASN1(rand.Reader, key, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	der, err := asn1.Marshal(struct {
		TBS asn1.RawValue
		Alg pkix.AlgorithmIdentifier
		Sig asn1.BitString
	}{asn1.RawValue{FullBytes: tbs}, alg, asn1.BitString{Bytes: sig, BitLength: 8 * len(sig)}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	if c.Version != 1 || c.BasicConstraintsValid {
		t.Fatalf("made a version %d certificate, basic constraints %v", c.Version, c.BasicConstraintsValid)
	}
	if err := c.CheckSignatureFrom(c); err != nil {
		t.Fatalf("the version 1 certificate does not verify itself: %v", err)
	}
	return c
}

// An old version 1 authority (no basic constraints) is refused: only a version 3 one with CA:TRUE is
// taken (owner, 2026-12-10), though crypto/x509 would take it as a root. It is its own issuer, so it is
// told to be issued again as a version 3 one rather than to paste the authority that issued it; a
// server's certificate with no basic constraints from another authority is still told to paste that.
func TestAnOldVersionOneAuthorityIsRefusedAndToldToBeIssuedAgain(t *testing.T) {
	useDir(t)
	old := versionOne(t, "Old Home CA")
	_, _, err := Save(pemOf(old), now)
	if !refusedAs(err, RefusedNoBasicConstraints) || !strings.Contains(err.Error(), "version 3") || strings.Contains(err.Error(), "issued it") {
		t.Errorf("a version 1 authority: %v, want it refused as having no basic constraints", err)
	}
	if _, err := Saved(); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a version 1 authority was saved: %v", err)
	}

	ca, caKey := cert(t, "Home CA", true, now.AddDate(-1, 0, 0), now.AddDate(5, 0, 0), nil, nil)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: "ha.home.arpa"},
		NotBefore: now.AddDate(-1, 0, 0), NotAfter: now.AddDate(1, 0, 0),
	}, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Check(pemOf(leaf), now); !refusedAs(err, RefusedNotCA) {
		t.Errorf("a server's certificate with no basic constraints: %v, want it refused as not an authority", err)
	}
}

// A certificate whose text is within MaxPEM with LF line endings is taken when it is pasted with CRLF
// ones, as a browser sends a textarea's, though that is over MaxPEM: the length is counted as the
// page's textarea counts it. One over MaxPEM either way is refused as too long.
func TestTheLengthIsCountedWithLFLineEndings(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	// An authority padded with an extension of its own to just under MaxPEM.
	padded := func(n int) *x509.Certificate {
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Home CA"},
			NotBefore: now.AddDate(-1, 0, 0), NotAfter: now.AddDate(5, 0, 0),
			BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign,
			ExtraExtensions: []pkix.Extension{{Id: asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 99999, 1}, Value: make([]byte, n)}},
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		c, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	var long *x509.Certificate
	for n := MaxPEM / 2; long == nil; n += 8 {
		if c := padded(n); len(pemOf(c)) > MaxPEM-80 {
			long = c
		}
	}
	lf := pemOf(long)
	crlf := strings.ReplaceAll(lf, "\n", "\r\n")
	if len(lf) > MaxPEM || len(strings.TrimSpace(crlf)) <= MaxPEM {
		t.Fatalf("the padded certificate is %d bytes with LF and %d with CRLF, want it within MaxPEM (%d) only with LF", len(lf), len(crlf), MaxPEM)
	}
	if c, err := Check(crlf, now); err != nil || !c.Equal(long) {
		t.Errorf("a certificate within MaxPEM pasted with CRLF: %v", err)
	}
	if _, err := Check(crlf+strings.Repeat("A\r\n", 60), now); !refusedAs(err, RefusedTooLong) {
		t.Errorf("one over MaxPEM with CRLF: %v, want it refused as too long", err)
	}
}

// refusedAs is whether err is Check's refusal for why.
func refusedAs(err error, why Refusal) bool {
	var r *RefusedError
	return errors.As(err, &r) && r.Why == why
}

// caWithUsage is a self-signed authority whose key usage is usage, and a server's certificate it issued.
func caWithUsage(t *testing.T, usage x509.KeyUsage) (ca, leaf *x509.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: "Home CA", Organization: []string{"Home"}},
		NotBefore:             now.AddDate(-1, 0, 0),
		NotAfter:              now.AddDate(5, 0, 0),
		BasicConstraintsValid: true,
		IsCA:                  true,
		KeyUsage:              usage,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	if ca, err = x509.ParseCertificate(der); err != nil {
		t.Fatal(err)
	}
	leaf, _ = cert(t, "ha.home.arpa", false, now.AddDate(-1, 0, 0), now.AddDate(1, 0, 0), ca, key)
	return ca, leaf
}

// An authority whose key usage is stated without signing certificates is refused: nothing it issued
// would verify. One with none stated is taken, and what it issued verifies.
func TestCheckWantsAnAuthorityThatMaySignCertificates(t *testing.T) {
	verifies := func(ca, leaf *x509.Certificate) bool {
		pool := x509.NewCertPool()
		pool.AddCert(ca)
		_, err := leaf.Verify(x509.VerifyOptions{DNSName: "ha.home.arpa", Roots: pool, CurrentTime: now})
		return err == nil
	}

	ca, leaf := caWithUsage(t, x509.KeyUsageDigitalSignature|x509.KeyUsageCRLSign)
	if verifies(ca, leaf) {
		t.Fatal("crypto/x509 took a chain through an authority without keyCertSign; the check is not needed")
	}
	if _, err := Check(pemOf(ca), now); err == nil || !strings.Contains(err.Error(), "keyCertSign") || !refusedAs(err, RefusedNoCertSign) {
		t.Errorf("an authority without keyCertSign: %v, want it refused for that", err)
	}

	for name, usage := range map[string]x509.KeyUsage{
		"none stated":  0,
		"cert signing": x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	} {
		ca, leaf := caWithUsage(t, usage)
		if _, err := Check(pemOf(ca), now); err != nil {
			t.Errorf("%s: refused: %v", name, err)
		}
		if !verifies(ca, leaf) {
			t.Errorf("%s: what it issued does not verify", name)
		}
	}
}

// Before the clock is set (it starts in 1970) an authority's dates cannot be checked: a valid one, or an
// expired one, is refused as that, not as out of date or taken. One already saved stays saved and
// trusted through a start like that.
func TestCheckWaitsForTheClock(t *testing.T) {
	ca, _ := cert(t, "Home CA", true, now.AddDate(-1, 0, 0), now.AddDate(5, 0, 0), nil, nil)
	expired, _ := cert(t, "Old CA", true, time.Date(1969, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(1971, 1, 1, 0, 0, 0, 0, time.UTC), nil, nil)
	boot := time.Date(1970, 1, 1, 0, 0, 42, 0, time.UTC)
	for name, c := range map[string]*x509.Certificate{"valid": ca, "expired": expired} {
		if _, err := Check(pemOf(c), boot); err == nil || !strings.Contains(err.Error(), "clock isn't set yet") || !refusedAs(err, RefusedClockNotSet) {
			t.Errorf("%s, at %v: %v, want it refused until the clock is set", name, boot, err)
		}
	}
	// What is not an authority at all is still told so first.
	if _, err := Check("-----BEGIN PUBLIC KEY-----\nAAAA\n-----END PUBLIC KEY-----\n", boot); err == nil || !strings.Contains(err.Error(), "not a certificate") {
		t.Errorf("a public key at %v: %v, want it refused as not a certificate", boot, err)
	}
	set := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	older, _ := cert(t, "Home CA", true, set.AddDate(-1, 0, 0), set.AddDate(5, 0, 0), nil, nil)
	if _, err := Check(pemOf(older), set); err != nil {
		t.Errorf("at the start of 2025: refused: %v", err)
	}

	useDir(t)
	t.Setenv("SSL_CERT_DIR", "")
	if _, _, err := Save(pemOf(ca), now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Save(pemOf(ca), boot); err == nil {
		t.Error("saved with the clock not set")
	}
	if got, err := Saved(); err != nil || got.Subject != ca.Subject.String() {
		t.Errorf("after a save refused for the clock, the saved one is %v, %v", got, err)
	}
	if err := Trust(); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(filepath.SplitList(os.Getenv("SSL_CERT_DIR")), Dir) {
		t.Errorf("SSL_CERT_DIR %q does not have the saved authority's folder", os.Getenv("SSL_CERT_DIR"))
	}
}

func TestSaveShowsSubjectAndFingerprint(t *testing.T) {
	useDir(t)
	ca, _ := cert(t, "Home CA", true, now.AddDate(-1, 0, 0), now.AddDate(5, 0, 0), nil, nil)
	got, _, err := Save(pemOf(ca), now)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha512.Sum384(ca.Raw)
	var want []string
	for _, b := range sum {
		want = append(want, fmt.Sprintf("%02X", b))
	}
	if got.SHA384 != strings.Join(want, ":") {
		t.Errorf("fingerprint %s, want %s", got.SHA384, strings.Join(want, ":"))
	}
	if got.Subject != "CN=Home CA,O=Home" {
		t.Errorf("subject %q", got.Subject)
	}
	read, err := Saved()
	if err != nil || read != got {
		t.Errorf("read back %+v, %v; saved %+v", read, err, got)
	}
	// The folder crypto/x509 reads holds the certificate and nothing else.
	entries, err := os.ReadDir(Dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != file {
		t.Errorf("the folder holds %v (%v)", entries, err)
	}
	// And nothing is left beside it from the writing.
	if beside, err := os.ReadDir(filepath.Dir(Dir)); err != nil || len(beside) != 1 {
		t.Errorf("beside the folder: %v (%v)", beside, err)
	}
}

func TestARefusedCertificateLeavesTheSavedOne(t *testing.T) {
	useDir(t)
	ca, caKey := cert(t, "Home CA", true, now.AddDate(-1, 0, 0), now.AddDate(5, 0, 0), nil, nil)
	leaf, _ := cert(t, "ha.home.arpa", false, now.AddDate(-1, 0, 0), now.AddDate(1, 0, 0), ca, caKey)
	saved, _, err := Save(pemOf(ca), now)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"not a certificate", pemOf(leaf), pemOf(ca) + keyPEM(t, caKey)} {
		if _, _, err := Save(bad, now); err == nil {
			t.Fatalf("saved %q", bad[:20])
		}
	}
	if got, err := Saved(); err != nil || got != saved {
		t.Errorf("after refusals: %+v, %v; want %+v", got, err, saved)
	}
	b, _ := os.ReadFile(filepath.Join(Dir, file))
	if strings.Contains(string(b), "PRIVATE KEY") {
		t.Error("a key reached the disk")
	}
}

// Remove with none saved is no fault and no change; with one saved it is a change, and it is gone.
func TestRemove(t *testing.T) {
	useDir(t)
	if changed, err := Remove(); err != nil || changed {
		t.Errorf("removing with none saved: changed %v, %v", changed, err)
	}
	if _, err := Saved(); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("none saved reads as %v", err)
	}
	ca, _ := cert(t, "Home CA", true, now.AddDate(-1, 0, 0), now.AddDate(5, 0, 0), nil, nil)
	if _, _, err := Save(pemOf(ca), now); err != nil {
		t.Fatal(err)
	}
	if changed, err := Remove(); err != nil || !changed {
		t.Fatalf("removing the one saved: changed %v, %v", changed, err)
	}
	if _, err := Saved(); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("after Remove: %v", err)
	}
	if _, err := os.Stat(filepath.Join(Dir, file)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the certificate is still on disk: %v", err)
	}
	// A bundle in RAM is no change to restart for, and Remove leaves it for the next start to clear: a
	// stream may have been given its name and not opened it yet.
	if err := os.MkdirAll(BundleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(BundleDir, bundleFile), []byte(pemOf(ca)), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := Remove(); err != nil || changed {
		t.Errorf("removing a second time: changed %v, %v", changed, err)
	}
	if _, err := os.Stat(filepath.Join(BundleDir, bundleFile)); err != nil {
		t.Errorf("Remove took the bundle from under whatever was given its name: %v", err)
	}
	t.Setenv("SSL_CERT_DIR", "")
	if err := Trust(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(BundleDir, bundleFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a bundle left outlived the start after Remove: %v", err)
	}
}

// The certificate saved already and trusted since the start, pasted again (with space around it), is no
// change: nothing is written. Another is a change.
func TestSavingTheSameCertificateAgainWritesNothing(t *testing.T) {
	useDir(t)
	t.Setenv("SSL_CERT_DIR", "")
	ca, _ := cert(t, "Home CA", true, now.AddDate(-1, 0, 0), now.AddDate(5, 0, 0), nil, nil)
	first, changed, err := Save(pemOf(ca), now)
	if err != nil || !changed {
		t.Fatalf("the first save: changed %v, %v", changed, err)
	}
	// The restart that follows.
	if err := Trust(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(Dir, file)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	again, changed, err := Save("\n  "+pemOf(ca)+"\n\n", now)
	if err != nil || changed || again != first {
		t.Errorf("saved again: %+v, changed %v, %v; want %+v, unchanged", again, changed, err, first)
	}
	// A write renames a new file into place, so the file would not be the same one.
	if after, err := os.Stat(path); err != nil || !os.SameFile(before, after) {
		t.Errorf("the certificate was written again (%v)", err)
	}
	if beside, err := os.ReadDir(filepath.Dir(Dir)); err != nil || len(beside) != 1 {
		t.Errorf("beside the folder: %v (%v)", beside, err)
	}

	other, _ := cert(t, "Other CA", true, now.AddDate(-1, 0, 0), now.AddDate(5, 0, 0), nil, nil)
	if a, changed, err := Save(pemOf(other), now); err != nil || !changed || a.Subject != "CN=Other CA,O=Home" {
		t.Errorf("another: %+v, changed %v, %v", a, changed, err)
	}
	if got, err := Saved(); err != nil || got.Subject != "CN=Other CA,O=Home" {
		t.Errorf("after another: %+v, %v", got, err)
	}
}

// The certificate saved already but not trusted by this process (Trust failed at the start, or has not
// run since it was saved), pasted again, is a change: the restart that follows has it trusted. Once
// Trust has added its folder, the same paste is no change.
func TestSavingTheSameCertificateNotTrustedIsAChange(t *testing.T) {
	useDir(t)
	t.Setenv("SSL_CERT_DIR", "/system/etc/security/cacerts")
	ca, _ := cert(t, "Home CA", true, now.AddDate(-1, 0, 0), now.AddDate(5, 0, 0), nil, nil)
	if _, changed, err := Save(pemOf(ca), now); err != nil || !changed {
		t.Fatalf("the first save: changed %v, %v", changed, err)
	}
	// A start whose Trust failed: the folder is not in SSL_CERT_DIR.
	if _, changed, err := Save(pemOf(ca), now); err != nil || !changed {
		t.Errorf("the same again, not trusted: changed %v, %v; want a change, to restart for", changed, err)
	}
	if got, err := Saved(); err != nil || got.Subject != ca.Subject.String() {
		t.Errorf("after saving it again: %+v, %v", got, err)
	}
	if err := Trust(); err != nil {
		t.Fatal(err)
	}
	if _, changed, err := Save(pemOf(ca), now); err != nil || changed {
		t.Errorf("the same again, trusted: changed %v, %v; want no change", changed, err)
	}
}

// Only a certificate that is not there is none saved to Trust. One it cannot look for is an error, and
// SSL_CERT_DIR and the bundle are left as they were: it is not known to be gone.
func TestTrustTellsNoneSavedFromOneItCannotLookFor(t *testing.T) {
	useDir(t)
	t.Setenv("SSL_CERT_DIR", "/system/etc/security/cacerts")
	made := filepath.Join(BundleDir, bundleFile)
	if err := os.MkdirAll(BundleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(made, []byte("bundle"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Dir a file, not a folder: looking for the certificate in it fails with ENOTDIR, not ErrNotExist,
	// as root too (a folder without permission would not stop root).
	if err := os.WriteFile(Dir, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	err := Trust()
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Trust with the certificate not to be looked for: %v, want an error that is not ErrNotExist", err)
	}
	if got := os.Getenv("SSL_CERT_DIR"); got != "/system/etc/security/cacerts" {
		t.Errorf("SSL_CERT_DIR became %q", got)
	}
	if _, err := os.Stat(made); err != nil {
		t.Errorf("the bundle was removed: %v", err)
	}

	// None there at all is none saved: no error, and the bundle left from one is cleared.
	if err := os.Remove(Dir); err != nil {
		t.Fatal(err)
	}
	if err := Trust(); err != nil {
		t.Errorf("Trust with none saved: %v", err)
	}
	if _, err := os.Stat(made); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("with none saved the bundle is still there: %v", err)
	}
}

// Several camera tiles ask for the bundle at once: each is given the whole bundle, nothing is left from
// the writing, and a removal among them takes no file from under a tile given its name: each is given
// the bundle or the image's roots, and what it was given is there to open. After the removal the image's
// roots are given, never the bundle made with it, and the next start clears that. Run with -race.
func TestBundleAskedForAtOnce(t *testing.T) {
	useDir(t)
	start := time.Now()
	public, _ := cert(t, "Public Root", true, start.Add(-time.Hour), start.AddDate(1, 0, 0), nil, nil)
	own, _ := cert(t, "Home CA", true, start.Add(-time.Hour), start.AddDate(1, 0, 0), nil, nil)
	image := filepath.Join(t.TempDir(), "ca-certificates.crt")
	if err := os.WriteFile(image, []byte(pemOf(public)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Save(pemOf(own), start); err != nil {
		t.Fatal(err)
	}
	made := filepath.Join(BundleDir, bundleFile)
	want := pemOf(public) + pemOf(own)

	const tiles = 16
	var wg sync.WaitGroup
	got := make([]string, tiles)
	for i := range tiles {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i] = Bundle(image)
		}()
	}
	wg.Wait()
	for i, p := range got {
		if p != made {
			t.Errorf("tile %d was given %s, want %s", i, p, made)
		}
	}
	if b, err := os.ReadFile(made); err != nil || string(b) != want {
		t.Errorf("the bundle (%v):\n%s", err, b)
	}
	if entries, _ := os.ReadDir(BundleDir); len(entries) != 1 {
		t.Errorf("beside the bundle: %v", entries)
	}

	// Removed while tiles ask for it.
	for i := range tiles {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if i == tiles/2 {
				if _, err := Remove(); err != nil {
					t.Error(err)
				}
				return
			}
			got[i] = Bundle(image)
		}()
	}
	wg.Wait()
	for i, p := range got {
		if i == tiles/2 {
			continue
		}
		if p != made && p != image {
			t.Errorf("tile %d was given %s", i, p)
		}
		if b, err := os.ReadFile(p); err != nil || p == made && string(b) != want {
			t.Errorf("tile %d was given %s, which does not open as it was made (%v)", i, p, err)
		}
	}
	if got := Bundle(image); got != image {
		t.Errorf("after the removal: %s, want the image's roots", got)
	}
	if entries, _ := os.ReadDir(BundleDir); len(entries) > 1 {
		t.Errorf("left in the bundle's folder from the writing: %v", entries)
	}
	t.Setenv("SSL_CERT_DIR", "")
	if err := Trust(); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(BundleDir); len(entries) != 0 {
		t.Errorf("left in the bundle's folder after the start that follows: %v", entries)
	}
}

func TestTrustAddsTheFolderOnceAfterTheOthers(t *testing.T) {
	useDir(t)
	t.Setenv("SSL_CERT_DIR", "")

	// With none saved, the environment is left as it was: unset stays unset, and a value stays.
	if err := os.Unsetenv("SSL_CERT_DIR"); err != nil {
		t.Fatal(err)
	}
	if err := Trust(); err != nil {
		t.Fatal(err)
	}
	if got, set := os.LookupEnv("SSL_CERT_DIR"); set {
		t.Errorf("with none saved, SSL_CERT_DIR was set to %q", got)
	}
	t.Setenv("SSL_CERT_DIR", "/system/etc/security/cacerts")
	if err := Trust(); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("SSL_CERT_DIR"); got != "/system/etc/security/cacerts" {
		t.Errorf("with none saved, SSL_CERT_DIR became %q", got)
	}

	ca, _ := cert(t, "Home CA", true, now.AddDate(-1, 0, 0), now.AddDate(5, 0, 0), nil, nil)
	if _, _, err := Save(pemOf(ca), now); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_DIR", "")
	if err := Trust(); err != nil {
		t.Fatal(err)
	}
	want := strings.Join(append(append([]string{}, defaultDirs...), Dir), ":")
	if got := os.Getenv("SSL_CERT_DIR"); got != want {
		t.Errorf("with none set: %q, want %q", got, want)
	}
	if err := Trust(); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("SSL_CERT_DIR"); got != want {
		t.Errorf("a second time: %q, want %q", got, want)
	}

	// What android/setup set is kept, in front.
	t.Setenv("SSL_CERT_DIR", "/system/etc/security/cacerts:/data/misc/keychain/certs-added")
	if err := Trust(); err != nil {
		t.Fatal(err)
	}
	if got, want := os.Getenv("SSL_CERT_DIR"), "/system/etc/security/cacerts:/data/misc/keychain/certs-added:"+Dir; got != want {
		t.Errorf("after Android's: %q, want %q", got, want)
	}
}

// Once Trust has run, crypto/x509's own roots take a certificate the saved authority issued: everything
// that checks against them (a nil RootCAs) trusts it, with nothing else to change. crypto/x509 reads the
// system roots once a process and keeps them (x509.SystemCertPool), so the check is made in a fresh run of
// this test binary, with the environment Trust left: in this one, a second run (-count=2) would be shown
// the roots the first read, without this run's folder.
func TestTheSystemRootsTrustTheSavedAuthority(t *testing.T) {
	if leafFile := os.Getenv(systemRootsLeaf); leafFile != "" {
		verifyAgainstTheSystemRoots(t, leafFile)
		return
	}
	useDir(t)
	t.Setenv("SSL_CERT_DIR", "")
	start := time.Now()
	ca, caKey := cert(t, "Home CA", true, start.Add(-time.Hour), start.AddDate(1, 0, 0), nil, nil)
	leaf, _ := cert(t, "ha.home.arpa", false, start.Add(-time.Hour), start.AddDate(1, 0, 0), ca, caKey)
	if _, _, err := Save(pemOf(ca), start); err != nil {
		t.Fatal(err)
	}
	if err := Trust(); err != nil {
		t.Fatal(err)
	}
	leafFile := filepath.Join(t.TempDir(), "leaf.pem")
	if err := os.WriteFile(leafFile, []byte(pemOf(leaf)), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestTheSystemRootsTrustTheSavedAuthority$", "-test.count=1", "-test.v")
	cmd.Env = append(os.Environ(), systemRootsLeaf+"="+leafFile)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Errorf("a certificate from the saved authority does not verify against the system roots: %v\n%s", err, out)
	} else if !strings.Contains(string(out), "--- PASS: TestTheSystemRootsTrustTheSavedAuthority") {
		// A -test.run that matches nothing passes too: the fresh run has to be seen to have run.
		t.Errorf("the fresh run did not run the check:\n%s", out)
	}
}

// systemRootsLeaf names, for the fresh run TestTheSystemRootsTrustTheSavedAuthority starts, the file
// holding the certificate to verify.
const systemRootsLeaf = "TECHO5_OWNCA_TEST_SYSTEM_ROOTS_LEAF"

// verifyAgainstTheSystemRoots is that fresh run: the certificate in leafFile, against the roots
// crypto/x509 reads from this process's environment.
func verifyAgainstTheSystemRoots(t *testing.T, leafFile string) {
	b, err := os.ReadFile(leafFile)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(b)
	if block == nil {
		t.Fatal("the certificate to verify is not PEM")
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := x509.SystemCertPool()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{DNSName: "ha.home.arpa", Roots: pool}); err != nil {
		t.Errorf("SSL_CERT_DIR %q: %v", os.Getenv("SSL_CERT_DIR"), err)
	}
}

// A program that reads one bundle file (ffmpeg) gets the image's with no authority saved, and with one a
// bundle of the image's roots first and the authority after them, made afresh, outside the folder
// crypto/x509 reads. After Remove it gets the image's again, the bundle made before left in place until a
// start with none saved (the restart after Remove, or after a reset) clears it.
func TestBundleForAProgramThatReadsOneFile(t *testing.T) {
	useDir(t)
	start := time.Now()
	public, publicKey := cert(t, "Public Root", true, start.Add(-time.Hour), start.AddDate(1, 0, 0), nil, nil)
	publicLeaf, _ := cert(t, "ha.home.arpa", false, start.Add(-time.Hour), start.AddDate(1, 0, 0), public, publicKey)
	own, ownKey := cert(t, "Home CA", true, start.Add(-time.Hour), start.AddDate(1, 0, 0), nil, nil)
	ownLeaf, _ := cert(t, "ha.home.arpa", false, start.Add(-time.Hour), start.AddDate(1, 0, 0), own, ownKey)
	image := filepath.Join(t.TempDir(), "ca-certificates.crt")
	if err := os.WriteFile(image, []byte(pemOf(public)), 0o644); err != nil {
		t.Fatal(err)
	}
	made := filepath.Join(BundleDir, bundleFile)

	if got := Bundle(image); got != image {
		t.Errorf("with none saved: %s, want the image's", got)
	}
	if _, err := os.Stat(made); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("with none saved a bundle was made: %v", err)
	}

	if _, _, err := Save(pemOf(own), start); err != nil {
		t.Fatal(err)
	}
	got := Bundle(image)
	if got != made || filepath.Dir(got) == Dir {
		t.Fatalf("with one saved: %s, want %s", got, made)
	}
	b, err := os.ReadFile(got)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(b), pemOf(public)) || !strings.HasSuffix(string(b), pemOf(own)) {
		t.Errorf("the bundle is not the image's roots and then the authority:\n%s", b)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(b)
	for name, leaf := range map[string]*x509.Certificate{"public": publicLeaf, "own": ownLeaf} {
		if _, err := leaf.Verify(x509.VerifyOptions{DNSName: "ha.home.arpa", Roots: pool}); err != nil {
			t.Errorf("the bundle refuses a certificate from the %s authority: %v", name, err)
		}
	}
	if entries, _ := os.ReadDir(BundleDir); len(entries) != 1 {
		t.Errorf("beside the bundle: %v", entries)
	}

	// Made afresh: the image's roots as they are now.
	other, _ := cert(t, "Public Root 2", true, start.Add(-time.Hour), start.AddDate(1, 0, 0), nil, nil)
	if err := os.WriteFile(image, []byte(pemOf(other)), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(Bundle(image)); !strings.HasPrefix(string(b), pemOf(other)) {
		t.Error("the bundle kept the image's old roots")
	}

	if _, err := Remove(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(made); err != nil {
		t.Errorf("Remove took the bundle from under a stream given its name: %v", err)
	}
	if got := Bundle(image); got != image {
		t.Errorf("after Remove: %s, want the image's", got)
	}
	t.Setenv("SSL_CERT_DIR", "")
	if err := Trust(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(made); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the bundle outlived the restart after Remove: %v", err)
	}

	// A reset removes the folder with the daemon stopped; the next start, with none saved, the bundle.
	if err := os.WriteFile(made, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Trust(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(made); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a bundle left from a removed authority outlived a start: %v", err)
	}
}

// A save a power cut stopped leaves its file beside the folder, and a bundle being written its file beside
// the bundle; the next start clears both, with a certificate saved or none (as after a reset, which
// removes the folder only).
func TestAStartClearsASaveCutShort(t *testing.T) {
	useDir(t)
	t.Setenv("SSL_CERT_DIR", "")
	ca, _ := cert(t, "Home CA", true, now.AddDate(-1, 0, 0), now.AddDate(5, 0, 0), nil, nil)
	for _, saved := range []bool{false, true} {
		if saved {
			if _, _, err := Save(pemOf(ca), now); err != nil {
				t.Fatal(err)
			}
		}
		left := filepath.Join(filepath.Dir(Dir), filepath.Base(Dir)+"-123456.tmp")
		if err := os.WriteFile(left, []byte(pemOf(ca)[:40]), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(BundleDir, 0o755); err != nil {
			t.Fatal(err)
		}
		leftBundle := filepath.Join(BundleDir, bundleFile+"-654321.tmp")
		if err := os.WriteFile(leftBundle, []byte(pemOf(ca)[:40]), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := Trust(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(left); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("saved %v: a save cut short is still there: %v", saved, err)
		}
		if _, err := os.Stat(leftBundle); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("saved %v: a bundle cut short is still there: %v", saved, err)
		}
	}
	if _, err := Saved(); err != nil {
		t.Errorf("the saved certificate went with it: %v", err)
	}
}

// A start clears a bundle only from a BundleDir that is root's own, as Bundle makes it (a removal never
// clears one). On an image whose /run is anybody's to write in, a link someone else put at that name, or
// a folder others can write in, is not looked into: what is there, or what the link points at, is left
// as it is.
func TestABundleFolderNotRootsOwnIsNotCleared(t *testing.T) {
	for _, kind := range []string{"a link", "a folder others can write in"} {
		t.Run(kind, func(t *testing.T) {
			useDir(t)
			t.Setenv("SSL_CERT_DIR", "")
			// What the link points at: somebody's files, by the names a bundle has.
			target := t.TempDir()
			dir := target
			switch kind {
			case "a link":
				if err := os.Symlink(target, BundleDir); err != nil {
					t.Fatal(err)
				}
			case "a folder others can write in":
				if err := os.Mkdir(BundleDir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(BundleDir, 0o777); err != nil {
					t.Fatal(err)
				}
				dir = BundleDir
			}
			files := []string{filepath.Join(dir, bundleFile), filepath.Join(dir, bundleFile+"-654321.tmp")}
			for _, f := range files {
				if err := os.WriteFile(f, []byte("not the daemon's"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			// A start with none saved, one with one saved, a removal, and the start after it: each start
			// would clear a bundle.
			if err := Trust(); err != nil {
				t.Fatal(err)
			}
			ca, _ := cert(t, "Home CA", true, now.AddDate(-1, 0, 0), now.AddDate(5, 0, 0), nil, nil)
			if _, _, err := Save(pemOf(ca), now); err != nil {
				t.Fatal(err)
			}
			if err := Trust(); err != nil {
				t.Fatal(err)
			}
			if _, err := Remove(); err != nil {
				t.Fatal(err)
			}
			if err := Trust(); err != nil {
				t.Fatal(err)
			}
			for _, f := range files {
				if _, err := os.Stat(f); err != nil {
					t.Errorf("%s was removed through %s: %v", filepath.Base(f), kind, err)
				}
			}
		})
	}
}

// Environ is the environment less Dir in SSL_CERT_DIR: the folders before it kept, and the variable gone
// where it is then Linux's defaults (as Trust wrote it where none was set) or nothing.
func TestEnvironLeavesTheAuthorityOut(t *testing.T) {
	useDir(t)
	sep := string(filepath.ListSeparator)
	for set, want := range map[string]string{
		"":  "",
		Dir: "",
		strings.Join(append(slices.Clone(defaultDirs), Dir), sep):                            "",
		"/system/etc/security/cacerts" + sep + Dir:                                           "/system/etc/security/cacerts",
		"/system/etc/security/cacerts" + sep + "/data/misc/keychain/certs-added" + sep + Dir: "/system/etc/security/cacerts" + sep + "/data/misc/keychain/certs-added",
		"/system/etc/security/cacerts":                                                       "/system/etc/security/cacerts",
	} {
		t.Setenv("SSL_CERT_DIR", set)
		t.Setenv("TECHO5_OWNCA_TEST", "kept")
		var got string
		var others bool
		for _, kv := range Environ() {
			if v, ok := strings.CutPrefix(kv, "SSL_CERT_DIR="); ok {
				got = v
			}
			others = others || kv == "TECHO5_OWNCA_TEST=kept"
		}
		if got != want {
			t.Errorf("SSL_CERT_DIR %q: %q, want %q", set, got, want)
		}
		if !others {
			t.Errorf("SSL_CERT_DIR %q: the rest of the environment is not kept", set)
		}
	}
}
