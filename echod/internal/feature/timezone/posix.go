package timezone

import (
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/tzrule"
)

// Home Assistant answers GetTimeRequest with a POSIX TZ rule rather than a zone name; pkg/tzrule makes
// a zoneinfo file and a location of it.

// tzif is a zoneinfo file whose only content is rule.
func tzif(rule string) []byte { return tzrule.TZif(rule) }

// loadRule is rule as a location, and an error when rule is not one Go can apply.
func loadRule(rule string) (*time.Location, error) { return tzrule.Load(rule) }
