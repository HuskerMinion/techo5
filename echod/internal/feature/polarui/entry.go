package polarui

import (
	"strconv"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/security"
)

// entryState is something being typed: a password, a name, the PIN.
type entryState struct {
	open   bool
	title  string
	note   string
	value  string
	keys   string // "digits" or "text"
	masked bool
	done   func(text string)
}

// ask puts the keyboard up; done is given what was typed.
func (u *UI) ask(e entryState) {
	e.open = true
	u.mu.Lock()
	u.entry = e
	u.mu.Unlock()
	u.wake()
}

func (u *UI) closeEntry() {
	u.mu.Lock()
	u.entry = entryState{}
	u.mu.Unlock()
}

// afterPIN does something at once, or once the PIN has been typed when the screen has one.
func (u *UI) afterPIN(do func()) {
	if !security.LockSet() || !security.Locked() {
		do()
		return
	}
	u.askPIN("", do)
}

func (u *UI) askPIN(note string, do func()) {
	u.ask(entryState{title: "PIN", note: note, keys: "digits", masked: true, done: func(pin string) {
		ok, wait := security.TryPIN(pin)
		switch {
		case ok:
			security.KeepOpen()
			do()
		case wait > 0:
			u.askPIN(word("Wait ", "Aspetta ")+strconv.Itoa(int(wait.Round(time.Second).Seconds()))+" s", do)
		default:
			u.askPIN(word("Wrong PIN", "PIN errato"), do)
		}
	}})
}

func (u *UI) entryScreen(time.Time) *screenOf {
	u.mu.Lock()
	e := u.entry
	u.mu.Unlock()
	if !e.open {
		return nil
	}
	s := newScreen("entry", e.title)
	s.Note, s.Value, s.Keys, s.Masked, s.Modal = e.note, e.value, e.keys, e.masked, true
	s.actions["ok"] = func(text string) {
		u.closeEntry()
		if e.done != nil {
			e.done(text)
		}
	}
	s.actions["cancel"] = func(string) { u.closeEntry() }
	return s
}
