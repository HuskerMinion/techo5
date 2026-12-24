package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/ownca"
)

// mirror is an update source: a folder served over http holding a signed manifest and the file it names,
// where the manifest names the file by the address GitHub would have served it from.
type mirror struct {
	srv  *httptest.Server
	body []byte
	m    Manifest

	mu       sync.Mutex
	manifest []byte
	sig      string
	seen     []string
	github   atomic.Int32
}

func newMirror(t *testing.T, version string) *mirror {
	t.Helper()
	seed, pub := testKey(t)
	s := &mirror{body: []byte("the new echod, from a folder")}
	sum := sha256.Sum256(s.body)
	s.m = Manifest{Version: version, Binaries: map[string]Binary{arch: {
		URL:    "https://github.com/example/releases/download/v9/echod-" + arch,
		SHA256: hex.EncodeToString(sum[:]), Size: int64(len(s.body)),
	}}}
	s.manifest, _ = json.Marshal(s.m)
	s.sig, _ = Sign(s.manifest, seed)

	mux := http.NewServeMux()
	mux.HandleFunc("/techo5/", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.seen = append(s.seen, r.URL.Path)
		switch r.URL.Path {
		case "/techo5/manifest.json":
			_, _ = w.Write(s.manifest)
		case "/techo5/manifest.json.sig":
			_, _ = w.Write([]byte(s.sig))
		case "/techo5/echod-" + arch:
			_, _ = w.Write(s.body)
		default:
			http.NotFound(w, r)
		}
	})
	s.srv = httptest.NewServer(mux)
	t.Cleanup(s.srv.Close)

	restoreKey, restoreClock, restoreURL, restoreSource, restoreClient := releaseKey, clockSet, channelURL, source, client
	t.Cleanup(func() {
		releaseKey, clockSet, channelURL, source, client = restoreKey, restoreClock, restoreURL, restoreSource, restoreClient
	})
	releaseKey = pub
	clockSet = func() bool { return true }
	base := s.srv.URL + "/techo5/"
	source = func() string { return base }
	// GitHub is wherever the channel and the default client would go; none of it may be touched.
	channelURL = func(Channel) string { return "https://github.com/example/releases/latest/download/manifest.json" }
	client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		s.github.Add(1)
		return nil, errors.New("GitHub is not to be reached")
	})}
	return s
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSourceGoodReleaseReachesTheInstall(t *testing.T) {
	s := newMirror(t, "v9.0.0")

	m, err := Fetch(context.Background(), Stable)
	if err != nil {
		t.Fatal(err)
	}
	if m.Version != "v9.0.0" {
		t.Fatalf("version %q", m.Version)
	}
	// What Install does with it: every address moves to the source, by file name only.
	at, err := m.atSource(source())
	if err != nil {
		t.Fatal(err)
	}
	b, err := at.For(arch)
	if err != nil {
		t.Fatal(err)
	}
	if want := s.srv.URL + "/techo5/echod-" + arch; b.URL != want {
		t.Fatalf("address %q, want %q", b.URL, want)
	}
	if m.Binaries[arch].URL == b.URL {
		t.Error("atSource changed the manifest it was called on")
	}
	to := filepath.Join(t.TempDir(), "echod")
	if err := download(context.Background(), b, to, nil); err != nil {
		t.Fatalf("download from the source: %v", err)
	}
	if n := s.github.Load(); n != 0 {
		t.Errorf("%d requests went to GitHub", n)
	}
}

