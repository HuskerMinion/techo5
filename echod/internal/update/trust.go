package update

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/ownca"
)

// releaseKey is the public half of the key releases are signed with (tools/release.ps1 signs
// manifest.json into manifest.json.sig). An update installs as root, so a manifest is believed only
// when this key signed it: HTTPS alone would let anything that can present a certificate the device
// accepts, or a device told to skip certificate checks, hand it a root filesystem.
var releaseKey = "KVUuQUbhyKwPBbIneqFEvXYSI+3Hkfu/heCTy5YNVMk="

// client is the updater's own HTTP client. Not wrapped with tlsskip: updates believe only the
// release key, so the diagnostics switch that skips certificate checks never reaches here. Nor does a
// certificate authority of the owner's own (lib/ownca), which the rest of the device trusts:
// certificates are checked against the image's own roots only (publicRoots), so what can vouch for a
// release, an image or the add-on catalog is what the image came with. The two exceptions are addresses the
// owner typed, read on those roots and the owner's authority both: the entry of an add-on of the owner's own
// and the files it names (ownClient), and the update source (sourceClient), whose files are still checked
// against the release key.
var client = &http.Client{
	Transport: &publicTransport{},
	// A release asset on GitHub answers with a redirect to its CDN, and a resumed download has to
	// arrive there still asking for the rest rather than the whole. Go carries the header over on its
	// own; this makes it so whatever the default becomes.
	CheckRedirect: checkRedirect,
}

// checkRedirect is client's rule for redirects, and the start of ownClient's and sourceClient's.
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("update: stopped after 10 redirects")
	}
	// The hash would still catch a changed file, but what is being fetched is nobody else's
	// business: an https asset does not go on over plain http.
	if via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
		return fmt.Errorf("update: refusing a redirect from https to %s", req.URL.Scheme)
	}
	if r := via[0].Header.Get("Range"); r != "" {
		req.Header.Set("Range", r)
	}
	return nil
}

