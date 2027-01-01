package firstrun

import (
	"os"
	"path/filepath"
	"testing"
)

// A reset clears the logs where the board keeps them, which is not the state directory but on a Panel (#1368),
// and the daemon goes on in the log it has open.
func TestAResetEmptiesTheLogs(t *testing.T) {
	fresh(t)
	logs := filepath.Dir(logPath)
	kept := filepath.Join(logs, "wpa_supplicant.conf")
	emptied := []string{logPath, filepath.Join(logs, "boot.log"), bootLog}
	older := logPath + ".1"
	for _, p := range append([]string{kept, older, resetPath()}, emptied...) {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("the old home\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The daemon's own output, as techo5-run opens it.
	out, err := os.OpenFile(logPath, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()

	BeforeConfig()

	for _, p := range emptied {
		if b, err := os.ReadFile(p); err != nil || len(b) != 0 {
			t.Errorf("%s holds %q (err %v), want it there and empty", p, b, err)
		}
	}
	if _, err := os.Stat(older); !os.IsNotExist(err) {
		t.Errorf("the older part is still there (err %v)", err)
	}
	if b, _ := os.ReadFile(kept); len(b) == 0 {
		t.Error("a file that is no log was emptied")
	}
	if _, err := out.WriteString("first line of the new home\n"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(logPath); string(b) != "first line of the new home\n" {
		t.Errorf("the log goes on as %q", b)
	}
}

// A start with no reset asked for leaves the logs alone.
func TestAnOrdinaryStartKeepsTheLogs(t *testing.T) {
	fresh(t)
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	BeforeConfig()
	if b, _ := os.ReadFile(logPath); string(b) != "mine\n" {
		t.Errorf("the log holds %q", b)
	}
}

// A Panel keeps its logs in the state directory itself: they are cleared the same way there.
func TestAResetEmptiesLogsInTheStateDirectory(t *testing.T) {
	dir := fresh(t)
	logPath, bootLog = filepath.Join(dir, "techo5.log"), filepath.Join(dir, "boot.log")
	for _, p := range []string{logPath, logPath + ".1", bootLog, resetPath()} {
		if err := os.WriteFile(p, []byte("the old home\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	BeforeConfig()
	for _, p := range []string{logPath, bootLog} {
		if b, err := os.ReadFile(p); err != nil || len(b) != 0 {
			t.Errorf("%s holds %q (err %v), want it there and empty", filepath.Base(p), b, err)
		}
	}
	if _, err := os.Stat(logPath + ".1"); !os.IsNotExist(err) {
		t.Errorf("the older part is still there (err %v)", err)
	}
}