func TestSourceInstallAsksTheSourceAndChecksTheHash(t *testing.T) {
	somewhere(t)
	s := newMirror(t, "v9.0.0")
	s.m.Binaries[arch] = Binary{URL: "https://github.com/x/echod-" + arch, SHA256: strings.Repeat("a", 64), Size: int64(len(s.body))}

	err := Install(context.Background(), s.m, nil, nil)
	if err == nil {
		t.Fatal("a file that does not match its hash was installed")
	}
	if n := s.github.Load(); n != 0 {
		t.Errorf("%d requests went to GitHub", n)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Either the room check stopped it first, or the download did and the source was the one asked.
	for _, p := range s.seen {
		if p != "/techo5/echod-"+arch {
			t.Errorf("unexpected request %s", p)
		}
	}
}

func TestSourceRefusesATamperedManifest(t *testing.T) {
	s := newMirror(t, "v9.0.0")
	s.manifest = []byte(strings.Replace(string(s.manifest), "v9.0.0", "v9.0.1", 1))

	if _, err := Fetch(context.Background(), Stable); err == nil || errors.Is(err, ErrSource) {
		t.Errorf("a manifest changed after signing: %v", err)
	}
}

func TestSourceRefusesABadSignature(t *testing.T) {
	s := newMirror(t, "v9.0.0")
	otherSeed, _ := testKey(t)
	s.sig, _ = Sign(s.manifest, otherSeed)

	if _, err := Fetch(context.Background(), Stable); err == nil || errors.Is(err, ErrSource) {
		t.Errorf("a manifest signed by another key: %v", err)
	}
	s.sig = ""
	if _, err := Fetch(context.Background(), Stable); err == nil {
		t.Error("a manifest with an empty signature")
	}
}

func TestSourceRefusesAHashMismatch(t *testing.T) {
	s := newMirror(t, "v9.0.0")
	s.body = []byte("the new echod, from a fo1der") // same length, other bytes

	m, err := Fetch(context.Background(), Stable)
	if err != nil {
		t.Fatal(err)
	}
	at, err := m.atSource(source())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := at.For(arch)
	err = download(context.Background(), b, filepath.Join(t.TempDir(), "echod"), nil)
	if err == nil || !strings.Contains(err.Error(), "hash") {
		t.Errorf("a file that is not the one signed for: %v", err)
	}
}

func TestSourceDowngradeIsRefused(t *testing.T) {
	somewhere(t)
	s := newMirror(t, "v0.0.1")
	running := layout.Version
	t.Cleanup(func() { layout.Version = running })
	layout.Version = "v9.0.0"

	m, err := Fetch(context.Background(), Stable)
	if err != nil {
		t.Fatal(err)
	}
	if err := Install(context.Background(), m, nil, nil); err == nil || !strings.Contains(err.Error(), "older") {
		t.Errorf("an older release from a folder: %v", err)
	}
	if n := s.github.Load(); n != 0 {
		t.Errorf("%d requests went to GitHub", n)
	}
}

func TestSourceUnreachableIsReportedWithoutGitHub(t *testing.T) {
	s := newMirror(t, "v9.0.0")
	s.srv.Close()

	_, err := Fetch(context.Background(), Stable)
	if !errors.Is(err, ErrSource) {
		t.Errorf("a folder that is not there: %v", err)
	}
	if n := s.github.Load(); n != 0 {
		t.Errorf("%d requests went to GitHub as a fallback", n)
	}

	// Answering without the file is out of reach too.
	s2 := newMirror(t, "v9.0.0")
	base := s2.srv.URL + "/elsewhere/"
	source = func() string { return base }
	if _, err := Fetch(context.Background(), Stable); !errors.Is(err, ErrSource) {
		t.Errorf("a folder with no manifest: %v", err)
	}
	if n := s2.github.Load(); n != 0 {
		t.Errorf("%d requests went to GitHub as a fallback", n)
	}
}

func TestSourceRefusesARedirectToAnotherHost(t *testing.T) {
	s := newMirror(t, "v9.0.0")
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(s.manifest) }))
	t.Cleanup(elsewhere.Close)
	hop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+"/manifest.json", http.StatusFound)
	}))
	t.Cleanup(hop.Close)
	base := hop.URL + "/techo5/"
	source = func() string { return base }

	_, err := Fetch(context.Background(), Stable)
	if err == nil || !strings.Contains(err.Error(), "refusing a redirect") {
		t.Errorf("a redirect to another host: %v", err)
	}
}

func TestSourceFollowsARedirectOnItsOwnHost(t *testing.T) {
	s := newMirror(t, "v9.0.0")
	mux := http.NewServeMux()
	mux.HandleFunc("/mirror/", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/techo5/"+strings.TrimPrefix(r.URL.Path, "/mirror/"), http.StatusFound)
	})
	mux.HandleFunc("/techo5/", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, ".sig"):
			_, _ = w.Write([]byte(s.sig))
		default:
			_, _ = w.Write(s.manifest)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	base := srv.URL + "/mirror/"
	source = func() string { return base }

	if _, err := Fetch(context.Background(), Stable); err != nil {
		t.Errorf("a redirect inside the source: %v", err)
	}
}

