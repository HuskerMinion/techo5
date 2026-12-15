//go:build !dot && !spot

package display

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/feature/tessera"
	"golang.org/x/image/font"
)

// The vacuum sheet: a tap on a vacuum's tile on the Tessera page brings up its keys over the page,
// start or pause, and back to its dock, with what it is doing above them (#1012). Where the vacuum
// has them, it also offers Spot and Locate, its suction speeds, and the rooms Home Assistant has linked
// to its segments, tapped in the order they are to be cleaned and cleaned with one key (#1026).
// Each part is there only when the vacuum takes it, as its supported features say; one that says
// nothing of them gets start and dock alone. Done, or a tap beside the sheet, puts it away.

// What a part of the vacuum sheet is, for a tap.
const (
	vacuumPartNone = iota + 300 // apart from the other sheets' parts
	vacuumPartDone
	vacuumPartRun    // start, or pause (or stop) while it cleans
	vacuumPartDock   // back to the dock
	vacuumPartSpot   // clean the spot it is on
	vacuumPartLocate // make it say where it is
	vacuumPartSpeed  // a suction speed, by its index
	vacuumPartRoom   // a room, by its index in the vacuum's rooms
	vacuumPartFloor  // a floor, by its index
	vacuumPartMore   // the next page of rooms
	vacuumPartClean  // clean the rooms picked, in the order they were
)

// Home Assistant's vacuum features, as supported_features has them, that the sheet's parts need.
const (
	vacuumPause      = 4
	vacuumStop       = 8
	vacuumReturnHome = 16
	vacuumFanSpeed   = 32
	vacuumLocate     = 512
	vacuumCleanSpot  = 1024
	vacuumStart      = 8192
	vacuumCleanArea  = 16384
)

// vacuumRoom is a room the vacuum cleans by: the Home Assistant area linked to its segments, with the
// icon the area has (an mdi name, or none) and the floor it is on, by its index in the floors.
type vacuumRoom struct {
	ID, Name, Icon string
	Floor          int
}

// vacuumNow is a vacuum as its sheet shows it, from what Home Assistant last said.
type vacuumNow struct {
	Entity, Name, State string
	Features            int // its supported features; -1 where it says none, which offers start and dock
	// Speed is its suction speed, Speeds the ones it offers and SpeedWords their words, as the add-on
	// names them (empty where it names none).
	Speed              string
	Speeds, SpeedWords []string
	// Rooms are the rooms linked to its segments, in Home Assistant's order, and Floors the floors they
	// are on, when that is more than one. Unmapped is a vacuum that cleans by area with no room linked
	// yet.
	Rooms    []vacuumRoom
	Floors   []string
	Unmapped bool
}

// has is whether the vacuum takes feature f: every one when it does not say.
func (v vacuumNow) has(f int) bool {
	return v.Features < 0 || v.Features&f != 0
}

// offers is whether the vacuum says it takes feature f: the parts beyond start and dock are there only
// when it does.
func (v vacuumNow) offers(f int) bool {
	return v.Features >= 0 && v.Features&f != 0
}

// live is whether the vacuum can be asked anything beyond start and dock now.
func (v vacuumNow) live() bool {
	return v.State != "unavailable"
}

// spot, locate, speeds and rooms are the parts the sheet offers beyond start and dock.
func (v vacuumNow) spot() bool   { return v.live() && v.offers(vacuumCleanSpot) }
func (v vacuumNow) locate() bool { return v.live() && v.offers(vacuumLocate) }
func (v vacuumNow) speeds() []string {
	if !v.live() || !v.offers(vacuumFanSpeed) {
		return nil
	}
	return v.Speeds
}
func (v vacuumNow) rooms() []vacuumRoom {
	if !v.live() || !v.offers(vacuumCleanArea) {
		return nil
	}
	return v.Rooms
}

// unlinked is whether the sheet says where to link the rooms: the vacuum cleans by area, and nobody
// linked any.
func (v vacuumNow) unlinked() bool {
	return v.live() && v.offers(vacuumCleanArea) && v.Unmapped && len(v.Rooms) == 0
}

