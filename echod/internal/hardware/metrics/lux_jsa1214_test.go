package metrics

import "testing"

// A black unit's alscal (made-up values in the format idme holds; a real unit's is its own): high 1088,
// low 50, as Amazon's driver would report them (als_cali_value). 4.9 read raw 408 = 150 lux on range 4; 6.18 read
// raw 24 at the mainline driver's scale 0.5 (range 0) in the same light.
func TestJSA1214MatchesAmazon(t *testing.T) {
	c, ok := parseJSA1214Cal("40043200,capColor=0,scaler=100\x00", "0")
	if !ok {
		t.Fatal("alscal did not parse")
	}
	if high, low := c.value&0xFFFF, c.value>>16; high != 1088 || low != 50 {
		t.Fatalf("calibration high %d low %d, want 1088 50 (Amazon's driver)", high, low)
	}
	if !c.black || c.scaler != 100 || c.oldCurve {
		t.Fatalf("parsed %+v, want black, scaler 100, new curve", c)
	}
	// The range PrepareLux asks for is Amazon's: 128/4096 on black (patch 0074's scale list).
	if c.amazonScale() != "0.031250" {
		t.Errorf("black unit scale %q, want 0.031250", c.amazonScale())
	}
	// Amazon's own reading: 408 counts on range 4 (scale 128/4096).
	if lux, ok := c.lux(408, 128.0/4096); !ok || lux != 150 {
		t.Errorf("408 counts on Amazon's range = %v lux, want 150", lux)
	}
	// The mainline driver's range 0: 24 raw at scale 0.5 is 384 Amazon counts.
	if lux, ok := c.lux(24, 0.5); !ok || lux != 141 {
		t.Errorf("raw 24 at scale 0.5 = %v lux, want 141 (384*400/1088)", lux)
	}
	// Low light uses the low point: 20 counts <= 50*1.05 -> 20*20/50 = 8.
	if lux, _ := c.lux(20, 128.0/4096); lux != 8 {
		t.Errorf("20 counts = %v lux, want 8 (low-point curve)", lux)
	}
	if lux, ok := c.lux(0, 0.5); !ok || lux != 0 {
		t.Errorf("darkness = %v, %v; want 0 lux", lux, ok)
	}
}

func TestJSA1214Variants(t *testing.T) {
	// The scaler multiplies on the new curve.
	c, _ := parseJSA1214Cal("40043200,capColor=0,scaler=150", "0")
	if lux, _ := c.lux(408, 128.0/4096); lux != 225 {
		t.Errorf("scaler 150: %v lux, want 225", lux)
	}
	// A white unit: Amazon's range 3 (256), and productid2 other than '0' takes the old curve with
	// the default transmittance 765 when alscal does not fit 16 bits: 100 counts -> 100*1100/765 = 143.
	w, _ := parseJSA1214Cal("40043200,capColor=1,scaler=100", "1")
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
	d, _ := parseJSA1214Cal("40043200,scaler=0", "0")
	if d.scaler != 100 || !d.black {
		t.Errorf("defaults parsed %+v", d)
	}
	for _, bad := range []string{"", "xyz", "3C04,capColor=0", "4004320011"} {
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
