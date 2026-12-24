package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// Manifest is what a release says about itself, and the only thing a device reads to decide there is
// something newer. It is written by the release build and served beside the binaries it describes.
//
// The device does not compare versions: Home Assistant does that, with a parser that forces the update
// card permanently on for anything it cannot rank. So Version has to stay something AwesomeVersion can
// read — dotted numerals, optionally a prerelease, and any build detail after an underscore, which is
// where Home Assistant truncates before comparing.
type Manifest struct {
	// Version is what a device reports as available, and what Home Assistant ranks against what it is
	// running. ValidVersion is that rule, and a manifest breaking it is refused rather than offered.
	Version string `json:"version"`

	// URL, SHA256 and Size are the arm64 build. An echod that reads only these is arm64 by
	// construction, and they are its only route onto a newer build.
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`

	// Binaries is keyed by the Go architecture each build targets.
	Binaries map[string]Binary `json:"binaries"`

	// Rootfs is the whole root filesystem for devices that boot from slots (the Linux image),
	// keyed the same way. A manifest without one leaves those devices where they are.
	Rootfs map[string]Binary `json:"rootfs,omitempty"`

	// Assets is everything else a release ships that somebody's computer downloads and then runs or
	// writes to a unit, keyed by the file name the release publishes it under: the Show's boot images,
	// the Dot's and the Spot's Bluetooth kernels, the Spot's rescue bundle, the Dot's rescue packages.
	//
	// The daemon reads none of these — the installers do. They are named here because this is the one
	// file in a release that carries a signature, and until they were, the installers had nothing but
	// the release's SHA256SUMS to check them against. That file is plain text with nothing over it, so
	// anything able to serve a different manifest could serve a matching SHA256SUMS beside it, and the
	// Spot's installer unpacks the rescue bundle and runs scripts out of it on the user's own machine.
	//
	// Keyed by name rather than by architecture because these are not per-device builds a unit chooses
	// between: they are named files an installer asks for, and the name is what it has to go on.
	Assets map[string]Binary `json:"assets,omitempty"`

	Title      string `json:"title,omitempty"`
	Notes      string `json:"notes,omitempty"`
	ReleaseURL string `json:"release_url,omitempty"`

	// Expires is when the manifest stops being believed: mkmanifest -expires stamps it into the copy
	// that is signed. Without it, an old manifest, signed as well as today's, could be served again to
	// a unit for as long as it is newer than what the unit runs, and offer a release since replaced.
	//
	// A manifest without one is still believed: every release signed before the field existed has none,
	// and so do the channels whose release scripts do not stamp one yet (the Show's, the Spot's). So the
	// protection covers manifests signed with an expiry; one signed without stays replayable as before.
	// A daemon older than the field ignores it.
	//
	// It is read against the unit's clock, and only once that clock is set (Fetch fetches nothing
	// before): a clock that runs far ahead makes a current manifest look expired, and the error says
	// what the clock reads so it can be put right. A release left unsigned for longer than the window
	// stops being offered until it is signed again (mkmanifest -sign-key over the same files).
	Expires time.Time `json:"expires,omitzero"`

	// custom is a manifest from the custom server (custom.go), whose files are that server's: they are never
	// asked of an update source.
	custom bool
}

// ErrExpired is a signed manifest past its expiry: nothing it offers is installed, from a fresh fetch or
// from an answer kept since an earlier one.
var ErrExpired = errors.New("update: the manifest has expired")

// notExpired says why the manifest is no longer believed, or nil.
func (m Manifest) notExpired() error {
	if !m.Expired(now()) {
		return nil
	}
	return fmt.Errorf("%w: the manifest for %s expired at %s (this unit's clock reads %s); it has to be signed again before it is offered, or the clock put right",
		ErrExpired, m.Version, m.Expires.UTC().Format(time.RFC3339), now().UTC().Format(time.RFC3339))
}

// Expired is whether the manifest was stamped with an expiry that now is not before. A clock that is
// not set says nothing about it.
func (m Manifest) Expired(now time.Time) bool {
	return !m.Expires.IsZero() && clockSet() && !now.Before(m.Expires)
}

// Binary is one build of a release. SHA256 and Size are both checked before anything is written: a
// length that matches proves nothing, and neither proves the file came from us, which is what signing
// is for.
type Binary struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`

	// Delta is, on a rootfs entry only, the same root filesystem as a per-file pack and its index
	// (internal/update/delta, cmd/mkpack), so a unit can download only the files it does not have. A
	// daemon without the delta client ignores it and fetches the tarball, as does one whose delta build
	// fails for any reason.
	Delta *Delta `json:"delta,omitempty"`

	// MinKernelABI and TreeFlashBytes belong to a 6.18 image (the Rootfs entry keyed rootfsKey618):
	// SHA256 and Size are then the SquashFS image's own, MinKernelABI is the lowest running kernel ABI
	// that can boot it (checked before anything is downloaded), and TreeFlashBytes is what the unpacked
	// tree takes on flash, measured at release for the space report. The Echo Dot 4th gen's 4.9 tree
	// (rootfsKey49) carries TreeFlashBytes too: an upper bound, which a unit's first 6.18 update needs. Zero is
	// "not given"; every other entry leaves both out, and an older daemon ignores them.
	MinKernelABI   int   `json:"min_kernel_abi,omitempty"`
	TreeFlashBytes int64 `json:"tree_flash_bytes,omitempty"`
}

