package diag

import (
	"slices"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
	esphome "github.com/ygelfand/go-esphome-device"
)

// On a tablet only the sensors with a reading are offered (techo5-panel#16); Wi-Fi traffic goes as a pair.
func TestPickReadable(t *testing.T) {
	d := Get()
	known := metrics.Reading{Value: 1, Known: true}
	ids := func(es []esphome.Entity) []string {
		var out []string
		for _, e := range es {
			out = append(out, e.(interface{ Object() string }).Object())
		}
		return out
	}
	for _, tc := range []struct {
		name       string
		s          sensorReadings
		radio, lux bool
		want       []string
	}{
		{"nothing readable", sensorReadings{}, true, true, nil},
		{"everything readable", sensorReadings{known, known, known, known, known, known, known}, true, true,
			[]string{"cpu_temperature", "load_average", "wifi_signal", "wifi_received", "wifi_sent", "radio_temperature", "lux"}},
		{"traffic without signal", sensorReadings{rx: known, tx: known}, true, true, []string{"wifi_received", "wifi_sent"}},
		{"one counter only", sensorReadings{rx: known}, true, true, nil},
		{"board without radio or lux", sensorReadings{radio: known, lux: known}, false, false, nil},
	} {
		got := ids(pickReadable(d, tc.s, tc.radio, tc.lux))
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
