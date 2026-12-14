//go:build !dot && !spot

package display

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/feature/security"
	"github.com/HuskerMinion/techo5/echod/internal/feature/tessera"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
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
	// pend is the call in flight, kept here and not in the sheet so that closing the sheet (or sleeping,
	// or opening it again) neither hides it from the back-off nor loses a refusal that answers it.
	pend *alarmAttempt
}

// alarmAttempt is a call asked of a panel that the panel has not yet answered.
type alarmAttempt struct {
	entity, service string
	from            string // the state when it was asked
	at              time.Time
	coded           bool // it carried a code: not being acted on counts toward the back-off
	seenAF          uint // the refusal already there when it was asked, which is not its answer
	seenSome        bool
	// viaReply is a coded call sent as the device's own action, which Home Assistant answers (or, when
	// the device is not allowed to perform actions, does not): it is not judged until it has.
	viaReply, replied bool
	repliedAt         time.Time // when the answer came: the panel's state follows it, not the call
}

// alarmAnswersSince is the first Home Assistant that answers a device's action. An older one runs the
// action and never says so, which a code must not be sent to: a wrong code would never be counted.
const alarmAnswersSince = "2025.12"

// alarmReplyGrace is how long a call asked for an answer waits for it before it is given up on as not
// allowed, though the answer itself comes sooner (api's replyWait) when it comes at all.
const alarmReplyGrace = 15 * time.Second

// settleFrom is when the panel's time to answer began: for a call Home Assistant answers, when it did.
func (p *alarmAttempt) settleFrom() time.Time {
	if p.viaReply && p.replied {
		return p.repliedAt
	}
	return p.at
}

// alarmRefusalWindow is how long after a call a refusal from the panel is taken to answer it.
const alarmRefusalWindow = 20 * time.Second

// alarmTargets are the states a service has reached, or is reaching, when the panel acts on it.
func alarmTargets(service string) []string {
	switch service {
	case "alarm_control_panel.alarm_disarm":
		return []string{"disarmed", "disarming"}
	case "alarm_control_panel.alarm_arm_home":
		return []string{"arming", "armed_home"}
	case "alarm_control_panel.alarm_arm_away":
		return []string{"arming", "armed_away"}
	case "alarm_control_panel.alarm_arm_night":
		return []string{"arming", "armed_night"}
	case "alarm_control_panel.alarm_arm_vacation":
		return []string{"arming", "armed_vacation"}
	case "alarm_control_panel.alarm_arm_custom_bypass":
		return []string{"arming", "armed_custom_bypass"}
	}
	return nil
}

// alarmBegin notes a call in flight. A call with a code that is still unanswered is not replaced by one
// without, so that no run of calls hides one from the back-off.
func alarmBegin(entity, service, from string, coded, viaReply bool, rf dashboard.AlarmRefusal, at time.Time) {
	g := &alarmGuard
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.pend != nil && g.pend.coded && !coded {
		return
	}
	g.pend = &alarmAttempt{entity: entity, service: service, from: from, at: at, coded: coded, viaReply: coded && viaReply, seenAF: rf.ID, seenSome: rf.Some}
}

// alarmPending is whether a call that carried a code has not yet been answered.
func alarmPending() bool {
	g := &alarmGuard
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.pend != nil && g.pend.coded
}

