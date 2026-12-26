//go:build dot && cannoli && !brownie && !churro

package privacy

import (
	"os"
	"path/filepath"
	"testing"
)

func fakePWM(t *testing.T) (chip, channel string) {
	t.Helper()
	chip = t.TempDir()
	channel = filepath.Join(chip, "pwm2")
	if err := os.Mkdir(channel, 0o755); err != nil {
		t.Fatal(err)
	}
	return chip, channel
}

func TestTheMuteLightGetsTheLevelForItsCover(t *testing.T) {
	for _, test := range []struct {
		cover int
		level float64
		duty  string
	}{
		{4, 0, "4500"},
		{4, 0.5, "143375"},
		{4, 1, "560000"},
		{4, 2, "560000"},
		{glacierCover, 0, "2500"},
		{glacierCover, 1, "350000"},
	} {
		chip, channel := fakePWM(t)
		light, ok := newPWMLight(chip, test.cover)
		if !ok {
			t.Fatal("no light")
		}
		if err := light.SetLevel(test.level); err != nil {
			t.Fatal(err)
		}
		for attribute, want := range map[string]string{"period": "640000", "duty_cycle": test.duty, "enable": "1"} {
			if got, _ := os.ReadFile(filepath.Join(channel, attribute)); string(got) != want {
				t.Errorf("cover %d at %v: %s %q, want %q", test.cover, test.level, attribute, got, want)
			}
		}
	}
}

func TestNoMuteLightWithoutTheChannel(t *testing.T) {
	if _, ok := newPWMLight(filepath.Join(t.TempDir(), "missing"), 0); ok {
		t.Error("found a light on a chip that is not there")
	}
}
