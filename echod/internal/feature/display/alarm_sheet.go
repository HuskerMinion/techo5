//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"image/draw"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/feature/security"
)

// The alarm panel sheet: a tap on an alarm panel's tile, on the drawn dashboard or the Tessera page,
// brings up its state and the buttons it supports over the page, and a number keypad when the panel
// asks for a code. Home Assistant checks the code; the screen knows whether it was right only by the
// state that follows. The code lives in the sheet's memory alone: it is never logged, never saved, and
// is cleared once sent, when the sheet closes, after 30 s without a touch, and when the screen sleeps.

// What a part of the alarm sheet is, for a tap.
const (
	alarmPartNone = iota + 200 // apart from the other sheets' parts
	alarmPartDone
	alarmPartAction // one of the panel's buttons: index into the view's buttons
	alarmPartKey    // a digit key: index into alarmKeys
)

// alarmKeys are the keypad's keys in reading order, as the Settings Lock's pad has them.
var alarmKeys = []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "clear", "0", "enter"}

// The sheet's timings, variables so that a test need not wait for them.
var (
	alarmIdle   = 30 * time.Second // without a touch, the sheet puts itself away
	alarmSettle = 5 * time.Second  // how long a code is given to change the panel's state
	alarmClock  = time.Now
)

const (
	alarmTries   = 3                // codes not accepted before the keypad locks
	alarmFirst   = 30 * time.Second // the first lockout, doubling after each one
	alarmLongest = 5 * time.Minute
	alarmMaxCode = 12 // digits the keypad takes
)

// alarmGuard is the keypad's back-off: in memory only, for the device, so that a restart clears it and a
// sheet closed and opened again does not.
var alarmGuard struct {
	mu    sync.Mutex
	fails int
	next  time.Duration // the next lockout's length
	until time.Time
}

// alarmRejected notes a code that was not accepted, and locks the keypad once alarmTries have been.
func alarmRejected(now time.Time) {
	g := &alarmGuard
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.next == 0 {
		g.next = alarmFirst
	}
	g.fails++
	if g.fails >= alarmTries {
		g.fails = 0
		g.until = now.Add(g.next)
		g.next = min(g.next*2, alarmLongest)
	}
}

// alarmAccepted forgets the codes that were not accepted: one was.
func alarmAccepted() {
	g := &alarmGuard
	g.mu.Lock()
	g.fails, g.next, g.until = 0, 0, time.Time{}
	g.mu.Unlock()
}

// alarmLocked is how long the keypad stays locked, or zero.
func alarmLocked(now time.Time) time.Duration {
	g := &alarmGuard
	g.mu.Lock()
	defer g.mu.Unlock()
	return max(g.until.Sub(now), 0)
}

// alarmSheet is the sheet while it is up. Its fields are guarded by mu, and the code is in no other
// place: not in a view, a log line or the configuration.
type alarmSheet struct {
	mu     sync.Mutex
	entity string
	code   string // the digits typed, until sent
	action string // the service chosen, when it needs a code that is still to be typed
	msg    string // "Not accepted", until the next touch
	// sent is the call that carried a code, until the panel's state answers it.
	sent    bool
	sentAt  time.Time
	sentOld string // the state when it was sent
	// attempt is a call in flight, which a refusal from the panel (Alarmo's) answers; seenAF is the
	// refusal already handled.
	attempt   bool
	attemptAt time.Time
	seenAF    uint
	seenSome  bool
	names     string    // what is open, for the "open" message
	openUntil time.Time // how long that message stays
	idle      *time.Timer
}

// alarmButton is one of the panel's buttons as the sheet shows it.
type alarmButton struct {
	service string // alarm_control_panel.alarm_arm_home, ...
	word    string // the key of its label in alarmWords
	coded   bool   // it needs the code, so a tap on it chooses it, and Enter sends it
}

