//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"image/draw"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/feature/tessera"
)

// The vacuum sheet: a tap on a vacuum's tile on the Tessera page brings up its two keys over the page,
// start or pause, and back to its dock, with what it is doing above them (#1012).
// Each key is there only when the vacuum takes it, as its supported features say; one that says
// nothing of them gets both. Done, or a tap beside the sheet, puts it away.

// What a part of the vacuum sheet is, for a tap.
const (
	vacuumPartNone = iota + 300 // apart from the other sheets' parts
	vacuumPartDone
	vacuumPartRun  // start, or pause (or stop) while it cleans
	vacuumPartDock // back to the dock
)

// Home Assistant's vacuum features, as supported_features has them, that the sheet's keys need.
const (
	vacuumPause      = 4
	vacuumStop       = 8
	vacuumReturnHome = 16
	vacuumStart      = 8192
)

// vacuumNow is a vacuum as its sheet shows it, from what Home Assistant last said.
type vacuumNow struct {
	Entity, Name, State string
	Features            int // its supported features; -1 where it says none, which offers every key
}

// has is whether the vacuum takes feature f: every one when it does not say.
func (v vacuumNow) has(f int) bool {
	return v.Features < 0 || v.Features&f != 0
}

// cleaning is whether the vacuum is out cleaning, when its run key pauses it.
func (v vacuumNow) cleaning() bool {
	return v.State == "cleaning"
}

// runService is what the run key calls, and its word and icon: pause while it cleans (stop when it
// cannot pause), else start. False when the vacuum takes neither.
func (v vacuumNow) runService() (service, word, icon string, ok bool) {
	if v.cleaning() {
		switch {
		case v.has(vacuumPause):
			return "vacuum.pause", "pause", "pause", true
		case v.has(vacuumStop):
			return "vacuum.stop", "stop", "stop", true
		}
		return "", "", "", false
	}
	if v.has(vacuumStart) {
		return "vacuum.start", "start", "play", true
	}
	return "", "", "", false
}

// vacuumOf is a vacuum from its state and attributes.
func vacuumOf(entity, state string, a map[string]any) vacuumNow {
	v := vacuumNow{Entity: entity, State: state, Features: -1}
	v.Name, _ = a["friendly_name"].(string)
	if f, ok := a["supported_features"].(float64); ok {
		v.Features = int(f)
	}
	return v
}

// vacuumHold is how long the sheet shows what a key asked for while Home Assistant says nothing back, as
// a tile does: a vacuum that does not do it (one asked to dock that is docked already) is not shown doing
// it for longer.
const vacuumHold = 5 * time.Second

// vacuumSheet is the sheet while it is up: the vacuum, and the state a key asked for, shown over the
// one it was in until Home Assistant says another, or for vacuumHold.
type vacuumSheet struct {
	entity      string
	asked, from string
	at          time.Time
}

// vacuumView is the sheet as one frame draws it.
type vacuumView struct {
	now vacuumNow
}

// over is now with what a key asked for put over it, while Home Assistant still says what it said
// when the key was tapped, and for vacuumHold at most.
func (s vacuumSheet) over(now vacuumNow) vacuumNow {
	if s.asked != "" && now.State == s.from && time.Since(s.at) < vacuumHold {
		now.State = s.asked
	}
	return now
}

// vacuumWords are the sheet's words, in the screen's language: its keys, Done, and the states Home
// Assistant's vacuums are in. Empty is English.
var vacuumWords = map[string]map[string]string{
	"": {"start": "Start", "pause": "Pause", "stop": "Stop", "dock": "Dock", "done": "Done",
		"cleaning": "Cleaning", "docked": "Docked", "idle": "Idle", "paused": "Paused", "returning": "Returning",
		"error": "Error", "unavailable": "Unavailable", "unknown": "Unknown"},
	"de": {"start": "Start", "pause": "Pause", "stop": "Stopp", "dock": "Zur Station", "done": "Fertig",
		"cleaning": "Reinigt", "docked": "In der Station", "idle": "Untätig", "paused": "Pausiert", "returning": "Kehrt zurück",
		"error": "Fehler", "unavailable": "Nicht verfügbar", "unknown": "Unbekannt"},
	"es": {"start": "Iniciar", "pause": "Pausa", "stop": "Detener", "dock": "A la base", "done": "Listo",
		"cleaning": "Limpiando", "docked": "En la base", "idle": "Inactivo", "paused": "En pausa", "returning": "Volviendo",
		"error": "Error", "unavailable": "No disponible", "unknown": "Desconocido"},
	"fr": {"start": "Démarrer", "pause": "Pause", "stop": "Arrêter", "dock": "À la base", "done": "OK",
		"cleaning": "Nettoie", "docked": "Sur la base", "idle": "Inactif", "paused": "En pause", "returning": "Retour à la base",
		"error": "Erreur", "unavailable": "Indisponible", "unknown": "Inconnu"},
	"it": {"start": "Avvia", "pause": "Pausa", "stop": "Ferma", "dock": "Alla base", "done": "Fatto",
		"cleaning": "Pulizia", "docked": "Alla base", "idle": "Inattivo", "paused": "In pausa", "returning": "Rientro",
		"error": "Errore", "unavailable": "Non disponibile", "unknown": "Sconosciuto"},
	"pt": {"start": "Iniciar", "pause": "Pausar", "stop": "Parar", "dock": "Para a base", "done": "Pronto",
		"cleaning": "Limpando", "docked": "Na base", "idle": "Ocioso", "paused": "Pausado", "returning": "Voltando",
		"error": "Erro", "unavailable": "Indisponível", "unknown": "Desconhecido"},
	"ru": {"start": "Старт", "pause": "Пауза", "stop": "Стоп", "dock": "На базу", "done": "Готово",
		"cleaning": "Уборка", "docked": "На базе", "idle": "Простаивает", "paused": "Пауза", "returning": "Возвращается",
		"error": "Ошибка", "unavailable": "Недоступен", "unknown": "Неизвестно"},
}