// publicTransport is the updater's transport, checking certificates against publicRoots. It is made the
// first time it is used rather than as echod starts: reading the roots is a few hundred certificates
// parsed, for a check made a few times a day. Only roots read are kept: while none could be, each request
// reads them again, so one read that failed (the image's bundle being replaced by an update, say) does
// not hold up every update and catalog check until the daemon restarts.
type publicTransport struct {
	mu sync.Mutex
	// t is the transport, on the image's roots once they are read, and on an empty pool before.
	t *http.Transport
	// loaded is whether t is on the image's roots.
	loaded bool
	// own adds the owner's own certificate authority (lib/ownca) to the roots. Only ownClient's and
	// sourceClient's https
	// transport sets it: the default one, for GitHub, is on the image's roots alone.
	own bool
	// ownPEM is the owner's authority t was made with, so a certificate saved or removed later is
	// taken up by the next request rather than after a restart.
	ownPEM []byte
	// dial, when set, makes the transport's connections, and no proxy is asked: the one who sets it
	// checks the address each connection is made to (ownClient), which a proxy would hide from it.
	dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

func (p *publicTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var rootsErr error
	p.mu.Lock()
	if p.own {
		pem, _ := ownca.PEM()
		if !bytes.Equal(pem, p.ownPEM) {
			p.ownPEM, p.loaded = pem, false
		}
	}
	if !p.loaded {
		roots, err := publicRoots()
		if err != nil {
			rootsErr = fmt.Errorf("update: no root certificates to check the server with: %w", err)
			// An empty pool, never nil: nil is the system pool, which holds the owner's authority, so
			// anything that got past the check below is refused rather than trusted.
			roots = x509.NewCertPool()
		}
		if p.own && len(p.ownPEM) > 0 {
			roots.AppendCertsFromPEM(p.ownPEM)
		}
		// Made again only to put it on the roots read, or the first time: the one on an empty pool is
		// kept while there are still none, rather than a new one (and its connections) each request.
		if err == nil || p.t == nil {
			if p.t != nil {
				p.t.CloseIdleConnections()
			}
			// Not wrapped with tlsskip: see client.
			p.t = &http.Transport{
				Proxy:               http.ProxyFromEnvironment,
				TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
				TLSHandshakeTimeout: 15 * time.Second,
			}
			if p.dial != nil {
				p.t.Proxy, p.t.DialContext = nil, p.dial
			}
			p.loaded = err == nil
		}
	}
	t := p.t
	p.mu.Unlock()
	if rootsErr != nil && strings.EqualFold(req.URL.Scheme, "https") {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, rootsErr
	}
	return t.RoundTrip(req)
}

// The image's own roots, where crypto/x509 would find them, less anything added on the device: the
// first of the bundle files crypto/x509 looks for on Linux (crypto/x509/root_linux.go) that holds a
// certificate, and on Android the platform's store, never the folder of certificates the user added
// there. Not SSL_CERT_FILE or SSL_CERT_DIR, which android/setup and lib/ownca set for the rest of the
// daemon. Variables for the tests.
var (
	publicRootFiles = []string{
		"/etc/ssl/certs/ca-certificates.crt",
		"/etc/pki/tls/certs/ca-bundle.crt",
		"/etc/ssl/ca-bundle.pem",
		"/etc/pki/tls/cacert.pem",
		"/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem",
		"/etc/ssl/cert.pem",
	}
	publicRootDirs = func() []string {
		if onAndroid() {
			return []string{"/system/etc/security/cacerts"}
		}
		return nil
	}
)

// publicRoots reads the image's own roots into a pool of their own. A pool with nothing in it is an
// error: every certificate would be refused, and the reason would read as the server's fault.
func publicRoots() (*x509.CertPool, error) {
	pool := x509.NewCertPool()
	var found bool
	// The first that holds a certificate: one that is there but empty or unreadable as PEM (a package
	// half installed, a placeholder) is passed over rather than leaving the updater with none.
	for _, f := range publicRootFiles {
		if b, err := os.ReadFile(f); err == nil && pool.AppendCertsFromPEM(b) {
			found = true
			break
		}
	}
	for _, dir := range publicRootDirs() {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if b, err := os.ReadFile(filepath.Join(dir, e.Name())); err == nil {
				found = pool.AppendCertsFromPEM(b) || found
			}
		}
	}
	if !found {
		return nil, errors.New("none found")
	}
	return pool, nil
}

// clockSet is how an unset clock is recognized: this kernel starts in 1970 and NTP corrects it a
// little after boot. Certificates cannot be checked against a clock like that, so nothing is fetched.
var clockSet = func() bool { return time.Now().Year() >= 2025 }

// ErrClock is a check that was not made because the clock is not set yet.
var ErrClock = errors.New("update: the clock is not set yet; checking later")

// verify checks a manifest's detached signature: base64 of the 64-byte ed25519 signature over the
// manifest's bytes exactly as served.
func verify(manifest, sig []byte, key string) error {
	return verifyBy(manifest, sig, key, "release")
}

// verifyBy is verify with the key named in its errors: "release", or "custom" for the key a build
// stamps for its custom update server, so a failed check says which key it was held to.
func verifyBy(manifest, sig []byte, key, whose string) error {
	pub, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("update: no usable %s key in this build", whose)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sig)))
	if err != nil || len(raw) != ed25519.SignatureSize {
		return fmt.Errorf("update: the manifest signature is malformed")
	}
	if !ed25519.Verify(ed25519.PublicKey(pub), manifest, raw) {
		return fmt.Errorf("update: the manifest is not signed by the %s key", whose)
	}
	return nil
}

// CatalogDomain is what the add-on catalog's signature is made over, ahead of the catalog's own bytes.
// The catalog is signed with the same key as the firmware's manifests, and without it a catalog's
// signature would be a good signature over those bytes for whatever reads them: a JSON file that parsed
// as both could be passed off as one where the other was asked for. With it, a signature made for a
// catalog never verifies a manifest, and a manifest's never verifies a catalog.
const CatalogDomain = "TECHO5 add-on catalog v1\n"

