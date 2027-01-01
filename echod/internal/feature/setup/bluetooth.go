package setup

import (
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/feature/btaudio"
)

// secureConnSetting is the part of btaudio the section uses: Secure Connections, and Bluetooth sets
// the volume.
type secureConnSetting interface {
	SecureConnectionsHere() bool
	SecureConnections() bool
	SetSecureConnections(on bool) error
	AudioHere() bool
	SetsVolume() bool
	SetSetsVolume(on bool) error
}

// btInputSetting is the optional controller/keyboard pairing surface implemented by *btaudio.Feature
// on builds with a screen.
type btInputSetting interface {
	InputsHere() bool
	State() btaudio.State
	SetPairing(on bool)
	Choose(address string)
	ForgetInput(address string)
}

// secureConns is btaudio's setting. A variable for the tests, which leave btaudio unstarted: Get
// starts its Secure Connections loop, which reads the config the other tests swap.
var secureConns = func() secureConnSetting { return btaudio.Get() }

// bluetoothSection is the controller's Secure Connections (#183): on, as it comes, and off for a phone
// that pairs and is dropped a second or two later. On every device that offers it, the Dot too, whose
// only place for it besides Home Assistant this is. Not on athena on mainline or the Echo Pop, which have it off for good.
//
// And Bluetooth sets the volume (#245): on, as it comes, a phone's volume slider is the device's volume;
// off, the device keeps its own. On every device a phone plays to, athena on mainline too; not on a
// panel, whose Bluetooth is Android's.
//
// On devices with a screen, it also lists paired Bluetooth game controllers and keyboards and lets the
// owner pair or forget them (giving Echo Spot a device picker and keyboard passkey readout).
func bluetoothSection(w http.ResponseWriter, token string) {
	bt := secureConns()
	sc, vol := bt.SecureConnectionsHere(), bt.AudioHere()
	inCtl, hasIn := bt.(btInputSetting)
	inputs := hasIn && inCtl.InputsHere()
	if !sc && !vol && !inputs {
		return
	}
	sectionOpen(w, "bluetooth", tr("web_bluetooth_title"), bluetoothSummary(bt, sc, vol)...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "bluetooth")
	if vol && phoneWindow != nil {
		action, label := "start", tr("cast_pair_a_phone")
		if phoneWindow() {
			action, label = "stop", tr("bluetooth_pairing")+" · "+tr("web_cancel")
		}
		fmt.Fprintf(w, `<p><button type="submit" name="btphone" value="%s">%s</button></p>`, action, html.EscapeString(label))
	}
	if vol {
		fmt.Fprintf(w, `
	 <p><label><input type="checkbox" name="setsvolume" value="yes" style="width:auto"%s> %s</label></p>
	 <p class="note">%s</p>`, checkedIf(bt.SetsVolume()), tr("web_bluetooth_sets_volume"), tr("web_bluetooth_sets_volume_note"))
	}
	if sc {
		fmt.Fprintf(w, `
	 <p><label><input type="checkbox" name="sc" value="yes" style="width:auto"%s> %s</label></p>
	 <p class="note">%s</p>
	 <p class="note">%s</p>`, checkedIf(bt.SecureConnections()), tr("web_bluetooth_secure_connections"),
			tr("web_bluetooth_secure_connections_note"), tr("web_bluetooth_restarts"))
	}
	if vol || sc {
		fmt.Fprintf(w, `
	 <p><button type="submit">%s</button></p>`, tr("web_save"))
	}
	if inputs {
		renderBluetoothInputs(w, inCtl.State())
	}
	fmt.Fprint(w, `</form>`)
	sectionClose(w)
}