func TestSourceTakesOnlyTheFileNamesFromTheManifest(t *testing.T) {
	m := Manifest{
		Version:  "v1.0.0",
		URL:      "https://example.test/a/b/echod-arm64?x=1",
		Binaries: map[string]Binary{"arm64": {URL: "https://example.test/a/b/echod-arm64"}},
		Rootfs:   map[string]Binary{"arm": {URL: "https://other.test/rootfs one.tar.gz"}},
		Assets:   map[string]Binary{"boot.img": {URL: "http://169.254.0.1/boot.img"}},
	}
	at, err := m.atSource("http://198.51.100.7/techo5/")
	if err != nil {
		t.Fatal(err)
	}
	for got, want := range map[string]string{
		at.URL:                    "http://198.51.100.7/techo5/echod-arm64",
		at.Binaries["arm64"].URL:  "http://198.51.100.7/techo5/echod-arm64",
		at.Rootfs["arm"].URL:      "http://198.51.100.7/techo5/rootfs%20one.tar.gz",
		at.Assets["boot.img"].URL: "http://198.51.100.7/techo5/boot.img",
	} {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	bad := Manifest{Version: "v1.0.0", Binaries: map[string]Binary{"arm64": {URL: "https://example.test/"}}}
	if _, err := bad.atSource("http://198.51.100.7/techo5/"); err == nil {
		t.Error("an address with no file name was moved to the source")
	}
}

// With no source the default client and the channel are used as they always were.
func TestNoSourceLeavesGitHubAlone(t *testing.T) {
	restore := source
	t.Cleanup(func() { source = restore })
	source = func() string { return "" }
	if clientAt(context.Background(), "https://github.com/x") != client {
		t.Error("GitHub is not on the default client")
	}
	if Source() != "" {
		t.Error("a source with none set")
	}
}

func TestSourceTransportTrustsTheOwnAuthorityAndTheDefaultDoesNot(t *testing.T) {
	if _, ok := client.Transport.(*publicTransport); !ok || client.Transport.(*publicTransport).own {
		t.Error("the default client's transport trusts more than the image's roots")
	}
	if tr, ok := sourceClient.Transport.(*publicTransport); !ok || !tr.own {
		t.Error("the source's transport does not add the owner's own authority")
	}
}

// Over https the source is trusted on the image's roots and the owner's own authority, and GitHub's
// client on the image's roots alone: a server vouched for only by the owner's authority is read through
// the source's client and refused through the default one.
func TestSourceHTTPSTrustsTheOwnAuthorityOnlyForTheSource(t *testing.T) {
	public, own := issue(t, "public"), issue(t, "own")
	trustBoth(t, public, own)
	restoreSource := sourceClient.Transport
	t.Cleanup(func() { sourceClient.Transport = restoreSource })
	sourceClient.Transport = &publicTransport{own: true}

	srv := own.serve(t)
	base := srv.URL + "/techo5/"
	restoreFn := source
	t.Cleanup(func() { source = restoreFn })
	source = func() string { return base }

	if _, err := get(context.Background(), base+"manifest.json", maxManifest); err != nil {
		t.Errorf("the source on the owner's own authority: %v", err)
	}
	if _, err := get(context.Background(), srv.URL+"/elsewhere/manifest.json", maxManifest); err == nil {
		t.Error("an address outside the source was trusted on the owner's own authority")
	}
	source = func() string { return "" }
	if _, err := get(context.Background(), base+"manifest.json", maxManifest); err == nil {
		t.Error("the default client trusted the owner's own authority")
	}
}

// A source written into the settings by hand without its closing '/' is still read as a folder.
func TestSourceWithoutTheSlashIsAFolder(t *testing.T) {
	for in, want := range map[string]string{"": "", "http://nas/techo5": "http://nas/techo5/", "http://nas/techo5/": "http://nas/techo5/", " http://nas/ ": "http://nas/"} {
		if got := withSlash(in); got != want {
			t.Errorf("withSlash(%q) = %q, want %q", in, got, want)
		}
	}
}

// A file the source stops serving mid-install is the source out of reach (ErrSource), so the card says
// so in words rather than showing the source's address.
func TestSourceInstallFailureIsErrSource(t *testing.T) {
	s := newMirror(t, "v9.0.0")
	m, err := Fetch(context.Background(), Stable)
	if err != nil {
		t.Fatal(err)
	}
	at, err := m.atSource(source())
	if err != nil {
		t.Fatal(err)
	}
	s.srv.Close()
	b, _ := at.For(arch)
	err = download(context.Background(), b, filepath.Join(t.TempDir(), "echod"), nil)
	if !errors.Is(err, ErrSource) {
		t.Errorf("a source gone mid-install: %v, want ErrSource", err)
	}
}

// The source's transport takes up an owner's certificate authority saved or removed after its first
// request, rather than keeping the one it started with until a restart.
func TestSourceTransportFollowsTheOwnersAuthority(t *testing.T) {
	was := ownca.Dir
	ownca.Dir = t.TempDir()
	t.Cleanup(func() { ownca.Dir = was })
	p := &publicTransport{own: true}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer srv.Close()
	get := func() {
		req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
		if resp, err := p.RoundTrip(req); err == nil {
			resp.Body.Close()
		}
	}
	get()
	first := p.t
	if len(p.ownPEM) != 0 {
		t.Fatalf("no authority saved, yet the transport holds one")
	}
	pemBytes := []byte("-----BEGIN CERTIFICATE-----\nMA==\n-----END CERTIFICATE-----\n")
	if err := os.WriteFile(filepath.Join(ownca.Dir, "ca.pem"), pemBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	get()
	if !bytes.Equal(p.ownPEM, pemBytes) || p.t == first {
		t.Fatalf("an authority saved later was not taken up")
	}
	second := p.t
	if err := os.Remove(filepath.Join(ownca.Dir, "ca.pem")); err != nil {
		t.Fatal(err)
	}
	get()
	if len(p.ownPEM) != 0 || p.t == second {
		t.Fatalf("an authority removed was still trusted")
	}
}

// Every address a manifest can name a file by goes to the source, the delta pack's and its index's included,
// and one added to the manifest later fails here until atSource moves it. The manifest it was called on
// stays as it was signed.
func TestSourceMovesEveryAddress(t *testing.T) {
	file := func(name string) Binary {
		return Binary{URL: "https://github.com/x/" + name, SHA256: strings.Repeat("a", 64), Size: 1}
	}
	root := file("rootfs.tar.gz")
	root.Delta = &Delta{Index: file("rootfs.index"), Pack: file("rootfs.pack")}
	m := Manifest{Version: "v1.0.0", URL: "https://github.com/x/echod-arm64", Binaries: map[string]Binary{"arm": file("echod-arm")},
		Rootfs: map[string]Binary{"arm": root}, Assets: map[string]Binary{"boot.img": file("boot.img")}}
	before, _ := json.Marshal(m)
	const base = "http://198.51.100.7/techo5/"
	at, err := m.atSource(base)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(at)
	if n := strings.Count(string(before), "https://github.com/"); n != 6 || strings.Count(string(after), base) != n || strings.Contains(string(after), "github") {
		t.Errorf("of %d addresses, not all moved: %s", n, after)
	}
	if now, _ := json.Marshal(m); string(now) != string(before) {
		t.Error("atSource changed the manifest it was called on")
	}
	fields := func(ty reflect.Type) (addresses, files int) {
		for i := range ty.NumField() {
			switch f := ty.Field(i); {
			case strings.Contains(f.Name, "URL"):
				addresses++
			case f.Type == reflect.TypeFor[map[string]Binary](), f.Type == reflect.TypeFor[Binary](), f.Type == reflect.TypeFor[*Delta]():
				files++
			}
		}
		return addresses, files
	}
	// The manifest's own address, the release's page (only a link), Binaries, Rootfs and Assets.
	if a, f := fields(reflect.TypeFor[Manifest]()); a != 2 || f != 3 {
		t.Errorf("a manifest has %d addresses and %d sets of files, not those atSource was written for", a, f)
	}
	if a, f := fields(reflect.TypeFor[Binary]()); a != 1 || f != 1 {
		t.Errorf("a file has %d addresses and %d of a delta, not those atSource was written for", a, f)
	}
	if a, f := fields(reflect.TypeFor[Delta]()); a != 0 || f != 2 {
		t.Errorf("a delta has %d addresses and %d files, not those atSource was written for", a, f)
	}
}

// A build for a custom server gets its files from that server, with an update source set as well: the
// folder holds a release's files, not the server's.
func TestSourceLeavesACustomServersFilesAlone(t *testing.T) {
	somewhere(t)
	s := newMirror(t, "v9.0.0")
	seed, pub := testKey(t)
	var asked atomic.Int32
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	body, _ := json.Marshal(Manifest{Version: "v9.0.1", Binaries: map[string]Binary{arch: {URL: srv.URL + "/echod", SHA256: strings.Repeat("a", 64), Size: 1}}})
	sig, _ := SignCustom(body, seed)
	path := "/fetch/firmware/" + arch + "/manifest.json"
	mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) })
	mux.HandleFunc(path+".sig", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(sig)) })
	mux.HandleFunc("/echod", func(w http.ResponseWriter, _ *http.Request) { asked.Add(1); _, _ = w.Write([]byte("x")) })
	restoreKey, restoreURL := customKey, customURL
	t.Cleanup(func() { customKey, customURL = restoreKey, restoreURL })
	customKey, customURL = pub, srv.URL
	client = srv.Client()

	m, err := Fetch(context.Background(), Stable)
	if err != nil || m.Version != "v9.0.1" {
		t.Fatalf("the custom build: %q, %v", m.Version, err)
	}
	if err := Install(context.Background(), m, nil, nil); err == nil {
		t.Fatal("a file that does not match its hash was installed")
	} else if errors.Is(err, ErrSource) {
		t.Errorf("a custom build's failure is put down to the update source: %v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.seen) != 0 {
		t.Errorf("the folder was asked for %v", s.seen)
	}
}