// alarmView is the sheet as one frame draws it: the panel, the buttons it has and whether the keypad
// is there. It never holds the code, only how many digits there are.
type alarmView struct {
	now     dashboard.AlarmNow
	buttons []alarmButton
	chosen  string        // the service Enter would send
	keypad  bool          // the keypad is offered
	noKey   bool          // the keypad is needed but the link has no encryption key
	digits  int           // dots to show
	slots   int           // dots to show at least (the code's length, when the tile says), or 0
	sends   bool          // the code sends itself after slots digits: there is no Enter
	names   string        // what is open, for the "open" message
	msg     string        // a key of alarmWords, or empty
	locked  time.Duration // the keypad is locked for this long
}

// alarmWords are the sheet's words, in the screen's language. Empty is English.
var alarmWords = map[string]map[string]string{
	"": {"disarmed": "Disarmed", "armed_home": "Armed home", "armed_away": "Armed away", "armed_night": "Armed night",
		"armed_vacation": "Armed vacation", "armed_custom_bypass": "Custom bypass", "pending": "Pending", "arming": "Arming",
		"disarming": "Disarming", "triggered": "Triggered",
		"arm_home": "Arm home", "arm_away": "Arm away", "arm_night": "Arm night", "arm_vacation": "Arm vacation",
		"arm_custom_bypass": "Custom bypass", "disarm": "Disarm", "done": "Done", "clear": "Clear", "enter": "Enter",
		"not_accepted": "Not accepted", "wrong_code": "Wrong code", "open": "open", "locked": "Too many tries. Try again in", "sec": "s", "min": "min",
		"no_key": "Set an encryption key to use the keypad"},
	"de": {"disarmed": "Unscharf", "armed_home": "Scharf, zu Hause", "armed_away": "Scharf, abwesend", "armed_night": "Scharf, Nacht",
		"armed_vacation": "Scharf, Urlaub", "armed_custom_bypass": "Scharf, Umgehung", "pending": "Ausstehend", "arming": "Wird scharf",
		"disarming": "Wird unscharf", "triggered": "Alarm ausgelöst",
		"arm_home": "Zu Hause scharf", "arm_away": "Abwesend scharf", "arm_night": "Nacht scharf", "arm_vacation": "Urlaub scharf",
		"arm_custom_bypass": "Umgehung", "disarm": "Unscharf schalten", "done": "Fertig", "clear": "Löschen", "enter": "Eingabe",
		"not_accepted": "Nicht akzeptiert", "wrong_code": "Falscher Code", "open": "offen", "locked": "Zu viele Versuche. Nochmal in", "sec": "s", "min": "Min.",
		"no_key": "Verschlüsselungsschlüssel festlegen, um das Tastenfeld zu nutzen"},
	"es": {"disarmed": "Desarmada", "armed_home": "Armada en casa", "armed_away": "Armada fuera", "armed_night": "Armada noche",
		"armed_vacation": "Armada vacaciones", "armed_custom_bypass": "Omisión personalizada", "pending": "Pendiente", "arming": "Armando",
		"disarming": "Desarmando", "triggered": "Disparada",
		"arm_home": "Armar en casa", "arm_away": "Armar fuera", "arm_night": "Armar noche", "arm_vacation": "Armar vacaciones",
		"arm_custom_bypass": "Omisión personalizada", "disarm": "Desarmar", "done": "Listo", "clear": "Borrar", "enter": "Aceptar",
		"not_accepted": "No aceptado", "wrong_code": "Código incorrecto", "open": "abierto", "locked": "Demasiados intentos. Vuelve a intentarlo en", "sec": "s", "min": "min",
		"no_key": "Define una clave de cifrado para usar el teclado"},
	"fr": {"disarmed": "Désactivée", "armed_home": "Activée présent", "armed_away": "Activée absent", "armed_night": "Activée nuit",
		"armed_vacation": "Activée vacances", "armed_custom_bypass": "Contournement perso", "pending": "En attente", "arming": "Activation",
		"disarming": "Désactivation", "triggered": "Déclenchée",
		"arm_home": "Activer présent", "arm_away": "Activer absent", "arm_night": "Activer nuit", "arm_vacation": "Activer vacances",
		"arm_custom_bypass": "Contournement perso", "disarm": "Désactiver", "done": "OK", "clear": "Effacer", "enter": "Valider",
		"not_accepted": "Refusé", "wrong_code": "Code erroné", "open": "ouvert", "locked": "Trop d'essais. Réessayez dans", "sec": "s", "min": "min",
		"no_key": "Définissez une clé de chiffrement pour utiliser le clavier"},
	"it": {"disarmed": "Disattivato", "armed_home": "Attivo in casa", "armed_away": "Attivo fuori casa", "armed_night": "Attivo notte",
		"armed_vacation": "Attivo vacanza", "armed_custom_bypass": "Esclusione personalizzata", "pending": "In attesa", "arming": "Attivazione",
		"disarming": "Disattivazione", "triggered": "Scattato",
		"arm_home": "Attiva in casa", "arm_away": "Attiva fuori casa", "arm_night": "Attiva notte", "arm_vacation": "Attiva vacanza",
		"arm_custom_bypass": "Esclusione personalizzata", "disarm": "Disattiva", "done": "Fatto", "clear": "Cancella", "enter": "Invio",
		"not_accepted": "Non accettato", "wrong_code": "Codice errato", "open": "aperto", "locked": "Troppi tentativi. Riprova tra", "sec": "s", "min": "min",
		"no_key": "Imposta una chiave di crittografia per usare il tastierino"},
	"pt": {"disarmed": "Desarmado", "armed_home": "Armado em casa", "armed_away": "Armado ausente", "armed_night": "Armado noite",
		"armed_vacation": "Armado férias", "armed_custom_bypass": "Bypass personalizado", "pending": "Pendente", "arming": "Armando",
		"disarming": "Desarmando", "triggered": "Disparado",
		"arm_home": "Armar em casa", "arm_away": "Armar ausente", "arm_night": "Armar noite", "arm_vacation": "Armar férias",
		"arm_custom_bypass": "Bypass personalizado", "disarm": "Desarmar", "done": "Pronto", "clear": "Limpar", "enter": "Confirmar",
		"not_accepted": "Não aceito", "wrong_code": "Código incorreto", "open": "aberto", "locked": "Tentativas demais. Tente de novo em", "sec": "s", "min": "min",
		"no_key": "Defina uma chave de criptografia para usar o teclado"},
	"ru": {"disarmed": "Снято с охраны", "armed_home": "Охрана: дома", "armed_away": "Охрана: уехали", "armed_night": "Охрана: ночь",
		"armed_vacation": "Охрана: отпуск", "armed_custom_bypass": "Охрана с исключениями", "pending": "Ожидание", "arming": "Постановка",
		"disarming": "Снятие", "triggered": "Тревога",
		"arm_home": "Охрана: дома", "arm_away": "Охрана: уехали", "arm_night": "Охрана: ночь", "arm_vacation": "Охрана: отпуск",
		"arm_custom_bypass": "С исключениями", "disarm": "Снять с охраны", "done": "Готово", "clear": "Сброс", "enter": "Ввод",
		"not_accepted": "Не принято", "wrong_code": "Неверный код", "open": "открыто", "locked": "Слишком много попыток. Повторите через", "sec": "с", "min": "мин",
		"no_key": "Задайте ключ шифрования, чтобы пользоваться клавиатурой"},
}

