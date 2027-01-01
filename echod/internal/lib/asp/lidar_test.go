package asp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The Echo Plus 2nd gen's coefficient files end in a stray "]" and "}". They are passed over once every
// coefficient is in, and nowhere else.
func TestAStrayCloseAfterTheLastCoefficient(t *testing.T) {
	path := filepath.Join(t.TempDir(), "EQ_50.cfg")
	write := func(s string) {
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	list := strings.Repeat("0.5,\n", 7) + "0.25\n"

	write(list + "]\n}")
	h, err := readFloats(path, 8)
	if err != nil {
		t.Fatal(err)
	}
	if len(h) != 8 || h[7] != 0.25 {
		t.Errorf("read %v", h)
	}

	write("0.5,\n]\n" + list)
	if _, err := readFloats(path, 9); err == nil {
		t.Error("a close among the coefficients was taken")
	}
	write(list + "]\n0.5\n")
	if _, err := readFloats(path, 8); err == nil {
		t.Error("a coefficient after the close was taken")
	}
}
