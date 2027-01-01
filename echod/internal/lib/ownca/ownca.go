// Package ownca is a certificate authority of the owner's own (#918): one, saved on the setup page, that
// the daemon trusts beside the public ones for every HTTPS connection it makes itself, whatever the
// name, so that a Home Assistant, a Music Assistant or a trainer with a certificate from a home's own
// authority is checked rather than refused, or reached with checks off. The video decoder, which reads a
// bundle file of its own, is given one with it (Bundle). Images and media the daemon fetches for an
// add-on are checked like its own connections; an add-on program's own connections are not: it is
// started with an environment of its own, and checks against the public roots only. Nor do the streaming
// receivers (librespot, shairport-sync): they are given the daemon's environment less the authority
// (Environ). tailscaled is started with the daemon's environment, so it trusts it too, for its control
// server (Tailscale's or a Headscale), its DERP relays and its login. That is on purpose: a self-hosted
// Headscale is often behind a home's own authority, and with it the device can join one.
//
// It is added to the public roots and never replaces them. It is trusted the way crypto/x509 trusts
// anything: its folder is one more in SSL_CERT_DIR (Trust), which is read once, the first time a
// certificate is checked, so a change is in use from the daemon's next start. The updater never trusts
// it: it checks GitHub against the image's own roots only (update/trust.go).
package ownca

import (
	"bytes"
	"crypto/sha512"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/rootonly"
)

// Dir is the folder crypto/x509 is pointed at. It holds the one certificate and nothing else: every
// file in it is read as certificates, so a file being written is kept beside it, never in it.
var Dir = filepath.Join(layout.StateDir, "own-ca")

// file is the certificate in Dir.
const file = "ca.pem"

// BundleDir is where Bundle writes the bundle it makes: in RAM, so it is made again from the image's
// roots each time and never outlives a reboot. Not Dir, which crypto/x509 reads every file of, and a
// folder of its own, 0755, so that the video decoder's user can open it: not /run/techo5, which
// Tailscale keeps 0700 for its socket (feature/tailscale).
var BundleDir = "/run/techo5-ca"

// bundleFile is the bundle in BundleDir.
const bundleFile = "ca-bundle.pem"

// MaxPEM is the most a certificate's text may be, counted with its line endings as LF (a browser sends
// a textarea's as CRLF). A certificate authority's is about 1.9 KB with a 4096-bit RSA key, 1.2 KB with a
// 2048-bit one and 0.7 KB with a P-384 key (measured with OpenSSL): this is room for a long subject and
// many extensions besides. The setup page takes a form with a paste well past this (feature/setup), so a
// paste too long is told so, not that the form was.
const MaxPEM = 8 << 10

// mu keeps Save, Remove, Bundle and Trust to one at a time: several camera tiles can ask for the bundle
// at once, and a bundle asked for after a removal is not to be made from the certificate read before it.
var mu sync.Mutex

// defaultDirs are the folders crypto/x509 scans on Linux when SSL_CERT_DIR is not set
// (crypto/x509/root_linux.go). Setting it replaces them, so they are named again ahead of Dir.
var defaultDirs = []string{"/etc/ssl/certs", "/etc/pki/tls/certs"}

// Authority is the saved certificate as the setup page shows it.
type Authority struct {
	// Subject is who the certificate names, as RFC 2253 writes it (CN=Home CA,O=Home).
	Subject string
	// SHA384 is the SHA-384 of the certificate, in the form openssl x509 -fingerprint -sha384 prints, so
	// it can be compared with that.
	SHA384 string
	// NotAfter is when it expires.
	NotAfter time.Time
}

