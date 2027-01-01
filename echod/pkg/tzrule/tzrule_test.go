package tzrule

import (
	"testing"
	"time"
)

func TestLoadValidatesWithSentinel(t *testing.T) {
	invalid := []string{
		"UTCgarbage",
		"UTC0DST,M99.9.9",
	}
	for _, rule := range invalid {
		if loc, err := Load(rule); err == nil {
			t.Errorf("Load(%q) = %v, want error", rule, loc)
		}
	}

	valid := []struct {
		rule      string
		jan, july string
	}{
		{"UTC0", "UTC", "UTC"},
		{"<UTC>0", "UTC", "UTC"},
		{"GMT0UTC,M3.5.0/1,M10.5.0", "GMT", "UTC"},
		{"MST7MDT,M3.2.0,M11.1.0", "MST", "MDT"},
	}
	for _, tc := range valid {
		loc, err := Load(tc.rule)
		if err != nil {
			t.Errorf("Load(%q) unexpected error: %v", tc.rule, err)
			continue
		}
		jan, _ := time.Date(2026, time.January, 15, 12, 0, 0, 0, loc).Zone()
		july, _ := time.Date(2026, time.July, 15, 12, 0, 0, 0, loc).Zone()
		if jan != tc.jan || july != tc.july {
			t.Errorf("Load(%q) zones = (%q, %q), want (%q, %q)", tc.rule, jan, july, tc.jan, tc.july)
		}
	}
}
