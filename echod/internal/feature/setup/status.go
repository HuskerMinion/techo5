package setup

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
	"github.com/HuskerMinion/techo5/echod/internal/feature/firmware"
	"github.com/HuskerMinion/techo5/echod/internal/feature/firstrun"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
)

// The Status tab is where the page opens: whether the device is on its network, whether Home Assistant
// is connected to it, what goes off next, whether it is on a tailnet, what software it runs and whether
// newer is waiting, and when this page closes.
// A device with no screen has nowhere else to say any of it, and on every device these were spread over
// three tabs or not said at all (nothing told whether Home Assistant was connected).
//
// It shows and links; everything it names is changed on its own tab.

// statusHome is whether Home Assistant is connected to the device now; a variable for the tests.
var statusHome = func() bool { return firstrun.HomeConnected() }

// statusSaid is statusLine for a line whose words are one sentence of the page's, what it is about in
// its <strong> with the rest: said is trusted HTML, made here from escaped parts.
func statusSaid(w http.ResponseWriter, dot, said string) {
	fmt.Fprintf(w, `<p class="st"><span class="dot %s"></span><span>%s</span></p>`, dot, said)
}

func statusSection(w http.ResponseWriter) {
	sectionOpen(w, "now", tr("web_status_title"))

	if statusHome() {
		statusSaid(w, "ok", tr("web_status_ha_connected"))
	} else {
		statusSaid(w, "bad", tr("web_status_ha_not_connected"))
	}

	if wifi.Available() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		st := wifi.Current(ctx)
		cancel()
		if st.Connected {
			at, v6 := wifiAt(st.Address)
			statusSaid(w, "ok", trf("web_status_wifi_on_s_s", html.EscapeString(st.SSID), at))
			if v6 != "" {
				statusSaid(w, "ok", v6)
			}
		} else {
			statusSaid(w, "bad", trf("web_status_wifi_off_s", html.EscapeString(st.State)))
		}
	}

	statusAlarms(w, time.Now())
	statusTailnet(w)

	fw := firmware.Get()
	running := trf("web_status_software_s", html.EscapeString(layout.Version))
	switch on, _ := fw.Installing(); {
	case on:
		statusSaid(w, "", running+` `+tr("web_status_software_installing"))
	case fw.Failed() != "":
		statusSaid(w, "bad", running+` `+tr("web_status_software_failed"))
	case fw.Offered() != "":
		statusSaid(w, "", running+` `+trf("web_status_software_offered_s", html.EscapeString(fw.Offered())))
	default:
		statusSaid(w, "ok", running+` `+tr("web_status_software_nothing_newer"))
	}
	statusStorage(w)

	longest := trf("web_d_minutes", int(life/time.Minute))
	if life == time.Hour {
		longest = tr("web_an_hour")
	}
	statusSaid(w, "", trf("web_status_page_closes_d_s_s", int(idle/time.Minute), longest, letInBy()))
	sectionClose(w)
}

// ipv6Addresses is the device's stable IPv6 addresses on its Wi-Fi (wifi.IPv6); a variable for the tests.
var ipv6Addresses = wifi.IPv6

// ipv6Words is the line under the Wi-Fi one with the device's IPv6 addresses, for adding it to a Home
// Assistant that is reached over IPv6 alone (#1063); empty when it has none. Trusted HTML, the addresses
// escaped in it.
func ipv6Words() string {
	a := ipv6Addresses()
	if len(a) == 0 {
		return ""
	}
	return trf("web_wifi_ipv6_s", html.EscapeString(strings.Join(a, ", ")))
}

// wifiAt is what a joined Wi-Fi's line says it is at, escaped, and the IPv6 line to put under it
// (ipv6Words), empty for none. With an IPv4 address, that and the IPv6 line as before; on a network that
// gives no IPv4 address (#1063), the IPv6 addresses themselves and no second line; with neither, "no
// address yet", never an empty "at .".
func wifiAt(ipv4 string) (at, v6 string) {
	if ipv4 != "" {
		return html.EscapeString(ipv4), ipv6Words()
	}
	if a := ipv6Addresses(); len(a) > 0 {
		return html.EscapeString(strings.Join(a, ", ")), ""
	}
	return html.EscapeString(tr("ui_wifi_no_address")), ""
}

// statusAlarms writes what goes off next: the next alarm and the timers running, or that every alarm is
// off, or that nothing is set.
func statusAlarms(w http.ResponseWriter, now time.Time) {
	running := 0
	for _, t := range timer.Get().List(now) {
		if t.Active {
			running++
		}
	}
	timers := ""
	switch {
	case running == 1:
		timers = " " + tr("web_status_a_timer_running")
	case running > 1:
		timers = " " + trf("web_status_d_timers_running", running)
	}
	link := ` ` + tr("web_status_alarms_link")
	v := alarm.Get().View(now)
	switch {
	case v.Ringing != nil:
		statusSaid(w, "", tr("web_status_alarm_ringing")+timers)
	case config.Get().Alarms.AllOff:
		statusSaid(w, "", tr("web_status_alarms_all_off")+timers+link)
	case v.Next != nil:
		statusSaid(w, "", trf("web_status_next_alarm_s_s_s",
			dayWord(v.Next.At, now), clockText(v.Next.At), labelSuffix(v.Next.Label))+timers)
	case running > 0:
		statusSaid(w, "", tr("web_status_no_alarm")+timers)
	default:
		statusSaid(w, "", tr("web_status_no_alarm")+link)
	}
}

// dayWord is the day of at as seen from now: today, tomorrow, the weekday within the week, or the date,
// in the page's language as the screen's clock says them (lib/locale).
func dayWord(at, now time.Time) string {
	day := func(t time.Time) time.Time { y, m, d := t.Date(); return time.Date(y, m, d, 0, 0, 0, 0, t.Location()) }
	days := int(day(at).Sub(day(now)).Hours()/24 + 0.5)
	lang := pageLang()
	switch {
	case days <= 0:
		return locale.Today(lang)
	case days == 1:
		return locale.Tomorrow(lang)
	case days < 7:
		return locale.Weekday(at, lang)
	}
	return locale.LongDate(at, lang)
}
