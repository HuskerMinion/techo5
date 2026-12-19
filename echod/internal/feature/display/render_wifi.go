//go:build !dot && !spot

package display

import (
	"fmt"
	"image"
	"image/draw"
	"strings"
	"unicode/utf8"

	"golang.org/x/image/font"

	"github.com/HuskerMinion/techo5/echod/internal/feature/improv"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
)

// The Wi-Fi pages: a list of the networks the radio hears with a Connect button each, and a
// keyboard for the passphrase. They open from the Connections card, and on their own when a device has
// no address a while after boot — a fresh unit, or one carried to another house.

// wifiState is what the pages show.
type wifiState struct {
	status   wifi.Status
	nets     []wifi.Network
	scanning bool
	page     int
	pick     *wifi.Network // the network being joined; nil is the list
	text     string        // the passphrase so far
	// A school or work network (pick.Enterprise) is typed in three goes: the username, the password,
	// then the sign-in server's name. step is which, and login holds the ones done.
	step    int
	login   wifi.Login
	mac     string // the Wi-Fi hardware address, which school networks ask for to register a device
	shift   bool
	symbols bool
	busy    string    // "Connecting to X…" while a join runs
	err     string    // why the last join failed
	addr    *addrForm // the network address page (address_page.go), when it is the one open
	// phone is the page a phone sends the network from over Bluetooth (phonewifi.go), and phoneStatus
	// how its offer stands.
	phone       bool
	phoneStatus improv.Status
}

// The sizes below are the ones this page was drawn at on a Show 5. Everything that is a length goes
// through paint.s, so the same layout comes out right on the Show 8's wider panel; wifiRows and
// keyRows are counts of things rather than lengths, so they stay as they are.
const (
	wifiRowTopBase    = 118
	wifiRowHeightBase = 44
	wifiRows          = 6
	wifiDoneBarBase   = 64

	keyTopBase    = 150
	keyHBase      = 62
	keyGapBase    = 6
	keyWBase      = 88
	keyRows       = 4
	keyMarginBase = 13
)

func (p *paint) wifiRowTop() int    { return p.s(wifiRowTopBase) }
func (p *paint) wifiRowHeight() int { return p.s(wifiRowHeightBase) }
func (p *paint) wifiDoneBar() int   { return p.s(wifiDoneBarBase) }
func (p *paint) keyTop() int        { return p.s(keyTopBase) }
func (p *paint) keyH() int          { return p.s(keyHBase) }
func (p *paint) keyGap() int        { return p.s(keyGapBase) }
func (p *paint) keyW() int          { return p.s(keyWBase) }
func (p *paint) keyMargin() int     { return p.s(keyMarginBase) }
func (p *paint) buttonWide() int    { return p.s(buttonWideBase) }
func (p *paint) buttonGap() int     { return p.s(buttonGapBase) }

var (
	keyRowsLetters = []string{"qwertyuiop", "asdfghjkl", "zxcvbnm"}
	keyRowsSymbols = []string{"1234567890", "-_.,!?@#/", "$%&*()'~+"}
)

// wifiHit is what a tap on the network list landed on.
type wifiHit struct {
	row    int // a network row, or -1
	rescan bool
	scanQR bool
	phone  bool
	done   bool
}

func (r *renderer) wifiListHit(x, y int) wifiHit {
	h := wifiHit{row: -1}
	top, rowH := r.wifiRowTop(), r.wifiRowHeight()
	switch {
	case y >= r.h-r.wifiDoneBar():
		for _, it := range r.wifiBar() {
			if x >= it.x0 && x < it.x1 {
				switch it.act {
				case "rescan":
					h.rescan = true
				case "qr":
					h.scanQR = true
				case "phone":
					h.phone = true
				case "done":
					h.done = true
				}
			}
		}
	case y >= top && (y-top)/rowH < wifiRows:
		h.row = (y - top) / rowH
	}
	return h
}

