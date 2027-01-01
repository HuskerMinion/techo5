package nowtext

import (
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/tzrule"
)

func TestZone(t *testing.T) {
	local := func(rule string) *time.Location {
		l, err := time.LoadLocationFromTZData("Local", tzrule.TZif(rule))
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no zone database:", err)
	}
	at := time.Date(2026, 12, 19, 0, 42, 0, 0, time.UTC)
	for _, c := range []struct {
		loc  *time.Location
		want string
	}{
		{local("EST5EDT,M3.2.0,M11.1.0"), "UTC-05:00 (EST)"},
		{local("<+0530>-5:30"), "UTC+05:30"},
		{local("NST3:30NDT,M3.2.0,M11.1.0"), "UTC-03:30 (NST)"},
		{time.UTC, "UTC+00:00 (UTC)"},
		{ny, "UTC-05:00 (EST, America/New_York)"},
	} {
		if got := Zone(at.In(c.loc)); got != c.want {
			t.Errorf("Zone in %v = %q, want %q", c.loc, got, c.want)
		}
	}
	if got := Stamp(at.In(local("EST5EDT,M3.2.0,M11.1.0"))); got != "Friday 2026-12-18 19:42 UTC-05:00 (EST)" {
		t.Errorf("Stamp = %q", got)
	}
}
