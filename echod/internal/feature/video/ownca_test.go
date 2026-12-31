//go:build !dot && !panel

package video

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/ownca"
	"github.com/HuskerMinion/techo5/echod/internal/lib/rootonly"
)

// caArg is the file ffmpeg is told to check https against, or "" for none.
func caArg(a []string) string {
	if i := slices.Index(a, "-ca_file"); i >= 0 && i+1 < len(a) {
		return a[i+1]
	}
	return ""
}

// The decoder checks https against the image's bundle with no certificate authority of the owner's own
// saved, exactly as before there was one, and against the image's roots and the authority with one.
func TestTheDecoderTrustsACertificateAuthorityOfTheOwnersOwn(t *testing.T) {
	wasFile, wasDir, wasBundles, wasOwner := caFile, ownca.Dir, ownca.BundleDir, rootonly.Owner
	t.Cleanup(func() { caFile, ownca.Dir, ownca.BundleDir, rootonly.Owner = wasFile, wasDir, wasBundles, wasOwner })
	// The test runs as somebody other than root: the folder lib/ownca makes for its bundle passes as
	// root's would.
	rootonly.Owner = os.Getuid()
	caFile = filepath.Join(t.TempDir(), "ca-certificates.crt")
	ownca.Dir = filepath.Join(t.TempDir(), "own-ca")
	ownca.BundleDir = filepath.Join(t.TempDir(), "run")
	const public = "-----BEGIN CERTIFICATE-----\nthe image's roots\n-----END CERTIFICATE-----\n"
	if err := os.WriteFile(caFile, []byte(public), 0o644); err != nil {
		t.Fatal(err)
	}
	url := "https://198.51.100.20/dvd.ts"

	if got := caArg(ProbeArgs(Decoding{URL: url, CAFile: caFileIf()})); got != caFile {
		t.Errorf("with none saved, -ca_file %q, want the image's %q", got, caFile)
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Home CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(1, 0, 0),
		BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	own := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	if _, _, err := ownca.Save(own, time.Now()); err != nil {
		t.Fatal(err)
	}
	got := caArg(DecodeArgs(Decoding{URL: url, Info: Info{}, Screen: Screen{W: 960, H: 480}, CAFile: caFileIf()}))
	if got == "" || got == caFile || strings.HasPrefix(got, ownca.Dir) {
		t.Fatalf("with one saved, -ca_file %q", got)
	}
	b, err := os.ReadFile(got)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(b), public) || !strings.HasSuffix(string(b), own) {
		t.Errorf("the decoder's bundle is not the image's roots and then the authority:\n%s", b)
	}

	// Removed: a decoder given the bundle's name just before can still open it, one started after is
	// given the image's, and the restart that follows clears the bundle.
	if _, err := ownca.Remove(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(got); err != nil {
		t.Errorf("Remove took the bundle from under a decoder given its name: %v", err)
	}
	if got := caArg(ProbeArgs(Decoding{URL: url, CAFile: caFileIf()})); got != caFile {
		t.Errorf("after Remove, -ca_file %q, want the image's %q", got, caFile)
	}
	t.Setenv("SSL_CERT_DIR", "")
	if err := ownca.Trust(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(got); !os.IsNotExist(err) {
		t.Errorf("the decoder's bundle outlived the restart after Remove: %v", err)
	}
}
