package wifi

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/rootonly"
)

type recordedCmd struct {
	name string
	args []string
}

func stubRestartEnv(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	prevLib := keeperLib
	prevPause := restartPause
	prevRun := runCmd
	prevIface := iface
	prevConf := Conf
	prevFlag := setupFlag
	prevOwner := rootonly.Owner

	setupFlag = filepath.Join(dir, "wifi-setup")
	restartPause = time.Millisecond
	Conf = filepath.Join(dir, "wpa_supplicant.conf")
	rootonly.Owner = os.Getuid()

	t.Cleanup(func() {
		keeperLib = prevLib
		restartPause = prevPause
		runCmd = prevRun
		iface = prevIface
		Conf = prevConf
		setupFlag = prevFlag
		rootonly.Owner = prevOwner
		Hold("restart", false)
	})
	return dir
}

func TestRestartRunsKeeperScriptWhenPresent(t *testing.T) {
	dir := stubRestartEnv(t)

	lib := filepath.Join(dir, "techo5-lib.sh")
	if err := os.WriteFile(lib, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatalf("write keeper lib: %v", err)
	}
	if err := os.Chmod(lib, 0o644); err != nil {
		t.Fatalf("chmod keeper lib: %v", err)
	}
	keeperLib = lib
	iface = func() string { return "wlan0" }

	var calls []recordedCmd
	heldDuring := false
	flagDuring := false
	runCmd = func(ctx context.Context, name string, args ...string) (string, error) {
		heldDuring = Held()
		_, err := os.Stat(setupFlag)
		flagDuring = err == nil
		calls = append(calls, recordedCmd{name: name, args: append([]string(nil), args...)})
		return "", nil
	}

	if err := Restart(context.Background()); err != nil {
		t.Fatalf("Restart returned error: %v", err)
	}
	if !heldDuring || !flagDuring {
		t.Errorf("SetupFlag not held while Restart ran: held=%v file=%v", heldDuring, flagDuring)
	}
	if Held() {
		t.Errorf("SetupFlag still held after Restart returned")
	}
	if _, err := os.Stat(setupFlag); !os.IsNotExist(err) {
		t.Errorf("SetupFlag file still present after Restart returned: %v", err)
	}

	want := []string{"-c", keeperRestartScript, "wifi-restart", lib, "wlan0", Conf}
	if len(calls) != 1 || calls[0].name != "/bin/sh" || !slices.Equal(calls[0].args, want) {
		t.Fatalf("unexpected command calls: %+v", calls)
	}
}

func TestRestartDoesNothingWithoutKeeper(t *testing.T) {
	for _, tc := range []struct {
		name      string
		ifName    string
		createLib bool
	}{
		{"no keeper lib on wlan0", "wlan0", false},
		{"non-wlan0 interface even with keeper lib", "mlan0", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := stubRestartEnv(t)
			lib := filepath.Join(dir, "techo5-lib.sh")
			if tc.createLib {
				if err := os.WriteFile(lib, []byte("#!/bin/sh\n"), 0o644); err != nil {
					t.Fatalf("write keeper lib: %v", err)
				}
			}
			keeperLib = lib
			iface = func() string { return tc.ifName }

			var calls []recordedCmd
			runCmd = func(ctx context.Context, name string, args ...string) (string, error) {
				calls = append(calls, recordedCmd{name: name, args: append([]string(nil), args...)})
				return "OK", nil
			}

			if err := Restart(context.Background()); !errors.Is(err, ErrNoRestart) {
				t.Fatalf("Restart = %v, want ErrNoRestart", err)
			}
			if len(calls) != 0 {
				t.Errorf("Restart ran commands without the keeper: %+v", calls)
			}
			if Held() {
				t.Errorf("SetupFlag held after a Restart that did nothing")
			}
		})
	}
}
