package setup

import (
	"fmt"
	"log/slog"
	"net/http"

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

// secureConns is btaudio's setting. A variable for the tests, which leave btaudio unstarted: Get
// starts its Secure Connections loop, which reads the config the other tests swap.
var secureConns = func() secureConnSetting { return btaudio.Get() }

// bluetoothSection is the controller's Secure Connections (#183): on, as it comes, and off for a phone
// that pairs and is dropped a second or two later. On every device that offers it, the Dot too, whose
// only place for it besides Home Assistant this is. Not on athena on mainline, which has it off for good.
//
// And Bluetooth sets the volume (#245): on, as it comes, a phone's volume slider is the device's volume;
// off, the device keeps its own. On every device a phone plays to, athena on mainline too; not on a
// panel, whose Bluetooth is Android's.
func bluetoothSection(w http.ResponseWriter, token string) {
	bt := secureConns()
	sc, vol := bt.SecureConnectionsHere(), bt.AudioHere()
	if !sc && !vol {
		return
	}
	sectionOpen(w, "bluetooth", tr("web_bluetooth_title"), bluetoothSummary(bt, sc, vol)...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "bluetooth")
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
	fmt.Fprintf(w, `
	 <p><button type="submit">%s</button></p></form>`, tr("web_save"))
	sectionClose(w)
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

func saveBluetooth(r *http.Request) string {
	bt := secureConns()
	sc, vol := bt.SecureConnectionsHere(), bt.AudioHere()
	if !sc && !vol {
		return tr("web_bluetooth_no_such_setting")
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
