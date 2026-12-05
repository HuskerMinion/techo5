package polarui

import (
	"context"
	"strconv"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
)

const (
	scanFor = 20 * time.Second
	joinFor = 45 * time.Second
)

type wifiState struct {
	networks []wifi.Network
	status   wifi.Status
	busy     string // what is being done, "" for nothing
	problem  string
}

// wifiScan reads the connection and looks for networks, unless that is already going on.
func (u *UI) wifiScan() {
	u.mu.Lock()
	if u.wifi.busy != "" {
		u.mu.Unlock()
		return
	}
	u.wifi.busy, u.wifi.problem = word("Looking for networks", "Ricerca delle reti"), ""
	u.mu.Unlock()
	safe.Go("wifi scan from the screen", func() {
		ctx, cancel := context.WithTimeout(context.Background(), scanFor)
		defer cancel()
		status := wifi.Current(ctx)
		networks, err := wifi.Scan(ctx)
		u.mu.Lock()
		u.wifi.busy, u.wifi.status, u.wifi.networks = "", status, networks
		if err != nil {
			u.wifi.problem = err.Error()
		}
		u.mu.Unlock()
		u.wake()
	})
}

func (u *UI) wifiJoin(name string, join func(context.Context) error) {
	u.mu.Lock()
	u.wifi.busy, u.wifi.problem = word("Connecting to ", "Connessione a ")+name, ""
	u.mu.Unlock()
	safe.Go("wifi join from the screen", func() {
		ctx, cancel := context.WithTimeout(context.Background(), joinFor)
		defer cancel()
		err := join(ctx)
		u.mu.Lock()
		u.wifi.busy = ""
		if err != nil {
			u.wifi.problem = err.Error()
		}
		u.mu.Unlock()
		if err == nil {
			u.wifiScan()
		}
		u.wake()
	})
}

// wifiPick joins a network, asking first for what it wants.
func (u *UI) wifiPick(n wifi.Network) {
	switch {
	case n.Enterprise:
		u.ask(entryState{title: word("Username for ", "Nome utente per ") + n.SSID, keys: "text", done: func(user string) {
			u.ask(entryState{title: word("Password for ", "Password per ") + n.SSID, keys: "text", masked: true, done: func(password string) {
				u.wifiJoin(n.SSID, func(ctx context.Context) error {
					return wifi.JoinLogin(ctx, n.SSID, wifi.Login{Identity: user, Password: password})
				})
			}})
		}})
	case n.Secured:
		u.ask(entryState{title: word("Password for ", "Password per ") + n.SSID, keys: "text", masked: true, done: func(password string) {
			u.wifiJoin(n.SSID, func(ctx context.Context) error { return wifi.Join(ctx, n.SSID, password) })
		}})
	default:
		u.wifiJoin(n.SSID, func(ctx context.Context) error { return wifi.Join(ctx, n.SSID, "") })
	}
}

// networkList is the Wi-Fi page's lines.
func (u *UI) networkList(title string) *screenOf {
	u.mu.Lock()
	w := u.wifi
	u.mu.Unlock()
	s := newScreen("list", title)
	s.Text = w.busy
	s.Note = w.problem
	if w.status.Connected {
		s.Note = w.status.SSID + "  " + w.status.Address
		if w.problem != "" {
			s.Note = w.problem
		}
	}
	for _, n := range w.networks {
		detail := strconv.Itoa(n.Signal) + " dBm"
		if n.Secured {
			detail += word("  secured", "  protetta")
		}
		s.row(n.SSID, detail, w.status.Connected && n.SSID == w.status.SSID, func() { u.wifiPick(n) })
	}
	s.button("scan", word("Search again", "Cerca ancora"), "", u.wifiScan)
	return s
}

func (u *UI) wifiScreen(time.Time) *screenOf {
	u.mu.Lock()
	up := u.opened.name == "wifi"
	u.mu.Unlock()
	if !up {
		return nil
	}
	s := u.networkList("Wi-Fi")
	s.Modal = true
	s.button("close", word("Close", "Chiudi"), "primary", u.close)
	return s
}
