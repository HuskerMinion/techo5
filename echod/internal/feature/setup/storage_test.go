package setup

import (
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/diag"
)

func TestStorageSectionAndStatusWarning(t *testing.T) {
	oldState := storageState
	oldSched, oldCancel, oldReboot := scheduleStorageCheck, cancelStorageCheck, checkAndRebootStorage
	t.Cleanup(func() {
		storageState = oldState
		scheduleStorageCheck, cancelStorageCheck, checkAndRebootStorage = oldSched, oldCancel, oldReboot
	})

	cur := diag.FilesystemState{
		Supported:  true,
		CanCheck:   true,
		Device:     "mmcblk0p16",
		Errors:     332,
		BootStatus: "repaired",
	}
	storageState = func() diag.FilesystemState { return cur }
	scheduleStorageCheck = func() error { cur.Scheduled = true; return nil }
	cancelStorageCheck = func() error { cur.Scheduled = false; return nil }
	var rebootAsked bool
	checkAndRebootStorage = func() error { cur.Scheduled = true; rebootAsked = true; return nil }

	f, c := in(t)

	// Status tab shows a warning when errors > 0 and links to System's Storage card.
	status := get(f, "/setup?tab=status", c).Body.String()
	if !strings.Contains(status, "332 filesystem errors recorded") || !strings.Contains(status, "open=storage#sec-storage") {
		t.Errorf("Status missing storage error warning: %s", first(status))
	}

	// System tab draws the Storage card with the error count and boot repair note.
	sys := get(f, "/setup?tab=system&open=storage", c).Body.String()
	for _, want := range []string{`id="sec-storage" open`, "332 errors", "repaired userdata", "Check on next boot", "Check now and reboot"} {
		if !strings.Contains(sys, want) {
			t.Errorf("System Storage card missing %q", want)
		}
	}

	// Find matches the Storage card by keyword ("e2fsck").
	if names, tabs, _ := found(t, f, c, "e2fsck"); !has(names, "storage") || tabs["storage"] != "system" {
		t.Errorf("find e2fsck = %v (%v), want storage on system", names, tabs)
	}

	// Schedule next-boot check, then cancel it, then reboot to check now.
	to := post(t, f, c, url.Values{"what": {"fsck-next"}})
	if to.Query().Get("saved") != "scheduled" || to.Query().Get("at") != "storage" || !cur.Scheduled {
		t.Fatalf("fsck-next -> %s scheduled=%t", to, cur.Scheduled)
	}
	afterSched := get(f, to.RequestURI(), c).Body.String()
	if !strings.Contains(afterSched, "Scheduled for the next boot.") || !strings.Contains(afterSched, `value="fsck-cancel"`) {
		t.Error("scheduled state not shown on Storage card")
	}

	to = post(t, f, c, url.Values{"what": {"fsck-cancel"}})
	if to.Query().Get("saved") != "canceled" || cur.Scheduled {
		t.Fatalf("fsck-cancel -> %s scheduled=%t", to, cur.Scheduled)
	}

	to = post(t, f, c, url.Values{"what": {"fsck-reboot"}})
	if to.Query().Get("saved") != "restarting" || !rebootAsked {
		t.Fatalf("fsck-reboot -> %s rebootAsked=%t", to, rebootAsked)
	}

	// Refused reboot (for example during an active update) reports the problem in the Storage card.
	checkAndRebootStorage = func() error { return errors.New("update: an install is already running") }
	to = post(t, f, c, url.Values{"what": {"fsck-reboot"}})
	if !strings.Contains(to.Query().Get("problem"), "install is already running") || to.Query().Get("at") != "storage" {
		t.Errorf("refused fsck-reboot -> %s", to)
	}
}
