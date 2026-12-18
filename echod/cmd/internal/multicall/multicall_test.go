package multicall

import (
	"bytes"
	"strings"
	"testing"
)

// fake puts stand-ins in the table for one test and restores it after.
func fake(t *testing.T, ran *[]string) {
	t.Helper()
	saved := programs
	programs = map[string]Main{}
	for _, n := range Names {
		n := n
		programs[n] = func(args []string) int {
			*ran = append(*ran, n+" "+strings.Join(args, " "))
			return 7
		}
	}
	t.Cleanup(func() { programs = saved })
}

func TestDispatchOnTheNameRunAs(t *testing.T) {
	var ran []string
	fake(t, &ran)
	for _, tc := range []struct {
		argv    []string
		handled bool
		want    string
	}{
		{[]string{"/usr/local/bin/btbridge", "-bdaddr", "idme"}, true, "btbridge -bdaddr idme"},
		{[]string{"btbridge"}, true, "btbridge "},
		{[]string{"/usr/local/bin/ubiblock", "create", "/dev/ubi0_9"}, true, "ubiblock create /dev/ubi0_9"},
		{[]string{"/usr/local/bin/echod", "ubiblock", "remove", "/dev/ubi0_9"}, true, "ubiblock remove /dev/ubi0_9"},
		{[]string{"echod", "btbridge", "-h"}, true, "btbridge -h"},
		// echod's own command lines, and names that only look like a program's.
		{[]string{"/usr/local/bin/echod"}, false, ""},
		{[]string{"/usr/local/bin/echod", "run", "btbridge"}, false, ""},
		{[]string{"/usr/local/bin/echod", "--config", "ubiblock"}, false, ""},
		{[]string{"/usr/local/bin/btbridge2"}, false, ""},
		{[]string{"/usr/local/bin/ubiblock.old"}, false, ""},
		{nil, false, ""},
	} {
		ran = nil
		var stderr bytes.Buffer
		code, handled := Run(tc.argv, &stderr)
		if handled != tc.handled {
			t.Errorf("Run(%q) handled = %v, want %v", tc.argv, handled, tc.handled)
			continue
		}
		if !handled {
			if len(ran) != 0 || code != 0 {
				t.Errorf("Run(%q) ran %q (status %d), want echod itself", tc.argv, ran, code)
			}
			continue
		}
		if code != 7 || len(ran) != 1 || ran[0] != tc.want {
			t.Errorf("Run(%q) = %d, ran %q, want %q", tc.argv, code, ran, tc.want)
		}
	}
}

// A program the build does not carry is refused by name: never taken for echod, which would start a
// second daemon under btbridge's name at every boot.
func TestAProgramNotCarriedIsRefused(t *testing.T) {
	saved := programs
	programs = map[string]Main{"ubiblock": func([]string) int { return 0 }}
	t.Cleanup(func() { programs = saved })
	var stderr bytes.Buffer
	code, handled := Run([]string{"/usr/local/bin/btbridge", "-h"}, &stderr)
	if !handled || code != 127 {
		t.Fatalf("Run(btbridge) = %d, %v; want 127, handled", code, handled)
	}
	if !strings.Contains(stderr.String(), "does not carry btbridge (it carries: ubiblock)") {
		t.Errorf("said %q", stderr.String())
	}
}
