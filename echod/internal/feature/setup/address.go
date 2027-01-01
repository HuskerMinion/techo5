//go:build !dot

package setup

import (
	"context"
	"fmt"
	"html"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
)

// addressSection is how the device gets its address on the network: from the router's DHCP, as every
// device starts, or fixed. A new fixed address that does not work, taken by another device or with a
// gateway that does not answer from it, is dropped and the setting in use kept, and this says why.
// Not offered on an image without the techo5-net that tries one, which could save a setting but never
// try it, and not built for the Echo Dot (address_dot.go).
func addressSection(w http.ResponseWriter, token string) {
	if !wifi.Available() || !wifi.AddressSupported() {
		return
	}
	addressForm(w, token, wifi.LoadAddress(), wifi.AddressFallback())
}

// addressForm is the section for a setting, and why the last change was not kept if it was not: apart
// from whether this device offers it, so it can be drawn where there is no Wi-Fi to ask.
func addressForm(w http.ResponseWriter, token string, a wifi.Address, reason string) {
	sectionOpen(w, "address", tr("web_address_title"), addressSummary(a, reason)...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "address")
	if reason != "" {
		fmt.Fprintf(w, `<p class="bad">%s</p>`, trf("web_address_not_kept_s", html.EscapeString(reason)))
	}
	checked := func(on bool) string {
		if on {
			return " checked"
		}
		return ""
	}
	dns := a.DNSList()
	if a.Fixed && len(a.DNS) == 1 && a.DNS[0].Equal(a.Gateway) {
		dns = "" // the default, shown as the placeholder
	}
	// The address, gateway and DNS are for a fixed address: the page leaves them out while Automatic is
	// chosen (.fixedonly, tabs.go). They are still sent, and saveAddress ignores them for Automatic.
	fmt.Fprintf(w, `<label><input type="radio" name="mode" value="dhcp"%s> %s</label>
	 <label><input type="radio" name="mode" value="fixed"%s> %s</label>
	 <div class="fixedonly"><label for="address">%s</label>
	 <input id="address" name="address" value="%s" autocomplete="off" placeholder="192.168.1.50/24">
	 <label for="gateway">%s</label>
	 <input id="gateway" name="gateway" value="%s" autocomplete="off" placeholder="192.168.1.1">
	 <label for="dns">DNS</label>
	 <input id="dns" name="dns" value="%s" autocomplete="off" placeholder="%s">
	 <p class="note">%s</p></div>
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`,
		checked(!a.Fixed), tr("web_address_automatic"), checked(a.Fixed), tr("web_address_fixed"), tr("web_address_address"),
		html.EscapeString(a.CIDR()), tr("web_address_gateway"), html.EscapeString(ipString(a)), html.EscapeString(dns),
		trAttr("web_address_dns_placeholder"), tr("web_address_fixed_note"), tr("web_address_change_note"), tr("web_save"))
	sectionClose(w)
}

// addressSummary is the line on the shut card: automatic or fixed, with the fixed address, and when the
// last change was not kept.
func addressSummary(a wifi.Address, reason string) []string {
	out := []string{tr("web_address_sum_automatic")}
	if a.Fixed {
		out = []string{tr("web_address_sum_fixed"), a.CIDR()}
	}
	if reason != "" {
		out = append(out, tr("web_address_sum_not_kept"))
	}
	return out
}

func ipString(a wifi.Address) string {
	if !a.Fixed {
		return ""
	}
	return a.Gateway.String()
}

// applyAfter is how long after the answer the new address is put on, so the browser has the page that
// says where the device went before the connection it came on goes away.
var applyAfter = 2 * time.Second

// saveAddress keeps the address setting and puts it on the interface. It answers the browser itself
// when the device is moving, since the redirect the other settings use would go to the old address;
// handled is false when the usual redirect is still right, with problem saying what was refused.
func saveAddress(w http.ResponseWriter, r *http.Request) (problem string, handled bool) {
	address := r.PostFormValue("address")
	if r.PostFormValue("mode") != "fixed" {
		address = ""
	}
	a, err := wifi.ParseAddress(address, r.PostFormValue("gateway"), r.PostFormValue("dns"))
	if err != nil {
		return err.Error(), false
	}
	if r.PostFormValue("mode") == "fixed" && !a.Fixed {
		return trf("web_address_needs_address_s", "192.168.1.50/24"), false
	}
	if !wifi.AddressSupported() {
		return tr("web_address_unsupported"), false
	}
	if wifi.AddressUnchanged(r.Context(), a) {
		return "", false // the setting in use, and in place: nothing to try, nothing moves
	}
	before := wifi.LoadAddress()
	slog.Info("setup page: network address set", "address", a.String())

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	here := wifi.Current(ctx).Address
	cancel()
	safe.Go("network address", func() {
		time.Sleep(applyAfter)
		if _, err := wifi.ChangeAddress(context.Background(), a); err != nil {
			slog.Warn("setup page: the network address could not be applied", "err", err)
		} else if why := wifi.AddressFallback(); why != "" {
			slog.Warn("setup page: the network address was not kept", "address", a.String(), "reason", why)
		}
	})
	switch {
	case a.Fixed && a.IP.String() == here:
		return "", false // the address it already has: nothing moves
	case !a.Fixed && !before.Fixed:
		return "", false
	}
	head(w)
	fmt.Fprintf(w, `<div class="wrap"><h1>%s</h1><p class="sub">%s</p>`, html.EscapeString(deviceName()), tr("web_setup"))
	if a.Fixed {
		next := "http://" + net.JoinHostPort(a.IP.String(), strconv.Itoa(web.Port)) + "/setup"
		fmt.Fprintf(w, `<p>%s</p>
		 <p>%s</p></div>`, trf("web_address_saved_moves_s", html.EscapeString(a.IP.String())),
			trf("web_address_open_there_s", html.EscapeString(next)))
	} else {
		fmt.Fprintf(w, `<p>%s</p>
		 <p>%s</p></div>`, tr("web_address_saved_dhcp"), tr("web_address_new_address_where"))
	}
	return "", true
}