// alarmWord is one of the sheet's words; a state it has no word for is shown as Home Assistant names it.
func alarmWord(key string) string {
	w, ok := alarmWords[screenLang()]
	if !ok {
		w = alarmWords[""]
	}
	if s, ok := w[key]; ok {
		return s
	}
	if s, ok := alarmWords[""][key]; ok {
		return s
	}
	return key
}

// alarmNow, alarmCall and alarmEncrypted are how the sheet reads the panel, how what it asks for reaches
// Home Assistant (by the dashboard whose sheet it is) and whether the link has a key of its own;
// variables so that a test can see what they are asked.
var (
	alarmNow       = func(entity string) (dashboard.AlarmNow, bool) { return sheets().AlarmNow(entity) }
	alarmCall      = func(entity, service, code string) { sheets().Alarm(entity, service, code) }
	alarmEncrypted = security.Encrypted
)

// alarmButtonsOf is the buttons a panel has in its state: its arm buttons while it is disarmed, Disarm
// while it is armed, arming, pending or triggered. Trigger is never offered. A button that needs a code
// the keypad cannot give (a text code) is left out.
func alarmButtonsOf(a dashboard.AlarmNow) []alarmButton {
	var out []alarmButton
	needs := func(arm bool) bool { return a.CodeFormat != "" && (!arm || a.ArmRequired) }
	add := func(service, word string, arm bool) {
		b := alarmButton{service: "alarm_control_panel." + service, word: word, coded: needs(arm)}
		if b.coded && a.CodeFormat != "number" {
			return
		}
		out = append(out, b)
	}
	switch a.State {
	case "disarmed":
		for _, f := range []struct {
			bit            int
			service, label string
		}{
			{dashboard.AlarmArmHome, "alarm_arm_home", "arm_home"},
			{dashboard.AlarmArmAway, "alarm_arm_away", "arm_away"},
			{dashboard.AlarmArmNight, "alarm_arm_night", "arm_night"},
			{dashboard.AlarmArmVacation, "alarm_arm_vacation", "arm_vacation"},
			{dashboard.AlarmArmCustomBypass, "alarm_arm_custom_bypass", "arm_custom_bypass"},
		} {
			if a.Can(f.bit) {
				add(f.service, f.label, true)
			}
		}
	case "armed_home", "armed_away", "armed_night", "armed_vacation", "armed_custom_bypass", "arming", "pending", "triggered":
		add("alarm_disarm", "disarm", false)
	}
	return out
}

