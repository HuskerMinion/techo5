//go:build linux && dot

package multicall

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Every Echo Dot build carries both: build-dot-rootfs.py links them to echod on every board but the
// Echo Pop, and checks the binary it is given has them.
func TestTheDotsCarryBothPrograms(t *testing.T) {
	if got := Carried(); !reflect.DeepEqual(got, Names) {
		t.Fatalf("Carried() = %q, want %q", got, Names)
	}
}

// The real programs, through the table: ubiblock's usage (which techo5-dot's tools read for "update")
// and btbridge's -h (which techo5-bt reads for -legacy-advertising) come out as from the standalone ones.
func TestTheRealPrograms(t *testing.T) {
	if os.Getenv("MULTICALL_CHILD") != "" {
		code, _ := Run(strings.Split(os.Getenv("MULTICALL_CHILD"), " "), os.Stderr)
		os.Exit(code)
	}
	for _, tc := range []struct {
		argv string
		code int
		want string
	}{
		{"/usr/local/bin/ubiblock", 2, "ubiblock update /dev/ubiD_N"},
		{"/usr/local/bin/ubiblock create " + filepath.Join(t.TempDir(), "none"), 1, "ubiblock: open"},
		{"/usr/local/bin/btbridge -h", 0, "-legacy-advertising"},
		{"echod btbridge -no-such-flag", 2, "flag provided but not defined"},
	} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestTheRealPrograms$")
		cmd.Env = append(os.Environ(), "MULTICALL_CHILD="+tc.argv)
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		err := cmd.Run()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		if code != tc.code || !strings.Contains(out.String(), tc.want) {
			t.Errorf("%s: status %d, %q; want %d and %q", tc.argv, code, out.String(), tc.code, tc.want)
		}
	}
}
