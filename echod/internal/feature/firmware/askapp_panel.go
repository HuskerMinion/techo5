//go:build panel

package firmware

import (
	"log/slog"
	"strconv"
	"strings"
	"unicode/utf8"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/panelctl"
)

// askApp has the panel app look for an update: the app carries this daemon and is updated as a whole,
// from the release server it was built for. A check only reports what the server offers ("update
// check"); an install looks again and installs a newer build if there is one ("update install"), which
// is Home Assistant's Install, or the night's automatic install (autoLoop) when that is switched on.
func askApp(install bool) {
	if install {
		// A new attempt: the last one's failure no longer says how things stand.
		Get().clearFailed()
		tellApp("update install")
		return
	}
	tellApp("update check")
}

// tellApp is the control line, set apart so a test can read what the app is asked.
var tellApp = panelctl.Tell

// The app answers every check, and each new connection, with "update <running> [offered]": the app's
// versions, which are this daemon's too (build-apk.sh stamps the same one into both). An install
// Android turned down comes back as "update failed <status> [message]": PackageInstaller's status code
// and its message, which can be several words or none.
func init() {
	panelctl.Handle("update", func(args []string) {
		if len(args) == 0 {
			return
		}
		if args[0] == "failed" {
			Get().appFailed(args[1:])
			return
		}
		Get().appSays(args[0], args[len(args)-1])
	})
}

func (u *Firmware) appSays(running, offered string) {
	offered = "v" + strings.TrimPrefix(offered, "v")
	latest := layout.Version
	u.mu.Lock()
	u.appOffered = ""
	if offered != "v"+strings.TrimPrefix(running, "v") {
		u.appOffered, latest = offered, offered
	}
	u.mu.Unlock()
	u.entity.Set(esphome.UpdateState{CurrentVersion: layout.Version, LatestVersion: latest, Title: "TECHO5 Panel"})
}

// appFailed is Android's answer to an install the app committed, when it is not a success: logged in
// full, and kept short for the Updates row and the setup page (Failed).
func (u *Firmware) appFailed(args []string) {
	status, message := "", ""
	if len(args) > 0 {
		status, message = args[0], strings.Join(args[1:], " ")
	}
	why := failedReason(status, message)
	if VerifierBlocked(why) {
		slog.Warn("updates: the panel app's install failed: an app verifier blocked it (Meta's app verifier on a Portal, Play Protect elsewhere); see the panel's docs/install.md",
			"status", status, "message", message)
	} else {
		slog.Warn("updates: the panel app's install failed", "status", status, "message", message)
	}
	u.mu.Lock()
	u.failed = why
	u.mu.Unlock()
	if u.status != nil {
		u.Settled(EventFailed, "installing the panel app's update failed: "+why)
	}
}

// failedReason is a failed install's reason in a few words: Android's INSTALL_ code when the message
// has one (INSTALL_FAILED_VERIFICATION_FAILURE), else the message cut short, else the status code.
func failedReason(status, message string) string {
	for _, w := range strings.FieldsFunc(message, func(r rune) bool {
		return r == ' ' || r == ':' || r == ',' || r == ';' || r == '[' || r == ']' || r == '(' || r == ')'
	}) {
		if strings.HasPrefix(w, "INSTALL_") {
			return w
		}
	}
	if message = strings.TrimSpace(message); message != "" && message != "null" {
		const most = 60
		if utf8.RuneCountInString(message) > most {
			message = string([]rune(message)[:most-1]) + "…"
		}
		return message
	}
	if n, err := strconv.Atoi(status); err == nil {
		return "status " + strconv.Itoa(n)
	}
	return "status unknown"
}

// clearFailed forgets the last install's failure: only the panel's app reports one of its own.
func (u *Firmware) clearFailed() {
	u.mu.Lock()
	u.failed = ""
	u.mu.Unlock()
}