// alarmPress is a tap on an alarm panel's tile: its sheet.
func (d *Display) alarmPress(t *dashTile) { d.openAlarm(t.entity) }

// openAlarm puts the alarm sheet up for entity.
func (d *Display) openAlarm(entity string) bool {
	if _, ok := alarmNow(entity); !ok {
		return false
	}
	slog.Info("dashboard alarm sheet", "entity", entity)
	s := &alarmSheet{entity: entity}
	if now, ok := alarmNow(entity); ok && now.Refusal.Some {
		s.seenAF, s.seenSome = now.Refusal.ID, true // a refusal from before the sheet opened is not its attempt's
	}
	s.touch(d)
	d.mu.Lock()
	old := d.dashAlarm
	d.dashAlarm = s
	d.mu.Unlock()
	old.clear()
	d.wake()
	return true
}

// touch restarts the sheet's 30 s, after which it puts itself away.
func (s *alarmSheet) touch(d *Display) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.idle != nil {
		s.idle.Stop()
	}
	s.idle = time.AfterFunc(alarmIdle, func() { d.alarmClose(s) })
}

// clear forgets the code and the choice, and stops the timer; the sheet is going away or has sent it.
func (s *alarmSheet) clear() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.code, s.action, s.msg = "", "", ""
	if s.idle != nil {
		s.idle.Stop()
		s.idle = nil
	}
	s.mu.Unlock()
}

// alarmClose puts the sheet s away, if it is still the one up, with the code cleared.
func (d *Display) alarmClose(s *alarmSheet) {
	d.mu.Lock()
	if s != nil && d.dashAlarm == s {
		d.dashAlarm = nil
	} else if s != nil {
		s = nil // not the one that is up
	}
	d.mu.Unlock()
	if s != nil {
		s.clear()
		d.wake()
	}
}

