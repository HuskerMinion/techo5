// Package webtls is the certificate and private key of the web port (#976): opt-in HTTPS for the setup
// page, off until one is set, from the setup page's Network tab or by an action from Home Assistant, so a
// certificate that lasts 60 to 90 days can be renewed by a script without opening the page.
//
// The pair is kept as one file, the key first and then the chain, written beside it and renamed into
// place: a power cut or a renewal in progress leaves the old pair or the new one, never a certificate
// with the other's key. The file is 0600 in a folder that is 0700, in the daemon's state folder with the
// other secrets, and the key is never logged, never returned and never shown again: the page and the
// action show the subject, the names, the fingerprint and the date it expires, nothing else.
//
// The pair is used only while it is good (Load): it holds together (the key is the certificate's), the
// certificate is in force now and names the device (a DNS name or an address), and the clock is set. When
// it is not (expired, removed, unreadable, the clock not set yet) the web port answers as it did before
// there was one (feature/web): plain HTTP, with a log line and a state Home Assistant and the page show
// (State). So an expired certificate can never lock anyone out of the page. Switching it off (SetEnabled)
// keeps the pair and serves plain HTTP again.
//
// TLS itself is Go's: TLS 1.2 and up, its default suites, no options (feature/web).
package webtls

import (
	"bytes"
	"crypto"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// Dir is the folder the pair is kept in.
var Dir = filepath.Join(layout.StateDir, "web-tls")

const (
	pairFile = "pair.pem"
	// offFile exists while HTTPS is switched off with a pair kept (SetEnabled).
	offFile = "off"
)

// MaxChain and MaxKey are the most the certificate's and the key's text may be, with LF line endings: a
// leaf with its intermediates is a few KB, a key under 4 KB.
const (
	MaxChain = 32 << 10
	MaxKey   = 8 << 10
)

// mu keeps Save, Remove, SetEnabled and the reads to one at a time.
var mu sync.Mutex

// Refusal is why Check refuses what was given; RefusedError says it in English, for logs and tests, and
// the page and the action say each in the page's language (feature/setup).
type Refusal int

const (
	RefusedEmpty Refusal = iota + 1
	// RefusedTooLong: Detail is the most, in KB.
	RefusedTooLong
	// RefusedNoKey: no private key was given.
	RefusedNoKey
	// RefusedKeyInChain: a private key was in the certificate's box. Never repeated back.
	RefusedKeyInChain
	// RefusedNotPEM: not PEM, or something around the blocks.
	RefusedNotPEM
	// RefusedNotCertificate: a block that is not a certificate where one was wanted. Detail is its type.
	RefusedNotCertificate
	// RefusedUnparsable: Detail is why, as crypto/x509 says it.
	RefusedUnparsable
	// RefusedKeyUnreadable: the key is not one of the plain kinds (RSA, ECDSA, Ed25519). Detail is why.
	RefusedKeyUnreadable
	// RefusedKeyEncrypted: the key needs a passphrase, which the device has nowhere to be given.
	RefusedKeyEncrypted
	// RefusedMoreThanOneKey: more than one private key.
	RefusedMoreThanOneKey
	// RefusedMismatch: the key is not the certificate's.
	RefusedMismatch
	// RefusedClockNotSet: the device's clock is not set, so the dates cannot be checked.
	RefusedClockNotSet
	// RefusedExpired: Detail is the date.
	RefusedExpired
	// RefusedNotYetValid: Detail is the date.
	RefusedNotYetValid
	// RefusedIsCA: the first certificate is a certificate authority's, not the device's.
	RefusedIsCA
	// RefusedNoNames: the certificate names nothing (no DNS name or address), so no browser would accept
	// it for any address.
	RefusedNoNames
	// RefusedNotServer: its extended key usage leaves out serving (serverAuth).
	RefusedNotServer
	// RefusedTooManyCerts: the chain is longer than a chain is. Detail is the most.
	RefusedTooManyCerts
	// RefusedChainBroken: a certificate in the chain was not issued by the next one.
	RefusedChainBroken
)

// maxCerts is the most certificates the chain may hold: the device's and its intermediates.
const maxCerts = 5

// RefusedError is a pair Check refuses. Detail holds nothing of what was pasted but a block's type, a
// date or a limit.
type RefusedError struct {
	Why    Refusal
	Detail string
}

func (e *RefusedError) Error() string {
	switch e.Why {
	case RefusedEmpty:
		return "paste the certificate and its private key"
	case RefusedTooLong:
		return "that is longer than a certificate and key are (" + e.Detail + " KB at most)"
	case RefusedNoKey:
		return "the private key is missing"
	case RefusedKeyInChain:
		return "the certificate's box holds a private key: it goes in the key's box"
	case RefusedNotPEM:
		return "that is not PEM (-----BEGIN ...-----), or has something around the blocks"
	case RefusedNotCertificate:
		return "that is a " + e.Detail + ", not a certificate"
	case RefusedUnparsable:
		return "the certificate does not parse: " + e.Detail
	case RefusedKeyUnreadable:
		return "the private key can't be read (RSA, ECDSA or Ed25519, in PEM, is taken): " + e.Detail
	case RefusedKeyEncrypted:
		return "the private key is protected by a passphrase: save it without one"
	case RefusedMoreThanOneKey:
		return "there is more than one private key"
	case RefusedMismatch:
		return "the private key is not this certificate's"
	case RefusedClockNotSet:
		return "the device's clock isn't set yet, so the certificate's dates can't be checked: try again in a minute"
	case RefusedExpired:
		return "that certificate expired on " + e.Detail
	case RefusedNotYetValid:
		return "that certificate is not valid until " + e.Detail
	case RefusedIsCA:
		return "the first certificate is a certificate authority's: the device's own certificate comes first, then its intermediates"
	case RefusedNoNames:
		return "that certificate names no host (no DNS name or address), so nothing would accept it"
	case RefusedNotServer:
		return "that certificate is not for serving (its extended key usage leaves out server authentication)"
	case RefusedTooManyCerts:
		return "there are more certificates than a chain has (" + e.Detail + " at most)"
	case RefusedChainBroken:
		return "the certificates are not in order: each one is issued by the next, the device's own first"
	}
	return fmt.Sprintf("the certificate is refused (%d)", e.Why)
}

func refused(why Refusal, detail string) error { return &RefusedError{Why: why, Detail: detail} }

// Pair is a checked certificate chain and key.
type Pair struct {
	// Chain is the certificates in DER, the device's first.
	Chain [][]byte
	// Leaf is the device's own certificate.
	Leaf *x509.Certificate
	// KeyDER is the key as PKCS #8. Nothing here is ever shown or logged.
	KeyDER []byte
}

// Info is what is shown of a pair: nothing secret.
type Info struct {
	Subject string
	// Names are the DNS names and addresses the certificate is for.
	Names []string
	// SHA256 is the leaf's fingerprint, as openssl x509 -noout -fingerprint -sha256 prints it.
	SHA256   string
	NotAfter time.Time
}

func clockSet(now time.Time) bool { return now.Year() >= 2025 }

// Check is the pair in the two texts when the chain is the device's certificate first and then any
// intermediates, the key is the first certificate's, and the certificate is in force at now and names a
// host. What it refuses is a *RefusedError.
func Check(chainText, keyText string, now time.Time) (*Pair, error) {
	p, err := build(chainText, keyText)
	if err != nil {
		return nil, err
	}
	leaf := p.Leaf
	if !clockSet(now) {
		return nil, refused(RefusedClockNotSet, "")
	}
	if now.After(leaf.NotAfter) {
		return nil, refused(RefusedExpired, leaf.NotAfter.UTC().Format(time.DateOnly))
	}
	if now.Before(leaf.NotBefore) {
		return nil, refused(RefusedNotYetValid, leaf.NotBefore.UTC().Format(time.DateOnly))
	}
	return p, nil
}

// build is every check of Check but the dates: that the texts are a chain and a key, that the key is the
// certificate's, and that the certificate is one for serving.
func build(chainText, keyText string) (*Pair, error) {
	chainText = clean(chainText)
	keyText = clean(keyText)
	if chainText == "" && keyText == "" {
		return nil, refused(RefusedEmpty, "")
	}
	// A key in the certificate's box is told so before anything else, and never repeated.
	if strings.Contains(chainText, "PRIVATE KEY") {
		return nil, refused(RefusedKeyInChain, "")
	}
	if len(chainText) > MaxChain || len(keyText) > MaxKey {
		most := MaxChain
		if len(chainText) <= MaxChain {
			most = MaxKey
		}
		return nil, refused(RefusedTooLong, strconv.Itoa(most>>10))
	}
	if keyText == "" {
		return nil, refused(RefusedNoKey, "")
	}
	if chainText == "" {
		return nil, refused(RefusedNotPEM, "")
	}

	var chain [][]byte
	var certs []*x509.Certificate
	rest := []byte(chainText)
	for len(bytes.TrimSpace(rest)) > 0 {
		var b *pem.Block
		b, rest = pem.Decode(rest)
		if b == nil {
			return nil, refused(RefusedNotPEM, "")
		}
		if b.Type != "CERTIFICATE" {
			return nil, refused(RefusedNotCertificate, b.Type)
		}
		c, err := x509.ParseCertificate(b.Bytes)
		if err != nil {
			return nil, refused(RefusedUnparsable, err.Error())
		}
		if len(certs) == maxCerts {
			return nil, refused(RefusedTooManyCerts, strconv.Itoa(maxCerts))
		}
		chain = append(chain, b.Bytes)
		certs = append(certs, c)
	}
	if len(certs) == 0 {
		return nil, refused(RefusedNotPEM, "")
	}
	for i := 0; i+1 < len(certs); i++ {
		if certs[i].CheckSignatureFrom(certs[i+1]) != nil {
			return nil, refused(RefusedChainBroken, "")
		}
	}

	der, key, err := parseKey(keyText)
	if err != nil {
		return nil, err
	}
	leaf := certs[0]
	pub, ok := key.(interface{ Public() crypto.PublicKey })
	if !ok {
		return nil, refused(RefusedKeyUnreadable, "not a signing key")
	}
	same, ok := pub.Public().(interface{ Equal(crypto.PublicKey) bool })
	if !ok || !same.Equal(leaf.PublicKey) {
		return nil, refused(RefusedMismatch, "")
	}

	if leaf.IsCA {
		return nil, refused(RefusedIsCA, "")
	}
	if len(leaf.DNSNames) == 0 && len(leaf.IPAddresses) == 0 {
		return nil, refused(RefusedNoNames, "")
	}
	if len(leaf.ExtKeyUsage) > 0 && !servesTLS(leaf) {
		return nil, refused(RefusedNotServer, "")
	}
	return &Pair{Chain: chain, Leaf: leaf, KeyDER: der}, nil
}

func servesTLS(c *x509.Certificate) bool {
	for _, u := range c.ExtKeyUsage {
		if u == x509.ExtKeyUsageServerAuth || u == x509.ExtKeyUsageAny {
			return true
		}
	}
	return false
}

// clean is a text as the page's textarea counts it: LF line endings, no space around it.
func clean(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }

// parseKey reads one private key in PEM and returns it as PKCS #8.
func parseKey(text string) ([]byte, crypto.PrivateKey, error) {
	if strings.Contains(text, "ENCRYPTED") || strings.Contains(text, "Proc-Type:") {
		return nil, nil, refused(RefusedKeyEncrypted, "")
	}
	var found *pem.Block
	rest := []byte(text)
	for len(bytes.TrimSpace(rest)) > 0 {
		var b *pem.Block
		b, rest = pem.Decode(rest)
		if b == nil {
			return nil, nil, refused(RefusedNotPEM, "")
		}
		if !strings.HasSuffix(b.Type, "PRIVATE KEY") {
			return nil, nil, refused(RefusedKeyUnreadable, "that is a "+b.Type+", not a private key")
		}
		if found != nil {
			return nil, nil, refused(RefusedMoreThanOneKey, "")
		}
		found = b
	}
	if found == nil {
		return nil, nil, refused(RefusedNoKey, "")
	}
	var key crypto.PrivateKey
	var err error
	switch found.Type {
	case "PRIVATE KEY":
		key, err = x509.ParsePKCS8PrivateKey(found.Bytes)
	case "RSA PRIVATE KEY":
		key, err = x509.ParsePKCS1PrivateKey(found.Bytes)
	case "EC PRIVATE KEY":
		key, err = x509.ParseECPrivateKey(found.Bytes)
	default:
		return nil, nil, refused(RefusedKeyUnreadable, "the type "+found.Type)
	}
	if err != nil {
		// crypto/x509's own words name the kind of fault, never the key's bytes.
		return nil, nil, refused(RefusedKeyUnreadable, err.Error())
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, refused(RefusedKeyUnreadable, err.Error())
	}
	return der, key, nil
}

// encode is the pair as its file: the key, then the chain, as parsed, so nothing that was pasted around
// them is kept.
func encode(p *Pair) []byte {
	out := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: p.KeyDER})
	for _, c := range p.Chain {
		out = append(out, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c})...)
	}
	return out
}

