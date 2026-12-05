package fonts

import "testing"

func TestHebrewVisualOrder(t *testing.T) {
	tests := []struct{ logical, visual string }{
		{"Hello, Master Bedroom!", "Hello, Master Bedroom!"},
		{"שלום עולם", "םלוע םולש"},
		{"האורות בMaster Bedroom כובו", "ובוכ Master Bedroomב תורואה"},
		{"טמפרטורה 23.5°", "23.5° הרוטרפמט"},
		{"23 מעלות", "תולעמ 23"},
		{"שלום (בית)", "(תיב) םולש"},
		{"שָׁלוֹם", "םוֹלשָׁ"},
	}
	for _, tt := range tests {
		if got := hebrewVisualOrder(tt.logical); got != tt.visual {
			t.Errorf("visual order of %q = %q, want %q", tt.logical, got, tt.visual)
		}
	}
}

func TestCanSpace(t *testing.T) {
	for _, ok := range []string{"", "Sunny skies", "Café 72°", "Привет"} {
		if !CanSpace(ok) {
			t.Errorf("CanSpace(%q) = false, want true", ok)
		}
	}
	for _, no := range []string{
		"שלום עולם",
		"مرحبا بالعالم",
		"Room שלום",
		"नमस्ते",
		"👍🏽",
		"👨‍👩‍👧",
		"🇺🇸",
		"1️⃣",
	} {
		if CanSpace(no) {
			t.Errorf("CanSpace(%q) = true, want false", no)
		}
	}
}