// An add-on of the owner's own keeps its own client and rules, also from an address in the folder.
func TestSourceIsNotForOwnAddons(t *testing.T) {
	s := newMirror(t, "v9.0.0")
	at := s.srv.URL + "/techo5/entry.json"
	if clientAt(context.Background(), at) != sourceClient {
		t.Error("a file of the folder is not read with the source's client")
	}
	if got := clientAt(withClient(context.Background(), ownClient), at); got != ownClient {
		t.Error("an add-on of the owner's own is read with the source's client")
	}
}

// The device's own storage failing part way is not the source being out of reach.
func TestSourceIsNotBlamedForTheDisk(t *testing.T) {
	s := newMirror(t, "v9.0.0")
	b := Binary{URL: s.srv.URL + "/techo5/echod-" + arch, SHA256: strings.Repeat("a", 64), Size: int64(len(s.body))}
	name := filepath.Join(t.TempDir(), "part")
	if err := os.WriteFile(name, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(name) // for reading alone: every write fails
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, _, err := receive(context.Background(), b, f, sha256.New(), 0, nil, nil, nil); err == nil || errors.Is(err, ErrSource) {
		t.Errorf("a write that failed is said as %v", err)
	}
	s.srv.Close()
	if _, _, err := receive(context.Background(), b, f, sha256.New(), 0, nil, nil, nil); !errors.Is(err, ErrSource) {
		t.Errorf("a source that is gone is said as %v", err)
	}
}

// A redirect on the source's own host still may not leave https or carry a login.
func TestSourceRedirectKeepsHTTPSAndNoLogin(t *testing.T) {
	ask := func(from, to string) error {
		was, err := http.NewRequest(http.MethodGet, from, nil)
		if err != nil {
			t.Fatal(err)
		}
		next, err := http.NewRequest(http.MethodGet, to, nil)
		if err != nil {
			t.Fatal(err)
		}
		return sourceClient.CheckRedirect(next, []*http.Request{was})
	}
	if err := ask("https://nas.local/a", "https://nas.local/b"); err != nil {
		t.Errorf("a plain redirect: %v", err)
	}
	if ask("https://nas.local/a", "http://nas.local/b") == nil {
		t.Error("https to http was followed")
	}
	if ask("http://nas.local/a", "http://me:secret@nas.local/b") == nil {
		t.Error("an address with a login was followed")
	}
}
