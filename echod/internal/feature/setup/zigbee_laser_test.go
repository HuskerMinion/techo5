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

type fakeZigbee struct {
	state     string
	protocols []string
}

func (f *fakeZigbee) Protocols() []string { return f.protocols }
func (f *fakeZigbee) Protocol() string {
	if config.Get().Zigbee.Thread {
		return "Thread"
	}
	return "Zigbee"
}
func (f *fakeZigbee) SetProtocol(v string) error { return config.Set().Zigbee().Thread(v == "Thread") }

func (f *fakeZigbee) State() string             { return f.state }
func (f *fakeZigbee) SetOn(on bool) error       { return config.Set().Zigbee().On(on) }
func (f *fakeZigbee) SetAddress(a string) error { return config.Set().Zigbee().Address(a) }

func TestZigbeeSection(t *testing.T) {
	f, c := in(t)
	z := &fakeZigbee{state: "Off"}
	was := zigbeeRadio
	zigbeeRadio = func() radio { return z }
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
	if strings.Contains(draw(), "protocol") {
		t.Error("a choice of protocol for a radio that has none")
	}
	z.protocols = []string{"Zigbee", "Thread"}
	if got := draw(); !strings.Contains(got, "<option selected>Zigbee</option><option>Thread</option>") {
		t.Errorf("the protocols are not offered:\n%s", got)
	}
	post(t, f, c, url.Values{"what": {"zigbee"}, "on": {"yes"}, "address": {"198.51.100.7"}, "protocol": {"Thread"}, "was_protocol": {"Zigbee"}})
	if got := config.Get().Zigbee; !got.On || !got.Thread {
		t.Errorf("Thread: saved %+v", got)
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