// Trust adds Dir to the folders crypto/x509 scans for root certificates, after the ones it would scan
// anyway: what SSL_CERT_DIR already says (android/setup sets it on Android), or Linux's default folders.
// With no certificate saved it changes nothing, so a device without one has the environment it always
// had; a second time, nothing either. It clears what a save or a removal cut short left: a certificate
// being written (Save), a bundle being written and a bundle made with one since removed (Bundle), from a
// BundleDir that is root's own only; a reset removes the folder with the daemon stopped, and this is the
// start after it. The bundle file crypto/x509 reads (/etc/ssl/certs/ca-certificates.crt) is not
// SSL_CERT_DIR's to change. It has to run before anything checks a certificate: crypto/x509 reads the
// roots once, the first time, and keeps them for the life of the process (boot.Run, through
// android/setup's ApplyRoots). A program started with the daemon's environment sees the setting too:
// tailscaled (feature/tailscale), which then trusts the authority for its control server, DERP relays
// and login, on purpose (see the package comment). The streaming receivers (feature/streaming) are given
// that environment less the authority (Environ), so whatever they reach is vouched for by the public
// roots alone. The video decoder and add-ons are given environments of their own: the decoder is given
// the authority in its bundle file instead (Bundle), and add-ons are not. A certificate that cannot be
// looked for (anything but none there) is an error, and the environment and the bundle are left as they
// are: it is not known to be gone.
func Trust() error {
	mu.Lock()
	defer mu.Unlock()
	patterns := []string{filepath.Join(filepath.Dir(Dir), filepath.Base(Dir)+"-*.tmp")} // a save's (Save)
	bundles := bundleDirOwn()
	if bundles {
		patterns = append(patterns, filepath.Join(BundleDir, bundleFile+"-*.tmp")) // a bundle's (Bundle)
	}
	for _, pattern := range patterns {
		if left, err := filepath.Glob(pattern); err == nil {
			for _, p := range left {
				_ = os.Remove(p)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(Dir, file)); errors.Is(err, fs.ErrNotExist) {
		if bundles {
			_ = os.Remove(filepath.Join(BundleDir, bundleFile))
		}
		return nil
	} else if err != nil {
		return fmt.Errorf("looking for the saved certificate: %w", err)
	}
	dirs := defaultDirs
	if cur := os.Getenv("SSL_CERT_DIR"); cur != "" {
		dirs = filepath.SplitList(cur)
	}
	if slices.Contains(dirs, Dir) {
		return nil
	}
	return os.Setenv("SSL_CERT_DIR", strings.Join(append(slices.Clone(dirs), Dir), string(filepath.ListSeparator)))
}

// trusting is whether this process trusts what is in Dir: Trust put it in SSL_CERT_DIR at the start,
// before crypto/x509 read its roots, as it does only with a certificate saved and only when it can. It
// says nothing of a certificate saved since the start, which a restart is already on its way for.
func trusting() bool {
	return slices.Contains(filepath.SplitList(os.Getenv("SSL_CERT_DIR")), Dir)
}

// Environ is os.Environ without Dir in SSL_CERT_DIR: the environment to start a program with that is
// not to trust the owner's authority but is otherwise given the daemon's (the streaming receivers). With
// Dir gone, a SSL_CERT_DIR that is Linux's default folders, as Trust wrote it where none was set, is left
// out, so such a program has the environment it had before there was an authority to trust.
func Environ() []string {
	env := os.Environ()
	out := env[:0:0]
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "SSL_CERT_DIR="); ok {
			dirs := slices.DeleteFunc(filepath.SplitList(v), func(d string) bool { return d == Dir })
			if len(dirs) == 0 || slices.Equal(dirs, defaultDirs) {
				continue
			}
			kv = "SSL_CERT_DIR=" + strings.Join(dirs, string(filepath.ListSeparator))
		}
		out = append(out, kv)
	}
	return out
}

// Saved is the certificate saved, or an error that is fs.ErrNotExist when there is none.
func Saved() (Authority, error) {
	b, err := os.ReadFile(filepath.Join(Dir, file))
	if err != nil {
		return Authority{}, err
	}
	block, _ := pem.Decode(b)
	if block == nil {
		return Authority{}, errors.New("the saved certificate is not PEM")
	}
	c, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return Authority{}, fmt.Errorf("the saved certificate does not parse: %v", err)
	}
	return describe(c), nil
}

// PEM is the certificate saved, as PEM, or an error that is fs.ErrNotExist when there is none. For the
// two places that trust it beside the image's roots by building a pool of their own (the entry of an
// add-on of the owner's own and the update source, in update), rather than through the daemon's environment.
func PEM() ([]byte, error) {
	b, err := os.ReadFile(filepath.Join(Dir, file))
	if err != nil {
		return nil, err
	}
	if block, _ := pem.Decode(b); block == nil || block.Type != "CERTIFICATE" {
		return nil, errors.New("the saved certificate is not PEM")
	}
	return b, nil
}

