//go:build (dot && cannoli && brownie && laser) || (dot && lidar)

package setup

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

type fakeZigbee struct{ state string }

func (f *fakeZigbee) State() string             { return f.state }
func (f *fakeZigbee) SetOn(on bool) error       { return config.Set().Zigbee().On(on) }
func (f *fakeZigbee) SetAddress(a string) error { return config.Set().Zigbee().Address(a) }

func TestZigbeeSection(t *testing.T) {
	f, c := in(t)
	z := &fakeZigbee{state: "Off"}
	was := zigbeeRadio
	zigbeeRadio = func() interface {
		State() string
		SetOn(bool) error
		SetAddress(string) error
	} {
		return z
	}
	defer func() { zigbeeRadio = was }()

	draw := func() string {
		w := httptest.NewRecorder()
		zigbeeSection(w, "tok")
		return w.Body.String()
	}
	if got := draw(); strings.Contains(got, " checked") || strings.Contains(got, "Now:") || !strings.Contains(got, "no password or encryption") {
		t.Errorf("off, the card is:\n%s", got)
	}
	if to := post(t, f, c, url.Values{"what": {"zigbee"}, "on": {"yes"}, "address": {" 198.51.100.7 "}}); to.Query().Get("tab") != "network" {
		t.Errorf("the save came back to %s", to)
	}
	if got := config.Get().Zigbee; !got.On || got.Address != "198.51.100.7" {
		t.Fatalf("saved %+v", got)
	}
	z.state = `In use <b>`
	if got := draw(); !strings.Contains(got, " checked") || !strings.Contains(got, `value="198.51.100.7"`) ||
		!strings.Contains(got, "Now: In use &lt;b&gt;") || strings.Contains(got, "<b>") {
		t.Errorf("on, the card is:\n%s", got)
	}
	// An address that is not one saves nothing, the switch neither.
	r := httptest.NewRequest(http.MethodPost, "/setup/save", strings.NewReader("address=homeassistant.local"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if saveZigbee(r) == "" {
		t.Error("a name was taken for an address")
	}
	if got := config.Get().Zigbee; !got.On || got.Address != "198.51.100.7" {
		t.Errorf("a refused save changed %+v", got)
	}
}
