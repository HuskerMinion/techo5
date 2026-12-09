package setup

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
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/ownca"
)

// ApplyRoots trusts the owner's certificate authority: with one saved, its folder is among the ones
// SSL_CERT_DIR names once the roots are applied, so crypto/x509 reads it at the first certificate checked.
func TestApplyRootsTrustsTheOwnersAuthority(t *testing.T) {
	dir, bundles := ownca.Dir, ownca.BundleDir
	t.Cleanup(func() { ownca.Dir, ownca.BundleDir = dir, bundles })
	ownca.Dir = filepath.Join(t.TempDir(), "own-ca")
	ownca.BundleDir = filepath.Join(t.TempDir(), "run")

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Home CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(1, 0, 0),
		BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ownca.Save(string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), now); err != nil {
		t.Fatal(err)
	}

	t.Setenv("SSL_CERT_DIR", "")
	ApplyRoots()
	if dirs := filepath.SplitList(os.Getenv("SSL_CERT_DIR")); !slices.Contains(dirs, ownca.Dir) {
		t.Errorf("SSL_CERT_DIR is %q after ApplyRoots, without the owner's folder %s", os.Getenv("SSL_CERT_DIR"), ownca.Dir)
	}
}
