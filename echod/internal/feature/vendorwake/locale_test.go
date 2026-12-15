package vendorwake

import (
	"slices"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/sandbox"
)

func TestLocaleFor(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "en-US"},
		{"   ", "en-US"},
		{"en", "en-US"},
		{"EN", "en-US"},
		{"fr", "fr-FR"},
		{"de", "de-DE"},
		{"es", "es-ES"},
		{"it", "it-IT"},
		{"ja", "ja-JP"},
		{"nl", "nl-NL"},
		{"pl", "pl-PL"},
		{"pt", "pt-BR"},
		{"ro", "ro-RO"},
		{"ru", "ru-RU"},
		{"tr", "tr-TR"},
		{"ca", "ca-ES"},
		{"ca-valencia", "ca-ES"},
		{"gl", "gl-ES"},
		{"hi", "hi-IN"},
		{"ar", "ar-SA"},

		// Explicit region subtags are preserved and normalized to xx-YY.
		{"en-GB", "en-GB"},
		{"en-gb", "en-GB"},
		{"EN_au", "en-AU"},
		{"en-CA", "en-CA"},
		{"fr-CA", "fr-CA"},
		{"fr_fr", "fr-FR"},
		{"es-MX", "es-MX"},
		{"es-US", "es-US"},
		{"pt-PT", "pt-PT"},
		{"de-AT", "de-AT"},
		{"sv-SE", "sv-SE"},
		{"es-Latn-MX", "es-MX"},
		{"es-419", "es-ES"},

		// Unknown bare languages and malformed or unsafe values fall back to en-US.
		{"xx", "en-US"},
		{"e", "en-US"},
		{"english", "en-US"},
		{"en-", "en-US"},
		{"en--US", "en-US"},
		{"../fr-FR", "en-US"},
		{"en/GB", "en-US"},
		{"fr-FR/../../etc", "en-US"},
		{"12-34", "en-US"},
		{"fr-123456789", "en-US"},
	}

	for _, tc := range cases {
		got := LocaleFor(tc.in)
		if got != tc.want {
			t.Errorf("LocaleFor(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if _, err := sandbox.DefaultManifest(got); err != nil {
			t.Errorf("LocaleFor(%q) = %q rejected by DefaultManifest: %v", tc.in, got, err)
		}
	}
}

func TestCandidateLocales(t *testing.T) {
	cases := []struct {
		lang   string
		region string
		want   []string
	}{
		{"", "", []string{"en-US"}},
		{"en", "", []string{"en-US"}},
		{"en", "US", []string{"en-US"}},
		{"en", "GB", []string{"en-US"}}, // a country alone never moves English off en-US
		{"en", "au", []string{"en-US"}},
		{"en", "DE", []string{"en-US"}},
		{"", "GB", []string{"en-US"}},
		{"", "DE", []string{"en-US"}},
		{"en-AU", "GB", []string{"en-AU", "en-US"}}, // an explicit region still counts
		{"es", "", []string{"es-ES", "es-US", "es-MX"}},
		{"es", "MX", []string{"es-MX", "es-ES", "es-US"}},
		{"es", "US", []string{"es-US", "es-ES", "es-MX"}},
		{"es", "DE", []string{"es-ES", "es-US", "es-MX"}},
		{"es-MX", "US", []string{"es-MX", "es-US", "es-ES"}},
		{"fr", "", []string{"fr-FR", "fr-CA"}},
		{"fr", "CA", []string{"fr-CA", "fr-FR"}},
		{"pt", "", []string{"pt-BR", "pt-PT"}},
		{"pt", "PT", []string{"pt-PT", "pt-BR"}},
		{"de", "", []string{"de-DE", "de-AT", "de-CH"}},
		{"de", "AT", []string{"de-AT", "de-DE", "de-CH"}},
		{"sv-SE", "", []string{"sv-SE"}},
		{"xx", "MX", []string{"en-US"}},
		{"../es-MX", "MX", []string{"en-US"}},
	}

	for _, tc := range cases {
		got := CandidateLocales(tc.lang, tc.region)
		if !slices.Equal(got, tc.want) {
			t.Errorf("CandidateLocales(%q, %q) = %v, want %v", tc.lang, tc.region, got, tc.want)
		}
		for _, loc := range got {
			if _, err := sandbox.DefaultManifest(loc); err != nil {
				t.Errorf("CandidateLocales(%q, %q) returned %q rejected by DefaultManifest: %v", tc.lang, tc.region, loc, err)
			}
		}
	}
}

func TestSelectLocaleFromUnitAvailable(t *testing.T) {
	// Echo 2nd gen (radar) Fire OS carries en-AU, en-CA, en-GB, en-US, es-MX, es-US (no es-ES).
	echo2 := []string{"en-AU", "en-CA", "en-GB", "en-US", "es-MX", "es-US"}
	// Dot 2/3/4/5 Fire OS carries en-US only.
	dotOnly := []string{"en-US"}
	// Echo Input (cupcake) carries many locales.
	input := []string{"ar-SA", "de-DE", "en-AU", "en-CA", "en-GB", "en-IN", "en-US", "es-ES", "es-MX", "es-US", "fr-CA", "fr-FR", "hi-IN", "it-IT", "ja-JP", "pt-BR"}

	cases := []struct {
		name   string
		lang   string
		region string
		avail  []string
		want   string
	}{
		{"echo2 bare es falls back to es-US", "es", "", echo2, "es-US"},
		{"echo2 es-ES falls back to es-US", "es-ES", "", echo2, "es-US"},
		{"echo2 bare es with MX config picks es-MX", "es", "MX", echo2, "es-MX"},
		{"echo2 bare es with US config picks es-US", "es", "US", echo2, "es-US"},
		{"echo2 explicit es-MX wins over US config", "es-MX", "US", echo2, "es-MX"},
		{"echo2 bare en with GB config stays en-US", "en", "GB", echo2, "en-US"},
		{"echo2 empty lang with AU config stays en-US", "", "AU", echo2, "en-US"},
		{"echo2 empty lang with DE config stays en-US", "", "DE", echo2, "en-US"},
		{"echo2 absent fr falls back to en-US", "fr", "", echo2, "en-US"},

		{"dot only es falls back to en-US", "es", "MX", dotOnly, "en-US"},
		{"dot only fr falls back to en-US", "fr", "FR", dotOnly, "en-US"},
		{"dot only en-GB falls back to en-US", "en-GB", "GB", dotOnly, "en-US"},

		{"input bare es picks es-ES", "es", "", input, "es-ES"},
		{"input bare es with MX config picks es-MX", "es", "MX", input, "es-MX"},
		{"input bare fr with CA config picks fr-CA", "fr", "CA", input, "fr-CA"},
		{"input pt-PT falls back to pt-BR", "pt-PT", "", input, "pt-BR"},

		// Unlisted same-language regions present on a unit are still picked over en-US.
		{"unlisted region es-AR picked for bare es", "es", "", []string{"en-US", "es-AR"}, "es-AR"},
		{"unlisted region es-AR picked via country config", "es", "AR", []string{"en-US", "es-AR", "es-MX"}, "es-AR"},
		{"malformed lang always returns en-US", "../es-MX", "MX", echo2, "en-US"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SelectLocale(tc.lang, tc.region, tc.avail)
			if got != tc.want {
				t.Fatalf("SelectLocale(%q, %q, %v) = %q, want %q", tc.lang, tc.region, tc.avail, got, tc.want)
			}
		})
	}
}