// Save checks a certificate authority's certificate, pasted as PEM, and keeps it in place of any saved
// before. What it refuses is Check's *RefusedError; anything else is the storage's. changed is false when the
// one saved is this one already and this process trusts it (trusting): nothing is written, and there is
// nothing to restart for. Saved but not trusted (Trust failed at the start) it is written again, the
// same, and changed is true: the restart that follows is what has it trusted.
func Save(text string, now time.Time) (a Authority, changed bool, err error) {
	c, err := Check(text, now)
	if err != nil {
		return Authority{}, false, err
	}
	// The certificate as it parsed, written afresh: nothing that was pasted around it is kept.
	b := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})
	mu.Lock()
	defer mu.Unlock()
	if was, err := os.ReadFile(filepath.Join(Dir, file)); err == nil && bytes.Equal(was, b) && trusting() {
		return describe(c), false, nil
	}
	if err := os.MkdirAll(Dir, 0o755); err != nil {
		return Authority{}, false, err
	}
	// Written beside the folder, under a name of its own so that two saves at once do not write into one
	// file, and renamed into it: a power cut mid-write leaves the old certificate or the new one, and
	// never half of one, or a stray file, in the folder that is trusted.
	f, err := os.CreateTemp(filepath.Dir(Dir), filepath.Base(Dir)+"-*.tmp")
	if err != nil {
		return Authority{}, false, err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Chmod(0o644)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(Dir, file))
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return Authority{}, false, err
	}
	// The rename on the flash before the restart that follows it, and the folder's own entry too, when
	// it was made just now (as catalogstore.go's writeWhole does).
	syncDir(Dir)
	syncDir(filepath.Dir(Dir))
	return describe(c), true, nil
}

// Remove forgets the saved certificate. None saved is not a fault, and changed is false: there was
// nothing to forget, and nothing to restart for. The bundle made with it is left where it is, for the
// restart that follows to clear (Trust): a video stream starting this instant may have been given its
// name by Bundle and not opened it yet, and would fail on a file gone, a public stream too. Until the
// restart Bundle gives the image's roots, and the daemon itself trusts the authority until then anyway:
// crypto/x509 keeps the roots it read.
func Remove() (changed bool, err error) {
	mu.Lock()
	defer mu.Unlock()
	switch err := os.Remove(filepath.Join(Dir, file)); {
	case err == nil:
		// On the flash before the restart that follows: a power cut in it must not bring it back.
		syncDir(Dir)
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	default:
		return false, err
	}
}

// bundleDirOwn is whether BundleDir is a folder to clear a bundle from: root's own, as bundle makes it.
// On an image whose /run is anybody's to write in, a folder or a link someone else put at that fixed
// name would otherwise be looked into, and what is in it or what it points at removed, as root. Bundle
// never writes into such a folder, so there is nothing of the daemon's in it to clear.
func bundleDirOwn() bool { return rootonly.Dir(BundleDir) }

// syncDir puts a folder's entries (a rename, an unlink) on the storage. At best, as writeWhole's: the
// change is made either way.
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}

// Bundle is the bundle file to give a program that checks certificates against one file (ffmpeg's
// -ca_file) in place of public, the image's: public itself with no certificate saved, and otherwise a
// copy of it with the saved certificate after its roots, made afresh in BundleDir each time it is asked
// for, so it follows the image's roots through an update. One that cannot be made is public, and the
// reason is logged: the public roots alone, as before there was one. A bundle is replaced by a rename
// and never removed while the daemon runs (Remove), so the name given is there when the program opens
// it; with none saved, after a removal too, it is public, never the bundle made before.
func Bundle(public string) string {
	mu.Lock()
	defer mu.Unlock()
	own, err := os.ReadFile(filepath.Join(Dir, file))
	if errors.Is(err, fs.ErrNotExist) {
		return public
	}
	path := ""
	if err == nil {
		path, err = bundle(public, own)
	}
	if err != nil {
		slog.Warn("own certificate authority: no bundle with it; the public roots only", "err", err)
		return public
	}
	return path
}