// keyAt maps a tap on the keyboard page to a key: a character, or "shift", "symbols", "space",
// "backspace", "cancel", "join"; empty for nothing.
func (r *renderer) keyAt(x, y int, symbols bool) string {
	keyTop, keyH, keyGap, keyW, keyMargin := r.keyTop(), r.keyH(), r.keyGap(), r.keyW(), r.keyMargin()
	if y < keyTop {
		return ""
	}
	row := (y - keyTop) / (keyH + keyGap)
	if row >= keyRows {
		return ""
	}
	pitch := keyW + keyGap
	switch row {
	case 0, 1, 2:
		letters := keyRowsLetters[row]
		if symbols {
			letters = keyRowsSymbols[row]
		}
		x0 := keyMargin + (10-len(letters))*pitch/2
		if row == 2 && !symbols {
			// Shift on the left, backspace on the right, the letters between.
			if x >= keyMargin && x < keyMargin+pitch+keyW/2 {
				return "shift"
			}
			if x >= r.w-keyMargin-pitch-keyW/2 {
				return "backspace"
			}
		} else if row == 2 && symbols && x >= r.w-keyMargin-pitch-keyW/2 {
			return "backspace"
		}
		i := (x - x0) / pitch
		if i < 0 || i >= len(letters) || x < x0 {
			return ""
		}
		return string(letters[i])
	default:
		// [symbols] [    space    ] [cancel] [join]
		switch {
		case x < keyMargin+pitch*2:
			return "symbols"
		case x < keyMargin+pitch*6:
			return "space"
		case x < keyMargin+pitch*8:
			return "cancel"
		default:
			return "join"
		}
	}
}

func (r *renderer) wifiPage(s scene) {
	w := s.wifi
	if w.phone {
		r.phoneWifiPage(w.phoneStatus)
		return
	}
	if w.addr != nil {
		r.addressPage(s)
		return
	}
	if w.pick != nil {
		r.keyboardPage(s)
		return
	}
	r.text(r.body, tr("wi_fi"), r.margin, r.s(52), amber)
	t := clockHM(s.now)
	r.text(r.small, t, r.w-r.margin-r.width(r.small, t), r.s(52), dim)
	line := tr("not_connected")
	if w.status.Connected {
		line = fmt.Sprintf(tr("ui_connected_to_s"), w.status.SSID)
		if a := shownAddress(w.status); a != "" {
			line += "  ·  " + a
		}
	} else if w.status.SSID != "" {
		line = w.status.SSID + ": " + w.status.State
	}
	if w.mac != "" {
		line += "  ·  MAC " + w.mac
	}
	if w.busy != "" {
		line = w.busy
	} else if w.err != "" {
		line = w.err
	}
	r.text(r.tiny, line, r.margin, r.s(92), dim)

	if len(w.nets) == 0 {
		msg := tr("no_networks_heard_yet")
		if w.scanning {
			msg = strings.TrimSuffix(tr("ui_scanning"), "…") + "..."[:int(s.now.UnixMilli()/400%4)]
		}
		r.text(r.small, msg, r.margin, r.wifiRowTop()+r.s(34), dim)
	}
	rowTop, rowH := r.wifiRowTop(), r.wifiRowHeight()
	btnW, btnGap := r.buttonWide(), r.buttonGap()
	start, end, more := pageWith(len(w.nets), w.page, wifiRows)
	for i, n := range w.nets[start:end] {
		top := rowTop + i*rowH
		draw.Draw(r.dst, image.Rect(r.margin, top+rowH-r.s(1), r.w-r.margin, top+rowH), image.NewUniform(ember), image.Point{}, draw.Src)
		c := cream
		if n.SSID == w.status.SSID && w.status.Connected {
			c = amber
		}
		r.text(r.small, n.SSID, r.margin, top+r.s(31), c)
		info := bars(n.Signal)
		if n.Enterprise {
			info += "  ·  " + tr("ui_wifi_login")
		} else if n.Secured {
			info += "  ·  " + tr("ui_wifi_locked")
		}
		label := tr("connect")
		if n.SSID == w.status.SSID && w.status.Connected {
			label = tr("ui_wifi_joined")
		}
		// The button grows for a word longer than Connect, as some languages have, rather than let it
		// spill out; the row's info moves left with it.
		bw := max(btnW, r.width(r.tiny, label)+r.s(24))
		r.text(r.tiny, info, r.w-r.margin-bw-btnGap-r.width(r.tiny, info), top+r.s(29), dim)
		r.bevel(image.Rect(r.w-r.margin-bw, top+r.s(7), r.w-r.margin, top+rowH-r.s(7)), shift(ember, 12), true)
		r.text(r.tiny, label, r.w-r.margin-bw+(bw-r.width(r.tiny, label))/2, top+r.s(29), cream)
	}
	if more {
		top := rowTop + (wifiRows-1)*rowH
		r.text(r.small, tr("ui_more"), r.margin, top+r.s(31), dim)
		r.bevel(image.Rect(r.w-r.margin-btnW, top+r.s(7), r.w-r.margin, top+rowH-r.s(7)), shift(ember, 12), true)
		r.text(r.tiny, tr("next"), r.w-r.margin-btnW+(btnW-r.width(r.tiny, tr("next")))/2, top+r.s(29), cream)
	}

	// The bar: rescan on the left, done on the right, and between them Scan a Wi-Fi QR code where this
	// build and board have a camera, and Bluetooth where a phone can send the network over it.
	top := r.h - r.wifiDoneBar()
	draw.Draw(r.dst, image.Rect(0, top, r.w, r.h), image.NewUniform(ember), image.Point{}, draw.Src)
	for i, it := range r.wifiBar() {
		if i > 0 {
			draw.Draw(r.dst, image.Rect(it.x0-r.s(1), top+r.s(10), it.x0+r.s(1), r.h-r.s(10)), image.NewUniform(dim), image.Point{}, draw.Src)
		}
		r.wifiBarLabel(it.x0, it.x1, top, it.label)
	}
}