// alarmJudgeAttempt says whether the panel has answered the call in flight, from what it is now: with a
// refusal (a wrong code at once; something open, which is not a wrong code), by reaching the state the
// service is for (accepted), or by alarmSettle going by without (a code not accepted). It returns the
// message to show, when there is one.
func alarmJudgeAttempt(now dashboard.AlarmNow, at time.Time) (msg, names string) {
	g := &alarmGuard
	g.mu.Lock()
	p := g.pend
	if p == nil || p.entity != now.Entity {
		g.mu.Unlock()
		return "", ""
	}
	rf := now.Refusal
	switch {
	case rf.Some && (!p.seenSome || rf.ID != p.seenAF) && at.Sub(p.at) < alarmRefusalWindow:
		g.pend = nil
		if rf.Kind == "code" {
			msg = "wrong_code"
			if p.coded {
				alarmRejectedLocked(at)
			}
		} else {
			msg, names = "open", rf.Names
		}
	case slices.Contains(alarmTargets(p.service), now.State):
		g.pend = nil
		if p.coded {
			alarmAcceptedLocked()
		}
	case at.Sub(p.at) >= alarmSettle && p.viaReply && !p.replied:
		// Not answered at all is a device Home Assistant does not let perform actions, not a wrong code.
		if at.Sub(p.at) >= alarmReplyGrace {
			// Counted: Home Assistant may have run it and lost the answer, and a free retry is a way round
			// the back-off. The hint still says what to turn on.
			g.pend, msg = nil, "no_action"
			alarmRejectedLocked(at)
		}
	case at.Sub(p.settleFrom()) >= alarmSettle:
		g.pend = nil
		if p.coded {
			msg = "not_accepted"
			alarmRejectedLocked(at)
		}
	}
	g.mu.Unlock()
	return msg, names
}

// alarmSettled judges the call in flight once its time is up, whether or not a sheet is showing: a panel
// that has gone, or that did not move, is a code not accepted.
func (d *Display) alarmSettled() {
	g := &alarmGuard
	g.mu.Lock()
	var entity string
	if g.pend != nil {
		entity = g.pend.entity
	}
	g.mu.Unlock()
	if entity == "" {
		return
	}
	now, ok := alarmNow(entity)
	if !ok {
		now = dashboard.AlarmNow{Entity: entity}
	}
	at := alarmClock()
	msg, names := alarmJudgeAttempt(now, at)
	d.alarmDeliver(entity, msg, names, at)
	d.wake()
}

// alarmDeliver puts a verdict on the sheet that is up for entity, if there is one.
func (d *Display) alarmDeliver(entity, msg, names string, at time.Time) {
	if msg == "" {
		return
	}
	d.mu.Lock()
	s := d.dashAlarm
	d.mu.Unlock()
	if s != nil && s.entity == entity {
		s.say(msg, names, at)
	}
}

// alarmAnswered is Home Assistant's answer to a coded call sent as the device's own action. Never
// answered, or nobody to ask, is a device not allowed to perform actions: said so, and not counted as a
// wrong code. An error is the panel not accepting the code. Success leaves the judging to the state that
// follows.
func (d *Display) alarmAnswered(entity string, sentAt time.Time, err error) {
	g := &alarmGuard
	g.mu.Lock()
	p := g.pend
	msg := ""
	if p != nil && p.entity == entity && p.viaReply && p.at.Equal(sentAt) {
		p.replied, p.repliedAt = true, alarmClock()
		switch {
		case err == nil:
		case errors.Is(err, component.ErrNoHomeAssistant):
			g.pend, msg = nil, "no_ha" // nothing was sent: free
		case errors.Is(err, component.ErrNoAnswer):
			g.pend, msg = nil, "no_action"
			alarmRejectedLocked(alarmClock())
		default:
			g.pend, msg = nil, "not_accepted"
			alarmRejectedLocked(alarmClock())
		}
	}
	g.mu.Unlock()
	d.alarmDeliver(entity, msg, "", alarmClock())
	if err == nil {
		// The state follows the answer, not the call: judged a settle after it.
		time.AfterFunc(alarmSettle, d.alarmSettled)
	}
	d.wake()
}

// alarmRejected notes a code that was not accepted, and locks the keypad once alarmTries have been.
func alarmRejected(now time.Time) {
	g := &alarmGuard
	g.mu.Lock()
	defer g.mu.Unlock()
	alarmRejectedLocked(now)
}

// alarmRejectedLocked is alarmRejected with alarmGuard.mu held.
func alarmRejectedLocked(now time.Time) {
	g := &alarmGuard
	if g.next == 0 {
		g.next = alarmFirst
	}
	g.fails++
	if g.fails >= alarmTries {
		g.fails = 0
		g.until = now.Add(g.next)
		g.next = min(g.next*2, alarmLongest)
	}
	saveAlarmGuardLocked()
}

