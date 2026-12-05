package polarui

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
)

const (
	scanFor = 20 * time.Second
	// More than the join itself waits (wifi.Join's minute), so that it is the one to give up and say why.
	joinFor = 75 * time.Second
)

type wifiState struct {
	networks []wifi.Network
	status   wifi.Status
	busy     string // what is being done, "" for nothing
	problem  string
	saved    []string // the networks whose password the device keeps
	// forgetting shows the saved networks to forget one, and sure is the one tapped once.
	forgetting bool
	sure       string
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
		saved := wifi.Saved()
		u.mu.Lock()
		u.wifi.busy, u.wifi.status, u.wifi.networks, u.wifi.saved = "", status, networks, saved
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

// wifiPick joins a network: with what is kept for it, else asking first for what it wants. A password
// that has changed since is put right by forgetting the network and joining it again.
func (u *UI) wifiPick(n wifi.Network) {
	u.mu.Lock()
	saved := slices.Contains(u.wifi.saved, n.SSID)
	u.mu.Unlock()
	switch {
	case saved:
		u.wifiJoin(n.SSID, func(ctx context.Context) error { return wifi.Rejoin(ctx, n.SSID) })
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

// wifiForgetting shows the saved networks, or goes back to the ones found.
func (u *UI) wifiForgetting(on bool) {
	u.mu.Lock()
	u.wifi.forgetting, u.wifi.sure, u.wifi.problem = on, "", ""
	u.mu.Unlock()
	u.wake()
}

// wifiForget forgets a saved network on its second tap: forgetting the one in use drops the device
// off the network.
func (u *UI) wifiForget(name string) {
	u.mu.Lock()
	if u.wifi.busy != "" || u.wifi.sure != name {
		u.wifi.sure = name
		u.mu.Unlock()
		u.wake()
		return
	}
	u.wifi.busy, u.wifi.sure, u.wifi.problem = word("Forgetting ", "Rimozione di ")+name, "", ""
	u.mu.Unlock()
	safe.Go("wifi forget from the screen", func() {
		ctx, cancel := context.WithTimeout(context.Background(), scanFor)
		defer cancel()
		err := wifi.Forget(ctx, name)
		saved := wifi.Saved()
		u.mu.Lock()
		u.wifi.busy, u.wifi.saved = "", saved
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

// savedList is the Wi-Fi page while a network is being forgotten.
func (u *UI) savedList(w wifiState) *screenOf {
	s := newScreen("list", word("Saved networks", "Reti salvate"))
	s.Text, s.Note = w.busy, w.problem
	if s.Note == "" && len(w.saved) == 0 {
		s.Note = word("No saved networks", "Nessuna rete salvata")
	}
	for _, name := range w.saved {
		detail := word("Tap to forget", "Tocca per dimenticare")
		switch {
		case w.sure == name && w.status.Connected && w.status.SSID == name:
			detail = word("In use: tap again to disconnect and forget", "In uso: tocca ancora per scollegare e dimenticare")
		case w.sure == name:
			detail = word("Tap again to forget", "Tocca ancora per dimenticare")
		}
		s.row(name, detail, w.sure == name, func() { u.wifiForget(name) })
	}
	s.button("back", word("Back", "Indietro"), "", func() { u.wifiForgetting(false) })
	return s
}

// networkList is the Wi-Fi page's lines.
func (u *UI) networkList(title string) *screenOf {
	u.mu.Lock()
	w := u.wifi
	u.mu.Unlock()
	if w.forgetting {
		return u.savedList(w)
	}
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
		switch {
		case slices.Contains(w.saved, n.SSID):
			detail += word("  saved", "  salvata")
		case n.Secured:
			detail += word("  secured", "  protetta")
		}
		s.row(n.SSID, detail, w.status.Connected && n.SSID == w.status.SSID, func() { u.wifiPick(n) })
	}
	s.button("scan", word("Search again", "Cerca ancora"), "", u.wifiScan)
	if len(w.saved) > 0 {
		s.button("saved", word("Forget", "Dimentica"), "", func() { u.wifiForgetting(true) })
	}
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
	s.button("close", word("Close", "Chiudi"), "primary", func() { u.wifiForgetting(false); u.close() })
	return s
}