// alarmDrop puts whatever alarm sheet is up away at once, for the screen sleeping or the dashboard
// leaving, with the code cleared.
func (d *Display) alarmDrop() {
	d.mu.Lock()
	s := d.dashAlarm
	d.dashAlarm = nil
	d.mu.Unlock()
	s.clear()
}

// alarmViewNow is the sheet with what its panel is doing now, for a frame; nil without a sheet. It also
// judges a code that was sent: the panel's state not having changed alarmSettle after it was is a code
// not accepted.
func (d *Display) alarmViewNow() *alarmView {
	d.mu.Lock()
	s, on := d.dashAlarm, d.on
	d.mu.Unlock()
	if s == nil {
		return nil
	}
	if !on {
		d.alarmClose(s)
		return nil
	}
	now, ok := alarmNow(s.entity)
	if !ok {
		return nil
	}
	s.judge(now, alarmClock())
	return s.view(now, alarmClock())
}

// judge says whether a code that was sent has been answered: by the state changing (accepted), or by
// alarmSettle going by without (not accepted, the keypad cleared).
func (s *alarmSheet) judge(now dashboard.AlarmNow, at time.Time) {
	s.mu.Lock()
	// A refusal that came while a call was in flight answers it: a wrong code at once, or something open,
	// which is not a wrong code. One already handled is not handled again.
	if rf := now.Refusal; rf.Some && s.attempt && (!s.seenSome || rf.ID != s.seenAF) && at.Sub(s.attemptAt) < 20*time.Second {
		s.seenAF, s.seenSome, s.attempt = rf.ID, true, false
		s.sent, s.code, s.action = false, "", ""
		if rf.Kind == "code" {
			s.msg = "wrong_code"
			s.mu.Unlock()
			alarmRejected(at)
			return
		}
		s.msg, s.names, s.openUntil = "open", rf.Names, at.Add(6*time.Second)
		s.mu.Unlock()
		return
	}
	if s.msg == "open" && !at.Before(s.openUntil) {
		s.msg, s.names = "", ""
	}
	if !s.sent {
		s.mu.Unlock()
		return
	}
	switch {
	case now.State != s.sentOld:
		s.sent, s.attempt = false, false
		s.mu.Unlock()
		alarmAccepted()
	case at.Sub(s.sentAt) >= alarmSettle:
		s.sent, s.attempt, s.code, s.action = false, false, "", ""
		s.msg = "not_accepted"
		s.mu.Unlock()
		alarmRejected(at)
	default:
		s.mu.Unlock()
	}
}

// view is the sheet for a frame. The code is not in it, only how many digits it has.
func (s *alarmSheet) view(now dashboard.AlarmNow, at time.Time) *alarmView {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := &alarmView{now: now, digits: len(s.code), msg: s.msg, names: s.names, locked: alarmLocked(at), chosen: s.action,
		slots: now.SendAfter, sends: now.SendAfter > 0}
	v.buttons = alarmButtonsOf(now)
	coded := false
	for _, b := range v.buttons {
		coded = coded || b.coded
	}
	switch {
	case coded && !alarmEncrypted():
		v.noKey = true
		v.buttons = slices.DeleteFunc(v.buttons, func(b alarmButton) bool { return b.coded })
	case coded:
		v.keypad = true
		if v.chosen == "" && len(v.buttons) == 1 && v.buttons[0].coded {
			v.chosen = v.buttons[0].service // Disarm is the one thing to send
		}
	}
	return v
}