// Delta is the pack and the index of a rootfs. The index is believed through its sha256 here, and the
// pack's blobs through theirs in the index.
type Delta struct {
	Index Binary `json:"index"`
	Pack  Binary `json:"pack"`
}

// maxDeltaIndex bounds the index a manifest may offer: it is fetched whole before anything is planned.
const maxDeltaIndex = 4 << 20

// valid checks a delta entry is whole: an index the device can afford to read and a pack.
func (d *Delta) valid(version, key string) error {
	if d == nil {
		return nil
	}
	if err := d.Index.valid(version, key+" delta index"); err != nil {
		return err
	}
	if d.Index.Size > maxDeltaIndex {
		return fmt.Errorf("update: the %s delta index for %s is %d bytes, more than %d", key, version, d.Index.Size, maxDeltaIndex)
	}
	if d.Index.Delta != nil || d.Pack.Delta != nil {
		return fmt.Errorf("update: the %s delta for %s nests another", key, version)
	}
	return d.Pack.valid(version, key+" delta pack")
}

const flatArch = "arm64"

// arch is a variable so a test can stand somewhere other than the machine it runs on. archSuffix
// separates builds that share an architecture but not a device: the Dot and the Show are both arm,
// and each other's binaries would start and then drive the wrong hardware.
var arch = runtime.GOARCH + archSuffix

// manifestTimeout bounds the fetch. Home Assistant asks for this on connect and after every selection
// change, so it has to fail quickly rather than hold up a configuration reply.
const manifestTimeout = 10 * time.Second

// maxManifest is a sanity bound on the response. A manifest is a few hundred bytes; anything else is a
// captive portal or a mistake.
const maxManifest = 64 << 10

