package setup

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
)

// A join that failed is told on the page by how far it came, in plain words, and not by the
// supplicant's name for the state it stopped in (#894).
func TestJoinProblemSaysHowFarTheJoinCame(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{&wifi.JoinError{SSID: "Upstairs", State: "scanning", Reached: "scanning"},
			"could not join Upstairs: the router did not answer"},
		{&wifi.JoinError{SSID: "Upstairs", State: "scanning", Reached: "associating"},
			"could not join Upstairs: the router did not answer"},
		{&wifi.JoinError{SSID: "Upstairs", State: "disconnected", Reached: "4way_handshake"},
			"could not join Upstairs: reached the router but the key exchange did not finish (often a wrong passphrase)"},
		{&wifi.JoinError{SSID: "Upstairs", State: "disconnected", Reached: "associated"},
			"could not join Upstairs: connected, then the link dropped"},
		// Nothing was learned of the network: the library's own words, as before.
		{&wifi.JoinError{SSID: "Upstairs", State: "no supplicant"}, `wifi: could not join "Upstairs" (no supplicant)`},
		{errors.New("wifi: a passphrase is 8 to 63 characters"), "wifi: a passphrase is 8 to 63 characters"},
	} {
		if got := joinProblem(c.err); got != c.want {
			t.Errorf("joinProblem(%v) = %q, want %q", c.err, got, c.want)
		}
	}
	// What a school or work login adds after the library's text stays after the page's.
	login := fmt.Errorf("%w. Check the username and password", &wifi.JoinError{SSID: "Campus", State: "scanning", Reached: "4way_handshake"})
	got := joinProblem(login)
	if !strings.HasPrefix(got, "could not join Campus: reached the router") || !strings.HasSuffix(got, "). Check the username and password") {
		t.Errorf("a login's hint was lost or misplaced: %q", got)
	}
	if strings.Contains(got, "wifi:") || strings.Contains(got, "4way") {
		t.Errorf("the supplicant's words are still on the page: %q", got)
	}
}