// CatalogDomainV2 is CatalogDomain for the format 2 catalog (catalog-v2.json), published beside the
// format 1 one that older devices read. Each format is signed under its own domain, so neither file's
// signature verifies the other: a device asking for one is never handed the other's bytes as it.
const CatalogDomainV2 = "TECHO5 add-on catalog v2\n"

// SignCatalog is Sign for the add-on catalog, over CatalogDomain and the catalog (cmd/mkcatalog).
func SignCatalog(catalog []byte, seed string) (string, error) {
	return Sign(append([]byte(CatalogDomain), catalog...), seed)
}

// SignCatalogV2 is SignCatalog for the format 2 catalog, over CatalogDomainV2.
func SignCatalogV2(catalog []byte, seed string) (string, error) {
	return Sign(append([]byte(CatalogDomainV2), catalog...), seed)
}

// VerifyCatalog checks an add-on catalog against its detached signature, for feature/addons, which
// keeps the catalog it last fetched and checks it again when it reads it back, so a copy changed on the
// device's storage is not believed either.
func VerifyCatalog(body, sig []byte) error {
	return verify(append([]byte(CatalogDomain), body...), sig, releaseKey)
}

// VerifyCatalogV2 is VerifyCatalog for the format 2 catalog.
func VerifyCatalogV2(body, sig []byte) error {
	return verify(append([]byte(CatalogDomainV2), body...), sig, releaseKey)
}

// FetchSignedCatalog is Fetch for the add-on catalog (feature/addons). The file is fetched through the
// updater's own client, its signature from beside it (url + ".sig"), and it is returned only once the
// signature is the release key's over CatalogDomain and exactly the bytes served. Nothing is fetched
// before the clock is set, for the reason Fetch gives. A catalog that is not there is ErrNotFound; one
// whose signature is not there is not.
func FetchSignedCatalog(ctx context.Context, url string, max int64) (body, sig []byte, err error) {
	return fetchSignedCatalog(ctx, url, max, VerifyCatalog)
}

// FetchSignedCatalogV2 is FetchSignedCatalog for the format 2 catalog, checked over CatalogDomainV2.
func FetchSignedCatalogV2(ctx context.Context, url string, max int64) (body, sig []byte, err error) {
	return fetchSignedCatalog(ctx, url, max, VerifyCatalogV2)
}

func fetchSignedCatalog(ctx context.Context, url string, max int64, check func(body, sig []byte) error) (body, sig []byte, err error) {
	if !clockSet() {
		return nil, nil, ErrClock
	}
	ctx, cancel := context.WithTimeout(ctx, manifestTimeout)
	defer cancel()
	body, err = get(ctx, url, max)
	if err != nil {
		return nil, nil, err
	}
	sig, err = get(ctx, url+".sig", 1<<10)
	if err != nil {
		// Not wrapped: a catalog published without its signature is a failure, never ErrNotFound, which
		// a caller may take for the file not being published at all, and fall back from.
		return nil, nil, fmt.Errorf("update: %s has no signature: %v", url, err)
	}
	if err := check(body, sig); err != nil {
		return nil, nil, err
	}
	return body, sig, nil
}

// Sign is what mkmanifest uses: the signature file's contents for a manifest, from the private key
// file's contents (base64 of the 32-byte seed).
func Sign(manifest []byte, seed string) (string, error) {
	s, err := base64.StdEncoding.DecodeString(strings.TrimSpace(seed))
	if err != nil || len(s) != ed25519.SeedSize {
		return "", errors.New("update: the signing key is not a base64 ed25519 seed")
	}
	return base64.StdEncoding.EncodeToString(ed25519.Sign(ed25519.NewKeyFromSeed(s), manifest)) + "\n", nil
}
