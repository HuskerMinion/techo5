//go:build !panel

package setup

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/security"
)

// Off a panel SSH and the camera page are shown on or off, with nothing about them missing.
func TestSSHIsShownOnOrOff(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	rec := httptest.NewRecorder()
	switchedOnSection(rec)
	got := rec.Body.String()
	if !strings.Contains(got, "SSH: off · Camera on the network: off · Screen on the network: off") {
		t.Errorf("page does not show the switches:\n%s", got)
	}
	if strings.Contains(got, "not available") || !strings.Contains(got, "or in Home Assistant.</p>") {
		t.Errorf("page changed:\n%s", got)
	}
}

// When SSH is switched on with no authorized keys yet, the setup card says nothing is listening and
// points to Home Assistant's ssh_keys action.
func TestSwitchedOnShowsSSHNoKeysNote(t *testing.T) {
	was := securityState
	var st security.State
	securityState = func() security.State { return st }
	t.Cleanup(func() { securityState = was })

	st = security.State{SSHAvailable: true, SSH: true, SSHNoKeys: true}
	rec := httptest.NewRecorder()
	switchedOnSection(rec)
	got := rec.Body.String()
	if !strings.Contains(got, "SSH: <strong>on</strong>") {
		t.Errorf("page does not show SSH on:\n%s", got)
	}
	if !strings.Contains(got, tr("web_page_ssh_no_keys")) {
		t.Errorf("page has no SSH no-keys note:\n%s", got)
	}

	// With keys present, or with SSH off, the note stays hidden.
	for _, s := range []security.State{
		{SSHAvailable: true, SSH: true, SSHNoKeys: false},
		{SSHAvailable: true, SSH: false, SSHNoKeys: false},
	} {
		st = s
		rec = httptest.NewRecorder()
		switchedOnSection(rec)
		if strings.Contains(rec.Body.String(), tr("web_page_ssh_no_keys")) {
			t.Errorf("unexpected SSH no-keys note for %+v:\n%s", s, rec.Body.String())
		}
	}
}
