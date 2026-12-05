package polarui

import (
	"context"
	"strconv"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/firmware"
)

const (
	updateErrorFor = 20 * time.Second
	updateCheckFor = 30 * time.Second
)

type updateCheck int

const (
	notChecked updateCheck = iota
	checking
	checkAnswered
	checkFailed
)

// updateRows are the About page's two rows: updating by itself, and looking for or installing one now.
func (u *UI) updateRows() []setting {
	updates := firmware.Get()
	auto := updates.AutoInstall()
	toggle := setting{id: "autoupdate", label: word("Automatic updates", "Aggiornamenti automatici"),
		sub: word("At night, between 2 and 5", "Di notte, tra le 2 e le 5"), kind: "toggle", on: auto,
		press: func(int) { updates.SetAutoInstall(!auto) }}

	if version := updates.Offered(); version != "" {
		return []setting{toggle, {id: "install", label: word("Install ", "Installa ") + version, kind: "button",
			press: func(int) {
				u.closeSettings()
				go updates.Install(context.Background())
			}}}
	}

	u.mu.Lock()
	checked := u.checked
	u.mu.Unlock()
	answer := map[updateCheck]string{
		checking:      word("Checking...", "Controllo in corso..."),
		checkAnswered: word("Polar is up to date", "Polar è aggiornato"),
		checkFailed:   word("Could not check: try again", "Controllo non riuscito: riprova"),
	}[checked]
	return []setting{toggle, {id: "check", label: word("Check for updates", "Cerca aggiornamenti"), sub: answer, kind: "button",
		press: func(int) { u.checkForUpdate() }}}
}

func (u *UI) checkForUpdate() {
	u.mu.Lock()
	busy := u.checked == checking
	u.checked = checking
	u.mu.Unlock()
	if busy {
		return
	}
	u.wake()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), updateCheckFor)
		defer cancel()
		result := checkAnswered
		if err := firmware.Get().CheckNow(ctx); err != nil {
			result = checkFailed // CheckNow has logged why
		}
		u.mu.Lock()
		u.checked = result
		u.mu.Unlock()
		u.wake()
	}()
}

type updateState struct {
	active   bool
	progress float32
	target   string
	message  string
	until    time.Time // how long a failure stays up
}

// updateChanged is the firmware feature saying how an install is going.
func (u *UI) updateChanged(active bool, progress float32, _, target, message string) {
	u.mu.Lock()
	u.update = updateState{active: active, progress: min(max(progress, 0), 1), target: target, message: message}
	if !active && message != "" {
		u.update.until = time.Now().Add(updateErrorFor)
	}
	u.mu.Unlock()
	u.wake()
}

func (u *UI) updateScreen(now time.Time) *screenOf {
	u.mu.Lock()
	up := u.update
	u.mu.Unlock()
	switch {
	case up.active:
		s := newScreen("card", word("Updating to ", "Aggiornamento a ")+up.target)
		s.Text = strconv.Itoa(int(up.progress*100)) + "%"
		s.Note = word("Do not unplug the device.", "Non staccare il dispositivo.")
		s.Modal = true
		return s
	case up.message != "" && now.Before(up.until):
		s := newScreen("card", word("Update", "Aggiornamento"))
		s.Text = up.message
		s.button("close", word("Close", "Chiudi"), "primary", func() {
			u.mu.Lock()
			u.update.message = ""
			u.mu.Unlock()
		})
		return s
	}
	return nil
}
