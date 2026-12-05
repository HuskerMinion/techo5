package polarui

import (
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/firstrun"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timezone"
)

// firstRunScreen is the steps a new unit goes through.
func (u *UI) firstRunScreen(time.Time) *screenOf {
	if !firstrun.Pending() {
		return nil
	}
	step := firstrun.Step()
	next := func() { firstrun.Go(firstrun.After(step)) }
	var s *screenOf
	switch step {
	case firstrun.Language:
		s = newScreen("list", "Language / Lingua")
		for _, l := range []struct{ code, name string }{{"en", "English"}, {"it", "Italiano"}} {
			s.row(l.name, "", config.Get().Screen.Language == l.code, func() {
				if err := firstrun.SetLanguage(l.code); err != nil {
					warn("saving the language failed", err)
					return
				}
				next()
			})
		}
	case firstrun.Wifi:
		u.mu.Lock()
		unread := u.wifi.networks == nil && u.wifi.busy == "" && u.wifi.problem == ""
		u.mu.Unlock()
		if unread {
			u.wifiScan()
		}
		s = u.networkList("Wi-Fi")
		s.button("next", word("Next", "Avanti"), "primary", next)
	case firstrun.Zone:
		s = newScreen("list", word("Time zone", "Fuso orario"))
		current := timezone.Get().Current()
		for _, zone := range timezone.Common {
			s.row(zone, "", zone == current, func() {
				if err := timezone.Get().Choose(zone); err != nil {
					warn("saving the time zone failed", err)
					return
				}
				next()
			})
		}
		s.button("next", word("Next", "Avanti"), "primary", next)
	case firstrun.Name:
		s = newScreen("card", word("Name", "Nome"))
		s.Text = config.Get().Device.Name
		s.button("change", word("Change", "Cambia"), "", func() {
			u.ask(entryState{title: word("Name", "Nome"), value: config.Get().Device.Name, keys: "text", done: func(name string) {
				if name == "" || name == config.Get().Device.Name {
					return
				}
				if problem := firstrun.Rename(name); problem != "" {
					u.ask(entryState{title: word("Name", "Nome"), note: problem, value: name, keys: "text"})
				}
			}})
		})
		s.button("next", word("Next", "Avanti"), "primary", next)
	case firstrun.Home:
		s = newScreen("list", word("Room", "Stanza"))
		for _, room := range firstrun.Rooms {
			s.row(room, "", false, func() {
				if err := firstrun.SetArea(room); err != nil {
					warn("saving the room failed", err)
					return
				}
				next()
			})
		}
		s.button("next", word("Skip", "Salta"), "primary", next)
	case firstrun.Updates:
		s = newScreen("card", word("Updates", "Aggiornamenti"))
		s.Text = word("New versions of Polar are published on its GitHub page.", "Le nuove versioni di Polar sono pubblicate sulla sua pagina GitHub.")
		s.button("next", word("Next", "Avanti"), "primary", next)
	case firstrun.Sound:
		s = newScreen("card", word("Volume", "Volume"))
		s.Text = percent(float64(media.Get().Volume()) / media.VolumeSteps)
		s.button("down", "-", "", func() { media.Get().Adjust(-1) })
		s.button("up", "+", "", func() { media.Get().Adjust(1) })
		s.button("next", word("Next", "Avanti"), "primary", next)
	case firstrun.Done:
		s = newScreen("card", word("All set", "Tutto pronto"))
		s.button("finish", word("Finish", "Fine"), "primary", firstrun.Finish)
	default:
		s = newScreen("card", "Polar")
		s.Text = "Welcome  /  Benvenuto"
		s.button("next", word("Start", "Inizia"), "primary", next)
	}
	if firstrun.HasBack(step) {
		s.button("back", word("Back", "Indietro"), "", func() { firstrun.Go(firstrun.Before(step)) })
	}
	s.Modal = true
	return s
}
