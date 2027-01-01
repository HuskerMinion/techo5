package hass

import (
	"strings"
	"testing"
)

// When Home Assistant answers /api/states with a 500, which one entity it cannot put into JSON causes for
// the whole list, the weather sources and Music Assistant's player are still found through a template
// over the websocket that reads only their domain and the attributes the device uses (#985).
func TestEntitiesWhenTheStatesListFails(t *testing.T) {
	render := `[{"entity_id":"weather.forecast_home","attributes":{"friendly_name":"Forecast Home"}},` +
		`{"entity_id":"weather.dwd_berlin","attributes":{"friendly_name":"DWD Berlin"}}]`
	f := newFakeAdminHA(t, nil, render)
	defer f.Close()
	c := newClient(f.URL, "user")

	list, err := c.Entities("weather")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[1].ID != "weather.dwd_berlin" || list[1].Name != "DWD Berlin" {
		t.Errorf("listed %+v", list)
	}
	if !strings.Contains(f.template, "states.weather") || !strings.Contains(f.template, `"friendly_name"`) {
		t.Errorf("template %q", f.template)
	}
	if f.times("GET /api/states") != 1 || f.times("ws render_template") != 1 {
		t.Errorf("states %d, rendered %d", f.times("GET /api/states"), f.times("ws render_template"))
	}
}

func TestMusicAssistantForWhenTheStatesListFails(t *testing.T) {
	render := `[{"entity_id":"media_player.office_ma","attributes":{"app_id":"music_assistant",` +
		`"active_queue":"media_player.office","friendly_name":"Office","mass_player_type":"player"}}]`
	f := newFakeAdminHA(t, nil, render)
	defer f.Close()
	c := newClient(f.URL, "user")

	got, err := c.MusicAssistantFor("media_player.office", "Office", "")
	if err != nil {
		t.Fatal(err)
	}
	if got != "media_player.office_ma" {
		t.Errorf("found %q", got)
	}
	for _, a := range []string{"app_id", "active_queue", "mass_player_type"} {
		if !strings.Contains(f.template, `"`+a+`"`) {
			t.Errorf("template has no %s: %q", a, f.template)
		}
	}
}

// A domain that is not a plain name is never put into a template.
func TestDomainTemplateTakesOnlyPlainDomains(t *testing.T) {
	f := newFakeAdminHA(t, nil, "[]")
	defer f.Close()
	c := newClient(f.URL, "user")
	if _, err := c.Entities("weather %}{{ x"); err == nil {
		t.Error("an odd domain was rendered")
	}
	if f.times("ws render_template") != 0 {
		t.Error("rendered a template for an odd domain")
	}
}