// Save checks a pair and keeps it in place of any before it, switched on: the whole file is written
// beside its place and renamed over it. Nothing is written for a pair that is refused, so a failed
// renewal leaves the pair in use as it was. changed is false when this very pair is saved already and on.
func Save(chainText, keyText string, now time.Time) (info Info, changed bool, err error) {
	p, err := Check(chainText, keyText, now)
	if err != nil {
		return Info{}, false, err
	}
	b := encode(p)
	mu.Lock()
	defer mu.Unlock()
	was, rerr := os.ReadFile(filepath.Join(Dir, pairFile))
	if rerr == nil && bytes.Equal(was, b) && enabledLocked() {
		return describe(p.Leaf), false, nil
	}
	if err := os.MkdirAll(Dir, 0o700); err != nil {
		return Info{}, false, err
	}
	_ = os.Chmod(Dir, 0o700)
	f, err := os.CreateTemp(Dir, pairFile+"-*.tmp") // 0600
	if err != nil {
		return Info{}, false, err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Chmod(0o600)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(Dir, pairFile))
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return Info{}, false, err
	}
	forget()
	// A pair set is a pair wanted: switched on, whatever it was before. The pair is saved either way; where
	// the switch cannot be turned on HTTPS stays off, and the log says why.
	if err := os.Remove(filepath.Join(Dir, offFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("setup page over HTTPS: the certificate is saved but HTTPS could not be switched on", "err", err)
	}
	syncDir(Dir)
	return describe(p.Leaf), true, nil
}