// alarmAcceptedLocked forgets the codes that were not accepted, one having been; alarmGuard.mu is held.
func alarmAcceptedLocked() {
	g := &alarmGuard
	had := g.fails != 0 || g.next != 0 || !g.until.IsZero()
	g.fails, g.next, g.until = 0, 0, time.Time{}
	if had {
		saveAlarmGuardLocked()
	}
}

// alarmLocked is how long the keypad stays locked, or zero.
func alarmLocked(now time.Time) time.Duration {
	g := &alarmGuard
	g.mu.Lock()
	defer g.mu.Unlock()
	left := g.until.Sub(now)
	if !g.until.IsZero() && left <= 0 {
		// Over: forgotten, and kept so, so the next start does not lock the keypad again ([ring]'s check).
		// The tries and the next lockout's length stay until a code is accepted.
		g.until = time.Time{}
		saveAlarmGuardLocked()
	}
	return max(left, 0)
}

// alarmSheet is the sheet while it is up. Its fields are guarded by mu, and the code is in no other
// place: not in a view, a log line or the configuration.
type alarmSheet struct {
	mu        sync.Mutex
	entity    string
	auto      bool      // it opened by itself for an alarm going off (alarm_wake.go)
	code      string    // the digits typed, until sent
	action    string    // the service chosen, when it needs a code that is still to be typed
	msg       string    // "Not accepted", until the next touch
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
	alert   bool          // red over the whole screen: pending or triggered, and the sheet came up by itself
	left    time.Duration // the entry delay that is left, when the tile says (pending)
	busy    bool          // a code was sent and the panel has not answered: nothing more is taken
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
		"not_accepted": "Not accepted", "no_ha": "Home Assistant is not connected, or too old to take a code from here", "no_action": "Turn on \"Allow the device to perform Home Assistant actions\"", "wrong_code": "Wrong code", "open": "open", "locked": "Too many tries. Try again in", "sec": "s", "min": "min",
		"no_key": "Set an encryption key to use the keypad"},
	"de": {"disarmed": "Unscharf", "armed_home": "Scharf, zu Hause", "armed_away": "Scharf, abwesend", "armed_night": "Scharf, Nacht",
		"armed_vacation": "Scharf, Urlaub", "armed_custom_bypass": "Scharf, Umgehung", "pending": "Ausstehend", "arming": "Wird scharf",
		"disarming": "Wird unscharf", "triggered": "Alarm ausgelöst",
		"arm_home": "Zu Hause scharf", "arm_away": "Abwesend scharf", "arm_night": "Nacht scharf", "arm_vacation": "Urlaub scharf",
		"arm_custom_bypass": "Umgehung", "disarm": "Unscharf schalten", "done": "Fertig", "clear": "Löschen", "enter": "Eingabe",
		"not_accepted": "Nicht akzeptiert", "no_ha": "Home Assistant ist nicht verbunden oder zu alt, um hier einen Code anzunehmen", "no_action": "Aktiviere „Allow the device to perform Home Assistant actions“", "wrong_code": "Falscher Code", "open": "offen", "locked": "Zu viele Versuche. Nochmal in", "sec": "s", "min": "Min.",
		"no_key": "Verschlüsselungsschlüssel festlegen, um das Tastenfeld zu nutzen"},
	"es": {"disarmed": "Desarmada", "armed_home": "Armada en casa", "armed_away": "Armada fuera", "armed_night": "Armada noche",
		"armed_vacation": "Armada vacaciones", "armed_custom_bypass": "Omisión personalizada", "pending": "Pendiente", "arming": "Armando",
		"disarming": "Desarmando", "triggered": "Disparada",
		"arm_home": "Armar en casa", "arm_away": "Armar fuera", "arm_night": "Armar noche", "arm_vacation": "Armar vacaciones",
		"arm_custom_bypass": "Omisión personalizada", "disarm": "Desarmar", "done": "Listo", "clear": "Borrar", "enter": "Aceptar",
		"not_accepted": "No aceptado", "no_ha": "Home Assistant no está conectado o es demasiado antiguo para aceptar un código desde aquí", "no_action": "Activa «Allow the device to perform Home Assistant actions»", "wrong_code": "Código incorrecto", "open": "abierto", "locked": "Demasiados intentos. Vuelve a intentarlo en", "sec": "s", "min": "min",
		"no_key": "Define una clave de cifrado para usar el teclado"},
	"fr": {"disarmed": "Désactivée", "armed_home": "Activée présent", "armed_away": "Activée absent", "armed_night": "Activée nuit",
		"armed_vacation": "Activée vacances", "armed_custom_bypass": "Contournement perso", "pending": "En attente", "arming": "Activation",
		"disarming": "Désactivation", "triggered": "Déclenchée",
		"arm_home": "Activer présent", "arm_away": "Activer absent", "arm_night": "Activer nuit", "arm_vacation": "Activer vacances",
		"arm_custom_bypass": "Contournement perso", "disarm": "Désactiver", "done": "OK", "clear": "Effacer", "enter": "Valider",
		"not_accepted": "Refusé", "no_ha": "Home Assistant n'est pas connecté ou trop ancien pour recevoir un code d'ici", "no_action": "Activez « Allow the device to perform Home Assistant actions »", "wrong_code": "Code erroné", "open": "ouvert", "locked": "Trop d'essais. Réessayez dans", "sec": "s", "min": "min",
		"no_key": "Définissez une clé de chiffrement pour utiliser le clavier"},
	"it": {"disarmed": "Disattivato", "armed_home": "Attivo in casa", "armed_away": "Attivo fuori casa", "armed_night": "Attivo notte",
		"armed_vacation": "Attivo vacanza", "armed_custom_bypass": "Esclusione personalizzata", "pending": "In attesa", "arming": "Attivazione",
		"disarming": "Disattivazione", "triggered": "Scattato",
		"arm_home": "Attiva in casa", "arm_away": "Attiva fuori casa", "arm_night": "Attiva notte", "arm_vacation": "Attiva vacanza",
		"arm_custom_bypass": "Esclusione personalizzata", "disarm": "Disattiva", "done": "Fatto", "clear": "Cancella", "enter": "Invio",
		"not_accepted": "Non accettato", "no_ha": "Home Assistant non è connesso o è troppo vecchio per ricevere un codice da qui", "no_action": "Attiva «Allow the device to perform Home Assistant actions»", "wrong_code": "Codice errato", "open": "aperto", "locked": "Troppi tentativi. Riprova tra", "sec": "s", "min": "min",
		"no_key": "Imposta una chiave di crittografia per usare il tastierino"},
	"pt": {"disarmed": "Desarmado", "armed_home": "Armado em casa", "armed_away": "Armado ausente", "armed_night": "Armado noite",
		"armed_vacation": "Armado férias", "armed_custom_bypass": "Bypass personalizado", "pending": "Pendente", "arming": "Armando",
		"disarming": "Desarmando", "triggered": "Disparado",
		"arm_home": "Armar em casa", "arm_away": "Armar ausente", "arm_night": "Armar noite", "arm_vacation": "Armar férias",
		"arm_custom_bypass": "Bypass personalizado", "disarm": "Desarmar", "done": "Pronto", "clear": "Limpar", "enter": "Confirmar",
		"not_accepted": "Não aceito", "no_ha": "O Home Assistant não está conectado ou é antigo demais para receber um código daqui", "no_action": "Ative “Allow the device to perform Home Assistant actions”", "wrong_code": "Código incorreto", "open": "aberto", "locked": "Tentativas demais. Tente de novo em", "sec": "s", "min": "min",
		"no_key": "Defina uma chave de criptografia para usar o teclado"},
	"ru": {"disarmed": "Снято с охраны", "armed_home": "Охрана: дома", "armed_away": "Охрана: уехали", "armed_night": "Охрана: ночь",
		"armed_vacation": "Охрана: отпуск", "armed_custom_bypass": "Охрана с исключениями", "pending": "Ожидание", "arming": "Постановка",
		"disarming": "Снятие", "triggered": "Тревога",
		"arm_home": "Охрана: дома", "arm_away": "Охрана: уехали", "arm_night": "Охрана: ночь", "arm_vacation": "Охрана: отпуск",
		"arm_custom_bypass": "С исключениями", "disarm": "Снять с охраны", "done": "Готово", "clear": "Сброс", "enter": "Ввод",
		"not_accepted": "Не принято", "no_ha": "Home Assistant не подключён или слишком стар, чтобы принять код отсюда", "no_action": "Включите «Allow the device to perform Home Assistant actions»", "wrong_code": "Неверный код", "open": "открыто", "locked": "Слишком много попыток. Повторите через", "sec": "с", "min": "мин",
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
	alarmEncrypted = security.Encrypted
	// alarmHTTPS is whether the drawn dashboard's own link to Home Assistant is https://, which may carry
	// a code when the device has no encryption key of its own. The Tessera page has no such link.
	alarmHTTPS = func() bool {
		return dashboard.Get().ActiveMode() != config.DashboardTessera &&
			strings.HasPrefix(strings.ToLower(hass.Get().Address()), "https://")
	}
	// alarmSecret sends a call that carries a code as the device's own action, logged without its data;
	// alarmLink sends the rest by the dashboard whose sheet it is.
	alarmSecret = func(entity, service, code string, reply func(error)) {
		tessera.CallSecretReply(entity, service, map[string]any{"code": code}, alarmAnswersSince, reply)
	}
	alarmLink = func(entity, service, code string) { sheets().Alarm(entity, service, code) }
)

