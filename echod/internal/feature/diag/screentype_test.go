package diag

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/redact"
)

func TestScreenType(t *testing.T) {
	const glass = "1-st7701s_wsvga_dsi_vdo_checkers_st_kd_hsd"
	for cmdline, want := range map[string]string{
		"console=tty0 lcm=" + glass + " fps=6000 nt35521_id=2 androidboot.serialno=G0000TEST": glass + " (id 2)",
		"lcm=" + glass + "\n":        glass,
		"console=ttyS0 nt35521_id=2": "",
		"":                           "",
	} {
		if got := screenTypeOf(cmdline); got != want {
			t.Errorf("%q: %q, want %q", cmdline, got, want)
		}
	}
	// The download's redactor leaves it whole.
	if got := redact.New().Text(glass + " (id 2)"); got != glass+" (id 2)" {
		t.Errorf("redacted to %q", got)
	}
}