// speedWord is the word for the speed at index i: the add-on's, else Home Assistant's name made a word.
func (v vacuumNow) speedWord(i int) string {
	if i < len(v.SpeedWords) && v.SpeedWords[i] != "" {
		return v.SpeedWords[i]
	}
	return vacuumWord(v.Speeds[i])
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

// vacuumOf is a vacuum from its state and attributes, with what tessera.Entity puts in from the tile's
// extras: the suction speeds and their words, the rooms and the floors.
func vacuumOf(entity, state string, a map[string]any) vacuumNow {
	v := vacuumNow{Entity: entity, State: state, Features: -1}
	v.Name, _ = a["friendly_name"].(string)
	if f, ok := a["supported_features"].(float64); ok {
		v.Features = int(f)
	}
	v.Speed, _ = a["fan_speed"].(string)
	texts := func(raw any) []string {
		list, _ := raw.([]any)
		out := make([]string, 0, len(list))
		for _, x := range list {
			s, _ := x.(string)
			out = append(out, s)
		}
		return out
	}
	if speeds, ok := a["techo5_fan_speeds"]; ok {
		v.Speeds, v.SpeedWords = texts(speeds), texts(a["techo5_fan_words"])
	} else {
		v.Speeds = texts(a["fan_speed_list"])
	}
	v.Speeds = slices.DeleteFunc(v.Speeds, func(s string) bool { return s == "" })
	if len(v.SpeedWords) != len(v.Speeds) {
		v.SpeedWords = nil
	}
	rooms, _ := a["techo5_rooms"].([]any)
	for _, raw := range rooms {
		row, ok := raw.([]any)
		if !ok || len(row) < 4 {
			continue
		}
		r := vacuumRoom{}
		r.ID, _ = row[0].(string)
		r.Name, _ = row[1].(string)
		r.Icon, _ = row[2].(string)
		if f, ok := row[3].(float64); ok {
			r.Floor = int(f)
		}
		if r.ID != "" {
			v.Rooms = append(v.Rooms, r)
		}
	}
	v.Floors = texts(a["techo5_floors"])
	if len(v.Floors) < 2 {
		v.Floors = nil
	}
	v.Unmapped, _ = a["techo5_unmapped"].(bool)
	return v
}

// vacuumHold is how long the sheet shows what a key asked for while Home Assistant says nothing back, as
// a tile does: a vacuum that does not do it (one asked to dock that is docked already) is not shown doing
// it for longer.
const vacuumHold = 5 * time.Second

// vacuumSheet is the sheet while it is up: the vacuum; the state a key asked for, shown over the one it
// was in until Home Assistant says another, or for vacuumHold, and the suction speed likewise; the
// rooms picked, in the order they were; and the floor and the page of rooms on show.
type vacuumSheet struct {
	entity           string
	asked, from      string
	at               time.Time
	speed, speedFrom string
	speedAt          time.Time
	picks            []string
	floor, page      int
}

// vacuumView is the sheet as one frame draws it.
type vacuumView struct {
	now         vacuumNow
	picks       []string
	floor, page int
}

// over is now with what a key asked for put over it, while Home Assistant still says what it said
// when the key was tapped, and for vacuumHold at most.
func (s vacuumSheet) over(now vacuumNow) vacuumNow {
	if s.asked != "" && now.State == s.from && time.Since(s.at) < vacuumHold {
		now.State = s.asked
	}
	if s.speed != "" && now.Speed == s.speedFrom && time.Since(s.speedAt) < vacuumHold {
		now.Speed = s.speed
	}
	return now
}

// picked is the rooms picked that the vacuum still has, in the order they were picked.
func (s vacuumSheet) picked(now vacuumNow) []string {
	var out []string
	for _, id := range s.picks {
		if slices.ContainsFunc(now.Rooms, func(r vacuumRoom) bool { return r.ID == id }) {
			out = append(out, id)
		}
	}
	return out
}

// vacuumWords are the sheet's words, in the screen's language: its keys, Done, and the states Home
// Assistant's vacuums are in. Empty is English.
var vacuumWords = map[string]map[string]string{
	"": {"start": "Start", "pause": "Pause", "stop": "Stop", "dock": "Dock", "done": "Done",
		"cleaning": "Cleaning", "docked": "Docked", "idle": "Idle", "paused": "Paused", "returning": "Returning",
		"error": "Error", "unavailable": "Unavailable", "unknown": "Unknown",
		"spot": "Spot", "locate": "Locate", "suction": "Suction", "rooms": "Rooms", "more": "More",
		"clean_one": "Clean 1 room", "clean_many": "Clean %d rooms", "other_areas": "Other areas",
		"pick":     "Tap rooms in cleaning order",
		"unlinked": "To clean by room, link the robot's rooms to areas in its settings in Home Assistant",
	},
	"de": {"start": "Start", "pause": "Pause", "stop": "Stopp", "dock": "Zur Station", "done": "Fertig",
		"cleaning": "Reinigt", "docked": "In der Station", "idle": "Untätig", "paused": "Pausiert", "returning": "Kehrt zurück",
		"error": "Fehler", "unavailable": "Nicht verfügbar", "unknown": "Unbekannt",
		"spot": "Spot", "locate": "Orten", "suction": "Saugstärke", "rooms": "Räume", "more": "Mehr",
		"clean_one": "1 Raum reinigen", "clean_many": "%d Räume reinigen", "other_areas": "Andere Bereiche",
		"pick":     "Räume in Reinigungsreihenfolge antippen",
		"unlinked": "Für die Reinigung nach Raum die Räume des Roboters in seinen Einstellungen in Home Assistant mit Bereichen verknüpfen",
	},
	"es": {"start": "Iniciar", "pause": "Pausa", "stop": "Detener", "dock": "A la base", "done": "Listo",
		"cleaning": "Limpiando", "docked": "En la base", "idle": "Inactivo", "paused": "En pausa", "returning": "Volviendo",
		"error": "Error", "unavailable": "No disponible", "unknown": "Desconocido",
		"spot": "Puntual", "locate": "Localizar", "suction": "Succión", "rooms": "Habitaciones", "more": "Más",
		"clean_one": "Limpiar 1 habitación", "clean_many": "Limpiar %d habitaciones", "other_areas": "Otras áreas",
		"pick":     "Toca las habitaciones en orden de limpieza",
		"unlinked": "Para limpiar por habitación, vincula las habitaciones del robot con áreas en sus ajustes de Home Assistant",
	},
	"fr": {"start": "Démarrer", "pause": "Pause", "stop": "Arrêter", "dock": "À la base", "done": "OK",
		"cleaning": "Nettoie", "docked": "Sur la base", "idle": "Inactif", "paused": "En pause", "returning": "Retour à la base",
		"error": "Erreur", "unavailable": "Indisponible", "unknown": "Inconnu",
		"spot": "Localisé", "locate": "Localiser", "suction": "Aspiration", "rooms": "Pièces", "more": "Plus",
		"clean_one": "Nettoyer 1 pièce", "clean_many": "Nettoyer %d pièces", "other_areas": "Autres zones",
		"pick":     "Touchez les pièces dans l'ordre du nettoyage",
		"unlinked": "Pour nettoyer par pièce, associez les pièces du robot à des zones dans ses paramètres Home Assistant",
	},
	"it": {"start": "Avvia", "pause": "Pausa", "stop": "Ferma", "dock": "Alla base", "done": "Fatto",
		"cleaning": "Pulizia", "docked": "Alla base", "idle": "Inattivo", "paused": "In pausa", "returning": "Rientro",
		"error": "Errore", "unavailable": "Non disponibile", "unknown": "Sconosciuto",
		"spot": "Spot", "locate": "Localizza", "suction": "Aspirazione", "rooms": "Stanze", "more": "Altro",
		"clean_one": "Pulisci 1 stanza", "clean_many": "Pulisci %d stanze", "other_areas": "Altre aree",
		"pick":     "Tocca le stanze in ordine di pulizia",
		"unlinked": "Per pulire per stanza, collega le stanze del robot alle aree nelle sue impostazioni di Home Assistant",
	},
	"pt": {"start": "Iniciar", "pause": "Pausar", "stop": "Parar", "dock": "Para a base", "done": "Pronto",
		"cleaning": "Limpando", "docked": "Na base", "idle": "Ocioso", "paused": "Pausado", "returning": "Voltando",
		"error": "Erro", "unavailable": "Indisponível", "unknown": "Desconhecido",
		"spot": "Pontual", "locate": "Localizar", "suction": "Sucção", "rooms": "Cômodos", "more": "Mais",
		"clean_one": "Limpar 1 cômodo", "clean_many": "Limpar %d cômodos", "other_areas": "Outras áreas",
		"pick":     "Toque nos cômodos na ordem da limpeza",
		"unlinked": "Para limpar por cômodo, vincule os cômodos do robô a áreas nas configurações dele no Home Assistant",
	},
	"ru": {"start": "Старт", "pause": "Пауза", "stop": "Стоп", "dock": "На базу", "done": "Готово",
		"cleaning": "Уборка", "docked": "На базе", "idle": "Простаивает", "paused": "Пауза", "returning": "Возвращается",
		"error": "Ошибка", "unavailable": "Недоступен", "unknown": "Неизвестно",
		"spot": "Точечно", "locate": "Найти", "suction": "Мощность", "rooms": "Комнаты", "more": "Ещё",
		"clean_one": "Убрать 1 комнату", "clean_many": "Убрать комнат: %d", "other_areas": "Другие зоны",
		"pick":     "Нажимайте комнаты в порядке уборки",
		"unlinked": "Чтобы убирать по комнатам, свяжите комнаты робота с зонами в его настройках Home Assistant",
	},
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
	vacuumCall = func(entity, service string, data map[string]any) { tessera.Call(entity, service, data) }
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
	return &vacuumView{now: s.over(now), picks: s.picked(now), floor: s.floor, page: s.page}
}

// editVacuum changes the sheet that is up, if it is still the same vacuum's, and puts it back as a copy.
func (d *Display) editVacuum(entity string, change func(*vacuumSheet)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.dashVacuum == nil || d.dashVacuum.entity != entity {
		return
	}
	n := *d.dashVacuum
	n.picks = slices.Clone(n.picks)
	change(&n)
	d.dashVacuum = &n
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
	call := func(service string, data map[string]any, asked string) {
		slog.Info("tessera vacuum", "entity", s.entity, "service", service)
		vacuumCall(s.entity, service, data)
		if asked != "" || service == "vacuum.return_to_base" {
			d.editVacuum(s.entity, func(n *vacuumSheet) { n.asked, n.from, n.at = asked, raw.State, time.Now() })
		}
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
			call(service, nil, asked)
		}
	case z.kind == vacuumPartDock && now.has(vacuumReturnHome):
		asked := "returning"
		if raw.State == "docked" {
			asked = "" // it is where the key sends it
		}
		call("vacuum.return_to_base", nil, asked)
	case z.kind == vacuumPartSpot && now.spot():
		call("vacuum.clean_spot", nil, "cleaning")
	case z.kind == vacuumPartLocate && now.locate():
		call("vacuum.locate", nil, "")
	case z.kind == vacuumPartSpeed && z.index < len(now.speeds()):
		speed := now.Speeds[z.index]
		call("vacuum.set_fan_speed", map[string]any{"fan_speed": speed}, "")
		d.editVacuum(s.entity, func(n *vacuumSheet) { n.speed, n.speedFrom, n.speedAt = speed, raw.Speed, time.Now() })
	case z.kind == vacuumPartRoom && z.index < len(now.rooms()):
		// A room is picked by a tap and let go by another; the ones after it move up one place.
		id := now.Rooms[z.index].ID
		d.editVacuum(s.entity, func(n *vacuumSheet) {
			n.picks = s.picked(raw)
			if i := slices.Index(n.picks, id); i >= 0 {
				n.picks = slices.Delete(n.picks, i, i+1)
			} else {
				n.picks = append(n.picks, id)
			}
		})
	case z.kind == vacuumPartFloor && z.index < len(now.Floors):
		d.editVacuum(s.entity, func(n *vacuumSheet) { n.floor, n.page = z.index, 0 })
	case z.kind == vacuumPartMore:
		d.editVacuum(s.entity, func(n *vacuumSheet) { n.page++ })
	case z.kind == vacuumPartClean && len(now.rooms()) > 0:
		if picks := s.picked(raw); len(picks) > 0 {
			call("vacuum.clean_area", map[string]any{"cleaning_area_id": picks}, "cleaning")
			d.editVacuum(s.entity, func(n *vacuumSheet) { n.picks = nil })
		}
	}
	d.wake()
	return true
}