// How a call that carries a code is sent.
const (
	alarmRouteNone   = iota // no encrypted link: nothing is sent
	alarmRouteLink          // the dashboard's own link, which is https
	alarmRouteSecret        // the device's encrypted action, which Home Assistant answers
)

// alarmCodeRoute is how a call with a code is sent. The dashboard's own link comes first when it is
// https: it needs no option on Home Assistant's side. The device's encrypted action is for the rest, and
// Home Assistant runs it only with "Allow the device to perform Home Assistant actions" on.
func alarmCodeRoute(code string) int {
	switch {
	case code == "" || alarmHTTPS():
		return alarmRouteLink
	case alarmEncrypted():
		return alarmRouteSecret
	}
	return alarmRouteNone
}

// alarmCall sends a call. One that carries a code leaves only over an encrypted link (alarmCodeRoute; the
// sheet offers no keypad otherwise, so a code does not get here). reply, for the device's own action, is
// told how Home Assistant answered.
func alarmCall(entity, service, code string, route int, reply func(error)) {
	switch route {
	case alarmRouteSecret:
		alarmSecret(entity, service, code, reply)
	case alarmRouteLink:
		alarmLink(entity, service, code)
	}
}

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
	if s.auto {
		// One that came up for an alarm stays while it goes on, but what was typed does not wait for
		// whoever comes next.
		s.idle = time.AfterFunc(alarmIdle, func() {
			s.mu.Lock()
			s.code, s.action = "", ""
			s.mu.Unlock()
			d.wake()
		})
		return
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
	if !on && !s.auto {
		d.alarmClose(s)
		return nil
	}
	now, ok := alarmNow(s.entity)
	if !ok {
		d.alarmClose(s) // the panel is gone: so is the sheet, and what was typed
		return nil
	}
	if s.auto && !alarmActive(now.State) {
		d.alarmClose(s) // the alarm is over, or was disarmed: the sheet has done its work
		return nil
	}
	s.judge(now, alarmClock())
	return s.view(now, alarmClock())
}

