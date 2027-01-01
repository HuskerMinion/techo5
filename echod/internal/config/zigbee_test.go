package config

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestZigbeeAddress(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "  ": "", " 198.51.100.7 ": "198.51.100.7", "::ffff:198.51.100.7": "198.51.100.7",
		"2001:DB8:0::7": "2001:db8::7", "fe80::1%wlan0": "fe80::1",
	} {
		got, err := ParseZigbeeAddress(in)
		if err != nil || (want == "") == got.IsValid() || want != "" && got.String() != want {
			t.Errorf("%q: %v, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"0.0.0.0", "::", "127.0.0.1", "::1", "224.0.0.1", "ff02::1", "255.255.255.255",
		"homeassistant.local", "198.51.100.0/24", "198.51.100.7:6638", "198.51.100.7, 198.51.100.8"} {
		if a, err := ParseZigbeeAddress(bad); err == nil {
			t.Errorf("%q was taken as %s", bad, a)
		}
	}
}

// The radio is off on a new device and leaves nothing in the file, and a settings file from another device
// neither turns it on nor lets an address in.
func TestZigbeeIsTheDevicesOwn(t *testing.T) {
	b, err := json.Marshal(Defaults())
	if err != nil {
		t.Fatal(err)
	}
	if Defaults().Zigbee.On || strings.Contains(string(b), "zigbee") {
		t.Errorf("a new device: on %v, in the file %v", Defaults().Zigbee.On, strings.Contains(string(b), "zigbee"))
	}
	from := Defaults()
	from.Zigbee = Zigbee{On: true, Address: "198.51.100.9"}
	file, err := Export(from, "", "v0")
	if err != nil {
		t.Fatal(err)
	}
	got, err := Restored(Defaults(), file, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Config.Zigbee != (Zigbee{}) {
		t.Errorf("a restore changed the radio: %+v", got.Config.Zigbee)
	}
}

func TestZigbeeSaves(t *testing.T) {
	Use(filepath.Join(t.TempDir(), "state.json"))
	if err := Set().Zigbee().On(true); err != nil {
		t.Fatal(err)
	}
	if err := Set().Zigbee().Address("::ffff:198.51.100.7"); err != nil {
		t.Fatal(err)
	}
	if err := Set().Zigbee().Address("nonsense"); err == nil {
		t.Error("nonsense was saved")
	}
	if c := Get().Zigbee; !c.On || c.Address != "198.51.100.7" || c.Allowed().String() != "198.51.100.7" {
		t.Errorf("saved %+v", c)
	}
}
