package update

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
	return i.serveWith(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"version":"9.9.9"}`))
	}))
}

// serveWith is serve with a handler of the test's own.
func (i issued) serveWith(t *testing.T, h http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(h)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{i.leaf}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

// trustBoth makes public the image's only root and the updater's client new, then saves own as the
// owner's authority and trusts it as the daemon does at start (android/setup), with SSL_CERT_FILE naming
// it too, so whatever reads the system's roots from the environment has it.
func trustBoth(t *testing.T, public, own issued) {
	t.Helper()
	// The image's roots: a bundle holding the public authority only.
	bundle := filepath.Join(t.TempDir(), "ca-certificates.crt")
	if err := os.WriteFile(bundle, []byte(public.pem()), 0o644); err != nil {
		t.Fatal(err)
	}
	restoreFiles, restoreDirs, restoreClient := publicRootFiles, publicRootDirs, client.Transport
	t.Cleanup(func() { publicRootFiles, publicRootDirs, client.Transport = restoreFiles, restoreDirs, restoreClient })
	publicRootFiles = []string{bundle}
	publicRootDirs = func() []string { return nil }
	// The client as built is on the image's roots: a regression to http.DefaultTransport, which reads
	// SSL_CERT_DIR, fails here rather than passing under the fresh transport swapped in below to reset
	// its once.
	if _, ok := client.Transport.(*publicTransport); !ok {
		t.Fatalf("the updater's client goes through %T, not the image's roots", client.Transport)
	}
	client.Transport = &publicTransport{}

	// The owner's authority, saved and trusted as the daemon does it at start (android/setup).
	restoreDir, restoreBundles := ownca.Dir, ownca.BundleDir
	t.Cleanup(func() { ownca.Dir, ownca.BundleDir = restoreDir, restoreBundles })
	ownca.Dir = filepath.Join(t.TempDir(), "own-ca")
	ownca.BundleDir = filepath.Join(t.TempDir(), "run")
	if _, _, err := ownca.Save(own.pem(), time.Now()); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_DIR", "")
	if err := ownca.Trust(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(os.Getenv("SSL_CERT_DIR"), ownca.Dir) {
		t.Fatalf("SSL_CERT_DIR is %q, without the owner's folder", os.Getenv("SSL_CERT_DIR"))
	}
	ownFile := filepath.Join(t.TempDir(), "own.pem")
	if err := os.WriteFile(ownFile, []byte(own.pem()), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", ownFile)
}

// A certificate authority of the owner's own is trusted by the rest of the device, and never by the
// updater: a server it vouches for is refused for a manifest, an image or the add-on catalog, even with
// the authority saved and its folder in SSL_CERT_DIR, while one the image's own roots vouch for is not.
func TestTheUpdaterIgnoresACertificateAuthorityOfTheOwnersOwn(t *testing.T) {
	public, own := issue(t, "Public Root"), issue(t, "Home CA")
	trustBoth(t, public, own)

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

// The add-on catalog and a download (FetchSignedCatalog, Download) go through the same client: a server
// only the owner's authority vouches for is refused for either, with that authority saved and in
// SSL_CERT_DIR and SSL_CERT_FILE, and a server the image's roots vouch for still serves both.
func TestTheCatalogAndDownloadsStayOnThePublicRoots(t *testing.T) {
	public, own := issue(t, "Public Root"), issue(t, "Home CA")
	trustBoth(t, public, own)

	seed, pub := testKey(t)
	restoreKey, restoreClock := releaseKey, clockSet
	t.Cleanup(func() { releaseKey, clockSet = restoreKey, restoreClock })
	releaseKey = pub
	clockSet = func() bool { return true }
	set(t, &tries, 1)

	catalog := []byte(`{"serial":1}`)
	sig, err := SignCatalog(catalog, seed)
	if err != nil {
		t.Fatal(err)
	}
	blob := bytes.Repeat([]byte("echod"), 1000)
	sum := sha256.Sum256(blob)
	mux := http.NewServeMux()
	mux.HandleFunc("/catalog.json", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(catalog) })
	mux.HandleFunc("/catalog.json.sig", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(sig)) })
	mux.HandleFunc("/echod", func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "echod", time.Time{}, bytes.NewReader(blob))
	})
	ownURL, publicURL := own.serveWith(t, mux).URL, public.serveWith(t, mux).URL
	ctx := context.Background()
	var unknown x509.UnknownAuthorityError

	if _, _, err := FetchSignedCatalog(ctx, ownURL+"/catalog.json", 1<<10); !errors.As(err, &unknown) {
		t.Errorf("the catalog from a server the owner's authority vouches for: %v, want an unknown authority", err)
	}
	if got, _, err := FetchSignedCatalog(ctx, publicURL+"/catalog.json", 1<<10); err != nil || !bytes.Equal(got, catalog) {
		t.Errorf("the catalog from a server the image's roots vouch for: %q, %v", got, err)
	}

	dir := t.TempDir()
	b := Binary{SHA256: hex.EncodeToString(sum[:]), Size: int64(len(blob))}
	b.URL = ownURL + "/echod"
	to := filepath.Join(dir, "from-own")
	if err := Download(ctx, b, to, nil); !errors.As(err, &unknown) {
		t.Errorf("a download from a server the owner's authority vouches for: %v, want an unknown authority", err)
	}
	if _, err := os.Stat(to); !os.IsNotExist(err) {
		t.Errorf("a refused download left %s: %v", to, err)
	}
	b.URL = publicURL + "/echod"
	to = filepath.Join(dir, "from-public")
	if err := Download(ctx, b, to, nil); err != nil {
		t.Fatalf("a download from a server the image's roots vouch for: %v", err)
	}
	if got, err := os.ReadFile(to); err != nil || !bytes.Equal(got, blob) {
		t.Errorf("the download from the image's roots arrived as %d bytes, %v", len(got), err)
	}
}

// With no roots on the image the updater trusts nothing, not the system's roots in their place, which
// hold the owner's authority: the scheme is checked without case, and the pool behind the check is
// empty, not nil, so a server the owner's authority vouches for is refused even past it.
func TestTheUpdaterWithNoRootsTrustsNothing(t *testing.T) {
	public, own := issue(t, "Public Root"), issue(t, "Home CA")
	trustBoth(t, public, own)
	publicRootFiles = []string{filepath.Join(t.TempDir(), "none.crt")}
	p := &publicTransport{}

	req, err := http.NewRequest(http.MethodGet, own.serve(t).URL+"/manifest.json", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.URL.Scheme = "HTTPS"
	if _, err := p.RoundTrip(req); err == nil || !strings.Contains(err.Error(), "no root certificates") {
		t.Errorf("HTTPS with no roots: %v", err)
	}

	if p.t.TLSClientConfig.RootCAs == nil {
		t.Fatal("with no roots the pool is nil, which is the system's")
	}
	req.URL.Scheme = "https"
	var unknown x509.UnknownAuthorityError
	if resp, err := p.t.RoundTrip(req); !errors.As(err, &unknown) {
		if resp != nil {
			resp.Body.Close()
		}
		t.Errorf("past the check with no roots, a server the owner's authority vouches for: %v, want an unknown authority", err)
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

// A bundle file that is there but holds no certificate (empty, or not PEM) is passed over for the next
// one that does, rather than leaving the updater with no roots.
func TestTheUpdaterPassesOverARootFileWithNoCertificates(t *testing.T) {
	restoreFiles, restoreDirs := publicRootFiles, publicRootDirs
	t.Cleanup(func() { publicRootFiles, publicRootDirs = restoreFiles, restoreDirs })
	publicRootDirs = func() []string { return nil }
	public := issue(t, "Public Root")
	dir := t.TempDir()
	empty, notPEM, roots := filepath.Join(dir, "empty.crt"), filepath.Join(dir, "not-pem.crt"), filepath.Join(dir, "roots.crt")
	for f, b := range map[string]string{empty: "", notPEM: "not a certificate\n", roots: public.pem()} {
		if err := os.WriteFile(f, []byte(b), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	publicRootFiles = []string{empty, notPEM, roots}
	pool, err := publicRoots()
	if err != nil {
		t.Fatalf("with roots in the third file: %v", err)
	}
	if _, err := public.leaf.Leaf.Verify(x509.VerifyOptions{Roots: pool}); err != nil {
		t.Errorf("the roots in the third file are not in the pool: %v", err)
	}
}

// Roots that could not be read are read again at the next request, not kept as missing until the
// daemon restarts: once they are there, a server they vouch for is reached, and the owner's authority
// is still refused, as is everything while there were none. Roots read are kept, even if the file goes
// afterwards. Requests are made from several goroutines at once: run with -race.
func TestTheUpdaterReadsTheRootsAgainAfterAFailedRead(t *testing.T) {
	public, ownCA := issue(t, "Public Root"), issue(t, "Home CA")
	trustBoth(t, public, ownCA)
	bundle := filepath.Join(t.TempDir(), "ca-certificates.crt")
	publicRootFiles = []string{bundle}
	ctx := context.Background()
	publicURL, ownURL := public.serve(t).URL+"/manifest.json", ownCA.serve(t).URL+"/manifest.json"

	all := func(url string, check func(b []byte, err error)) {
		t.Helper()
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				check(get(ctx, url, 1<<10))
			}()
		}
		wg.Wait()
	}
	all(publicURL, func(_ []byte, err error) {
		if err == nil || !strings.Contains(err.Error(), "no root certificates") {
			t.Errorf("with no roots yet: %v, want it said there are none", err)
		}
	})
	all(ownURL, func(_ []byte, err error) {
		if err == nil || !strings.Contains(err.Error(), "no root certificates") {
			t.Errorf("the owner's authority with no roots yet: %v, want it said there are none", err)
		}
	})

	if err := os.WriteFile(bundle, []byte(public.pem()), 0o644); err != nil {
		t.Fatal(err)
	}
	all(publicURL, func(b []byte, err error) {
		if err != nil || !strings.Contains(string(b), "9.9.9") {
			t.Errorf("once the roots are there: %q, %v", b, err)
		}
	})
	all(ownURL, func(_ []byte, err error) {
		var unknown x509.UnknownAuthorityError
		if !errors.As(err, &unknown) {
			t.Errorf("the owner's authority once the roots are there: %v, want an unknown authority", err)
		}
	})

	if err := os.Remove(bundle); err != nil {
		t.Fatal(err)
	}
	all(publicURL, func(b []byte, err error) {
		if err != nil {
			t.Errorf("roots read are not kept: %v", err)
		}
	})
}
