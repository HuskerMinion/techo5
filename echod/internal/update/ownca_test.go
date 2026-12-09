package update

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/ownca"
)

// issued is a certificate authority, and a server certificate from it for 127.0.0.1.
type issued struct {
	ca   *x509.Certificate
	leaf tls.Certificate
}

func issue(t *testing.T, name string) issued {
	t.Helper()
	now := time.Now()
	sign := func(tmpl, parent *x509.Certificate, parentKey *ecdsa.PrivateKey) (*x509.Certificate, *ecdsa.PrivateKey) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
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
	ca, caKey := sign(&x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour),
		BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign,
	}, nil, nil)
	leaf, leafKey := sign(&x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "127.0.0.1"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
	}, ca, caKey)
	return issued{ca: ca, leaf: tls.Certificate{Certificate: [][]byte{leaf.Raw}, PrivateKey: leafKey, Leaf: leaf}}
}

func (i issued) pem() string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: i.ca.Raw}))
}

// serve is an HTTPS server showing i's certificate.
func (i issued) serve(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"version":"9.9.9"}`))
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{i.leaf}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

// A certificate authority of the owner's own is trusted by the rest of the device, and never by the
// updater: a server it vouches for is refused for a manifest, an image or the add-on catalog, even with
// the authority saved and its folder in SSL_CERT_DIR, while one the image's own roots vouch for is not.
func TestTheUpdaterIgnoresACertificateAuthorityOfTheOwnersOwn(t *testing.T) {
	public, own := issue(t, "Public Root"), issue(t, "Home CA")

	// The image's roots: a bundle holding the public authority only.
	bundle := filepath.Join(t.TempDir(), "ca-certificates.crt")
	if err := os.WriteFile(bundle, []byte(public.pem()), 0o644); err != nil {
		t.Fatal(err)
	}
	restoreFiles, restoreDirs, restoreClient := publicRootFiles, publicRootDirs, client.Transport
	t.Cleanup(func() { publicRootFiles, publicRootDirs, client.Transport = restoreFiles, restoreDirs, restoreClient })
	publicRootFiles = []string{bundle}
	publicRootDirs = func() []string { return nil }
	client.Transport = &publicTransport{}

	// The owner's authority, saved and trusted as the daemon does it at start (android/setup).
	restoreDir, restoreBundles := ownca.Dir, ownca.BundleDir
	t.Cleanup(func() { ownca.Dir, ownca.BundleDir = restoreDir, restoreBundles })
	ownca.Dir = filepath.Join(t.TempDir(), "own-ca")
	ownca.BundleDir = filepath.Join(t.TempDir(), "run")
	if _, err := ownca.Save(own.pem(), time.Now()); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_DIR", "")
	if err := ownca.Trust(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(os.Getenv("SSL_CERT_DIR"), ownca.Dir) {
		t.Fatalf("SSL_CERT_DIR is %q, without the owner's folder", os.Getenv("SSL_CERT_DIR"))
	}

	ctx := context.Background()
	_, err := get(ctx, own.serve(t).URL+"/manifest.json", 1<<10)
	var unknown x509.UnknownAuthorityError
	if !errors.As(err, &unknown) {
		t.Errorf("a server the owner's authority vouches for: %v, want an unknown authority", err)
	}
	if b, err := get(ctx, public.serve(t).URL+"/manifest.json", 1<<10); err != nil || !strings.Contains(string(b), "9.9.9") {
		t.Errorf("a server the image's roots vouch for: %q, %v", b, err)
	}

	// The pool itself: the public authority, and not the owner's.
	pool, err := publicRoots()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := own.leaf.Leaf.Verify(x509.VerifyOptions{Roots: pool}); err == nil {
		t.Error("the updater's roots take the owner's authority")
	}
	if _, err := public.leaf.Leaf.Verify(x509.VerifyOptions{Roots: pool}); err != nil {
		t.Errorf("the updater's roots refuse the public one: %v", err)
	}
}

// With no roots on the image, an https fetch says so rather than blaming the server's certificate; plain
// http is not held up by it.
func TestTheUpdaterWithNoRootsSaysSo(t *testing.T) {
	restoreFiles, restoreDirs, restoreClient := publicRootFiles, publicRootDirs, client.Transport
	t.Cleanup(func() { publicRootFiles, publicRootDirs, client.Transport = restoreFiles, restoreDirs, restoreClient })
	publicRootFiles = []string{filepath.Join(t.TempDir(), "none.crt")}
	publicRootDirs = func() []string { return nil }
	client.Transport = &publicTransport{}

	_, err := get(context.Background(), "https://127.0.0.1:1/manifest.json", 1<<10)
	if err == nil || !strings.Contains(err.Error(), "no root certificates") {
		t.Errorf("https with no roots: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	defer srv.Close()
	if _, err := get(context.Background(), srv.URL, 1<<10); err != nil {
		t.Errorf("plain http with no roots: %v", err)
	}
}

// The folders the updater reads roots from are the platform's own, on Android, and none on Linux: never
// what SSL_CERT_DIR says, which holds the owner's authority and, on Android, the user's.
func TestTheUpdatersRootFoldersAreNeverSSLCertDir(t *testing.T) {
	restore := onAndroid
	t.Cleanup(func() { onAndroid = restore })
	t.Setenv("SSL_CERT_DIR", strings.Join([]string{"/system/etc/security/cacerts", "/data/misc/keychain/certs-added", ownca.Dir}, ":"))
	t.Setenv("SSL_CERT_FILE", filepath.Join(ownca.Dir, "ca.pem"))

	onAndroid = func() bool { return false }
	if dirs := publicRootDirs(); len(dirs) != 0 {
		t.Errorf("off Android: %v, want none", dirs)
	}
	onAndroid = func() bool { return true }
	if dirs := publicRootDirs(); len(dirs) != 1 || dirs[0] != "/system/etc/security/cacerts" {
		t.Errorf("on Android: %v, want the platform's store only", dirs)
	}
	for _, f := range publicRootFiles {
		if strings.HasPrefix(f, ownca.Dir) {
			t.Errorf("the updater reads %s", f)
		}
	}
}
