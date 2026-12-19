// Package tzrule makes a time.Location from a POSIX TZ rule, the form Home Assistant gives its devices
// their time zone in. The daemon applies it to the device's clock with it, and an add-on can read the
// device's zone the same way (addonapi.Device.Location).
package tzrule

import (
	"bytes"
	"encoding/binary"
	"errors"
	"regexp"
	"time"
)

// Home Assistant answers GetTimeRequest with a POSIX TZ rule, the form ESPHome devices take — for
// example "MST7MDT,M3.2.0,M11.1.0" — rather than a zone name. A zoneinfo file can carry such a rule
// as its footer (TZif version 2 and later), where Go and musl both apply it to every time after the
// file's last transition. TZif builds that file: one transition, far in the past, and the rule.

// posixRule is the character set of a POSIX TZ string, bounded so nothing odd is written anywhere.
var posixRule = regexp.MustCompile(`^[A-Za-z<>+\-0-9,.:/]{3,64}$`)

// TZif is a zoneinfo file whose only content is rule.
func TZif(rule string) []byte {
	return tzif(rule, "UTC")
}

func tzif(rule, placeholder string) []byte {
	var b bytes.Buffer
	be := func(v any) { _ = binary.Write(&b, binary.BigEndian, v) }
	header := func(timecnt uint32) {
		b.WriteString("TZif2")
		b.Write(make([]byte, 15))
		// isutcnt, isstdcnt, leapcnt, timecnt, typecnt, charcnt
		for _, n := range []uint32{0, 0, 0, timecnt, 1, uint32(len(placeholder) + 1)} {
			be(n)
		}
	}
	types := func() {
		be(int32(0)) // offset of the placeholder type, used only before the transition
		b.WriteByte(0)
		b.WriteByte(0)
		b.WriteString(placeholder)
		b.WriteByte(0)
	}
	// Version 1 block: no transitions, 32-bit times; readers of version 2 skip it.
	header(0)
	types()
	// Version 2 block: one transition in 1901, so every later time is past the last one and the rule
	// decides it. With no transitions at all, Go would use the placeholder type instead of the rule.
	header(1)
	be(int64(-1 << 31))
	b.WriteByte(0)
	types()
	b.WriteString("\n" + rule + "\n")
	return b.Bytes()
}

// Load is rule as a location, and an error when rule is not one Go can apply: Go ignores a footer
// it cannot parse and would silently leave the placeholder in force.
func Load(rule string) (*time.Location, error) {
	if !posixRule.MatchString(rule) {
		return nil, errors.New("not a POSIX TZ rule")
	}
	// Validate against a sentinel abbreviation that posixRule excludes, so a rule
	// whose own abbreviation is "UTC" is accepted while an unparsed "UTC..." rule fails.
	const sentinel = "???"
	probe, err := time.LoadLocationFromTZData(rule, tzif(rule, sentinel))
	if err != nil {
		return nil, err
	}
	// The abbreviations in force in January and July must come from the rule, not the placeholder.
	for _, month := range []time.Month{time.January, time.July} {
		name, _ := time.Date(time.Now().Year(), month, 15, 12, 0, 0, 0, probe).Zone()
		if name == sentinel {
			return nil, errors.New("rule not understood")
		}
	}
	return time.LoadLocationFromTZData(rule, TZif(rule))
}

// Is says whether s has the shape of a POSIX TZ rule (it may still be one Load cannot apply).
func Is(s string) bool { return posixRule.MatchString(s) }
