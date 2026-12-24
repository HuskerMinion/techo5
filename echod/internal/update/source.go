package update

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// An update source is a folder on the owner's own network holding a release's files as downloaded
// (tools/mirror-release.sh), for a device kept off the internet. Nothing about trust moves with it: the
// manifest is the same file, checked against the same release key (verify), and every file it names is
// checked against the size and hash the signed manifest gives. What the folder can do is withhold an
// update; it cannot change one.
//
// With a source set the device does not go to GitHub for any of it, and does not fall back to it when
// the source is down: a device kept off the internet is not to be talking to it by surprise.

// ErrSource is the update source being out of reach: not answering, or answering with something other
// than the file. It is not a signature or a hash gone wrong, which are refused as they always were.
var ErrSource = errors.New("can't reach the update source")

// source is the update source in use, empty for GitHub; a variable so a test can name one.
var source = func() string { return withSlash(config.Get().Update.Source) }

// withSlash ends a source in '/', as the setup page saves it, so one written into the settings by hand
// ("http://nas/techo5") is still read as a folder rather than as a prefix of the files' names.
func withSlash(s string) string {
	if s = strings.TrimSpace(s); s != "" && !strings.HasSuffix(s, "/") {
		s += "/"
	}
	return s
}

// Source is the update source in use, empty when the device follows GitHub's channels.
func Source() string { return source() }

// sourceClient is client for the source: the same limits on redirects, plus that a redirect stays on the
// source's own host, never leaves https for http and carries no login, and, on https, the image's roots with the owner's own certificate authority
// (lib/ownca) beside them. The default client, for GitHub, is on the image's roots alone.
var sourceClient = &http.Client{
	Transport: &publicTransport{own: true},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Host != via[0].URL.Host {
			return fmt.Errorf("update: refusing a redirect from %s to %s: the update source's files come from the source", via[0].URL.Host, req.URL.Host)
		}
		if via[len(via)-1].URL.Scheme == "https" && req.URL.Scheme != "https" {
			return fmt.Errorf("update: refusing a redirect from https to %s", req.URL.Scheme)
		}
		if req.URL.User != nil {
			return errors.New("update: refusing a redirect to an address that carries a login")
		}
		return checkRedirect(req, via)
	},
}

// sourceOf is the update source rawURL is a file of, or empty. A fetch for an add-on of the owner's own has
// a client and rules of its own (own.go), wherever its address points, and is never the source's.
func sourceOf(ctx context.Context, rawURL string) string {
	if src := source(); src != "" && !hasClient(ctx) && strings.HasPrefix(rawURL, src) {
		return src
	}
	return ""
}

// clientAt is the client to fetch rawURL with under ctx: the source's for a file of the source in use, and
// otherwise what clientOf says.
func clientAt(ctx context.Context, rawURL string) *http.Client {
	if sourceOf(ctx, rawURL) != "" {
		return sourceClient
	}
	return clientOf(ctx)
}

// fileAt is where the source keeps a file the manifest names. Only the name is taken from the manifest's
// address: where the release was published says nothing about where a mirror keeps it.
func fileAt(base, manifestURL string) (string, error) {
	u, err := url.Parse(manifestURL)
	if err != nil {
		return "", fmt.Errorf("update: %q is not an address: %w", manifestURL, err)
	}
	name := path.Base(u.Path)
	if name == "." || name == "/" || name == ".." || name == "" {
		return "", fmt.Errorf("update: %q names no file", manifestURL)
	}
	return base + url.PathEscape(name), nil
}

// atSource is the manifest with every file's address moved to the source, for an install while one is
// set. Nothing else in it changes, so every check on size and hash stays as the signed manifest has it.
func (m Manifest) atSource(base string) (Manifest, error) {
	move := func(b Binary) (Binary, error) {
		to, err := fileAt(base, b.URL)
		if err != nil {
			return b, err
		}
		b.URL = to
		if b.Delta != nil {
			// The pack and its index are files of the release as well.
			d := *b.Delta
			if d.Index.URL, err = fileAt(base, d.Index.URL); err != nil {
				return b, err
			}
			if d.Pack.URL, err = fileAt(base, d.Pack.URL); err != nil {
				return b, err
			}
			b.Delta = &d
		}
		return b, nil
	}
	var err error
	if m.URL != "" {
		if m.URL, err = fileAt(base, m.URL); err != nil {
			return m, err
		}
	}
	for _, files := range []*map[string]Binary{&m.Binaries, &m.Rootfs, &m.Assets} {
		if *files == nil {
			continue
		}
		moved := make(map[string]Binary, len(*files))
		for k, b := range *files {
			if moved[k], err = move(b); err != nil {
				return m, err
			}
		}
		*files = moved
	}
	return m, nil
}
