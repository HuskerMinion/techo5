package metrics

import "testing"

// A black unit's alscal (made-up values in the format idme holds; a real unit's is its own): high 1000,
// low 40, as Amazon's driver would report them (als_cali_value).
func TestJSA1214MatchesAmazon(t *testing.T) {
	c, ok := parseJSA1214Cal("E8032800,capColor=0,scaler=100\x00", "0")
	if !ok {
		t.Fatal("alscal did not parse")
	}
	if high, low := c.value&0xFFFF, c.value>>16; high != 1000 || low != 40 {
		t.Fatalf("calibration high %d low %d, want 1000 40 (Amazon's driver)", high, low)
	}
	if !c.black || c.scaler != 100 || c.oldCurve {
		t.Fatalf("parsed %+v, want black, scaler 100, new curve", c)
	}
	// The range PrepareLux asks for is Amazon's: 128/4096 on black (patch 0074's scale list).
	if c.amazonScale() != "0.031250" {
		t.Errorf("black unit scale %q, want 0.031250", c.amazonScale())
	}
	// Amazon's own reading: 408 counts on range 4 (scale 128/4096).
	if lux, ok := c.lux(408, 128.0/4096); !ok || lux != 163 {
		t.Errorf("408 counts on Amazon's range = %v lux, want 163", lux)
	}
	// The mainline driver's range 0: 24 raw at scale 0.5 is 384 Amazon counts.
	if lux, ok := c.lux(24, 0.5); !ok || lux != 153 {
		t.Errorf("raw 24 at scale 0.5 = %v lux, want 153 (384*400/1000)", lux)
	}
	// Low light uses the low point: 20 counts <= 40*1.05 -> 20*20/40 = 10.
	if lux, _ := c.lux(20, 128.0/4096); lux != 10 {
		t.Errorf("20 counts = %v lux, want 10 (low-point curve)", lux)
	}
	if lux, ok := c.lux(0, 0.5); !ok || lux != 0 {
		t.Errorf("darkness = %v, %v; want 0 lux", lux, ok)
	}
}

func TestJSA1214Variants(t *testing.T) {
	// The scaler multiplies on the new curve.
	c, _ := parseJSA1214Cal("E8032800,capColor=0,scaler=150", "0")
	if lux, _ := c.lux(408, 128.0/4096); lux != 244 {
		t.Errorf("scaler 150: %v lux, want 244", lux)
	}
	// A white unit: Amazon's range 3 (256), and productid2 other than '0' takes the old curve with
	// the default transmittance 765 when alscal does not fit 16 bits: 100 counts -> 100*1100/765 = 143.
	w, _ := parseJSA1214Cal("E8032800,capColor=1,scaler=100", "1")
	if w.black || !w.oldCurve {
		t.Fatalf("white unit parsed %+v", w)
	}
	if w.amazonScale() != "0.062500" {
		t.Errorf("white unit scale %q, want 0.062500", w.amazonScale())
	}
	if lux, _ := w.lux(100, 256.0/4096); lux != 143 {
		t.Errorf("white unit 100 counts = %v lux, want 143", lux)
	}
	// Out-of-range scaler falls back to 100; no capColor field reads black, as Amazon's would not
	// change the range.
	d, _ := parseJSA1214Cal("E8032800,scaler=0", "0")
	if d.scaler != 100 || !d.black {
		t.Errorf("defaults parsed %+v", d)
	}
	for _, bad := range []string{"", "xyz", "3C04,capColor=0", "E803280011"} {
		if _, ok := parseJSA1214Cal(bad, "0"); ok {
			t.Errorf("alscal %q parsed", bad)
		}
	}
	// A missing calibration point reads as unknown, not zero lux.
	z, _ := parseJSA1214Cal("00000000", "0")
	if _, ok := z.lux(400, 128.0/4096); ok {
		t.Error("zero calibration gave a reading")
	}
}

// checkers calibrates at one point: Amazon's lux is counts*400 over the whole alscal value, then the
// scaler, with CALI_DEFAULT_DATA (2) where the value is out of range. The alscal strings are made up.
func TestJSA1214OnePoint(t *testing.T) {
	for _, tc := range []struct {
		alscal string
		want   float64
	}{
		{"E8030000,capColor=0,scaler=100", 400},    // 1000 counts over 1000
		{"E8030000,capColor=0,scaler=150", 600},    // and the scaler
		{"00000000,capColor=0,scaler=100", 200000}, // no calibration: 2
		{"00000100,capColor=0,scaler=100", 200000}, // 65536 is out of range: 2
	} {
		c, ok := parseJSA1214Cal(tc.alscal, "0")
		if !ok {
			t.Fatalf("%q did not parse", tc.alscal)
		}
		c.onePoint = true
		if got, ok := c.lux(1000, 0.03125); !ok || got != tc.want {
			t.Errorf("%q: %v, %v; want %v", tc.alscal, got, ok, tc.want)
		}
	}
	// The older formula is the same for both boards.
	c, _ := parseJSA1214Cal("FD020000,capColor=0,scaler=100", "1")
	two, _ := c.lux(1000, 0.03125)
	c.onePoint = true
	if one, _ := c.lux(1000, 0.03125); one != two {
		t.Errorf("old curve: one point %v, cronos %v", one, two)
	}
}