// wifiBarItem is one answer of the bottom bar, across x0..x1.
type wifiBarItem struct {
	act, label string
	x0, x1     int
}

// wifiBar is the bottom bar's answers, left to right. The QR one has two shares of the width, its
// words being the longest.
func (r *renderer) wifiBar() []wifiBarItem {
	items := []wifiBarItem{{act: "rescan", label: tr("ui_rescan")}}
	shares := []int{1}
	if wifiQROffered() {
		items, shares = append(items, wifiBarItem{act: "qr", label: tr("ui_wifi_qr_scan")}), append(shares, 2)
	}
	if improv.OnScreen {
		items, shares = append(items, wifiBarItem{act: "phone", label: tr("ui_improv_button")}), append(shares, 1)
	}
	items, shares = append(items, wifiBarItem{act: "done", label: tr("done")}), append(shares, 1)
	total := 0
	for _, n := range shares {
		total += n
	}
	at := 0
	for i := range items {
		items[i].x0 = r.w * at / total
		at += shares[i]
		items[i].x1 = r.w * at / total
	}
	return items
}

// wifiBarLabel draws one label centered in x0..x1 of the Wi-Fi page's bottom bar, stepping down in
// type size when a longer language needs it.
func (r *renderer) wifiBarLabel(x0, x1, top int, label string) {
	maxW := x1 - x0 - r.s(20)
	// Two lines, where a label has a line break (the Bluetooth button's), in the small type.
	if first, second, two := strings.Cut(label, "\n"); two {
		r.wifiBarLabel2(x0, x1, top, first, second)
		return
	}
	face, dy := r.body, r.s(45)
	if r.width(face, label) > maxW {
		face, dy = r.small, r.s(41)
	}
	if r.width(face, label) > maxW {
		face, dy = r.tiny, r.s(39)
	}
	label = r.fitText(face, label, maxW)
	r.text(face, label, x0+(x1-x0-r.width(face, label))/2, top+dy, cream)
}

