//go:build (!dot && !spot && !panel) || donut || cannoli || lidar

package mic

import "testing"

// The software mute's switches are the converter's channel enables, with a prefix where a board has
// more than one converter (the Echo Pop's ADC0 and ADC1); nothing else is.
func TestAthenaChannelEnableNames(t *testing.T) {
	for name, want := range map[string]bool{
		"CH1_ASI_EN Switch":               true,
		"CH4_ASI_EN Switch":               true,
		"ADC0 CH1_ASI_EN Switch":          true,
		"ADC1 CH2_ASI_EN Switch":          true,
		"ADC0 Digital CH1 Out Volume":     false,
		"ADC0 Analog CH1 Mic Gain Volume": false,
		"ADC0 MIC1P Input Mux":            false,
		"ADC0 IN1 Analog Mic Resistor":    false,
		"ADC0 ASI_EN Switch":              false,
		"ADC0 XCH1_ASI_EN Switch":         false,
		"CH1_ASI_EN":                      false,
		"O26 I42 Switch":                  false,
		"":                                false,
	} {
		if got := athenaChannelEnable(name); got != want {
			t.Errorf("athenaChannelEnable(%q) = %v, want %v", name, got, want)
		}
	}
}