func renderBluetoothInputs(w http.ResponseWriter, st btaudio.State) {
	fmt.Fprintf(w, `<hr><p><strong>%s</strong></p><p class="note">%s</p>`,
		html.EscapeString(tr("pair_a_new_device")), html.EscapeString(tr("put_it_in_pairing_mode_first")))
	if st.Status != "" && st.Status != "Not connected" {
		fmt.Fprintf(w, `<p class="note"><strong>%s</strong></p>`, html.EscapeString(st.Status))
	}
	if len(st.Inputs) > 0 {
		fmt.Fprint(w, `<ul>`)
		for _, in := range st.Inputs {
			stateWord := tr("not_connected")
			if in.Connected {
				stateWord = tr("ui_bt_connected")
			}
			fmt.Fprintf(w, `<li><strong>%s</strong> (%s) <button type="submit" name="btforget" value="%s">%s</button></li>`,
				html.EscapeString(in.Name), html.EscapeString(stateWord),
				html.EscapeString(in.Address), html.EscapeString(tr("ui_forget")))
		}
		fmt.Fprint(w, `</ul>`)
	}
	if st.Pairing {
		if len(st.Devices) > 0 {
			fmt.Fprint(w, `<ul>`)
			for _, d := range st.Devices {
				btn := tr("ui_pair")
				if d.Paired {
					btn = tr("connect")
				}
				if d.Busy {
					fmt.Fprintf(w, `<li>%s (%s)</li>`, html.EscapeString(d.Name), html.EscapeString(tr("ui_bt_working")))
				} else {
					fmt.Fprintf(w, `<li>%s <button type="submit" name="btchoose" value="%s">%s</button></li>`,
						html.EscapeString(d.Name), html.EscapeString(d.Address), html.EscapeString(btn))
				}
			}
			fmt.Fprint(w, `</ul>`)
		}
		fmt.Fprintf(w, `<p><button type="submit" name="btpair" value="stop">%s</button></p>`, html.EscapeString(tr("done")))
	} else {
		fmt.Fprintf(w, `<p><button type="submit" name="btpair" value="start">%s</button></p>`, html.EscapeString(tr("ui_pair")))
	}
}

// bluetoothSummary is the line on the shut card: the two settings, as far as this device has them.
func bluetoothSummary(bt secureConnSetting, sc, vol bool) []string {
	var out []string
	if vol {
		if bt.SetsVolume() {
			out = append(out, tr("web_bluetooth_sum_sets_volume"))
		} else {
			out = append(out, tr("web_bluetooth_sum_own_volume"))
		}
	}
	if sc {
		if bt.SecureConnections() {
			out = append(out, tr("web_bluetooth_sum_sc_on"))
		} else {
			out = append(out, tr("web_bluetooth_sum_sc_off"))
		}
	}
	return out
}

var phoneWindow func() bool
var phoneRequest func(bool) bool

// RegisterPhonePairing connects the Pop's physical and web controls to the same radio handoff.
func RegisterPhonePairing(active func() bool, request func(bool) bool) {
	phoneWindow, phoneRequest = active, request
}

func saveBluetooth(r *http.Request) string {
	bt := secureConns()
	sc, vol := bt.SecureConnectionsHere(), bt.AudioHere()
	inCtl, hasIn := bt.(btInputSetting)
	inputs := hasIn && inCtl.InputsHere()
	if !sc && !vol && !inputs {
		return tr("web_bluetooth_no_such_setting")
	}
	if action := r.PostFormValue("btphone"); action != "" {
		if !vol || phoneRequest == nil || (action != "start" && action != "stop") {
			return tr("web_bluetooth_no_such_setting")
		}
		if !phoneRequest(action == "start") {
			return tr("web_bluetooth_could_not_save")
		}
		return ""
	}
	if inputs {
		if pair := strings.TrimSpace(r.PostFormValue("btpair")); pair != "" {
			inCtl.SetPairing(pair == "start")
			slog.Info("setup page: bluetooth pairing toggled", "on", pair == "start")
			return ""
		}
		if addr := strings.TrimSpace(r.PostFormValue("btchoose")); addr != "" {
			inCtl.Choose(addr)
			slog.Info("setup page: bluetooth device chosen", "address", addr)
			return ""
		}
		if addr := strings.TrimSpace(r.PostFormValue("btforget")); addr != "" {
			inCtl.ForgetInput(addr)
			slog.Info("setup page: bluetooth input forgotten", "address", addr)
			return ""
		}
	}
	if vol {
		if on := r.PostFormValue("setsvolume") == "yes"; on != bt.SetsVolume() {
			if err := bt.SetSetsVolume(on); err != nil {
				return tr("web_bluetooth_could_not_save")
			}
			slog.Info("setup page: bluetooth sets the volume set", "on", on)
		}
	}
	if sc {
		if on := r.PostFormValue("sc") == "yes"; on != bt.SecureConnections() {
			if err := bt.SetSecureConnections(on); err != nil {
				return tr("web_bluetooth_could_not_save")
			}
			slog.Info("setup page: bluetooth secure connections set", "on", on)
		}
	}
	return ""
}
