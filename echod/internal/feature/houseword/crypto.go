package houseword

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

// The handover's cryptography, all of it from the standard library.
//
// Each side makes a fresh X25519 key for this one handover and throws it away after. The house's device
// commits to its key before it sees the new device's, and shows it only after: neither side can pick
// its key to steer the code, so a device in the middle, running an exchange of its own with each side,
// ends up with two codes that match one time in a million. Both devices show the code, and the person
// adding the device is the check: the same code on both, and the key the two of them worked out is
// theirs and nobody else's.
//
// Everything is bound to the transcript: both names, both keys and both nonces. The code, the key the
// word is sealed with and the key the answers are signed with are drawn from the shared secret with
// HKDF, salted by the transcript, and the word is sealed (AES-256-GCM) with the transcript as its
// associated data.

const (
	// version names the protocol in everything hashed, so nothing from another use of the same
	// primitives can be passed off as part of this one.
	version = "techo5-houseword v1"

	// nonceSize is each side's nonce, and keySize an X25519 public key.
	nonceSize = 16
	keySize   = 32
)

var errExchange = errors.New("houseword: the exchange did not check out")

// field writes one field of a hash, length first, so no two lists of fields hash the same.
func field(h interface{ Write([]byte) (int, error) }, b []byte) {
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(b)))
	h.Write(n[:])
	h.Write(b)
}

// commitment is what the house's device sends first in place of its key and nonce, and shows them
// against later.
func commitment(pub, nonce []byte) []byte {
	h := sha256.New()
	field(h, []byte(version+" commit"))
	field(h, pub)
	field(h, nonce)
	return h.Sum(nil)
}

// transcript is the whole exchange: the house's device and the new one by name (compared without
// regard to case, as the devices find each other), and each one's key and nonce.
func transcript(house, device string, housePub, houseNonce, devicePub, deviceNonce []byte) []byte {
	h := sha256.New()
	field(h, []byte(version))
	field(h, []byte(strings.ToLower(house)))
	field(h, []byte(strings.ToLower(device)))
	field(h, housePub)
	field(h, houseNonce)
	field(h, devicePub)
	field(h, deviceNonce)
	return h.Sum(nil)
}

// secrets are what the exchange gives both sides: the code they show, the key the word is sealed with,
// and the key the new device's answers are signed with.
type secrets struct {
	code          string
	seal, confirm []byte
}

// derive draws the secrets from the shared X25519 secret and the transcript.
func derive(shared, t []byte) (secrets, error) {
	okm, err := hkdf.Key(sha256.New, shared, t, version+" keys", 8+32+32)
	if err != nil {
		return secrets{}, err
	}
	// Six digits from 64 bits: what is left over from the modulo leans on no code enough to matter.
	n := binary.BigEndian.Uint64(okm[:8]) % 1_000_000
	return secrets{code: fmt.Sprintf("%06d", n), seal: okm[8:40], confirm: okm[40:72]}, nil
}

// exchange is one side's half: its key made, the other's taken, and the secrets drawn.
func exchange(own *ecdh.PrivateKey, theirs []byte, t []byte) (secrets, error) {
	pub, err := ecdh.X25519().NewPublicKey(theirs)
	if err != nil {
		return secrets{}, errExchange
	}
	// An all-zero result, from a key of low order, is refused here: nobody else could know it, but
	// everybody could.
	shared, err := own.ECDH(pub)
	if err != nil {
		return secrets{}, errExchange
	}
	return derive(shared, t)
}

// newKey is a fresh key and nonce, for one handover.
func newKey() (*ecdh.PrivateKey, []byte, error) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	n := make([]byte, nonceSize)
	if _, err := rand.Read(n); err != nil {
		return nil, nil, err
	}
	return k, n, nil
}

// seal encrypts the word for the new device: the GCM nonce, then the ciphertext and its tag.
func seal(key, t []byte, word string) ([]byte, error) {
	g, err := gcm(key)
	if err != nil {
		return nil, err
	}
	n := make([]byte, g.NonceSize())
	if _, err := rand.Read(n); err != nil {
		return nil, err
	}
	return g.Seal(n, n, []byte(word), t), nil
}

// open is seal undone, and fails for anything changed on the way or sealed for another exchange.
func open(key, t, sealed []byte) (string, error) {
	g, err := gcm(key)
	if err != nil {
		return "", err
	}
	if len(sealed) < g.NonceSize()+g.Overhead() {
		return "", errExchange
	}
	plain, err := g.Open(nil, sealed[:g.NonceSize()], sealed[g.NonceSize():], t)
	if err != nil {
		return "", errExchange
	}
	return string(plain), nil
}

func gcm(key []byte) (cipher.AEAD, error) {
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

// What the new device's answers are signed as: allowed by whoever is at it, and the word kept.
const (
	saysAllowed = "allowed"
	saysKept    = "kept"
)

// answer is the new device's signature on what it says, for this exchange.
func answer(key, t []byte, says string) []byte {
	m := hmac.New(sha256.New, key)
	field(m, []byte(version+" "+says))
	field(m, t)
	return m.Sum(nil)
}

// pretty is a code as it is shown, in two threes: easier to read off one screen and find on another.
func pretty(code string) string {
	if len(code) != 6 {
		return code
	}
	return code[:3] + " " + code[3:]
}
