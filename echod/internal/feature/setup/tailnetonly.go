package setup

// Setup page over the tailnet only (#975): a switch, off by default, that keeps the page off the home
// network for a device on a tailnet, where WireGuard already encrypts it. It is a setting, kept in the
// config, and not one opening's like Remote setup:
//   - Off, nothing changes.
//   - On, every time the page opens (the Setup page switch, or the device's settings screen) it opens
//     the way Remote setup does: reachable from the tailnet by the device's address, with the same
//     Let in step, and the page's own paths (/setup and /setup/...) answer 404 to the home network
//     (web.tailnetGate). The announcements, the cameras, the screenshot and the rest of the port are
//     the house's as ever.
//   - It counts only while the device is connected to its tailnet (web.TailnetOnlyActive); with none
//     (first setup, tailnet down, the add-on removed) the page opens on the home network as it always
//     did, so it cannot lock anybody out. It is turned off from Home Assistant, from the Network tab
//     (over the tailnet, as the page is then), or from the Privacy card of the device's own settings
//     screen, which needs neither the tailnet nor the page.
//   - The device's own loopback is not the home network, and is let through.

import (
	"fmt"
	"log/slog"
	"net/http"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
)

func init() { saves["tailnetonly"] = saveTailnetOnly }

// buildTailnetOnly makes the switch.
func (f *Feature) buildTailnetOnly() {
	f.tailnetOnly = &esphome.Switch{
		Base: esphome.Base{
			ObjectID: "setup_tailnet_only",
			Name:     "Setup page over VPN only",
			Icon:     "mdi:shield-lock",
			Category: esphome.CategoryConfig,
		},
		OnCommand: func(on bool) { f.SetTailnetOnly(on) },
	}
}

// Restore puts the switch where the device was left.
func (f *Feature) Restore(c config.Config) {
	f.tailnetOnly.Set(c.SetupPage.TailnetOnly)
	f.replyPlayer.Set(c.Brain.ReplyPlayer)
}

// SetTailnetOnly turns the setting on or off and says so to Home Assistant. Off lets go of the browsers
// that were let in over the tailnet unless Remote setup is still on for them.
func (f *Feature) SetTailnetOnly(on bool) error {
	if err := config.Set().SetupPage().TailnetOnly(on); err != nil {
		f.tailnetOnly.Set(config.Get().SetupPage.TailnetOnly)
		slog.Warn("setup page: the tailnet-only setting was not saved", "err", err)
		return err
	}
	f.tailnetOnly.Set(on)
	slog.Warn("setup page: over the tailnet only", "on", on, "active now", web.TailnetOnlyActive())
	if !on && !f.remote.on.Load() {
		f.remoteOff()
	}
	f.Changed.Emit(struct{}{})
	return nil
}

// tailnetOnlySection is the Network tab's card for the switch: on a build that carries Tailscale.
func tailnetOnlySection(w http.ResponseWriter, token string) {
	if !hasTailnet() {
		return
	}
	on := config.Get().SetupPage.TailnetOnly
	sectionOpen(w, "tailnetonly", tr("web_tailnet_only_title"), tailnetOnlySummary(on, web.TailnetOnlyActive())...)
	state := tr("web_tailnet_only_waiting")
	if web.TailnetOnlyActive() {
		state = tr("web_tailnet_only_active")
	}
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "tailnetonly")
	fmt.Fprintf(w, `
	 <p><label><input type="checkbox" name="on" value="yes" style="width:auto"%s> %s</label></p>
	 <p class="note">%s</p>
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`, checkedIf(on), tr("web_tailnet_only_label"),
		tr("web_tailnet_only_note"), state, tr("web_save"))
	sectionClose(w)
}

// tailnetOnlySummary is the line on the shut card: off, or on and whether it is closing the page to the
// home network now.
func tailnetOnlySummary(on, active bool) []string {
	switch {
	case !on:
		return []string{tr("web_off")}
	case active:
		return []string{tr("web_on")}
	}
	return []string{tr("web_on"), tr("web_tailnet_only_sum_waiting")}
}

func saveTailnetOnly(r *http.Request) string {
	if !hasTailnet() {
		return tr("web_tailscale_none_here")
	}
	if err := Get().SetTailnetOnly(r.PostFormValue("on") == "yes"); err != nil {
		return trf("web_page_could_not_save_it_s", err.Error())
	}
	return ""
}