// wifiBarLabel2 draws a label of two lines, centered in x0..x1 of the bottom bar.
func (r *renderer) wifiBarLabel2(x0, x1, top int, first, second string) {
	maxW := x1 - x0 - r.s(20)
	face := r.small
	if r.width(face, first) > maxW || r.width(face, second) > maxW {
		face = r.tiny
	}
	// The pair of lines is centered in the bar: its top is the cap height of the first line, its bottom the
	// baseline of the second.
	m := face.Metrics()
	capH := m.CapHeight.Ceil()
	if capH == 0 {
		capH = m.Ascent.Ceil() * 7 / 10
	}
	gap := r.s(8)
	block := 2*capH + gap
	base := top + (r.wifiDoneBar()-block)/2 + capH
	for i, line := range []string{first, second} {
		line = r.fitText(face, line, maxW)
		r.text(face, line, x0+(x1-x0-r.width(face, line))/2, base+i*(capH+gap), cream)
	}
}

// fitText trims s with an ellipsis when it is wider than maxW in face.
func (r *renderer) fitText(face font.Face, s string, maxW int) string {
	if maxW <= 0 || r.width(face, s) <= maxW {
		return s
	}
	for utf8.RuneCountInString(s) > 1 {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
		if r.width(face, s+"…") <= maxW {
			return s + "…"
		}
	}
	return s
}

// pageWith is pageOf for a page of rows rows: the list's slice, and whether a More row is needed.
func pageWith(n, page, rows int) (start, end int, more bool) {
	if n <= rows {
		return 0, n, false
	}
	per := rows - 1
	pages := (n + per - 1) / per
	page %= pages
	start = page * per
	end = start + per
	if end > n {
		end = n
	}
	return start, end, true
}

// bars is a signal strength as a word.
func bars(dbm int) string {
	switch {
	case dbm >= -55:
		return tr("ui_wifi_strong")
	case dbm >= -70:
		return tr("ui_wifi_good")
	case dbm >= -80:
		return tr("ui_wifi_weak")
	}
	return tr("ui_wifi_faint")
}

func (r *renderer) keyboardPage(s scene) {
	w := s.wifi
	shown := w.text
	if w.busy != "" {
		shown = w.busy
	} else if w.err != "" {
		shown = w.err
	}
	title, goLabel := tr("ui_password_for_s"), tr("connect")
	if w.pick.Enterprise {
		switch w.step {
		case loginUser:
			title, goLabel = tr("ui_username_for_s"), tr("next")
		case loginPass:
			goLabel = tr("next")
		case loginServer:
			title = tr("ui_server_for_s")
		}
	}
	r.keyboard(fmt.Sprintf(title, w.pick.SSID), shown, w.busy != "" || w.err != "",
		w.shift, w.symbols, goLabel)
}

