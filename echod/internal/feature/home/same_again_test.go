package home

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// An action that sets what is set already asks for no reconnect: run by an automation each time the device
// connects, it would end every connection it answers (#1500). A change still asks for one.
func TestSettingTheSameAgainDoesNotReconnect(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	f := newFeature(t)
	f.buildWeatherSelect()
	if err := config.Set().Home().OwnStations([]config.Station{{Name: "Mine", URL: "http://192.0.2.1/"}}); err != nil {
		t.Fatal(err)
	}
	var asked atomic.Int32
	t.Cleanup(component.Reconnect.Listen(func(struct{}) { asked.Add(1) }))
	actions := map[string]*esphome.Action{}
	for _, a := range f.Actions() {
		actions[a.Name] = a
	}
	type args = map[string]any
	for _, c := range []struct {
		name string
		runs []args
		want []int32 // the reconnects asked for by each run
	}{
		{"home_glance", []args{{"entities": "switch.a, sensor.b"}, {"entities": "switch.a,sensor.b"}, {"entities": "sensor.b,switch.a"}, {"entities": ""}, {"entities": ""}}, []int32{1, 0, 1, 1, 0}},
		{"home_location", []args{{"zone": "home"}, {"zone": "zone.cabin"}, {"zone": "zone.Cabin "}, {"zone": ""}}, []int32{0, 1, 0, 1}},
		{"home_weather", []args{{"entity": "weather.a"}, {"entity": "weather.a"}, {"entity": "none"}, {"entity": "none"}, {"entity": "default"}, {"entity": ""}}, []int32{1, 0, 1, 0, 1, 0}},
		{"home_radio", []args{{"stations": "input_select.a", "service": "script.play"}, {"stations": "input_select.a", "service": "script.play"}, {"stations": "input_select.a", "service": "script.play", "speaker": "media_player.b"}}, []int32{1, 0, 1}},
		{"todo_lists", []args{{"lists": "todo.a"}, {"lists": "todo.a,todo.a"}, {"lists": ""}}, []int32{1, 0, 1}},
	} {
		a := actions[c.name]
		if a == nil {
			t.Logf("%s is not on this device", c.name)
			continue
		}
		for i, r := range c.runs {
			all := args{}
			for _, arg := range a.Args {
				all[arg.Name] = ""
			}
			for k, v := range r {
				all[k] = v
			}
			call, err := esphome.NewCall(all)
			if err != nil {
				t.Fatal(err)
			}
			before := asked.Load()
			if _, err := a.Run(call); err != nil {
				t.Fatalf("%s %v: %v", c.name, r, err)
			}
			if got := asked.Load() - before; got != c.want[i] {
				t.Errorf("%s, run %d %v: %d reconnects asked for, want %d", c.name, i+1, r, got, c.want[i])
			}
		}
	}
	if own := config.Get().Home.Radio.Own; len(own) != 1 {
		t.Errorf("the device's own stations are %v", own)
	}
}

// A change that could not be saved is taken back, so that asking for it again is a change again and is
// carried out, rather than being taken for what is set already.
func TestAnActionThatCouldNotSaveWorksTheNextTime(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes to any folder")
	}
	dir := t.TempDir()
	config.Use(filepath.Join(dir, "state.json"))
	f := newFeature(t)
	f.buildWeatherSelect()
	var asked atomic.Int32
	t.Cleanup(component.Reconnect.Listen(func(struct{}) { asked.Add(1) }))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	changes := map[string]map[string]any{
		"home_glance": {"entities": "switch.a"}, "home_location": {"zone": "zone.cabin"}, "home_weather": {"entity": "weather.a"},
		"home_radio": {"stations": "input_select.a"}, "todo_lists": {"lists": "todo.a"},
	}
	for _, a := range f.Actions() {
		set, ok := changes[a.Name]
		if !ok {
			continue
		}
		all := map[string]any{}
		for _, arg := range a.Args {
			all[arg.Name] = ""
		}
		for k, v := range set {
			all[k] = v
		}
		call, err := esphome.NewCall(all)
		if err != nil {
			t.Fatal(err)
		}
		before := asked.Load()
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		_, _ = a.Run(call)
		if n := asked.Load() - before; n != 0 {
			t.Errorf("%s: %d reconnects for a change that was not saved", a.Name, n)
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Run(call); err != nil {
			t.Errorf("%s again: %v", a.Name, err)
		}
		if n := asked.Load() - before; n != 1 {
			t.Errorf("%s again: %d reconnects, want 1", a.Name, n)
		}
	}
}