// vacuumWord is one of the sheet's words; a state it has no word for is shown as Home Assistant names
// it, its first letter capital and underscores as spaces.
func vacuumWord(key string) string {
	w, ok := vacuumWords[screenLang()]
	if !ok {
		w = vacuumWords[""]
	}
	if s, ok := w[key]; ok {
		return s
	}
	if s, ok := vacuumWords[""][key]; ok {
		return s
	}
	key = strings.ReplaceAll(key, "_", " ")
	if key == "" {
		return key
	}
	return strings.ToUpper(key[:1]) + key[1:]
}

// vacuumState and vacuumCall are how the sheet reads the vacuum, from the tile that shows it, and how
// a key reaches Home Assistant, as the device's own action, as a tap on a tile does; variables so
// that a test can see what they ask for.
var (
	vacuumState = func(entity string) (vacuumNow, bool) {
		state, a, ok := tessera.Entity(entity)
		if !ok || tesseraDomain(entity) != "vacuum" {
			return vacuumNow{}, false
		}
		return vacuumOf(entity, state, a), true
	}
	vacuumCall = func(entity, service string) { tessera.Call(entity, service, nil) }
)

// openVacuum puts the vacuum sheet up for entity.
func (d *Display) openVacuum(entity string) bool {
	if _, ok := vacuumState(entity); !ok {
		return false
	}
	slog.Info("tessera vacuum sheet", "entity", entity)
	d.mu.Lock()
	d.dashVacuum = &vacuumSheet{entity: entity}
	d.mu.Unlock()
	d.wake()
	return true
}

// vacuumViewNow is the sheet with what its vacuum is doing now, for a frame; nil without a sheet.
func (d *Display) vacuumViewNow() *vacuumView {
	d.mu.Lock()
	s := d.dashVacuum
	d.mu.Unlock()
	if s == nil {
		return nil
	}
	now, _ := vacuumState(s.entity)
	return &vacuumView{now: s.over(now)}
}

// vacuumTap is a finger lifted at x, y while the vacuum sheet is up, which the sheet always takes. It
// says whether the sheet was up.
func (d *Display) vacuumTap(x, y int) bool {
	d.mu.Lock()
	s := d.dashVacuum
	d.mu.Unlock()
	if s == nil || d.r == nil {
		return false
	}
	raw, _ := vacuumState(s.entity)
	now := s.over(raw)
	z, in := d.r.vacuumAt(x, y)
	call := func(service, asked string) {
		slog.Info("tessera vacuum", "entity", s.entity, "service", service)
		vacuumCall(s.entity, service)
		d.mu.Lock()
		if d.dashVacuum != nil && d.dashVacuum.entity == s.entity {
			d.dashVacuum = &vacuumSheet{entity: s.entity, asked: asked, from: raw.State, at: time.Now()}
		}
		d.mu.Unlock()
	}
	switch {
	case !in || z.kind == vacuumPartDone:
		d.mu.Lock()
		d.dashVacuum = nil
		d.mu.Unlock()
	case z.kind == vacuumPartRun:
		if service, _, _, ok := now.runService(); ok {
			asked := "cleaning"
			switch service {
			case "vacuum.pause":
				asked = "paused"
			case "vacuum.stop":
				asked = "idle"
			}
			call(service, asked)
		}
	case z.kind == vacuumPartDock && now.has(vacuumReturnHome):
		asked := "returning"
		if raw.State == "docked" {
			asked = "" // it is where the key sends it
		}
		call("vacuum.return_to_base", asked)
	}
	d.wake()
	return true
}