// judge takes the panel's answer to a call in flight (alarmJudgeAttempt) into the sheet: what it says,
// and the code and choice cleared by it.
func (s *alarmSheet) judge(now dashboard.AlarmNow, at time.Time) {
	msg, names := alarmJudgeAttempt(now, at)
	if msg != "" {
		s.say(msg, names, at)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.msg == "open" && !at.Before(s.openUntil) {
		s.msg, s.names = "", ""
	}
}

// say puts a verdict on the sheet, with the code and the choice cleared by it.
func (s *alarmSheet) say(msg, names string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.msg, s.names, s.code, s.action = msg, names, "", ""
	if msg == "open" {
		s.openUntil = at.Add(6 * time.Second)
	}
}

// view is the sheet for a frame. The code is not in it, only how many digits it has.
func (s *alarmSheet) view(now dashboard.AlarmNow, at time.Time) *alarmView {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := &alarmView{alert: s.auto && alarmActive(now.State), busy: alarmPending(), now: now, digits: len(s.code), msg: s.msg, names: s.names, locked: alarmLocked(at), chosen: s.action,
		slots: now.SendAfter, sends: now.SendAfter > 0}
	if v.alert && !now.EndsAt.IsZero() && now.State == "pending" {
		v.left = max(now.EndsAt.Sub(at), 0)
	}
	v.buttons = alarmButtonsOf(now)
	if v.chosen != "" && !slices.ContainsFunc(v.buttons, func(b alarmButton) bool { return b.service == v.chosen }) {
		v.chosen, s.action = "", "" // the panel moved on: what was chosen is no longer on offer
	}
	coded := false
	for _, b := range v.buttons {
		coded = coded || b.coded
	}
	switch {
	case coded && !alarmEncrypted() && !alarmHTTPS():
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
	z, hitService, in := d.r.alarmHit(x, y)
	s.touch(d)
	switch {
	case !in || z.kind == alarmPartDone:
		d.alarmClose(s)
	case z.kind == alarmPartAction:
		// The button is the one the frame drew there, found among the buttons as they are now.
		svc := hitService
		if i := slices.IndexFunc(v.buttons, func(b alarmButton) bool { return b.service == svc }); i >= 0 &&
			!(v.buttons[i].coded && (v.locked > 0 || v.busy)) {
			d.alarmButton(s, v, v.buttons[i], at)
		}
	case z.kind == alarmPartKey && v.keypad && v.locked == 0 && !v.busy && z.index < len(alarmKeys):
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
	if code != "" && alarmPending() {
		return // one is still being answered: no second code until it is
	}
	route := alarmCodeRoute(code)
	if code != "" && route == alarmRouteNone {
		return // no encrypted link: the sheet offers no keypad, so this is not a code to send
	}
	slog.Info("dashboard alarm", "entity", s.entity, "service", service)
	// What was typed is cleared before the call: a verdict that comes at once must not be wiped by this.
	s.mu.Lock()
	s.action, s.msg, s.code = "", "", ""
	s.mu.Unlock()
	alarmBegin(s.entity, service, v.now.State, code != "", route == alarmRouteSecret, v.now.Refusal, at)
	entity := s.entity
	alarmCall(entity, service, code, route, func(err error) { d.alarmAnswered(entity, at, err) })
	// Judged once its time is up, with or without a sheet to show it, and with a frame to draw it; a call
	// waiting for Home Assistant's answer is looked at again once that wait is over too, so it is settled
	// even if no answer ever reaches alarmAnswered.
	time.AfterFunc(alarmSettle, d.alarmSettled)
	if route == alarmRouteSecret {
		time.AfterFunc(alarmReplyGrace+time.Second, d.alarmSettled)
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
		r.setAlarm(nil, image.Rectangle{}, nil)
		return
	}
	a := v.now
	pal := r.palette(th)
	fc := r.faces()
	if v.alert {
		// Red over the whole glass, in white: an alarm going off is not missed.
		red := color.RGBA{0x9B, 0x1C, 0x1C, 0xFF}
		pal.card, pal.bg, pal.text, pal.sub, pal.accent, pal.rad = red, red, color.RGBA{0xFF, 0xFF, 0xFF, 0xFF}, color.RGBA{0xF3, 0xC9, 0xC9, 0xFF}, color.RGBA{0xFF, 0xFF, 0xFF, 0xFF}, 0
	} else {
		draw.Draw(r.dst, r.dst.Rect, image.NewUniform(color.RGBA{0, 0, 0, 150}), image.Point{}, draw.Over)
	}

	pad, gap := r.s(18), r.s(10)
	titleH, subH, btnH, keyH := r.s(34), r.s(30), r.s(48), r.s(56)
	w := min(r.w-2*r.s(24), r.s(760))
	two := v.keypad
	if !two {
		w = min(w, r.s(520))
	}
	if v.alert {
		pad, w = r.s(28), r.w
		keyH = max(min((r.h-2*pad-3*gap-btnH-gap)/4, r.s(100)), r.s(56))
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
	} else if (v.msg == "open" || v.msg == "no_action" || v.msg == "no_ha") && v.locked == 0 {
		sayColor = pal.accent
	}
	var lines []string
	if say != "" {
		lines = r.wrapLines(fc.label, say, left)
		lines = lines[:min(len(lines), 3)]
	}
	sayH := 0
	if len(lines) > 0 {
		sayH = len(lines)*r.s(30) + r.s(10)
	}
	dotsH := 0
	if v.keypad {
		dotsH = r.s(30)
	}
	if v.alert {
		dotsH += subH // the line of words under the dots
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
	if v.alert {
		h, x0, y0 = r.h, 0, 0
	}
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
	if !v.alert {
		r.disc(x0+pad+r.s(8), y+r.s(12), r.s(8), state)
		r.text(fc.sub, r.fit(fc.sub, alarmWord(a.State), left-r.s(26)), x0+pad+r.s(26), y+r.s(20), state)
		y += subH
	}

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
		y += r.s(30)
	}
	if v.alert {
		// What is happening and the time left, when the tile says: "Pending · 0:24".
		line := alarmWord(a.State)
		if v.left > 0 {
			secs := int((v.left + time.Second - 1) / time.Second)
			line += fmt.Sprintf(" \u00b7 %d:%02d", secs/60, secs%60)
		}
		r.text(fc.sub, r.fit(fc.sub, line, left), x0+pad, y+r.s(24), pal.text)
		y += subH
	}
	if v.alert && !v.keypad {
		bh = r.s(110) // no code to type: one big Disarm
	}

	for i, b := range v.buttons {
		br := image.Rect(x0+pad, y, x0+pad+left, y+bh)
		fill, fg := lerp(pal.card, pal.text, 0.12), pal.text
		if (b.coded && b.service == v.chosen) || (v.alert && !b.coded) {
			fill, fg = pal.accent, pal.bg
		}
		if b.coded && (v.locked > 0 || v.busy) {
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
			if v.locked > 0 || v.busy {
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
			if v.locked > 0 || v.busy {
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
	if v.keypad {
		// A screenshot (/screen.png, a camera on the screen in Home Assistant) never shows the keypad: the
		// key lit under a finger and the dots would give the code away, a frame at a time.
		r.addSecret(card)
	}
	if z, ok := r.pressPart(zones, card); ok {
		r.pressOnPart(z.r, pal)
	}
	services := make([]string, len(v.buttons))
	for i, b := range v.buttons {
		services[i] = b.service
	}
	r.setAlarm(zones, card, services)
}

// alarmParts is the alarm sheet's parts and the sheet itself where they were last drawn, under zmu:
// empty while no sheet is up.
type alarmParts struct {
	alarmZones []mediaZone
	alarmCard  image.Rectangle
	// alarmServices are the services of the buttons as drawn, by their index in the zones.
	alarmServices []string
}

// setAlarm keeps the alarm sheet's parts where they were drawn, for the touch goroutine.
func (r *renderer) setAlarm(zones []mediaZone, card image.Rectangle, services []string) {
	r.zmu.Lock()
	r.alarmZones, r.alarmCard, r.alarmServices = zones, card, services
	r.zmu.Unlock()
}

// alarmAt is the part of the alarm sheet under x, y, and whether that is on the sheet at all.
func (r *renderer) alarmAt(x, y int) (mediaZone, bool) {
	z, _, in := r.alarmHit(x, y)
	return z, in
}

// alarmHit is alarmAt with the service of the button there, read under one hold of the lock with the
// parts, so that the two are of the same frame.
func (r *renderer) alarmHit(x, y int) (mediaZone, string, bool) {
	r.zmu.Lock()
	zones, card, services := slices.Clone(r.alarmZones), r.alarmCard, slices.Clone(r.alarmServices)
	r.zmu.Unlock()
	z, _, in := mediaHit(zones, card, x, y, r.s(sheetSlop))
	svc := ""
	if in && z.kind == alarmPartAction && z.index < len(services) {
		svc = services[z.index]
	}
	return z, svc, in
}
