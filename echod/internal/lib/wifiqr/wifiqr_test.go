package wifiqr

import (
	"errors"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    Network
		wantErr error
	}{
		{
			name: "standard WPA",
			raw:  "WIFI:T:WPA;S:HomeNet;P:correct-horse;;",
			want: Network{SSID: "HomeNet", Passphrase: "correct-horse", Type: TypeWPA},
		},
		{
			name: "WPA2 normalized to WPA",
			raw:  "WIFI:T:WPA2;S:HomeNet;P:secret123;;",
			want: Network{SSID: "HomeNet", Passphrase: "secret123", Type: TypeWPA},
		},
		{
			name: "fields in arbitrary order",
			raw:  "WIFI:H:true;P:passphrase;S:Rearranged;T:WPA;;",
			want: Network{SSID: "Rearranged", Passphrase: "passphrase", Type: TypeWPA, Hidden: true},
		},
		{
			name: "hidden network explicit false",
			raw:  "WIFI:T:WPA;S:Visible;P:passphrase;H:false;;",
			want: Network{SSID: "Visible", Passphrase: "passphrase", Type: TypeWPA, Hidden: false},
		},
		{
			name: "hidden network uppercase true",
			raw:  "WIFI:T:WPA;S:Stealth;P:passphrase;H:TRUE;;",
			want: Network{SSID: "Stealth", Passphrase: "passphrase", Type: TypeWPA, Hidden: true},
		},
		{
			name: "open network nopass",
			raw:  "WIFI:T:nopass;S:GuestCafe;;",
			want: Network{SSID: "GuestCafe", Type: TypeOpen},
		},
		{
			name: "open network nopass with empty P",
			raw:  "WIFI:T:nopass;S:GuestCafe;P:;;",
			want: Network{SSID: "GuestCafe", Type: TypeOpen},
		},
		{
			name: "open network missing T",
			raw:  "WIFI:S:OpenLobby;;",
			want: Network{SSID: "OpenLobby", Type: TypeOpen},
		},
		{
			name: "open network empty T",
			raw:  "WIFI:T:;S:OpenLobby;;",
			want: Network{SSID: "OpenLobby", Type: TypeOpen},
		},
		{
			name: "open network ignores stray passphrase",
			raw:  "WIFI:T:nopass;S:GuestCafe;P:ignored;;",
			want: Network{SSID: "GuestCafe", Type: TypeOpen},
		},
		{
			name: "escaped special characters",
			raw:  `WIFI:T:WPA;S:My\;Net\:One\,\"Two\"\\;P:a\;b\,c\:d\"e\\f;;`,
			want: Network{SSID: `My;Net:One,"Two"\`, Passphrase: `a;b,c:d"e\f`, Type: TypeWPA},
		},
		{
			name: "quotes around values that look like hex",
			raw:  `WIFI:T:WPA;S:"cafe";P:"12345678";;`,
			want: Network{SSID: "cafe", Passphrase: "12345678", Type: TypeWPA},
		},
		{
			name: "quotes around values with a hex prefix, no trailing semicolon",
			raw:  `WIFI:T:WPA;S:"0xCAFE";P:"0x12345678"`,
			want: Network{SSID: "0xCAFE", Passphrase: "0x12345678", Type: TypeWPA},
		},
		{
			name: "quotes around a value that ends in an escaped backslash",
			raw:  `WIFI:T:WPA;S:"Home\\";P:"pass\;phrase\\";;`,
			want: Network{SSID: `Home\`, Passphrase: `pass;phrase\`, Type: TypeWPA},
		},
		{
			name: "escaped quotes belong to the value",
			raw:  `WIFI:T:WPA;S:\"cafe\";P:\"12345678\";;`,
			want: Network{SSID: `"cafe"`, Passphrase: `"12345678"`, Type: TypeWPA},
		},
		{
			name: "a quote at one end only belongs to the value",
			raw:  `WIFI:T:WPA;S:";P:"12345678\";;`,
			want: Network{SSID: `"`, Passphrase: `"12345678"`, Type: TypeWPA},
		},
		{
			name:    "nothing between the quotes of the name",
			raw:     `WIFI:T:WPA;S:"";P:passphrase;;`,
			wantErr: ErrMissingSSID,
		},
		{
			name: "single trailing semicolon",
			raw:  "WIFI:T:WPA;S:SingleSemi;P:passphrase;",
			want: Network{SSID: "SingleSemi", Passphrase: "passphrase", Type: TypeWPA},
		},
		{
			name: "no trailing semicolon",
			raw:  "WIFI:T:WPA;S:NoTrail;P:passphrase",
			want: Network{SSID: "NoTrail", Passphrase: "passphrase", Type: TypeWPA},
		},
		{
			name: "WPA2/WPA3 transition flag R ignored",
			raw:  "WIFI:T:WPA;S:ModernNet;P:passphrase;R:1;;",
			want: Network{SSID: "ModernNet", Passphrase: "passphrase", Type: TypeWPA},
		},
		{
			name: "marked WPA3 (SAE) joins as WPA2",
			raw:  "WIFI:T:SAE;S:ModernNet;P:passphrase;;",
			want: Network{SSID: "ModernNet", Passphrase: "passphrase", Type: TypeWPA, WPA3: true},
		},
		{
			name: "marked WPA3 by name joins as WPA2",
			raw:  "WIFI:T:WPA3;S:ModernNet;P:passphrase;;",
			want: Network{SSID: "ModernNet", Passphrase: "passphrase", Type: TypeWPA, WPA3: true},
		},
		{
			name:    "marked WPA3 without a passphrase refused",
			raw:     "WIFI:T:SAE;S:ModernNet;;",
			wantErr: ErrInvalid,
		},
		{
			name:    "WEP refused",
			raw:     "WIFI:T:WEP;S:OldRouter;P:1234567890;;",
			wantErr: ErrWEP,
		},
		{
			name:    "WEP lowercase refused",
			raw:     "WIFI:T:wep;S:OldRouter;P:1234567890;;",
			wantErr: ErrWEP,
		},
		{
			name:    "WEP without passphrase refused",
			raw:     "WIFI:T:WEP;S:Locked;P:;;",
			wantErr: ErrWEP,
		},
		{
			name:    "enterprise via T:WPA2-EAP refused",
			raw:     "WIFI:T:WPA2-EAP;S:Campus;I:alice;P:passphrase;;",
			wantErr: ErrEnterprise,
		},
		{
			name:    "enterprise via E field refused",
			raw:     "WIFI:T:WPA;S:Office;E:PEAP;I:alice;P:passphrase;;",
			wantErr: ErrEnterprise,
		},
		{
			name:    "enterprise via E field without T refused",
			raw:     "WIFI:S:Office;E:TTLS;P:passphrase;;",
			wantErr: ErrEnterprise,
		},
		{
			name:    "missing SSID",
			raw:     "WIFI:T:WPA;P:passphrase;;",
			wantErr: ErrMissingSSID,
		},
		{
			name:    "empty SSID",
			raw:     "WIFI:T:WPA;S:;P:passphrase;;",
			wantErr: ErrMissingSSID,
		},
		{
			name:    "WPA missing passphrase",
			raw:     "WIFI:T:WPA;S:Locked;;",
			wantErr: ErrInvalid,
		},
		{
			name:    "unknown authentication type",
			raw:     "WIFI:T:MYSTERY;S:Home;P:passphrase;;",
			wantErr: ErrInvalid,
		},
		{
			name:    "invalid hidden value",
			raw:     "WIFI:T:WPA;S:Home;P:passphrase;H:maybe;;",
			wantErr: ErrInvalid,
		},
		{
			name:    "not a WIFI code URL",
			raw:     "https://example.com/setup",
			wantErr: ErrNotWifi,
		},
		{
			name:    "not a WIFI code Matter",
			raw:     "MT:Y.K9042C00KA0648G00",
			wantErr: ErrNotWifi,
		},
		{
			name:    "empty string",
			raw:     "",
			wantErr: ErrNotWifi,
		},
		{
			name:    "WIFI prefix only",
			raw:     "WIFI:",
			wantErr: ErrInvalid,
		},
		{
			name:    "WIFI empty terminators",
			raw:     "WIFI:;;",
			wantErr: ErrInvalid,
		},
		{
			name:    "garbage after WIFI prefix",
			raw:     "WIFI:not-a-field",
			wantErr: ErrInvalid,
		},
		{
			name:    "segment without colon",
			raw:     "WIFI:T:WPA;S:Home;garbage;P:passphrase;;",
			wantErr: ErrInvalid,
		},
		{
			name:    "dangling escape at end",
			raw:     `WIFI:T:WPA;S:Home;P:trailing\`,
			wantErr: ErrInvalid,
		},
		{
			name:    "trailing garbage after double semicolon",
			raw:     "WIFI:T:WPA;S:Home;P:passphrase;;extra",
			wantErr: ErrInvalid,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(tc.raw)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("Parse(%q) err = %v, want %v", tc.raw, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Parse(%q) unexpected err = %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("Parse(%q) = %+v, want %+v", tc.raw, got, tc.want)
			}
		})
	}
}

// TestRoundTripMatchesPortalJoinCode checks that Parse decodes every escape sequence emitted by
// feature/portal's joinCode builder (echod/internal/feature/portal/plan.go).
func TestRoundTripMatchesPortalJoinCode(t *testing.T) {
	// Same replacer and format as feature/portal's unexported joinCode.
	esc := strings.NewReplacer(`\`, `\\`, `;`, `\;`, `,`, `\,`, `:`, `\:`, `"`, `\"`).Replace
	build := func(ssid, password string) string {
		return "WIFI:T:WPA;S:" + esc(ssid) + ";P:" + esc(password) + ";;"
	}

	cases := []struct {
		ssid, pass string
	}{
		{"TECHO5-Setup", "eightchar"},
		{`Name;With:Special,"Chars"\`, `Pass;With:Special,"Chars"\`},
		{`EndsWithBackslash\`, `AlsoEndsWithBackslash\\`},
		{`;;;:::,,,\"\"`, `\"\,:\;\\`},
		{"Café Wi-Fi", "pässwörd!@#"},
	}

	for _, tc := range cases {
		raw := build(tc.ssid, tc.pass)
		got, err := Parse(raw)
		if err != nil {
			t.Fatalf("Parse(%q) err = %v", raw, err)
		}
		if got.SSID != tc.ssid || got.Passphrase != tc.pass || got.Type != TypeWPA || got.Hidden {
			t.Fatalf("round-trip (%q, %q) via %q -> %+v", tc.ssid, tc.pass, raw, got)
		}
	}
}
