//go:build !dot && !spot

package display

import (
	"encoding/json"
	"fmt"
	"image/color"
	"log/slog"
)

// The full settings on the Polar screen. They are built here as they are for the daemon's own page
// (categoryCard, pickerFor) and sent as they are; a tap comes back as the place it landed on and goes
// the way a tap on the daemon's page goes (tapZone), the settings lock with it.

type polarRow struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Sub    string `json:"sub"`
	Kind   string `json:"kind"`
	Value  string `json:"value"`
	On     bool   `json:"on"`
	Button string `json:"button"`
	// Days is ctlDays' bits, bit 0 Sunday.
	Days     uint8    `json:"days"`
	Swatches []string `json:"swatches"`
	RowTap   bool     `json:"row_tap"`
	Locked   bool     `json:"locked"`
}

type polarAction struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Danger bool   `json:"danger"`
}

type polarOption struct {
	Label  string `json:"label"`
	Ground string `json:"ground"` // with Accent, the two colors beside a theme
	Accent string `json:"accent"`
}

type polarSettings struct {
	Type       string        `json:"type"`
	Categories []string      `json:"categories"`
	Cat        int           `json:"cat"`
	Title      string        `json:"title"`
	Blurb      string        `json:"blurb"`
	Note       string        `json:"note"`
	Actions    []polarAction `json:"actions"`
	Rows       []polarRow    `json:"rows"`
	// The list of choices open over the card, if Picker is not empty.
	Picker  string        `json:"picker"`
	Options []polarOption `json:"options"`
	Chosen  int           `json:"chosen"`
}

var polarKinds = map[controlKind]string{
	ctlValue:    "value",
	ctlToggle:   "toggle",
	ctlStepper:  "stepper",
	ctlChoice:   "choice",
	ctlButton:   "button",
	ctlDanger:   "danger",
	ctlDays:     "days",
	ctlSwatches: "swatches",
	ctlHeading:  "heading",
}

func hexColor(c color.RGBA) string { return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B) }

func polarSettingsOf(sv sheetView) polarSettings {
	card := categoryCard(sv)
	m := polarSettings{
		Type: "settings", Cat: int(sv.st.cat), Title: card.title, Blurb: card.blurb, Note: card.note,
		Actions: []polarAction{}, Rows: []polarRow{}, Options: []polarOption{}, Chosen: -1,
	}
	word := tr // the keys come from a list, which has its own check
	for _, key := range categoryNameKeys {
		m.Categories = append(m.Categories, word(key))
	}
	for _, a := range card.actions {
		m.Actions = append(m.Actions, polarAction{ID: a.id, Label: a.label, Danger: a.style == btnDanger})
	}
	for _, r := range card.rows {
		row := polarRow{
			ID: r.id, Label: r.label, Sub: r.sub, Kind: polarKinds[r.kind], Value: r.value, On: r.on,
			Button: r.button, Days: r.days, Swatches: []string{}, RowTap: r.rowTap, Locked: r.locked,
		}
		if r.kind == ctlSwatches {
			for i := range swatchCount {
				row.Swatches = append(row.Swatches, hexColor(swatch(r.role, i)))
			}
		}
		m.Rows = append(m.Rows, row)
	}
	if sv.st.picker != "" {
		if p, ok := pickerFor(sv.st.picker, sv); ok {
			m.Picker, m.Chosen = p.title, p.cur
			for i, label := range p.opts {
				o := polarOption{Label: label}
				if i < len(p.swatches) {
					o.Ground, o.Accent = hexColor(p.swatches[i][0]), hexColor(p.swatches[i][1])
				}
				m.Options = append(m.Options, o)
			}
		}
	}
	return m
}

// polarSendSettings sends the settings as this frame's scene has them, if they changed.
func (d *Display) polarSendSettings(s scene) {
	d.polar.mu.Lock()
	conn := d.polar.conn
	d.polar.mu.Unlock()
	if conn == nil {
		return
	}
	line, err := json.Marshal(polarSettingsOf(s.view()))
	if err != nil {
		slog.Error("polar screen: encoding the settings failed", "err", err)
		return
	}
	if string(line) != d.polar.sentSettings {
		d.polarSend(conn, line)
		d.polar.sentSettings = string(line)
	}
}

// polarTap is a tap on the Polar screen's settings.
func (d *Display) polarTap(c polarCommand) {
	if !d.sheetUp() {
		return
	}
	z := zone{id: c.ID, part: part(c.Part), opt: c.Opt, label: c.Label}
	switch c.Target {
	case "row":
		z.kind = zoneRow
	case "category":
		if c.Cat < 0 || c.Cat >= int(categories) {
			return
		}
		z.kind, z.cat = zoneCat, category(c.Cat)
	case "action":
		z.kind = zoneAction
	case "option":
		z.kind = zoneOption
	case "dismiss":
		z.kind = zoneDismiss
	case "done":
		z.kind = zoneDone
	default:
		slog.Warn("polar screen: unknown settings tap", "target", c.Target)
		return
	}
	stillHere()
	d.tapZone(z)
}
