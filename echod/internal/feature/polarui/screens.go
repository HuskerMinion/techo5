package polarui

import (
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/announce"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/houseword"
	"github.com/HuskerMinion/techo5/echod/internal/feature/notify"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/portal"
	"github.com/HuskerMinion/techo5/echod/internal/feature/ring"
	"github.com/HuskerMinion/techo5/echod/internal/feature/security"
	"github.com/HuskerMinion/techo5/echod/internal/feature/setup"
	"github.com/HuskerMinion/techo5/echod/internal/feature/takes"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// opened is what somebody asked to see, until they close it or it has been up long enough.
type opened struct {
	name   string // "" for nothing: "apps", "weather", "music", "radar", "calendar", "todo", "calls", "missed", "wifi"
	until  time.Time
	offset int // the calendar's month, from this one
	hidden map[string]bool
}

// open puts a page up that somebody asked for.
func (u *UI) open(name string) {
	stay := openedFor
	if name == "weather" {
		stay = weatherFor
	}
	u.mu.Lock()
	u.opened.name, u.opened.until, u.opened.offset = name, time.Now().Add(stay), 0
	u.mu.Unlock()
	if name == "wifi" {
		u.wifiScan()
	}
	u.wake()
}

func (u *UI) close() {
	u.mu.Lock()
	u.opened.name = ""
	u.mu.Unlock()
	u.wake()
}

// stay keeps the page somebody is using from closing under their finger.
func (u *UI) stay() {
	u.mu.Lock()
	if u.opened.name != "" && u.opened.name != "weather" {
		u.opened.until = time.Now().Add(openedFor)
	}
	u.mu.Unlock()
	if security.LockSet() {
		security.KeepOpen()
	}
}

func (u *UI) expire(now time.Time) {
	u.mu.Lock()
	defer u.mu.Unlock()
	// The Wi-Fi page stays until it is closed: there may be no other way to the unit.
	if u.opened.name != "" && u.opened.name != "wifi" && u.opened.name != "music" && now.After(u.opened.until) {
		u.opened.name = ""
	}
}

// current is the view to have up, nil for none: the first of these that has something to say.
func (u *UI) current(now time.Time) *screenOf {
	for _, screen := range []func(time.Time) *screenOf{
		u.entryScreen,
		u.firstRunScreen,
		u.wifiScreen,
		u.callScreen,
		u.videoScreen,
		u.cameraScreen,
		u.announcementScreen,
		u.askScreen,
		u.notificationScreen,
		u.updateScreen,
		u.openedScreen,
		u.alertScreen,
		u.portalScreen,
		u.photoScreen,
	} {
		if s := screen(now); s != nil {
			return s
		}
	}
	return nil
}

func (u *UI) callScreen(now time.Time) *screenOf {
	call := phone.Get().State()
	if call.Phase == phone.Idle {
		return nil
	}
	peer := call.Peer
	if peer == "" {
		peer = word("Unknown", "Sconosciuto")
	}
	s := newScreen("card", peer)
	s.Modal = true
	switch {
	case call.Phase == phone.Ringing:
		s.Text = word("Incoming call", "Chiamata in arrivo")
		s.button("answer", word("Answer", "Rispondi"), "primary", func() { go phone.Get().Answer() })
		s.button("hangup", word("Decline", "Rifiuta"), "danger", func() { go phone.Get().Hangup() })
		return s
	case call.Phase == phone.Dialing:
		s.Text = word("Calling", "Chiamata in corso")
	case call.DropIn:
		s.Text = word("Drop-in", "Collegamento diretto")
	default:
		s.Text = word("In call", "In linea") + "  " + elapsed(now.Sub(call.Since))
	}
	s.button("hangup", word("Hang up", "Riaggancia"), "danger", func() { go phone.Get().Hangup() })
	return s
}

func elapsed(d time.Duration) string {
	seconds := int(d.Seconds())
	two := strconv.Itoa(seconds % 60)
	if len(two) < 2 {
		two = "0" + two
	}
	return strconv.Itoa(seconds/60) + ":" + two
}

func (u *UI) announcementScreen(time.Time) *screenOf {
	if announce.Get().Recording() {
		s := newScreen("card", word("Announcement", "Annuncio"))
		s.Text, s.Modal = word("Speak now", "Parla adesso"), true
		s.button("finish", word("Send", "Invia"), "primary", func() { go announce.Get().Finish() })
		s.button("cancel", word("Cancel", "Annulla"), "", func() { announce.Get().Cancel() })
		return s
	}
	m, up := announce.Get().Showing()
	if !up {
		return nil
	}
	s := newScreen("card", m.From)
	s.Text = m.Text
	if s.Text == "" {
		s.Text = word("Voice announcement", "Annuncio vocale")
	}
	s.button("ok", "OK", "primary", func() { announce.Get().Dismiss() })
	return s
}

// askScreen is something waiting for a yes at the device itself: a browser at the setup page, another
// device asking to join, a recording about to start.
func (u *UI) askScreen(time.Time) *screenOf {
	if setup.Get().Waiting() {
		asking := setup.Get().Asking()
		s := newScreen("card", word("Allow this browser?", "Consentire questo browser?"))
		s.Text, s.Modal = word("A browser on your network wants to open the settings page.",
			"Un browser sulla rete vuole aprire la pagina delle impostazioni."), true
		s.button("allow", word("Allow", "Consenti"), "primary", func() {
			u.afterPIN(func() { setup.Get().AllowAsking(asking) })
		})
		s.button("deny", word("Deny", "Nega"), "danger", func() { setup.Get().Answer(false) })
		return s
	}
	if ask := houseword.Get().Asking(); ask.Up() {
		s := newScreen("card", ask.From)
		s.Text, s.Note, s.Modal = word("Join its household? Check the code matches.", "Unirsi al suo gruppo? Controlla che il codice coincida."),
			ask.Code+"   "+ask.Address, true
		s.button("allow", word("Allow", "Consenti"), "primary", func() {
			u.afterPIN(func() { houseword.Get().Allow(ask.ID) })
		})
		s.button("deny", word("Deny", "Nega"), "danger", func() { houseword.Get().Decline(ask.ID) })
		return s
	}
	if card := takes.Get().Card(); card.Up() {
		s := newScreen("card", word("Recording: ", "Registrazione: ")+card.Word)
		s.Modal = true
		if card.Run {
			s.Text = strconv.Itoa(card.Take) + " / " + strconv.Itoa(card.Of)
		}
		if card.Elapsed > 0 || card.Run {
			s.button("stop", "Stop", "danger", func() { takes.Get().Stop() })
			return s
		}
		s.button("start", word("Start", "Avvia"), "primary", func() { takes.Get().Begin(card.ID) })
		s.button("deny", word("Cancel", "Annulla"), "", func() { takes.Get().Decline(card.ID) })
		return s
	}
	return nil
}

func (u *UI) notificationScreen(time.Time) *screenOf {
	n, up := notify.Get().Showing()
	if !up {
		return nil
	}
	s := newScreen("card", n.Title)
	s.Text, s.Modal = n.Message, n.Critical
	for i, b := range n.Buttons {
		s.button("button"+strconv.Itoa(i), b.Label, "primary", func() { notify.Get().Press(n.ID, i) })
	}
	s.button("close", word("Close", "Chiudi"), "", func() { notify.Get().DismissID(n.ID) })
	return s
}

func (u *UI) alertScreen(time.Time) *screenOf {
	u.mu.Lock()
	hidden := u.opened.hidden
	u.mu.Unlock()
	for _, a := range home.Get().Alerts().Here {
		if hidden[a.ID] {
			continue
		}
		s := newScreen("card", a.Event)
		s.Text, s.Note = a.Headline, a.Sender
		if s.Text == "" {
			s.Text = a.Description
		}
		s.button("close", word("Close", "Chiudi"), "primary", func() {
			u.mu.Lock()
			defer u.mu.Unlock()
			if u.opened.hidden == nil {
				u.opened.hidden = map[string]bool{}
			}
			u.opened.hidden[a.ID] = true
		})
		return s
	}
	return nil
}

func (u *UI) portalScreen(time.Time) *screenOf {
	p := portal.Get().State()
	if !p.Detected {
		return nil
	}
	u.mu.Lock()
	closed := u.opened.hidden["portal"]
	u.mu.Unlock()
	if closed {
		return nil
	}
	s := newScreen("card", word("This network wants a sign-in", "Questa rete richiede l'accesso"))
	s.Text = word("Open the setup page from a phone to sign in, or choose another network.",
		"Apri la pagina di configurazione dal telefono per accedere, oppure scegli un'altra rete.")
	s.Note = p.MAC
	s.button("wifi", "Wi-Fi", "primary", func() { u.open("wifi") })
	s.button("close", word("Close", "Chiudi"), "", func() {
		u.mu.Lock()
		defer u.mu.Unlock()
		if u.opened.hidden == nil {
			u.opened.hidden = map[string]bool{}
		}
		u.opened.hidden["portal"] = true
	})
	return s
}

func (u *UI) openedScreen(now time.Time) *screenOf {
	u.mu.Lock()
	name, offset := u.opened.name, u.opened.offset
	u.mu.Unlock()
	var s *screenOf
	switch name {
	case "apps":
		s = u.appsList()
	case "calendar":
		s = u.calendarList(now, offset)
	case "todo":
		s = u.todoList()
	case "calls":
		s = u.callList()
	case "missed":
		s = u.missedList()
	case "radar":
		s = u.radarPicture()
	default:
		return nil
	}
	s.button("close", word("Close", "Chiudi"), "", u.close)
	return s
}

// appsList is what can be opened by hand.
func (u *UI) appsList() *screenOf {
	s := newScreen("list", word("Open", "Apri"))
	for _, app := range []struct{ name, label string }{
		{"weather", word("Weather", "Meteo")},
		{"radar", word("Rain map", "Mappa pioggia")},
		{"calendar", word("Calendar", "Calendario")},
		{"todo", word("To-do lists", "Liste")},
		{"calls", word("Call", "Chiama")},
		{"missed", word("Missed alarms", "Sveglie perse")},
		{"wifi", "Wi-Fi"},
	} {
		s.row(app.label, "", false, func() { u.open(app.name) })
	}
	return s
}

func (u *UI) calendarList(now time.Time, offset int) *screenOf {
	month := time.Date(now.Year(), now.Month()+time.Month(offset), 1, 0, 0, 0, 0, now.Location())
	events, known, _ := home.Get().MonthRead(month)
	s := newScreen("list", month.Format("01/2006"))
	for _, e := range events {
		if offset == 0 && e.End.Before(now) {
			continue
		}
		when := e.Start.Format("02/01")
		if !e.AllDay {
			when += "  " + timeOfDay(e.Start)
		}
		s.row(e.Summary, strings.TrimSpace(when+"  "+e.Location), false, nil)
	}
	switch {
	case !known:
		s.Text = word("Loading, or no calendar is set up.", "Caricamento, o nessun calendario configurato.")
	case len(s.Rows) == 0:
		s.Text = word("Nothing this month.", "Niente questo mese.")
	}
	step := func(by int) func() {
		return func() {
			u.mu.Lock()
			u.opened.offset += by
			u.mu.Unlock()
		}
	}
	s.button("previous", "<", "", step(-1))
	s.button("next", ">", "", step(1))
	return s
}

func (u *UI) todoList() *screenOf {
	s := newScreen("list", word("To-do", "Da fare"))
	h := home.Get()
	for _, list := range h.TodoLists() {
		items, ok := h.TodoItems(list)
		if !ok {
			continue
		}
		for _, item := range items {
			s.row(item.Summary, h.TodoName(list), item.Done, func() {
				safe.Go("completing a to-do", func() {
					if err := h.CompleteTodo(list, item.UID); err != nil {
						warn("completing the to-do failed", err)
					}
					u.wake()
				})
			})
		}
	}
	if len(s.Rows) == 0 {
		s.Text = word("Nothing to do, or no list is set up.", "Niente da fare, o nessuna lista configurata.")
	}
	return s
}

func (u *UI) callList() *screenOf {
	s := newScreen("list", word("Call", "Chiama"))
	for _, c := range phone.Get().Callees() {
		s.row(c.Name, c.Number, false, func() {
			u.close()
			safe.Go("calling from the screen", func() {
				if err := phone.Get().CallCallee(c); err != nil {
					warn("calling failed", err)
				}
			})
		})
	}
	if len(s.Rows) == 0 {
		s.Text = word("No contacts or devices yet.", "Ancora nessun contatto o dispositivo.")
	}
	return s
}

func (u *UI) missedList() *screenOf {
	s := newScreen("list", word("Missed", "Perse"))
	for _, m := range ring.Missing() {
		s.row(m.Label, m.Due.Format("02/01")+"  "+timeOfDay(m.Due), false, nil)
	}
	if len(s.Rows) == 0 {
		s.Text = word("Nothing missed.", "Niente di perso.")
		return s
	}
	s.button("clear", word("Clear", "Cancella"), "danger", ring.ClearMissed)
	return s
}

func warn(message string, err error) { slog.Warn("polar screen: "+message, "err", err) }