// alarmTap is a finger lifted at x, y while the alarm sheet is up, which the sheet always takes. It says
// whether the sheet was up.
func (d *Display) alarmTap(x, y int) bool {
	d.mu.Lock()
	s := d.dashAlarm
	d.mu.Unlock()
	if s == nil || d.r == nil {
		return false
	}
	now, ok := alarmNow(s.entity)
	if !ok {
		d.alarmClose(s)
		return true
	}
	at := alarmClock()
	s.judge(now, at)
	v := s.view(now, at)
	z, in := d.r.alarmAt(x, y)
	s.touch(d)
	switch {
	case !in || z.kind == alarmPartDone:
		d.alarmClose(s)
	case z.kind == alarmPartAction && z.index < len(v.buttons) && !(v.buttons[z.index].coded && v.locked > 0):
		d.alarmButton(s, v, v.buttons[z.index], at)
	case z.kind == alarmPartKey && v.keypad && v.locked == 0 && z.index < len(alarmKeys):
		d.alarmKey(s, v, alarmKeys[z.index], at)
	}
	d.wake()
	return true
}

// alarmButton is a tap on one of the panel's buttons: one that needs no code is sent at once, one that
// does is chosen, for Enter to send.
func (d *Display) alarmButton(s *alarmSheet, v *alarmView, b alarmButton, at time.Time) {
	if !b.coded {
		d.alarmSend(s, v, b.service, "", at)
		return
	}
	s.mu.Lock()
	s.action, s.msg = b.service, ""
	code := s.code
	s.mu.Unlock()
	if v.sends && len(code) == v.slots {
		d.alarmSend(s, v, b.service, code, at) // the code was all there before the button was chosen
	}
}

// alarmKey is a tap on a key of the keypad.
func (d *Display) alarmKey(s *alarmSheet, v *alarmView, key string, at time.Time) {
	switch key {
	case "clear":
		s.mu.Lock()
		s.code, s.msg = "", ""
		s.mu.Unlock()
	case "enter":
		if v.sends {
			return // the code sends itself
		}
		s.mu.Lock()
		code, service := s.code, v.chosen
		s.mu.Unlock()
		if code != "" && service != "" {
			d.alarmSend(s, v, service, code, at)
		}
	default:
		s.mu.Lock()
		limit := alarmMaxCode
		if v.sends {
			limit = v.slots
		}
		if len(s.code) < limit {
			s.code += key
		}
		s.msg = ""
		code, service := s.code, v.chosen
		s.mu.Unlock()
		if v.sends && len(code) == v.slots && service != "" {
			d.alarmSend(s, v, service, code, at)
		}
		return
	}
}

// alarmSend asks the panel for service. The log line names the entity and the service, never the code;
// the code is cleared as it is sent, and kept nowhere else. A call that carried one is judged later by
// the state that follows (judge).
func (d *Display) alarmSend(s *alarmSheet, v *alarmView, service, code string, at time.Time) {
	slog.Info("dashboard alarm", "entity", s.entity, "service", service)
	alarmCall(s.entity, service, code)
	s.mu.Lock()
	s.action, s.msg = "", ""
	s.attempt, s.attemptAt = true, at
	if code != "" {
		s.code, s.sent, s.sentAt, s.sentOld = "", true, at, v.now.State
	}
	s.mu.Unlock()
	if code != "" {
		// The judging needs a frame after alarmSettle, and nobody may touch the screen till then.
		time.AfterFunc(alarmSettle, d.wake)
	}
}

// alarmColor is the color a state is shown in.
func alarmColor(state string, pal dashPal) color.RGBA {
	switch state {
	case "triggered":
		return color.RGBA{0xE5, 0x39, 0x35, 0xFF}
	case "disarmed":
		return pal.sub
	}
	return pal.accent
}