// Fetch reads the channel's manifest and checks that it describes something installable. A manifest
// that arrives without a version or without somewhere to fetch a binary from is a broken release, and
// saying so here is better than failing half way through an install.
//
// The manifest is believed only with its signature (trust.go): the file beside it, manifest.json.sig,
// must be the release key's signature over exactly the bytes served. And nothing is fetched on a clock
// that has not been set, which is how a device that just booted would otherwise meet certificates.
func Fetch(ctx context.Context, c Channel) (Manifest, error) {
	var m Manifest
	if !clockSet() {
		return m, ErrClock
	}

	ctx, cancel := context.WithTimeout(ctx, manifestTimeout)
	defer cancel()

	// A custom server, on a build that has one, is asked first (custom.go).
	if HasCustom() {
		m, err := fetchCustom(ctx)
		if !errors.Is(err, errNoCustomBuild) {
			m.custom = true
			return m, err
		}
	}

	// Then the update source, when one is set, in the channel's place and never beside it (source.go).
	url, src := channelURL(c), source()
	if src != "" {
		url = src + "manifest.json"
	}
	body, err := get(ctx, url, maxManifest)
	if err != nil {
		return m, fromSource(src, err)
	}
	sig, err := get(ctx, url+".sig", 1<<10)
	if err != nil {
		return m, fromSource(src, fmt.Errorf("update: the manifest has no signature: %w", err))
	}
	if err := verify(body, sig, releaseKey); err != nil {
		return m, err
	}
	if err := decodeManifest(body, url, &m); err != nil {
		return m, err
	}
	if err := m.notExpired(); err != nil {
		return Manifest{}, err
	}
	return m, m.Valid()
}

func decodeManifest(body []byte, url string, m *Manifest) error {
	if err := json.Unmarshal(body, m); err != nil {
		return fmt.Errorf("update: reading the manifest at %s: %w", noLogin(url), err)
	}
	return nil
}

// now is the clock a manifest's expiry is read against (a stand-in in tests).
var now = time.Now

// fromSource marks a failure to get a file from the update source (src is not empty) as ErrSource, so
// whoever reports it can say the source is out of reach rather than show a bare address.
func fromSource(src string, err error) error {
	if src == "" || err == nil {
		return err
	}
	return fmt.Errorf("%w: %w", ErrSource, err)
}

// channelURL is Channel.URL, a variable so a test can serve the channel itself.
var channelURL = Channel.URL

// ErrNotFound is a file the server says is not there, which is not a fault for a file that need not
// be published yet: the add-on catalog before its first signing (feature/addons).
var ErrNotFound = errors.New("404 Not Found")

// get fetches a small file through the updater's own client, refusing anything over max bytes.
func get(ctx context.Context, url string, max int64) ([]byte, error) {
	b, _, err := getAt(ctx, url, max)
	return b, err
}

// getAt is get, also answering the scheme of the address the file came from in the end, after any
// redirect: FetchOwn needs to know whether the last hop was plain http.
func getAt(ctx context.Context, url string, max int64) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, "", saidErr(ctx, err)
	}
	// at is the address as errors say it: without its query for an add-on of the owner's own (said).
	at := said(ctx, url)
	resp, err := clientAt(ctx, url).Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("update: fetching %s: %w", at, saidErr(ctx, err))
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, "", fmt.Errorf("update: fetching %s: %w", at, ErrNotFound)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("update: fetching %s: %s", at, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, "", fmt.Errorf("update: reading %s: %w", at, err)
	}
	if int64(len(b)) > max {
		return nil, "", fmt.Errorf("update: %s is larger than %d bytes", at, max)
	}
	return b, resp.Request.URL.Scheme, nil
}

func (m Manifest) flat() Binary {
	return Binary{URL: m.URL, SHA256: m.SHA256, Size: m.Size}
}

// versionPattern is the shape Home Assistant can rank: dotted numerals, optionally a prerelease
// (-beta.4), optionally build detail after the underscore Home Assistant truncates at before it
// compares. The leading v is optional because the releases predating the tags carry none and
// AwesomeVersion ranks either — what it cannot rank is a name with anything else in front of the
// numbers, and a tag name (dot-v0.5.10) is exactly that.
var versionPattern = regexp.MustCompile(`^v?\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?(_[0-9A-Za-z.-]+)?$`)

