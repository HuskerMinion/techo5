package led

import "testing"

// The still frame a restart leaves on the ring is a status indication like the chase before it, so
// in quiet hours it is held at the same dimmed brightness rather than at full (techo5-dot#134).
func TestTheRestartHoldDimsInQuietHours(t *testing.T) {
	for _, quiet := range []bool{false, true} {
		d := NewDriver(ringInDir(t))
		d.quiet = func() bool { return quiet }
		d.HoldOnStop(UpdateColor)
		if err := d.Close(); err != nil {
			t.Fatalf("closing: %v", err)
		}

		want := UpdateColor
		if quiet {
			want = dimSegments(Solid(UpdateColor))[0]
		}
		if got := shown(t, d.ring); got != want {
			t.Errorf("quiet %v: the restart held %+v, want %+v", quiet, got, want)
		}
	}
}

// A stop with nothing to hold stays dark, quiet hours or not.
func TestADarkHoldStaysDarkInQuietHours(t *testing.T) {
	d := NewDriver(ringInDir(t))
	d.quiet = func() bool { return true }
	if err := d.Close(); err != nil {
		t.Fatalf("closing: %v", err)
	}
	if got := shown(t, d.ring); got != (Color{}) {
		t.Errorf("a stop with nothing held showed %+v, want dark", got)
	}
}