// keyboard draws a title, the field with shown in it (dimmed, with no cursor, when it is a message
// rather than what was typed) and the keys under it, the last one labeled with what it does. keyAt
// reads taps on it. The Wi-Fi passphrase and first run's name both type on it.
func (r *renderer) keyboard(title, shown string, message, shifted, symbols bool, goLabel string) {
	keyTop, keyH, keyGap, keyW, keyMargin := r.keyTop(), r.keyH(), r.keyGap(), r.keyW(), r.keyMargin()
	r.text(r.small, title, r.margin, r.s(46), amber)
	// The field.
	field := image.Rect(r.margin, r.s(66), r.w-r.margin, r.s(126))
	r.bevel(field, shift(walnut, 8), false)
	for r.width(r.small, shown+"|") > field.Dx()-r.s(30) && utf8.RuneCountInString(shown) > 1 {
		_, size := utf8.DecodeRuneInString(shown) // a whole character, as a page's text can have any
		shown = shown[size:]
	}
	c := cream
	if message {
		c = dim
	} else {
		shown += "|"
	}
	r.text(r.small, shown, field.Min.X+r.s(15), r.s(109), c)

	pitch := keyW + keyGap
	for row := 0; row < 3; row++ {
		letters := keyRowsLetters[row]
		if symbols {
			letters = keyRowsSymbols[row]
		}
		x0 := keyMargin + (10-len(letters))*pitch/2
		y0 := keyTop + row*(keyH+keyGap)
		for i, ch := range letters {
			label := string(ch)
			if shifted && !symbols {
				label = strings.ToUpper(label)
			}
			r.key(image.Rect(x0+i*pitch, y0, x0+i*pitch+keyW, y0+keyH), label, false)
		}
		if row == 2 {
			if !symbols {
				r.key(image.Rect(keyMargin, y0, x0-keyGap, y0+keyH), tr("ui_key_shift"), shifted)
			}
			r.key(image.Rect(x0+len(letters)*pitch, y0, r.w-keyMargin, y0+keyH), tr("del"), false)
		}
	}
	y0 := keyTop + 3*(keyH+keyGap)
	sym := "123"
	if symbols {
		sym = "abc"
	}
	r.key(image.Rect(keyMargin, y0, keyMargin+pitch*2-keyGap, y0+keyH), sym, symbols)
	r.key(image.Rect(keyMargin+pitch*2, y0, keyMargin+pitch*6-keyGap, y0+keyH), tr("ui_key_space"), false)
	r.key(image.Rect(keyMargin+pitch*6, y0, keyMargin+pitch*8-keyGap, y0+keyH), tr("cancel"), false)
	r.key(image.Rect(keyMargin+pitch*8, y0, r.w-keyMargin, y0+keyH), goLabel, true)
}

// key draws one key.
func (r *renderer) key(rect image.Rectangle, label string, lit bool) {
	fill := shift(ember, 14)
	ink := cream
	if lit {
		fill, ink = amber, walnut
	}
	r.bevel(rect, fill, true)
	face := r.small
	if r.width(face, label) > rect.Dx()-r.s(10) {
		face = r.tiny
	}
	r.text(face, label, rect.Min.X+(rect.Dx()-r.width(face, label))/2, rect.Min.Y+rect.Dy()/2+r.s(12), ink)
}

// keyRow draws keys of one size: every label in the smaller type when any one of them needs it, so a
// row of choices does not mix two sizes.
func (r *renderer) keyRow(rects []image.Rectangle, labels []string, lit func(i int) bool) {
	small := true
	for i, b := range rects {
		if r.width(r.small, labels[i]) > b.Dx()-r.s(10) {
			small = false
		}
	}
	for i, b := range rects {
		fill, ink := shift(ember, 14), cream
		if lit(i) {
			fill, ink = amber, walnut
		}
		r.bevel(b, fill, true)
		face := r.tiny
		if small {
			face = r.small
		}
		r.text(face, labels[i], b.Min.X+(b.Dx()-r.width(face, labels[i]))/2, b.Min.Y+b.Dy()/2+r.s(12), ink)
	}
}

// shownAddress is the address a joined Wi-Fi is shown with: its IPv4 one, or on a network that gives
// none, its IPv6 one (firstIPv6, #1063); empty with neither.
func shownAddress(st wifi.Status) string {
	if st.Address != "" || !st.Connected {
		return st.Address
	}
	return firstIPv6()
}

// wifiSummary is a line for the connection.
func wifiSummary(st wifi.Status) string {
	switch {
	case st.Connected && shownAddress(st) != "":
		return fmt.Sprintf("%s  ·  %s", st.SSID, shownAddress(st))
	case st.Connected:
		return st.SSID + "  ·  " + tr("ui_wifi_no_address")
	case st.SSID != "":
		return st.SSID + "  ·  " + st.State
	}
	return tr("not_connected")
}