// ValidVersion reports whether a version is one Home Assistant can rank against what a device is
// running. It is exported so the release tooling can refuse a bad version before it measures or writes
// anything, rather than publishing a manifest every device would then have to throw away.
//
// A version Home Assistant cannot rank is worse than a missing one: it does not compare the two
// strings for order, it offers the update whenever they differ, so the card comes on and never goes
// off however many times somebody installs it.
func ValidVersion(version string) error {
	switch {
	case version == "":
		return errors.New("update: the manifest names no version")
	case !versionPattern.MatchString(version):
		return fmt.Errorf("update: %q is not a version Home Assistant can rank; it has to be vX.Y.Z, optionally -prerelease and _build detail", version)
	}
	return nil
}

// Valid reports whether the manifest describes something installable, which is checked both where one
// is written and where one is read. It does not ask whether this device is served — For does that.
func (m Manifest) Valid() error {
	if err := ValidVersion(m.Version); err != nil {
		return err
	}

	if flat := m.flat(); flat != (Binary{}) {
		if err := flat.valid(m.Version, flatArch); err != nil {
			return err
		}
	} else if len(m.Binaries) == 0 {
		return fmt.Errorf("update: the manifest for %s carries no binaries", m.Version)
	}

	for a, b := range m.Binaries {
		if err := b.valid(m.Version, a); err != nil {
			return err
		}
		if b.Delta != nil {
			return fmt.Errorf("update: the %s binary for %s carries a delta; only a rootfs does", a, m.Version)
		}
	}
	// A rootfs entry is checked whole where it is installed (installRootfs); its delta, which a daemon
	// with the delta client relies on, is checked here as well, so a release cannot sign a half one.
	for key, b := range m.Rootfs {
		if err := b.Delta.valid(m.Version, key); err != nil {
			return err
		}
	}

	// An asset entry that is half filled in is worse than none at all: an installer would take it for
	// cover it does not give. A manifest carrying no assets at all is fine — every release published
	// before they were named here is one, and the installers say so plainly rather than guessing.
	// The 6.18 image must say which kernel ABI it needs: an image without it could not be checked
	// against the running kernel, and the admission check refuses what it cannot check.
	if b, ok := m.Rootfs[rootfsKey618]; ok && b.MinKernelABI < 1 {
		return fmt.Errorf("update: the %s image for %s names no minimum kernel ABI", rootfsKey618, m.Version)
	}

	for name, b := range m.Assets {
		switch {
		case b.URL == "":
			return fmt.Errorf("update: the %s named by %s has no url", name, m.Version)
		case !usableHash(b.SHA256):
			return fmt.Errorf("update: the %s named by %s has no usable sha256", name, m.Version)
		case b.Size <= 0:
			return fmt.Errorf("update: the %s named by %s gives no size", name, m.Version)
		}
	}
	return nil
}

// Asset is the signed description of one of a release's named files, for whoever is about to download
// it. The second result is false when this release names no such file, which is not an error here: it
// is what every release published before Assets existed looks like, and the caller decides what to say.
func (m Manifest) Asset(name string) (Binary, bool) {
	b, ok := m.Assets[name]
	return b, ok
}

// usableHash is a sha256 as the release tooling writes it: 64 characters of lowercase hex. Anything
// else could never match what the download hashes to, and part of it goes into a file name.
func usableHash(h string) bool {
	return len(h) == 64 && strings.Trim(h, "0123456789abcdef") == ""
}

func (b Binary) valid(version, arch string) error {
	switch {
	case b.URL == "":
		return fmt.Errorf("update: the %s binary for %s has no url", arch, version)
	case !usableHash(b.SHA256):
		return fmt.Errorf("update: the %s binary for %s has no usable sha256", arch, version)
	case b.Size <= 0:
		return fmt.Errorf("update: the %s binary for %s gives no size", arch, version)
	}
	return nil
}

// For is the build a device of this architecture may install. A manifest carrying only the top-level
// fields answers for arm64.
func (m Manifest) For(arch string) (Binary, error) {
	if b, ok := m.Binaries[arch]; ok {
		return b, nil
	}
	if len(m.Binaries) == 0 && arch == flatArch {
		return m.flat(), nil
	}
	return Binary{}, fmt.Errorf("update: %s carries no %s binary", m.Version, arch)
}
