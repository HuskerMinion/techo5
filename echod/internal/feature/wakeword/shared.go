package wakeword

import (
	"regexp"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// trialSuffix is the version a trial build of a word carries at the end of its ID or name: "Hey Alfred
// v8test", "hey_alfred_v7test", "okay_nabu_v2".
var trialSuffix = regexp.MustCompile(`(?i)[\s_-]+v[0-9]+[a-z]*$`)

// SharedName is a wake word as the devices in a house compare it (feature/nearest's claims, and voice
// matching another device's confirmed wake to its own, #832): its ID without a trial version on the end,
// so a house trying a new version of its word on one device still has one word to share. Compared by ID, a
// kitchen on "Hey Alfred v8test" and the rest on v7test each took the word for theirs alone, and two or
// more of them answered (seen 2026-12-06). Add-on wake words (addon_<addon>:<local>) are kept intact so
// nearest-device arbitration always matches them by exact id. A word of the unit's own Amazon engine
// (vendor_alexa) is the same spoken word as ours ("alexa"), so it is shared as that: compared by ID, a
// Dot on Amazon's engine and one on our Alexa each took "Alexa" for theirs alone and both answered (seen
// 2026-12-13). Nothing else changes: an ID with no version on the end is the same as it was, so a device
// on an older release still matches it.
func SharedName(id string) string {
	if strings.HasPrefix(id, wake.AddonPrefix) {
		return id
	}
	id = strings.TrimPrefix(id, wake.VendorPrefix)
	return trialSuffix.ReplaceAllString(id, "")
}