// vacuumRoomCols is how many rooms stand side by side on the sheet, and vacuumSpeedCols how many
// suction speeds.
const (
	vacuumRoomCols  = 3
	vacuumSpeedCols = 4
)

// onFloor is the rooms of the floor on show, each with its index in all the rooms: all of them when
// they lie on one floor. floor is the one on show, kept to the floors there are.
func (v *vacuumView) onFloor() (rooms []int, floor int) {
	all := v.now.rooms()
	floor = v.floor
	if len(v.now.Floors) == 0 || floor < 0 || floor >= len(v.now.Floors) {
		floor = 0
	}
	for i, r := range all {
		if len(v.now.Floors) == 0 || r.Floor == floor {
			rooms = append(rooms, i)
		}
	}
	return rooms, floor
}

// roomPage is the rooms of the floor on show that fit in places, on the page on show: every one when
// they fit, else places-1 to a page and the last place a key to the next page.
func roomPage(rooms []int, places, page int) (shown []int, more bool) {
	if len(rooms) <= places || places < 2 {
		return rooms[:min(len(rooms), max(places, 1))], len(rooms) > max(places, 1)
	}
	per := places - 1
	pages := (len(rooms) + per - 1) / per
	page = ((page % pages) + pages) % pages
	return rooms[page*per : min(len(rooms), (page+1)*per)], true
}