// alarmSheet draws the alarm sheet over the drawn dashboard or the Tessera page and keeps where its
// parts are for alarmAt. With the keypad the buttons are on the left and the keys on the right, as the
// Settings Lock's pad has them.
func (r *renderer) alarmSheet(v *alarmView, th dashboard.Theme) {
	if v == nil {
		r.setAlarm(nil, image.Rectangle{})
		return
	}
	a := v.now
	pal := r.palette(th)
	fc := r.faces()
	draw.Draw(r.dst, r.dst.Rect, image.NewUniform(color.RGBA{0, 0, 0, 150}), image.Point{}, draw.Over)

	pad, gap := r.s(18), r.s(10)
	titleH, subH, btnH, keyH := r.s(34), r.s(30), r.s(48), r.s(56)
	w := min(r.w-2*r.s(24), r.s(760))
	two := v.keypad
	if !two {
		w = min(w, r.s(520))
	}
	inner := w - 2*pad
	left := inner
	if two {
		left = inner*11/20 - gap
	}
	// What the sheet has to say: not accepted, locked, or the keypad's missing key.
	say := ""
	switch {
	case v.locked > 0:
		secs := int((v.locked + time.Second - 1) / time.Second)
		if secs >= 60 {
			say = alarmWord("locked") + " " + strconv.Itoa((secs+59)/60) + " " + alarmWord("min")
		} else {
			say = alarmWord("locked") + " " + strconv.Itoa(secs) + " " + alarmWord("sec")
		}
	case v.msg == "open":
		say = v.names + " " + alarmWord("open")
	case v.msg != "":
		say = alarmWord(v.msg)
	case v.noKey:
		say = alarmWord("no_key")
	}
	sayColor := color.RGBA{0xE5, 0x39, 0x35, 0xFF}
	if v.noKey && v.msg == "" && v.locked == 0 {
		sayColor = pal.sub
	} else if v.msg == "open" && v.locked == 0 {
		sayColor = pal.accent
	}
	var lines []string
	if say != "" {
		lines = r.wrapLines(fc.label, say, left)
		lines = lines[:min(len(lines), 2)]
	}
	sayH := 0
	if len(lines) > 0 {
		sayH = len(lines)*r.s(30) + r.s(10)
	}
	dotsH := 0
	if v.keypad {
		dotsH = r.s(30)
	}
	rows := len(v.buttons)
	// The buttons shrink, down to a finger's width, so that the sheet fits a short screen.
	room := r.h - 2*r.s(8)
	bh := btnH
	if over := pad + titleH + subH + sayH + dotsH + rows*(bh+gap) + btnH + pad - room; over > 0 && rows > 0 {
		bh = max(btnH-(over+rows-1)/rows, r.s(36))
	}
	h := pad + titleH + subH + sayH + dotsH + rows*(bh+gap) + btnH + pad
	if two {
		h = max(h, pad+4*(keyH+gap)+r.s(52)+btnH+pad)
	}
	h = min(h, room)
	x0, y0 := (r.w-w)/2, max((r.h-h)/2, r.s(8))
	card := image.Rect(x0, y0, x0+w, y0+h)
	r.card(card, pal.rad, pal.card)

	var zones []mediaZone
	y := y0 + pad
	name := a.Name
	if name == "" {
		name = a.Entity
	}
	r.text(fc.labelBold, r.fit(fc.labelBold, name, left), x0+pad, y+r.s(26), pal.text)
	y += titleH
	state := alarmColor(a.State, pal)
	r.disc(x0+pad+r.s(8), y+r.s(12), r.s(8), state)
	r.text(fc.sub, r.fit(fc.sub, alarmWord(a.State), left-r.s(26)), x0+pad+r.s(26), y+r.s(20), state)
	y += subH

	// What the sheet has to say.
	for i, line := range lines {
		r.text(fc.label, line, x0+pad, y+r.s(26)+i*r.s(30), sayColor)
	}
	y += sayH

	// The dots, for a code being typed: one for each digit, rings for the rest of four.
	if v.keypad {
		cx, rad, step := x0+pad+r.s(12), r.s(9), r.s(30)
		for i := range max(v.digits, v.slots) {
			if i < v.digits {
				r.disc(cx+i*step, y+r.s(8), rad, pal.accent)
			} else {
				r.disc(cx+i*step, y+r.s(8), rad, pal.sub)
				r.disc(cx+i*step, y+r.s(8), rad-r.s(3), pal.card)
			}
		}
		y += dotsH
	}

	for i, b := range v.buttons {
		br := image.Rect(x0+pad, y, x0+pad+left, y+bh)
		fill, fg := lerp(pal.card, pal.text, 0.12), pal.text
		if b.coded && b.service == v.chosen {
			fill, fg = pal.accent, pal.bg
		}
		if b.coded && v.locked > 0 {
			fill, fg = lerp(pal.card, pal.text, 0.05), pal.sub // locked out with the keys
		}
		r.roundFill(br, pal.rad*0.6, fill, fill)
		word := r.fit(fc.button, alarmWord(b.word), left-r.s(16))
		r.text(fc.button, word, br.Min.X+(left-r.width(fc.button, word))/2, br.Min.Y+bh/2+r.s(9), fg)
		zones = append(zones, mediaZone{r: br, kind: alarmPartAction, index: i})
		y += bh + gap
	}

	if v.keypad {
		kw := inner - left - gap
		kx := x0 + pad + left + gap
		cell := (kw - 2*gap) / 3
		ky := y0 + pad
		for i, k := range alarmKeys {
			if k == "enter" && v.sends {
				continue // no Enter: the code sends itself
			}
			kr := image.Rect(kx+(i%3)*(cell+gap), ky+(i/3)*(keyH+gap), kx+(i%3)*(cell+gap)+cell, ky+(i/3)*(keyH+gap)+keyH)
			fill := lerp(pal.card, pal.text, 0.12)
			if v.locked > 0 {
				fill = lerp(pal.card, pal.text, 0.05)
			}
			r.roundFill(kr, pal.rad*0.5, fill, fill)
			label, face := k, fc.header
			switch k {
			case "clear", "enter":
				label, face = alarmWord(k), fc.sub
			}
			label = r.fit(face, label, cell-r.s(8))
			base := kr.Min.Y + keyH/2 + r.s(10)
			if face == fc.sub {
				base = kr.Min.Y + keyH/2 + r.s(7)
			}
			fg := pal.text
			if v.locked > 0 {
				fg = pal.sub
			}
			r.text(face, label, kr.Min.X+(cell-r.width(face, label))/2, base, fg)
			zones = append(zones, mediaZone{r: kr, kind: alarmPartKey, index: i})
		}
	}

	done := alarmWord("done")
	bw := max(r.width(fc.button, done)+2*r.s(28), r.s(140))
	btn := image.Rect(x0+w-pad-bw, y0+h-pad-btnH, x0+w-pad, y0+h-pad)
	r.roundFill(btn, pal.rad, pal.accent, pal.accent)
	r.text(fc.button, done, btn.Min.X+(bw-r.width(fc.button, done))/2, btn.Min.Y+btnH/2+r.s(9), pal.bg)
	zones = append(zones, mediaZone{r: btn, kind: alarmPartDone})
	if z, ok := r.pressPart(zones, card); ok {
		r.pressOnPart(z.r, pal)
	}
	r.setAlarm(zones, card)
}

// alarmParts is the alarm sheet's parts and the sheet itself where they were last drawn, under zmu:
// empty while no sheet is up.
type alarmParts struct {
	alarmZones []mediaZone
	alarmCard  image.Rectangle
}

// setAlarm keeps the alarm sheet's parts where they were drawn, for the touch goroutine.
func (r *renderer) setAlarm(zones []mediaZone, card image.Rectangle) {
	r.zmu.Lock()
	r.alarmZones, r.alarmCard = zones, card
	r.zmu.Unlock()
}

// alarmAt is the part of the alarm sheet under x, y, and whether that is on the sheet at all.
func (r *renderer) alarmAt(x, y int) (mediaZone, bool) {
	r.zmu.Lock()
	zones, card := slices.Clone(r.alarmZones), r.alarmCard
	r.zmu.Unlock()
	z, _, in := mediaHit(zones, card, x, y, r.s(sheetSlop))
	return z, in
}
