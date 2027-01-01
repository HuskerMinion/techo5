// Package wifiqr parses standard Wi-Fi share QR code strings such as
// "WIFI:T:WPA;S:<ssid>;P:<passphrase>;H:true;;".
package wifiqr

import (
	"errors"
	"strings"
)

// Authentication types reported in Network.Type.
const (
	TypeOpen = "nopass"
	TypeWPA  = "WPA"
)

var (
	// ErrNotWifi is a QR string that does not begin with "WIFI:".
	ErrNotWifi = errors.New("not a Wi-Fi QR code")
	// ErrInvalid is a malformed Wi-Fi QR string or an unsupported authentication value.
	ErrInvalid = errors.New("invalid Wi-Fi QR code")
	// ErrMissingSSID is a Wi-Fi QR string with no network name (S:).
	ErrMissingSSID = errors.New("Wi-Fi QR code has no network name")
	// ErrWPA3 is what a join of a code marked WPA3 (SAE) answers when it fails: the device joins WPA2
	// only, so the network may be WPA3-only. Parse never returns it.
	ErrWPA3 = errors.New("WPA3-only networks are not supported")
	// ErrWEP is a WEP network, which this device does not support.
	ErrWEP = errors.New("WEP networks are not supported")
	// ErrEnterprise is an 802.1X / EAP network, which this device does not join from a QR code yet.
	ErrEnterprise = errors.New("enterprise networks are not supported")
)

// Network is what a Wi-Fi share QR code carries.
type Network struct {
	SSID       string
	Passphrase string
	Type       string // TypeOpen or TypeWPA
	Hidden     bool
	// WPA3 is a code marked WPA3 (T:SAE). Android marks a network it reached by WPA3 so even when the
	// router takes WPA2 beside it, as most WPA3 home routers do, so it is joined as WPA2; a failed
	// join of one may be a WPA3-only network (ErrWPA3).
	WPA3 bool
}

// Parse reads a standard Wi-Fi share QR string. Fields may appear in any order and values unescape
// backslash-escaped \, ;, ,, : and " to match the device's own portal QR builder.
func Parse(raw string) (Network, error) {
	if !strings.HasPrefix(raw, "WIFI:") {
		return Network{}, ErrNotWifi
	}
	rest := raw[len("WIFI:"):]
	if rest == "" {
		return Network{}, ErrInvalid
	}

	var (
		ssid, pass, rawType, eap string
		hasType, hasEAP, hidden  bool
		fields                   int
	)

	for i := 0; i < len(rest); {
		if rest[i] == ';' {
			// The empty field at the end of ";;" closes the string; anything after it is garbage.
			if i+1 != len(rest) {
				return Network{}, ErrInvalid
			}
			break
		}
		colon := strings.IndexByte(rest[i:], ':')
		if colon <= 0 {
			return Network{}, ErrInvalid
		}
		key := rest[i : i+colon]
		if strings.IndexByte(key, ';') >= 0 {
			return Network{}, ErrInvalid
		}
		i += colon + 1

		val, next, err := readValue(rest, i)
		if err != nil {
			return Network{}, err
		}
		i = next
		fields++

		switch key {
		case "S":
			ssid = val
		case "P":
			pass = val
		case "T":
			rawType, hasType = val, true
		case "H":
			switch strings.ToLower(val) {
			case "true":
				hidden = true
			case "", "false":
				hidden = false
			default:
				return Network{}, ErrInvalid
			}
		case "E":
			eap, hasEAP = val, true
		}
	}

	if fields == 0 {
		return Network{}, ErrInvalid
	}

	auth := strings.ToUpper(rawType)
	if (hasEAP && eap != "") || strings.Contains(auth, "EAP") || strings.Contains(auth, "802.1X") {
		return Network{}, ErrEnterprise
	}
	if auth == "WEP" {
		return Network{}, ErrWEP
	}

	var typ string
	var wpa3 bool
	switch {
	case !hasType || auth == "" || auth == "NOPASS":
		typ = TypeOpen
		pass = "" // open networks join without a passphrase
	case auth == "WPA" || auth == "WPA2" || auth == "WPA/WPA2":
		typ = TypeWPA
	case auth == "SAE" || auth == "WPA3" || strings.Contains(auth, "SAE"):
		typ, wpa3 = TypeWPA, true
	default:
		return Network{}, ErrInvalid
	}

	if ssid == "" {
		return Network{}, ErrMissingSSID
	}
	if typ == TypeWPA && pass == "" {
		return Network{}, ErrInvalid
	}

	return Network{
		SSID:       ssid,
		Passphrase: pass,
		Type:       typ,
		Hidden:     hidden,
		WPA3:       wpa3,
	}, nil
}

// readValue reads one field value starting at start until an unescaped ';' or the end of s.
// Backslash escapes for \, ;, ,, : and " are decoded in the same pass so a value ending in an
// escaped backslash ("\\;") does not swallow the field separator.
//
// Quotes around the whole value are left out: the format puts them around a name or passphrase that
// could be read as hex ("ABCD1234"). A quote that belongs to the value is escaped, and stays.
func readValue(s string, start int) (string, int, error) {
	var b strings.Builder
	endQuote := false // the last byte read is a quote that is not escaped
	value := func() string {
		v := b.String()
		if endQuote && len(v) > 1 && s[start] == '"' {
			return v[1 : len(v)-1]
		}
		return v
	}
	for i := start; i < len(s); i++ {
		c := s[i]
		if c == ';' {
			return value(), i + 1, nil
		}
		endQuote = c == '"'
		if c == '\\' {
			if i+1 >= len(s) {
				return "", i, ErrInvalid
			}
			i++
			switch s[i] {
			case '\\', ';', ',', ':', '"':
				b.WriteByte(s[i])
			default:
				// Any other backslash sequence is kept literally rather than silently dropped.
				b.WriteByte('\\')
				b.WriteByte(s[i])
			}
			continue
		}
		b.WriteByte(c)
	}
	return value(), len(s), nil
}