// vacuumSheet draws the vacuum sheet over the page and keeps where its parts are for vacuumAt. With
// rooms to pick it has two columns, the vacuum's own keys at the left and its rooms at the right;
// without, one.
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
	titleH, subH, rowH, chipH, btnH, headH := r.s(34), r.s(28), r.s(64), r.s(44), r.s(46), r.s(26)
	service, runWord, runIcon, canRun := c.runService()
	canDock := c.has(vacuumReturnHome)
	spot, locate, speeds, rooms := c.spot(), c.locate(), c.speeds(), c.rooms()
	w := min(r.w-2*r.s(24), r.s(560))
	if len(rooms) > 0 {
		w = min(r.w-2*r.s(24), r.s(912))
	}
	inner := w - 2*pad
	leftW := inner
	if len(rooms) > 0 {
		leftW = min(r.s(360), inner*2/5)
	}

	// The left column's height: the vacuum, its keys, Spot and Locate, its suction speeds, and the line
	// that says where to link its rooms.
	var hint []string
	if c.unlinked() {
		hint = r.wrapWords(fc.sub, vacuumWord("unlinked"), leftW, 3)
	}
	// As many speeds side by side as leave each its whole word, in rows as even as they go.
	speedCols := min(len(speeds), vacuumSpeedCols)
	for speedCols > 1 {
		sw, widest := (leftW-gap*(speedCols-1))/speedCols, 0
		for i := range speeds {
			widest = max(widest, r.width(fc.sub, c.speedWord(i)))
		}
		if widest <= sw-r.s(16) {
			break
		}
		speedCols--
	}
	if speedCols > 0 {
		// Rows as even as they go: four speeds two by two rather than three and one.
		rows := (len(speeds) + speedCols - 1) / speedCols
		speedCols = (len(speeds) + rows - 1) / rows
	}
	speedRows := 0
	if speedCols > 0 {
		speedRows = (len(speeds) + speedCols - 1) / speedCols
	}
	left := titleH + subH + gap
	if canRun || canDock {
		left += rowH + gap
	}
	if spot || locate {
		left += chipH + gap
	}
	if speedRows > 0 {
		left += headH + speedRows*(chipH+gap)
	}
	left += len(hint) * r.s(24)

	// The right column: as many rows of rooms as the panel has room for, under the floors.
	most := r.h - 2*r.s(8) - 2*pad - btnH - gap
	right := 0
	var shown []int
	more := false
	floorOn := 0
	if len(rooms) > 0 {
		var onFloor []int
		onFloor, floorOn = v.onFloor()
		right = headH
		if len(c.Floors) > 0 {
			right += chipH + gap
		}
		fit := max((most-right)/(chipH+gap), 1)
		need := max((len(onFloor)+vacuumRoomCols-1)/vacuumRoomCols, 1)
		shown, more = roomPage(onFloor, min(fit, need)*vacuumRoomCols, v.page)
		right += min(fit, need) * (chipH + gap)
	}
	h := pad + max(left, right) + btnH + pad
	if len(rooms) > 0 || len(hint) > 0 || speedRows > 0 || spot || locate {
		h += gap
	}
	x0, y0 := (r.w-w)/2, max((r.h-h)/2, r.s(8))
	card := image.Rect(x0, y0, x0+w, y0+h)
	r.card(card, pal.rad, pal.card)

	var zones []mediaZone
	x, y := x0+pad, y0+pad
	name := c.Name
	if name == "" {
		name = c.Entity
	}
	r.text(fc.labelBold, r.fit(fc.labelBold, name, leftW), x, y+r.s(26), pal.text)
	y += titleH
	r.text(fc.sub, r.fit(fc.sub, vacuumWord(c.State), leftW), x, y+r.s(20), pal.sub)
	y += subH + gap

	// The keys, side by side: a key is lit while the vacuum does what it asks for.
	key := func(b image.Rectangle, icon, word string, lit bool, kind int) {
		fill, fg := lerp(pal.card, pal.text, 0.12), pal.text
		if lit {
			fill, fg = pal.accent, pal.bg
		}
		r.roundFill(b, float64(b.Dy())/2, fill, fill)
		is := 32
		if b.Dy() < rowH {
			is = 24
		}
		// The icon gives way to the word where both do not fit: a narrow key keeps its whole word.
		lead := r.s(is) + r.s(12)
		if r.width(fc.button, word) > b.Dx()-lead-2*r.s(16) {
			lead = 0
		}
		word = r.fit(fc.button, word, b.Dx()-lead-2*r.s(16))
		tx := b.Min.X + (b.Dx()-lead-r.width(fc.button, word))/2
		if lead > 0 {
			r.mdiIcon(icon, tx, b.Min.Y+(b.Dy()-r.s(is))/2, is, fg)
		}
		r.text(fc.button, word, tx+lead, b.Min.Y+b.Dy()/2+r.s(9), fg)
		zones = append(zones, mediaZone{r: b, kind: kind})
	}
	// A chip: a word, with an icon or a place in the order before it, lit when it is chosen; the two
	// together in its middle.
	chip := func(b image.Rectangle, icon, place, word string, lit bool, kind, index int) {
		fill, fg := lerp(pal.card, pal.text, 0.1), pal.text
		if lit {
			fill, fg = pal.accent, pal.bg
		}
		r.roundFill(b, pal.rad*0.6, fill, fill)
		lead := 0
		switch {
		case place != "":
			lead = b.Dy() - r.s(16)
		case icon != "":
			lead = r.s(22)
		}
		sep := 0
		if lead > 0 {
			sep = r.s(8)
		}
		word = r.fit(fc.sub, word, b.Dx()-lead-sep-r.s(16))
		lx := max(b.Min.X+(b.Dx()-lead-sep-r.width(fc.sub, word))/2, b.Min.X+r.s(8))
		switch {
		case place != "":
			dot := image.Rect(lx, b.Min.Y+r.s(8), lx+lead, b.Min.Y+r.s(8)+lead)
			r.roundFill(dot, float64(lead)/2, pal.bg, pal.bg)
			r.text(fc.sub, place, dot.Min.X+(lead-r.width(fc.sub, place))/2, b.Min.Y+b.Dy()/2+r.s(7), pal.accent)
		case icon != "":
			r.mdiIcon(icon, lx, b.Min.Y+(b.Dy()-r.s(22))/2, 22, fg)
		}
		r.text(fc.sub, word, lx+lead+sep, b.Min.Y+b.Dy()/2+r.s(7), fg)
		zones = append(zones, mediaZone{r: b, kind: kind, index: index})
	}

	keys := 0
	if canRun {
		keys++
	}
	if canDock {
		keys++
	}
	if keys > 0 {
		kw := (leftW - gap*(keys-1)) / keys
		kx := x
		if canRun {
			key(image.Rect(kx, y, kx+kw, y+rowH), runIcon, vacuumWord(runWord), service != "vacuum.start", vacuumPartRun)
			kx += kw + gap
		}
		if canDock {
			key(image.Rect(kx, y, kx+kw, y+rowH), "home-import-outline", vacuumWord("dock"), c.State == "returning", vacuumPartDock)
		}
		y += rowH + gap
	}
	if spot || locate {
		n := 0
		if spot {
			n++
		}
		if locate {
			n++
		}
		kw := (leftW - gap*(n-1)) / n
		kx := x
		if spot {
			chip(image.Rect(kx, y, kx+kw, y+chipH), "target", "", vacuumWord("spot"), false, vacuumPartSpot, 0)
			kx += kw + gap
		}
		if locate {
			chip(image.Rect(kx, y, kx+kw, y+chipH), "map-marker-radius", "", vacuumWord("locate"), false, vacuumPartLocate, 0)
		}
		y += chipH + gap
	}
	if speedRows > 0 {
		r.text(fc.sub, r.fit(fc.sub, vacuumWord("suction"), leftW), x, y+r.s(18), pal.sub)
		y += headH
		sw := (leftW - gap*(speedCols-1)) / speedCols
		for i := range speeds {
			cx := x + (i%speedCols)*(sw+gap)
			cy := y + (i/speedCols)*(chipH+gap)
			chip(image.Rect(cx, cy, cx+sw, cy+chipH), "", "", c.speedWord(i), speeds[i] == c.Speed, vacuumPartSpeed, i)
		}
		y += speedRows * (chipH + gap)
	}
	for _, line := range hint {
		r.text(fc.sub, line, x, y+r.s(18), pal.sub)
		y += r.s(24)
	}

	done := vacuumWord("done")
	bw := max(r.width(fc.button, done)+2*r.s(28), r.s(140))
	btn := image.Rect(x0+w-pad-bw, y0+h-pad-btnH, x0+w-pad, y0+h-pad)

	// The rooms: a chip each, its place in the order on it once picked; the floors above them, one at a
	// time; and the key that cleans the ones picked, beside Done.
	if len(rooms) > 0 {
		rx := x0 + pad + leftW + pad
		rw := x0 + w - pad - rx
		ry := y0 + pad
		r.text(fc.sub, r.fit(fc.sub, vacuumWord("rooms"), rw), rx, ry+r.s(18), pal.sub)
		ry += headH
		if n := len(c.Floors); n > 0 {
			fw := (rw - gap*(n-1)) / n
			for i, f := range c.Floors {
				if f == "" {
					f = vacuumWord("other_areas")
				}
				fx := rx + i*(fw+gap)
				chip(image.Rect(fx, ry, fx+fw, ry+chipH), "", "", f, i == floorOn, vacuumPartFloor, i)
			}
			ry += chipH + gap
		}
		cw := (rw - gap*(vacuumRoomCols-1)) / vacuumRoomCols
		at := func(n int) image.Rectangle {
			cx := rx + (n%vacuumRoomCols)*(cw+gap)
			cy := ry + (n/vacuumRoomCols)*(chipH+gap)
			return image.Rect(cx, cy, cx+cw, cy+chipH)
		}
		for n, i := range shown {
			room := rooms[i]
			place := ""
			if p := slices.Index(v.picks, room.ID); p >= 0 {
				place = strconv.Itoa(p + 1)
			}
			chip(at(n), room.Icon, place, room.Name, place != "", vacuumPartRoom, i)
		}
		if more {
			chip(at(len(shown)), "chevron-right", "", vacuumWord("more"), false, vacuumPartMore, 0)
		}
		bottom := image.Rect(rx, btn.Min.Y, btn.Min.X-gap, btn.Max.Y)
		if n := len(v.picks); n > 0 {
			word := vacuumWord("clean_one")
			if n > 1 {
				word = fmt.Sprintf(vacuumWord("clean_many"), n)
			}
			key(bottom, "play", word, false, vacuumPartClean)
		} else {
			// What to do, on one line or two beside Done.
			lines := r.wrapWords(fc.sub, vacuumWord("pick"), bottom.Dx(), 2)
			ly := bottom.Min.Y + btnH/2 + r.s(7) - (len(lines)-1)*r.s(10)
			for _, line := range lines {
				r.text(fc.sub, line, bottom.Min.X, ly, pal.sub)
				ly += r.s(20)
			}
		}
	}

	r.roundFill(btn, pal.rad, pal.accent, pal.accent)
	r.text(fc.button, done, btn.Min.X+(bw-r.width(fc.button, done))/2, btn.Min.Y+btnH/2+r.s(9), pal.bg)
	zones = append(zones, mediaZone{r: btn, kind: vacuumPartDone})
	if z, ok := r.pressPart(zones, card); ok {
		r.pressOnPart(z.r, pal)
	}
	r.setVacuum(zones, card)
}

// wrapWords breaks text into lines of at most room pixels, lines at most; the last one ends in an
// ellipsis where text goes on.
func (r *renderer) wrapWords(face font.Face, text string, room, lines int) []string {
	var out []string
	line := ""
	words := strings.Fields(text)
	for i, word := range words {
		next := word
		if line != "" {
			next = line + " " + word
		}
		if line == "" || r.width(face, next) <= room {
			line = next
			continue
		}
		if len(out) == lines-1 {
			return append(out, r.fit(face, strings.Join(append([]string{line}, words[i:]...), " "), room))
		}
		out = append(out, line)
		line = word
	}
	if line != "" {
		out = append(out, r.fit(face, line, room))
	}
	return out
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