// bundle writes public's roots and then own into BundleDir, atomically.
func bundle(public string, own []byte) (string, error) {
	if block, _ := pem.Decode(own); block == nil || block.Type != "CERTIFICATE" {
		return "", errors.New("the saved certificate is not PEM")
	}
	roots, err := os.ReadFile(public)
	if err != nil {
		return "", err
	}
	// A fixed name in /run, so used only if it is root's (rootonly), and set to 0755 if it was there with
	// another mode: the decoder's user has to get in.
	if !rootonly.MkdirAll(BundleDir, 0o755) {
		return "", fmt.Errorf("%s is not root's own folder", BundleDir)
	}
	if err := os.Chmod(BundleDir, 0o755); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(BundleDir, bundleFile+"-*.tmp")
	if err != nil {
		return "", err
	}
	// Readable by the program it is for, which runs as a user of its own (feature/video).
	err = f.Chmod(0o644)
	if err == nil {
		_, err = f.Write(append(append(bytes.TrimRight(roots, "\n"), '\n'), own...))
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	path := filepath.Join(BundleDir, bundleFile)
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return path, nil
}

// Refusal is why Check refuses what was pasted. The setup page says each in the page's language
// (feature/setup); RefusedError says it in English, for a log and for the tests.
type Refusal int

const (
	// RefusedEmpty: nothing was pasted.
	RefusedEmpty Refusal = iota + 1
	// RefusedTooLong: more than MaxPEM. Detail is the most, in KB.
	RefusedTooLong
	// RefusedPrivateKey: there is a private key in it, whole or in part. Never repeated back.
	RefusedPrivateKey
	// RefusedMoreThanOne: more than one PEM block, or something after the one.
	RefusedMoreThanOne
	// RefusedNotPEM: no PEM block, or text before it.
	RefusedNotPEM
	// RefusedNotCertificate: a PEM block of another type. Detail is the type (PUBLIC KEY).
	RefusedNotCertificate
	// RefusedUnparsable: a certificate crypto/x509 cannot read. Detail is why, as it says it.
	RefusedUnparsable
	// RefusedNotCA: its basic constraints do not say it is a certificate authority.
	RefusedNotCA
	// RefusedNoCertSign: its key usage is stated, and leaves out signing certificates.
	RefusedNoCertSign
	// RefusedClockNotSet: the device's clock is not set yet, so the dates cannot be checked.
	RefusedClockNotSet
	// RefusedExpired: it expired. Detail is when, as a date (2006-01-02).
	RefusedExpired
	// RefusedNotYetValid: it is not valid yet. Detail is from when, as a date.
	RefusedNotYetValid
	// RefusedNoBasicConstraints: it names itself as its issuer but has no basic constraints, as an old
	// version 1 certificate has none, so it does not say it is a certificate authority. Only a version 3
	// one with CA:TRUE is taken: there is no authority above it to paste, so it has to be issued again.
	RefusedNoBasicConstraints
)

// RefusedError is a certificate Check refuses: why, and what that names (a date, a block's type), if
// anything. Its words are for the person who pasted it; Detail holds nothing of what was pasted but a
// block's type.
type RefusedError struct {
	Why    Refusal
	Detail string
}

func (e *RefusedError) Error() string {
	switch e.Why {
	case RefusedEmpty:
		return "paste the certificate, from -----BEGIN CERTIFICATE----- to -----END CERTIFICATE-----"
	case RefusedTooLong:
		return "that is longer than one certificate (" + e.Detail + " KB at most)"
	case RefusedPrivateKey:
		return "that holds a private key, which never leaves where it is kept: paste only the certificate"
	case RefusedMoreThanOne:
		return "there is more than one certificate, or something after it: paste only the certificate authority's own"
	case RefusedNotPEM:
		return "that is not a PEM certificate, which starts with -----BEGIN CERTIFICATE-----"
	case RefusedNotCertificate:
		return "that is a " + e.Detail + ", not a certificate"
	case RefusedUnparsable:
		return "the certificate does not parse: " + e.Detail
	case RefusedNotCA:
		return "that is not a certificate authority's certificate (its basic constraints do not say CA): paste the authority that issued it"
	case RefusedNoCertSign:
		return "that certificate authority's key usage does not include signing certificates (keyCertSign), so nothing it issued would be trusted: paste the authority that issues your certificates"
	case RefusedClockNotSet:
		return "the device's clock isn't set yet, so the certificate's dates can't be checked: try again in a minute, once it has the time from the network"
	case RefusedExpired:
		return "that certificate expired on " + e.Detail
	case RefusedNotYetValid:
		return "that certificate is not valid until " + e.Detail
	case RefusedNoBasicConstraints:
		return "that certificate has no basic constraints, so it does not say it is a certificate authority (an old version 1 certificate has none): only a version 3 CA certificate (CA:TRUE) is taken, so issue it again as one"
	}
	return fmt.Sprintf("the certificate is refused (%d)", e.Why)
}

// refused is a RefusedError.
func refused(why Refusal, detail string) error { return &RefusedError{Why: why, Detail: detail} }

// Check is the certificate in text when it is one certificate authority's certificate, in force at now:
// one PEM block of type CERTIFICATE and nothing else, that parses, says it is a CA, may sign certificates
// and is in force. With the clock not set yet (a year before 2025) it is refused until it is.
// A private key is refused before anything else is looked at, and never repeated back. What it refuses
// is a *RefusedError.
func Check(text string, now time.Time) (*x509.Certificate, error) {
	// Counted as the page's textarea counts it, with LF line endings: a browser sends CRLF.
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if text == "" {
		return nil, refused(RefusedEmpty, "")
	}
	// Looked for in the text, not in what decodes, so that a key pasted in part is refused too. Before
	// the length: a certificate pasted with its key is often over MaxPEM, and the key is what to be told.
	if strings.Contains(text, "PRIVATE KEY") {
		return nil, refused(RefusedPrivateKey, "")
	}
	if len(text) > MaxPEM {
		return nil, refused(RefusedTooLong, strconv.Itoa(MaxPEM>>10))
	}
	// One BEGIN, and the text starting with it, is the one block pem.Decode finds or nothing: it passes
	// over a block it cannot read, and would take the next.
	if strings.Count(text, "-----BEGIN ") > 1 {
		return nil, refused(RefusedMoreThanOne, "")
	}
	block, rest := pem.Decode([]byte(text))
	switch {
	case block == nil || !strings.HasPrefix(text, "-----BEGIN "):
		return nil, refused(RefusedNotPEM, "")
	case block.Type != "CERTIFICATE":
		return nil, refused(RefusedNotCertificate, block.Type)
	case len(bytes.TrimSpace(rest)) > 0:
		return nil, refused(RefusedMoreThanOne, "")
	}
	c, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, refused(RefusedUnparsable, err.Error())
	}
	// A certificate with no basic constraints (every version 1 one) is not taken as an authority, though
	// crypto/x509 would take a version 1 root: only a version 3 one that says CA:TRUE is, on purpose
	// (docs/setup.md). One that names itself as its issuer has no authority above it to paste instead, so
	// it is told to be issued again.
	if !c.BasicConstraintsValid && bytes.Equal(c.RawIssuer, c.RawSubject) {
		return nil, refused(RefusedNoBasicConstraints, "")
	}
	if !c.BasicConstraintsValid || !c.IsCA {
		return nil, refused(RefusedNotCA, "")
	}
	// A key usage that is stated has to include signing certificates: crypto/x509 refuses a chain through
	// an authority whose key usage leaves it out (Certificate.CheckSignatureFrom). None stated allows any.
	if c.KeyUsage != 0 && c.KeyUsage&x509.KeyUsageCertSign == 0 {
		return nil, refused(RefusedNoCertSign, "")
	}
	// Its dates mean nothing against a clock still in 1970: a valid one would be refused, an expired one
	// taken. The page is the only caller, so it is refused for now and saved once the clock is set; a
	// certificate already saved is never checked again, so a start before the clock is set keeps it.
	if !clockSet(now) {
		return nil, refused(RefusedClockNotSet, "")
	}
	if now.After(c.NotAfter) {
		return nil, refused(RefusedExpired, c.NotAfter.UTC().Format(time.DateOnly))
	}
	if now.Before(c.NotBefore) {
		return nil, refused(RefusedNotYetValid, c.NotBefore.UTC().Format(time.DateOnly))
	}
	return c, nil
}

// clockSet is how an unset clock is recognized: this kernel starts in 1970 and NTP corrects it a little
// after boot (the same rule as the updater's, update/trust.go).
func clockSet(now time.Time) bool { return now.Year() >= 2025 }

// describe is a certificate as the page shows it.
func describe(c *x509.Certificate) Authority {
	sum := sha512.Sum384(c.Raw)
	hex := make([]string, len(sum))
	for i, b := range sum {
		hex[i] = fmt.Sprintf("%02X", b)
	}
	return Authority{Subject: c.Subject.String(), SHA384: strings.Join(hex, ":"), NotAfter: c.NotAfter}
}
