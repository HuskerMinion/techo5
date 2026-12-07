//go:build panel

package firmware

import (
	"context"
	"testing"
)

// Check only asks the app what its release server offers; Install is the one thing that has the app
// install, so a check on connect, on the timer or from the button never installs anything.
func TestAPanelChecksAndInstallsApart(t *testing.T) {
	var asked []string
	tell := tellApp
	tellApp = func(line string) { asked = append(asked, line) }
	t.Cleanup(func() { tellApp = tell })

	u := &Firmware{}
	u.Check(context.Background())
	u.Install(context.Background())
	if len(asked) != 2 || asked[0] != "update check" || asked[1] != "update install" {
		t.Errorf("Check then Install asked the app %q, want [update check, update install]", asked)
	}
}

// An install Android turned down ("update failed <status> <message>" from the app) is kept, short, for
// the Updates row and the setup page, with the verifier's code kept whole so the hint can follow; the
// next install asked for clears it.
func TestAPanelKeepsAFailedInstall(t *testing.T) {
	tell := tellApp
	tellApp = func(string) {}
	t.Cleanup(func() { tellApp = tell })

	u := Get()
	t.Cleanup(u.clearFailed)
	u.appFailed([]string{"1", "INSTALL_FAILED_VERIFICATION_FAILURE:", "Package", "Verifier", "blocked", "it"})
	if got := u.Failed(); got != "INSTALL_FAILED_VERIFICATION_FAILURE" || !VerifierBlocked(got) {
		t.Errorf("Failed after the verifier's refusal = %q, want INSTALL_FAILED_VERIFICATION_FAILURE", got)
	}
	askApp(true)
	if got := u.Failed(); got != "" {
		t.Errorf("Failed after a new install was asked for = %q, want empty", got)
	}
}

func TestAFailedInstallsReason(t *testing.T) {
	long := "the session was abandoned because the device ran out of room for the package while copying it"
	for _, c := range []struct{ status, message, want string }{
		{"4", "INSTALL_PARSE_FAILED_NO_CERTIFICATES: no certificates", "INSTALL_PARSE_FAILED_NO_CERTIFICATES"},
		{"5", "Failed to commit install session 12 with command [INSTALL_FAILED_UPDATE_INCOMPATIBLE]", "INSTALL_FAILED_UPDATE_INCOMPATIBLE"},
		{"3", "User rejected permissions", "User rejected permissions"},
		{"6", "null", "status 6"},
		{"8", "", "status 8"},
		{"", "", "status unknown"},
		{"1", long, long[:59] + "…"},
	} {
		if got := failedReason(c.status, c.message); got != c.want {
			t.Errorf("failedReason(%q, %q) = %q, want %q", c.status, c.message, got, c.want)
		}
	}
	if VerifierBlocked("INSTALL_FAILED_UPDATE_INCOMPATIBLE") || VerifierBlocked("") {
		t.Error("VerifierBlocked is true for a reason other than the verifier's")
	}
}
