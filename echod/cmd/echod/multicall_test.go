//go:build linux

package main

import (
	"os"
	"os/exec"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/cmd/internal/multicall"
)

// run starts this test binary, which links every package echod does, under another program's name, the
// way a hard link to echod starts it.
func run(t *testing.T, args ...string) (int, string) {
	t.Helper()
	cmd := &exec.Cmd{Path: os.Args[0], Args: args, Env: []string{"PATH=/usr/bin:/bin"}}
	out, err := cmd.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return code, string(out)
}

// Run as btbridge or ubiblock, echod is that program and nothing else: the program's own output, and
// none of what echod's packages say as they initialize (they build their components in init: the
// speaker's tuning, the privacy switch, the wake words), which would mean they had run first.
func TestRunAsAnotherProgram(t *testing.T) {
	carried := strings.Join(multicall.Carried(), " ")
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"/usr/local/bin/ubiblock"}, 2, "usage: ubiblock create|remove /dev/ubiD_N, or ubiblock update /dev/ubiD_N <image>\n"},
		{[]string{"/usr/local/bin/btbridge", "-h"}, 0, "Usage of btbridge:\n"},
	} {
		code, out := run(t, tc.args...)
		name := tc.args[0][strings.LastIndex(tc.args[0], "/")+1:]
		if !strings.Contains(carried, name) {
			// A build without it refuses by name rather than starting the daemon.
			if code != 127 || !strings.HasPrefix(out, "echod: this build does not carry "+name) {
				t.Errorf("%q: status %d, %q; want the refusal", tc.args, code, out)
			}
			continue
		}
		if code != tc.code || !strings.HasPrefix(out, tc.want) {
			t.Errorf("%q: status %d, %q; want %d and %q", tc.args, code, out, tc.code, tc.want)
		}
		for _, l := range strings.Split(out, "\n") {
			if strings.Contains(l, " INFO ") || strings.Contains(l, " WARN ") || strings.Contains(l, " ERROR ") || strings.Contains(l, "level=") {
				t.Errorf("%q: echod's own packages ran first: %q", tc.args, l)
			}
		}
	}
}

// Run as another program, echod builds none of its components first: no package outside the standard
// library that initializes before the program runs (GODEBUG=inittrace=1 lists each one that has work to
// do) may log, or need echod's components, configuration or board layout, directly or through others:
// that is where a component is registered and built. What may come first is tables computed from
// constants (multicall.go says why the rest comes after).
func TestNoComponentIsBuiltFirst(t *testing.T) {
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go command to list the packages with")
	}
	tags := ""
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			if s.Key == "-tags" {
				tags = s.Value
			}
		}
	}
	list := exec.Command(gobin, "list", "-deps", "-test", "-tags", tags, "-f", "{{.ImportPath}}{{range .Deps}} {{.}}{{end}}", ".")
	out, err := list.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	deps := map[string]map[string]bool{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Fields(l)
		deps[f[0]] = map[string]bool{}
		for _, d := range f[1:] {
			deps[f[0]][d] = true
		}
	}
	const ours = "github.com/HuskerMinion/techo5/echod/cmd/internal/"
	const echod = "github.com/HuskerMinion/techo5/echod/internal/"
	for _, name := range multicall.Names {
		cmd := &exec.Cmd{Path: os.Args[0], Args: []string{"/usr/local/bin/" + name, "-h"},
			Env: []string{"PATH=/usr/bin:/bin", "GODEBUG=inittrace=1"}}
		trace, _ := cmd.CombinedOutput()
		n := 0
		for _, l := range strings.Split(string(trace), "\n") {
			f := strings.Fields(l)
			if len(f) < 2 || f[0] != "init" {
				continue
			}
			n++
			pkg := f[1]
			if !strings.Contains(strings.SplitN(pkg, "/", 2)[0], ".") || strings.HasPrefix(pkg, ours) {
				continue // the standard library, and the programs themselves
			}
			d, known := deps[pkg]
			if !known {
				t.Errorf("%s: %s initialized, and go list -tags %q does not know it", name, pkg, tags)
				continue
			}
			for _, bad := range []string{"log", "log/slog", echod + "component", echod + "config", echod + "layout"} {
				if d[bad] {
					t.Errorf("%s: %s initialized before the program ran, and it needs %s", name, pkg, bad)
				}
			}
		}
		if n == 0 {
			t.Errorf("%s: no inittrace lines in %q", name, trace)
		}
	}
}
