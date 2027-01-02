package config

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDrawerTabsConfigRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	st, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	assertDefault := func() {
		t.Helper()
		sc := st.Get().Screen
		if len(sc.DrawerOrder) != 0 || len(sc.DrawerExclude) != 0 {
			t.Fatalf("default drawer: order %v, exclude %v", sc.DrawerOrder, sc.DrawerExclude)
		}
		raw, err := json.Marshal(sc)
		if err != nil || strings.Contains(string(raw), "drawer_order") || strings.Contains(string(raw), "drawer_exclude") {
			t.Fatalf("default drawer changed JSON: %s (%v)", raw, err)
		}
	}
	assertDefault()
	order := []string{DrawerRadio, DrawerAnnounce, DrawerCameras, DrawerCall}
	exclude := []string{DrawerCall, DrawerCameras}
	if err := st.Set().Screen().DrawerTabs(order, exclude); err != nil {
		t.Fatal(err)
	}
	order[0], exclude[0] = "mutated", "mutated"
	reloaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	st = reloaded
	wantOrder := []string{DrawerRadio, DrawerAnnounce, DrawerCameras, DrawerCall}
	wantExclude := []string{DrawerCall, DrawerCameras}
	assertCustom := func() {
		t.Helper()
		sc := st.Get().Screen
		if !slices.Equal(sc.DrawerOrder, wantOrder) || !slices.Equal(sc.DrawerExclude, wantExclude) {
			t.Fatalf("saved drawer: order %v, exclude %v", sc.DrawerOrder, sc.DrawerExclude)
		}
	}
	assertCustom()
	sc := st.Get().Screen
	sc.DrawerOrder[0], sc.DrawerExclude[0] = "mutated", "mutated"
	assertCustom()
	for _, bad := range []struct{ order, exclude []string }{
		{[]string{"unknown"}, nil},
		{[]string{DrawerRadio, DrawerRadio}, nil},
		{nil, []string{"unknown"}},
		{nil, DrawerKeys()},
	} {
		if err := st.Set().Screen().DrawerTabs(bad.order, bad.exclude); err == nil {
			t.Errorf("accepted invalid drawer: %+v", bad)
		}
		assertCustom()
	}
	if err := st.Set().Screen().DrawerTabs(DrawerKeys(), nil); err != nil {
		t.Fatal(err)
	}
	assertDefault()
}

func TestVisibleDrawerTabs(t *testing.T) {
	base := []string{DrawerCameras, DrawerRadio, DrawerAnnounce, DrawerCall}
	for _, tt := range []struct {
		name                             string
		order, excluded, available, want []string
	}{
		{"default", nil, nil, base, base},
		{"radio and announce", []string{DrawerRadio, DrawerAnnounce}, []string{DrawerCameras, DrawerCall}, base, []string{DrawerRadio, DrawerAnnounce}},
		{"order only", []string{DrawerRadio, DrawerAnnounce}, nil, base, []string{DrawerRadio, DrawerAnnounce, DrawerCameras, DrawerCall}},
		{"no microphone", []string{DrawerAnnounce, DrawerRadio}, []string{DrawerCameras}, base[:2], []string{DrawerRadio}},
		{"new addon appended", []string{DrawerRadio, DrawerAnnounce}, nil, DrawerKeys(), []string{DrawerRadio, DrawerAnnounce, DrawerCameras, DrawerCall, DrawerTodo, DrawerAddons}},
		{"configured addon removed", []string{DrawerAddons}, base, base, []string{DrawerRadio}},
		{"configured addon returns", []string{DrawerAddons}, base, append(slices.Clone(base), DrawerAddons), []string{DrawerAddons}},
		{"malformed saved order", []string{"unknown", DrawerRadio, DrawerRadio}, nil, base, []string{DrawerRadio, DrawerCameras, DrawerAnnounce, DrawerCall}},
		{"all hidden in old file", nil, DrawerKeys(), base, []string{DrawerRadio}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := Screen{DrawerOrder: tt.order, DrawerExclude: tt.excluded}
			if got := s.VisibleDrawerTabs(tt.available); !slices.Equal(got, tt.want) {
				t.Errorf("visible = %v, want %v", got, tt.want)
			}
		})
	}
}