// vacuumSheet draws the vacuum sheet over the page and keeps where its parts are for vacuumAt.
func (r *renderer) vacuumSheet(v *vacuumView, th dashboard.Theme) {
	if v == nil {
		r.setVacuum(nil, image.Rectangle{})
		return
	}
	c := v.now
	pal := r.palette(th)
	fc := r.faces()
	draw.Draw(r.dst, r.dst.Rect, image.NewUniform(color.RGBA{0, 0, 0, 150}), image.Point{}, draw.Over)

	pad, gap := r.s(18), r.s(10)
	titleH, subH, rowH, btnH := r.s(34), r.s(28), r.s(64), r.s(46)
	w := min(r.w-2*r.s(24), r.s(560))
	inner := w - 2*pad
	service, runWord, runIcon, canRun := c.runService()
	canDock := c.has(vacuumReturnHome)
	h := pad + titleH + subH + gap + btnH + pad
	if canRun || canDock {
		h += rowH + gap
	}
	x0, y0 := (r.w-w)/2, max((r.h-h)/2, r.s(8))
	card := image.Rect(x0, y0, x0+w, y0+h)
	r.card(card, pal.rad, pal.card)

	var zones []mediaZone
	y := y0 + pad
	name := c.Name
	if name == "" {
		name = c.Entity
	}
	r.text(fc.labelBold, r.fit(fc.labelBold, name, inner), x0+pad, y+r.s(26), pal.text)
	y += titleH
	r.text(fc.sub, r.fit(fc.sub, vacuumWord(c.State), inner), x0+pad, y+r.s(20), pal.sub)
	y += subH + gap

	// The keys, side by side: a key is lit while the vacuum does what it asks for.
	key := func(b image.Rectangle, icon, word string, lit bool, kind int) {
		fill, fg := lerp(pal.card, pal.text, 0.12), pal.text
		if lit {
			fill, fg = pal.accent, pal.bg
		}
		r.roundFill(b, float64(rowH)/2, fill, fill)
		is := 32
		word = r.fit(fc.button, word, b.Dx()-r.s(is)-r.s(12)-2*r.s(16))
		tw := r.s(is) + r.s(12) + r.width(fc.button, word)
		tx := b.Min.X + (b.Dx()-tw)/2
		r.mdiIcon(icon, tx, b.Min.Y+(rowH-r.s(is))/2, is, fg)
		r.text(fc.button, word, tx+r.s(is)+r.s(12), b.Min.Y+rowH/2+r.s(9), fg)
		zones = append(zones, mediaZone{r: b, kind: kind})
	}
	keys := 0
	if canRun {
		keys++
	}
	if canDock {
		keys++
	}
	if keys > 0 {
		kw := (inner - gap*(keys-1)) / keys
		kx := x0 + pad
		if canRun {
			key(image.Rect(kx, y, kx+kw, y+rowH), runIcon, vacuumWord(runWord), service != "vacuum.start", vacuumPartRun)
			kx += kw + gap
		}
		if canDock {
			key(image.Rect(kx, y, kx+kw, y+rowH), "home-import-outline", vacuumWord("dock"), c.State == "returning", vacuumPartDock)
		}
	}

	done := vacuumWord("done")
	bw := max(r.width(fc.button, done)+2*r.s(28), r.s(140))
	btn := image.Rect(x0+w-pad-bw, y0+h-pad-btnH, x0+w-pad, y0+h-pad)
	r.roundFill(btn, pal.rad, pal.accent, pal.accent)
	r.text(fc.button, done, btn.Min.X+(bw-r.width(fc.button, done))/2, btn.Min.Y+btnH/2+r.s(9), pal.bg)
	zones = append(zones, mediaZone{r: btn, kind: vacuumPartDone})
	if z, ok := r.pressPart(zones, card); ok {
		r.pressOnPart(z.r, pal)
	}
	r.setVacuum(zones, card)
}

// vacuumParts is the vacuum sheet's parts and the sheet itself where they were last drawn, under zmu:
// empty while no sheet is up.
type vacuumParts struct {
	vacuumZones []mediaZone
	vacuumCard  image.Rectangle
}

// setVacuum keeps the vacuum sheet's parts where they were drawn, for the touch goroutine.
func (r *renderer) setVacuum(zones []mediaZone, card image.Rectangle) {
	r.zmu.Lock()
	r.vacuumZones, r.vacuumCard = zones, card
	r.zmu.Unlock()
}

// vacuumAt is the part of the vacuum sheet under x, y, and whether that is on the sheet at all.
func (r *renderer) vacuumAt(x, y int) (mediaZone, bool) {
	r.zmu.Lock()
	zones, card := slices.Clone(r.vacuumZones), r.vacuumCard
	r.zmu.Unlock()
	z, _, in := mediaHit(zones, card, x, y, r.s(sheetSlop))
	return z, in
}
