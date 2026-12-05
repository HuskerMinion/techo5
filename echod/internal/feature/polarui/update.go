package polarui

import (
	"strconv"
	"time"
)

const updateErrorFor = 20 * time.Second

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