// Remove forgets the pair, and the switch with it. None saved is not a fault: changed is false.
func Remove() (changed bool, err error) {
	mu.Lock()
	defer mu.Unlock()
	_ = os.Remove(filepath.Join(Dir, offFile))
	forget()
	switch err := os.Remove(filepath.Join(Dir, pairFile)); {
	case err == nil:
		syncDir(Dir)
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	default:
		return false, err
	}
}

// SweepTemp removes what a save cut short left: a pair being written. Called at the start.
func SweepTemp() {
	mu.Lock()
	defer mu.Unlock()
	left, _ := filepath.Glob(filepath.Join(Dir, pairFile+"-*.tmp"))
	for _, p := range left {
		_ = os.Remove(p)
	}
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}

// Enabled is whether HTTPS is switched on: on, unless switched off with the pair kept. It says nothing of
// whether there is a pair or whether it is good (State).
func Enabled() bool {
	mu.Lock()
	defer mu.Unlock()
	return enabledLocked()
}

func enabledLocked() bool {
	_, err := os.Stat(filepath.Join(Dir, offFile))
	return err != nil
}

// SetEnabled switches HTTPS on or off with the pair kept, for Home Assistant's switch: off always works,
// pair or none, and the device answers plain HTTP again at once.
func SetEnabled(on bool) error {
	mu.Lock()
	defer mu.Unlock()
	path := filepath.Join(Dir, offFile)
	if on {
		err := os.Remove(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := os.MkdirAll(Dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, nil, 0o600)
}

// State is where HTTPS stands.
type State int

const (
	// StateNone: no pair saved. HTTP, as ever.
	StateNone State = iota
	// StateOn: a good pair, switched on. The page is served over TLS and plain HTTP redirects.
	StateOn
	// StateOff: a pair is saved and switched off.
	StateOff
	// StateExpired: the saved certificate has expired. Plain HTTP until a renewed one is saved.
	StateExpired
	// StateNotYetValid: the certificate's dates have not begun.
	StateNotYetValid
	// StateClockNotSet: the clock is not set, so the dates can't be checked yet. Plain HTTP meanwhile.
	StateClockNotSet
	// StateUnusable: the saved file can't be used (unreadable, key and certificate no longer match).
	StateUnusable
)

// Status is State with what goes with it.
type Status struct {
	State State
	// Info is set for every state but None and Unusable.
	Info Info
	// Err is why for Unusable.
	Err string
}

// cached is the pair parsed from the file as it stood: the file's identity (modification time, size and
// inode, which a renaming Save changes), and what came of reading it. The checks of a few KB of PEM, the
// chain's signatures and the key's parse are not repeated for every TLS handshake and every request for a
// setup path: only a change of the file, or a Save or Remove, has them made again.
var cached struct {
	valid bool
	id    fileID
	pair  *Pair
	key   crypto.PrivateKey
	err   string
}

// parses counts the times the file was parsed, for the tests.
var parses int

type fileID struct {
	mod  int64
	size int64
	ino  uint64
}

func identify(fi os.FileInfo) fileID {
	id := fileID{mod: fi.ModTime().UnixNano(), size: fi.Size()}
	if sys, ok := fi.Sys().(*syscall.Stat_t); ok {
		id.ino = uint64(sys.Ino)
	}
	return id
}

// forget drops what was parsed, for a Save or Remove to be seen at once.
func forget() { cached.valid = false }

// Load is the pair in use now: the certificate for TLS and the state. The certificate is non-nil only
// for StateOn. The file is looked at (one stat) for each call and parsed only when it has changed; the
// dates and the switch are checked against now each time, so a renewal or an expiry is seen by the next
// request or handshake with nothing to restart.
func Load(now time.Time) (*tls.Certificate, Status) {
	mu.Lock()
	defer mu.Unlock()
	path := filepath.Join(Dir, pairFile)
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		forget()
		return nil, Status{State: StateNone}
	}
	if err != nil {
		forget()
		return nil, Status{State: StateUnusable, Err: err.Error()}
	}
	if id := identify(fi); !cached.valid || cached.id != id {
		parse(path, id)
	}
	if cached.err != "" {
		return nil, Status{State: StateUnusable, Err: cached.err}
	}
	p := cached.pair
	st := Status{Info: describe(p.Leaf)}
	switch {
	case !enabledLocked():
		st.State = StateOff
	case !clockSet(now):
		st.State = StateClockNotSet
	case now.After(p.Leaf.NotAfter):
		st.State = StateExpired
	case now.Before(p.Leaf.NotBefore):
		st.State = StateNotYetValid
	default:
		st.State = StateOn
	}
	if st.State != StateOn {
		return nil, st
	}
	return &tls.Certificate{Certificate: p.Chain, Leaf: p.Leaf, PrivateKey: cached.key}, st
}

// parse reads the file and checks it from the beginning, as it was saved: a file edited or damaged on
// the flash is not served. The result, good or not, is kept for the file as identified.
func parse(path string, id fileID) {
	parses++
	cached.valid, cached.id, cached.pair, cached.key, cached.err = true, id, nil, nil, ""
	b, err := os.ReadFile(path)
	if err != nil {
		cached.err = err.Error()
		return
	}
	var keyText, chainText strings.Builder
	rest := b
	for len(bytes.TrimSpace(rest)) > 0 {
		var blk *pem.Block
		blk, rest = pem.Decode(rest)
		if blk == nil {
			cached.err = "the saved pair is not PEM"
			return
		}
		text := pem.EncodeToMemory(blk)
		if strings.HasSuffix(blk.Type, "PRIVATE KEY") {
			keyText.Write(text)
		} else {
			chainText.Write(text)
		}
	}
	p, err := build(chainText.String(), keyText.String())
	if err != nil {
		cached.err = err.Error()
		return
	}
	key, err := x509.ParsePKCS8PrivateKey(p.KeyDER)
	if err != nil {
		cached.err = "the saved key can't be read"
		return
	}
	cached.pair, cached.key = p, key
}

// describe is a certificate as shown.
func describe(c *x509.Certificate) Info {
	sum := sha256.Sum256(c.Raw)
	hex := make([]string, len(sum))
	for i, b := range sum {
		hex[i] = fmt.Sprintf("%02X", b)
	}
	names := append([]string(nil), c.DNSNames...)
	for _, ip := range c.IPAddresses {
		names = append(names, ip.String())
	}
	return Info{Subject: c.Subject.String(), Names: names, SHA256: strings.Join(hex, ":"), NotAfter: c.NotAfter}
}
