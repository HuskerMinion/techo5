// Package multicall lets one echod binary be other programs too, chosen by the name it is run as:
// the Echo Dots' root filesystems install /usr/local/bin/btbridge (and on the Echo Dot 5th gen
// /usr/local/bin/ubiblock) as hard links to /usr/local/bin/echod, so those programs share echod's Go
// runtime instead of each carrying their own, which keeps the Dot 5's root filesystem small enough to
// update in place with Fire OS kept (#1073, techo5-dot#113). A hard link, not a symlink: it is a
// regular root-owned file like the rest of /usr/local/bin, and busybox tar, slotctl and
// install-cannoli.py's split all carry it.
//
// The vendor-wake sandbox launcher (cmd/vendorwake-exec) is deliberately not one of them: it parses
// untrusted Fire OS files under limits measured for its own small binary (the extract child's
// RLIMIT_AS, sandbox/config.go), which echod's 43 MB image and its static data would mostly use up,
// and its package boundary (vendorwake/sandbox imports_test.go) keeps the rest of echod out of it.
//
// A build carries the programs its tags give it (programs_dot.go: linux and dot). Run as one of
// Names in a build without it, echod says so and exits 127 rather than starting the daemon a second
// time under the other program's name.
package multicall

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// The choice is made in this package's init, not in echod's main, so that echod's components have not
// been built: several of echod's packages do that in init (the speaker loads its tuning, the privacy
// switch finds its input device, wake words are counted), which a btbridge running beside the daemon
// must not do again, nor hold in memory for as long as it runs. Go initializes packages one at a time,
// each time the first one in import-path order whose imports are all done (the spec, since Go 1.21).
// This package, btbridge and ubiblock import only the standard library, and sit under echod/cmd, which
// sorts before echod/internal: so they run once the standard packages they need are done, before any of
// echod's that also need its configuration, logging or hardware. What runs first is what needs less:
// tables computed from constants, echod's internal/lib and third-party (the locale tables most of all:
// about 3 MB of heap that the Echo Dots' btbridge holds beside its own). cmd/echod's multicall_test.go
// runs the linked binary as each program with GODEBUG=inittrace=1 and checks that.
func init() {
	if code, handled := Run(os.Args, os.Stderr); handled {
		os.Exit(code)
	}
}

// Names is every program an echod can be run as, in every build: the ones a build does not carry are
// refused by name, never taken for echod itself.
// One board's own (programs_lidar.go) are named in its build only.
var Names = append([]string{"btbridge", "ubiblock"}, boardNames...)

// Main is a program's entry point: its arguments without the program name, and its exit status.
type Main func(args []string) int

// programs holds the ones this build carries, by name (programs_dot.go). A package variable, so it is
// set before init below reads it.
var programs = carried()

// Carried reports the programs this build carries, sorted as Names.
func Carried() []string {
	var out []string
	for _, n := range Names {
		if programs[n] != nil {
			out = append(out, n)
		}
	}
	return out
}

func known(name string) bool {
	for _, n := range Names {
		if n == name {
			return true
		}
	}
	return false
}

// Run runs the program argv asks for and reports its exit status, with handled true; handled is false
// when argv is echod's own command line. The program is the base name of argv[0] (a hard link named
// after it), or, run as echod, a first argument naming one (echod btbridge -h).
func Run(argv []string, stderr io.Writer) (code int, handled bool) {
	if len(argv) == 0 {
		return 0, false
	}
	name, args := filepath.Base(argv[0]), argv[1:]
	if !known(name) {
		if len(argv) < 2 || !known(argv[1]) {
			return 0, false
		}
		name, args = argv[1], argv[2:]
	}
	main := programs[name]
	if main == nil {
		have := "none"
		if c := Carried(); len(c) > 0 {
			have = strings.Join(c, ", ")
		}
		fmt.Fprintf(stderr, "echod: this build does not carry %s (it carries: %s)\n", name, have)
		return 127, true
	}
	return main(args), true
}
