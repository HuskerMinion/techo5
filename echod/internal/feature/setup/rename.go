package setup

import (
	"log/slog"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/lib/unseen"
	"github.com/HuskerMinion/techo5/echod/internal/update"
)

// Renaming a device.
//
// Home Assistant keys its entities on the device's MAC address, so a renamed device is the same
// device to it: the entity ids it was given stay, and automations naming them keep working. What
// changes is what Home Assistant shows, and that the entity ids stop looking like the name — enough
// to be told about, which is what the box on the page is for.
//
// On a device that has never met a Home Assistant there is nothing to think about at all, and naming
// one before it is handed to somebody is exactly what this is for.

// nameLimit is what the installer allows too, in characters rather than bytes: one line, short enough for
// the screen.
const nameLimit = 31

// rename writes the new name and restarts, since the name is announced when the daemon starts.
// It reports what was wrong, or empty when the device is on its way back up.
func rename(to string, acknowledged bool) string {
	to = strings.TrimSpace(to)
	switch {
	case to == "":
		return tr("web_rename_needs_name")
	case !utf8.ValidString(to):
		return tr("web_rename_utf8")
	case utf8.RuneCountInString(to) > nameLimit:
		return trf("web_rename_too_long_d", nameLimit)
	case strings.ContainsAny(to, "\n\r\t"):
		return tr("web_rename_one_line")
	case strings.IndexFunc(to, unseen.Rune) >= 0:
		return tr("web_rename_unseen")
	case to == config.Get().Device.Name:
		return tr("web_rename_same")
	case !acknowledged:
		return tr("web_rename_tick")
	}
	if err := os.WriteFile(layout.NamePath, []byte(to+"\n"), 0o644); err != nil {
		return trf("web_rename_write_failed_s", err.Error())
	}
	slog.Warn("device renamed from the setup page; restarting to announce it",
		"from", config.Get().Device.Name, "to", to)

	// Long enough for the page to answer, so whoever asked sees that it worked rather than a
	// connection that died mid-request.
	// The daemon restarts, not the device: the name is only the daemon's, and a reboot would bypass the
	// supervisor and roll back an update still on trial.
	safe.Go("restart after rename", func() {
		time.Sleep(3 * time.Second)
		update.Restart("renamed")
	})
	return ""
}
