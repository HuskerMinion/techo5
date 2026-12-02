package setup

import (
	"fmt"
	"html"
	"net/http"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/diag"
)

// Variables for unit tests.
var (
	storageState          = diag.FilesystemStatus
	scheduleStorageCheck  = diag.ScheduleFilesystemCheck
	cancelStorageCheck    = diag.CancelFilesystemCheck
	checkAndRebootStorage = func() error { return diag.CheckFilesystemAfter(2 * time.Second) }
)

func init() {
	saves["fsck-next"] = func(*http.Request) string {
		if err := scheduleStorageCheck(); err != nil {
			return err.Error()
		}
		return ""
	}
	saves["fsck-cancel"] = func(*http.Request) string {
		if err := cancelStorageCheck(); err != nil {
			return err.Error()
		}
		return ""
	}
	saves["fsck-reboot"] = func(*http.Request) string {
		if err := checkAndRebootStorage(); err != nil {
			return err.Error()
		}
		return ""
	}
}

// storageSection shows userdata's ext4 error count and lets the owner schedule a full boot-time check
// or reboot to run it right away. Omitted where /data is not ext4 or has no Linux boot check.
func storageSection(w http.ResponseWriter, token string) {
	st := storageState()
	if !st.CanCheck {
		return
	}
	sectionOpen(w, "storage", tr("web_storage_title"), storageSummary(st)...)
	switch {
	case st.Errors == 1:
		fmt.Fprintf(w, `<p class="bad">%s</p>`, tr("web_storage_errors_one"))
	case st.Errors > 1:
		fmt.Fprintf(w, `<p class="bad">%s</p>`, trf("web_storage_errors_many_d", st.Errors))
	default:
		fmt.Fprintf(w, `<p style="margin:0">%s</p>`, tr("web_storage_healthy"))
	}
	switch {
	case strings.HasPrefix(st.BootStatus, "failed"):
		fmt.Fprintf(w, `<p class="bad">%s</p>`, trf("web_storage_boot_failed_s", html.EscapeString(st.BootStatus)))
	case st.BootStatus == "repaired":
		fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_storage_boot_repaired"))
	case st.BootStatus == "checked":
		fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_storage_boot_checked"))
	}
	if st.Scheduled {
		fmt.Fprintf(w, `<p>%s</p><div class="btns">`, tr("web_storage_scheduled"))
		fmt.Fprint(w, `<form method="post" action="/setup/save">`)
		hidden(w, token, "fsck-reboot")
		fmt.Fprintf(w, `<button type="submit">%s</button></form>`, tr("web_storage_reboot_now"))
		fmt.Fprint(w, `<form method="post" action="/setup/save">`)
		hidden(w, token, "fsck-cancel")
		fmt.Fprintf(w, `<button type="submit" class="quiet">%s</button></form></div>`, tr("web_cancel"))
	} else {
		fmt.Fprint(w, `<div class="btns"><form method="post" action="/setup/save">`)
		hidden(w, token, "fsck-next")
		fmt.Fprintf(w, `<button type="submit" class="quiet">%s</button></form>`, tr("web_storage_check_next"))
		fmt.Fprint(w, `<form method="post" action="/setup/save">`)
		hidden(w, token, "fsck-reboot")
		fmt.Fprintf(w, `<button type="submit">%s</button></form></div>`, tr("web_storage_check_reboot"))
	}
	fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_storage_note"))
	sectionClose(w)
}

func storageSummary(st diag.FilesystemState) []string {
	var out []string
	switch {
	case st.Errors == 1:
		out = append(out, tr("web_storage_sum_error_one"))
	case st.Errors > 1:
		out = append(out, trf("web_storage_sum_errors_d", st.Errors))
	case st.BootStatus == "repaired":
		out = append(out, tr("web_storage_sum_repaired"))
	default:
		out = append(out, tr("web_storage_sum_healthy"))
	}
	if st.Scheduled {
		out = append(out, tr("web_storage_sum_scheduled"))
	}
	return out
}

func statusStorage(w http.ResponseWriter) {
	st := storageState()
	if !st.CanCheck || st.Errors <= 0 {
		return
	}
	if st.Errors == 1 {
		statusSaid(w, "bad", tr("web_status_storage_error_one"))
		return
	}
	statusSaid(w, "bad", trf("web_status_storage_errors_d", st.Errors))
}
