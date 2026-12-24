//go:build !dot

package display

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// fakeHost is the add-on host as the screen sees it, with add-ons and scenes a test gives it, and what the
// screen told it.
type fakeHost struct {
	mu      sync.Mutex
	tiles   []addonhost.ScreenTile
	scenes  map[string]hostScene // by id and where: "meals/page"
	images  map[string][]byte    // by name
	holding string
	listens bool // its add-ons hold listen.longer
	calls   []string
	revs    []uint64 // the revisions taps were sent with
}

func (h *fakeHost) ListensLonger(string) bool { return h.listens }

func (h *fakeHost) note(s string) { h.mu.Lock(); h.calls = append(h.calls, s); h.mu.Unlock() }

func (h *fakeHost) ScreenTiles() []addonhost.ScreenTile {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]addonhost.ScreenTile(nil), h.tiles...)
}

func (h *fakeHost) Scene(id, on string) (addonhost.Scene, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	sc, ok := h.scenes[id+"/"+on]
	return sc, ok
}

func (h *fakeHost) set(id, on string, root addonapi.Block, at time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.scenes == nil {
		h.scenes = map[string]hostScene{}
	}
	rev := h.scenes[id+"/"+on].Rev + 1
	h.scenes[id+"/"+on] = hostScene{Root: root, Rev: rev, At: at, Set: rev}
}

// setLine is the add-on setting its card in a line (addonapi.FormLine).
func (h *fakeHost) setLine(id string, root addonapi.Block, at time.Time) {
	h.set(id, addonapi.OnCard, root, at)
	h.mu.Lock()
	defer h.mu.Unlock()
	sc := h.scenes[id+"/"+addonapi.OnCard]
	sc.Form = addonapi.FormLine
	h.scenes[id+"/"+addonapi.OnCard] = sc
}

// lineScene is a line card as Meals would send one: tonight's dish in bold and what is left to buy, small.
func lineScene() addonapi.Block {
	return addonapi.Row(addonapi.Block{Type: addonapi.BlockText, Text: "Tonight: Lentil soup", Bold: true},
		addonapi.Block{Type: addonapi.BlockText, Text: "12 to buy", Size: addonapi.SizeSmall})
}

// patch is the add-on patching its scene: a new revision of the same scene.set.
func (h *fakeHost) patch(id, on string, root addonapi.Block, at time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	cur := h.scenes[id+"/"+on]
	h.scenes[id+"/"+on] = hostScene{Root: root, Rev: cur.Rev + 1, At: at, Set: cur.Set}
}

func (h *fakeHost) Shown(id, on string, shown bool) {
	h.note("shown " + id + " " + on + " " + map[bool]string{true: "on", false: "off"}[shown])
}

func (h *fakeHost) Touch(id, on, block string, rev uint64) bool {
	h.note("touch " + id + " " + on + " " + block)
	h.mu.Lock()
	h.revs = append(h.revs, rev)
	h.mu.Unlock()
	return true
}
func (h *fakeHost) Left(id string) { h.note("left " + id) }
func (h *fakeHost) Change(id, on, block string, rev uint64, value any) bool {
	h.note(fmt.Sprintf("change %s %s %s %v", id, on, block, value))
	h.mu.Lock()
	h.revs = append(h.revs, rev)
	h.mu.Unlock()
	return true
}
func (h *fakeHost) Swipe(id, direction string) bool {
	h.note("swipe " + id + " " + direction)
	return true
}
func (h *fakeHost) Back(id string) bool   { h.note("back " + id); return true }
func (h *fakeHost) DismissCard(id string) { h.note("dismiss " + id) }
func (h *fakeHost) Asked(id string)       { h.note("asked " + id) }
func (h *fakeHost) Holding() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.holding
}
func (h *fakeHost) PanelOwner() string   { return "" }
func (h *fakeHost) PanelTaking() string  { return "" }
func (h *fakeHost) PanelReleasing() bool { return false }
func (h *fakeHost) ReleasePanel(id, reason string) string {
	h.note("release-panel " + id + " " + reason)
	return ""
}
func (h *fakeHost) PanelTouch(id string, finger int, phase string, x, y int) bool {
	if finger == 0 {
		h.note(fmt.Sprintf("panel-touch %s %s %d,%d", id, phase, x, y))
	} else {
		h.note(fmt.Sprintf("panel-touch %s#%d %s %d,%d", id, finger, phase, x, y))
	}
	return true
}
func (h *fakeHost) PanelInput(id string, inputs []addonapi.PanelInput) bool {
	h.note(fmt.Sprintf("panel-input %s %d", id, len(inputs)))
	return true
}
func (h *fakeHost) VideoStreamTap(id string) {
	h.note("video-stream-tap " + id)
}
func (h *fakeHost) setHolding(id string) {
	h.mu.Lock()
	h.holding = id
	h.mu.Unlock()
}

func (h *fakeHost) Image(id string, b *addonapi.Block) ([]byte, string, bool) {
	if len(b.Data) > 0 {
		return b.Data, id + "/d", true
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	data, ok := h.images[b.Name]
	return data, id + "/n:" + b.Name, ok
}

func (h *fakeHost) said(s string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range h.calls {
		if c == s {
			return true
		}
	}
	return false
}

// useHost has the screen see h as the add-on host for the test.
func useHost(t *testing.T, h *fakeHost) {
	t.Helper()
	was := addonHost
	addonHost = func() screenHost { return h }
	forgetTiles()
	t.Cleanup(func() { addonHost = was; forgetTiles() })
}

// photo is a made-up photo, w by h: a warm sky over a dark field, with a sun.
func photo(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			c := color.RGBA{uint8(200 - 80*y/h), uint8(120 + 60*x/w), uint8(60 + 100*y/h), 255}
			if y > h*2/3 {
				c = color.RGBA{40, uint8(70 + 30*x/w), 40, 255}
			}
			dx, dy := x-w*3/4, y-h/3
			if dx*dx+dy*dy < (h/8)*(h/8) {
				c = color.RGBA{250, 220, 120, 255}
			}
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// Sample scenes, as an add-on like Meals would send them.

func cookingPage() addonapi.Block {
	tabs := addonapi.Row(addonapi.Chip("shopping", "Shopping", "mdi:cart"), addonapi.Chip("plan", "Plan", "mdi:calendar"),
		addonapi.Block{Type: addonapi.BlockChip, ID: "cooking", Label: "Cooking", Icon: "mdi:pot-steam", Selected: true})
	tabs.Spacing = "small"
	pic := addonapi.ImageNamed("dish")
	pic.Fit, pic.Weight = "cover", 1
	steps := addonapi.Column(
		addonapi.Block{Type: addonapi.BlockText, Text: "Step 2 of 5", Size: addonapi.SizeSmall},
		addonapi.Block{Type: addonapi.BlockText, ID: "step", Text: "Stir the onions until they are soft and golden, about eight minutes.", Size: addonapi.SizeTitle, MaxLines: 3},
		addonapi.Block{Type: addonapi.BlockProgress, ID: "timer", Timer: "local:onions"},
	)
	steps.Weight = 2
	body := addonapi.Row(pic, steps)
	body.Weight, body.Spacing = 1, "large"
	buttons := addonapi.Row(addonapi.Button("back", "Back", "mdi:arrow-left"), addonapi.Block{Type: addonapi.BlockSpacer, Weight: 1},
		addonapi.Button("timer_start", "", "mdi:timer-outline"), addonapi.Button("next", "Next step", "mdi:arrow-right"))
	return addonapi.Column(tabs, body, buttons)
}

func blocksPage() addonapi.Block {
	half := 0.6
	return addonapi.Column(
		addonapi.Row(
			addonapi.Block{Type: addonapi.BlockText, Text: "42°", Size: addonapi.SizeHuge, Bold: true},
			addonapi.Column(
				addonapi.Block{Type: addonapi.BlockText, Text: "A title, bold", Size: addonapi.SizeTitle, Bold: true},
				addonapi.Text("Body words wrap.\nLine breaks stay."),
			),
		),
		addonapi.Row(addonapi.Button("play", "Play", "mdi:play"), addonapi.Button("pause", "", "mdi:pause")),
		addonapi.Row(addonapi.Chip("chip", "A chip", ""), addonapi.Block{Type: addonapi.BlockChip, ID: "picked", Label: "Picked", Icon: "mdi:check", Selected: true}),
		addonapi.Block{Type: addonapi.BlockProgress, Value: &half},
		addonapi.Divider(),
		addonapi.Block{Type: addonapi.BlockText, Text: "Small words, centered", Size: addonapi.SizeSmall, Align: "center"},
	)
}

func cardsPage() addonapi.Block {
	cards := addonapi.Row(
		addonapi.Card("accent", addonapi.Block{Type: addonapi.BlockText, Text: "Accent", Bold: true}, addonapi.Text("The theme's accent")),
		addonapi.Card("dim", addonapi.Block{Type: addonapi.BlockText, Text: "Dim", Bold: true}, addonapi.Text("And its dim")),
		addonapi.Card("", addonapi.Block{Type: addonapi.BlockText, Text: "Plain", Bold: true}, addonapi.Text("No mark")),
	)
	cards.Spacing = "small"
	return addonapi.Column(cards,
		addonapi.Row(addonapi.ImageNamed("thumb"), addonapi.Spacer(),
			addonapi.Block{Type: addonapi.BlockText, Text: "An image put by name, and one still to come:", Size: addonapi.SizeSmall},
			addonapi.Image("http://192.168.1.20/missing.png")),
	)
}

func listPage() addonapi.Block {
	item := func(id, name, sub string) addonapi.Block {
		thumb := addonapi.ImageNamed("thumb")
		return addonapi.Block{Type: addonapi.BlockRow, ID: id, Children: []addonapi.Block{thumb,
			addonapi.Column(addonapi.Block{Type: addonapi.BlockText, Text: name, Bold: true}, addonapi.Block{Type: addonapi.BlockText, Text: sub, Size: addonapi.SizeSmall})}}
	}
	fav := item("soup", "Tomato soup", "30 min · 4 servings")
	fav.Children = append(fav.Children, addonapi.Block{Type: addonapi.BlockSpacer, Weight: 1}, addonapi.Chip("soup_fav", "", "mdi:star"))
	return addonapi.Column(
		addonapi.Block{Type: addonapi.BlockText, Text: "Recipes", Size: addonapi.SizeTitle, Bold: true},
		addonapi.List(
			addonapi.Section{Heading: "Soups", Items: []addonapi.Block{fav, item("stew", "Lentil stew", "45 min"), item("pho", "Pho", "2 h")}},
			addonapi.Section{Heading: "Bread", Items: []addonapi.Block{item("rye", "Rye loaf", "3 h"), item("flat", "Flatbread", "25 min"), addonapi.Text("An item with no id is not tapped.")}},
		),
	)
}

func cardScene() addonapi.Block {
	return addonapi.Row(addonapi.ImageNamed("thumb"),
		addonapi.Column(addonapi.Block{Type: addonapi.BlockText, Text: "Stir the onions", Size: addonapi.SizeTitle, MaxLines: 1},
			addonapi.Block{Type: addonapi.BlockProgress, Timer: "local:onions"}),
		addonapi.Chip("next", "Next", "mdi:arrow-right"))
}

func armedPage() addonapi.Block {
	modes := addonapi.Row(
		addonapi.Block{Type: addonapi.BlockChip, ID: "away", Label: "Away", Icon: "mdi:shield-lock", Selected: true},
		addonapi.Chip("home", "Home", "mdi:home-lock"),
	)
	modes.Spacing = "small"
	status := addonapi.Card("accent",
		addonapi.Block{Type: addonapi.BlockText, Text: "Armed away", Size: addonapi.SizeTitle, Bold: true},
		addonapi.Text("All doors and windows are locked."))
	actions := addonapi.Row(
		addonapi.Block{Type: addonapi.BlockText, Text: "Hold both volume buttons to leave", Size: addonapi.SizeSmall, Weight: 1},
		addonapi.Button("chime", "Chime", "mdi:bell-outline"),
	)
	return addonapi.Column(modes, status, addonapi.Block{Type: addonapi.BlockSpacer, Weight: 1}, actions)
}

// controlsPage is the controls an add-on takes a choice or a number with: a row of tabs, one selected (the
// add-on's to set), a stepper for the servings, toggles, and a list whose rows have a picture or an icon
// at their start.
func controlsPage() addonapi.Block {
	tabs := addonapi.Row(addonapi.Block{Type: addonapi.BlockChip, ID: "tab_week", Label: "This week", Selected: true},
		addonapi.Chip("tab_next", "Next week", ""))
	tabs.Spacing = "small"
	rows := addonapi.List(addonapi.Section{Heading: "Tonight", Items: []addonapi.Block{
		{Type: addonapi.BlockRow, ID: "soup", Name: "thumb", Children: []addonapi.Block{
			addonapi.Block{Type: addonapi.BlockText, Text: "Tomato soup", Bold: true}}},
		{Type: addonapi.BlockRow, ID: "oven", Icon: "mdi:stove", Children: []addonapi.Block{addonapi.Text("Oven at 200°")}},
	}})
	return addonapi.Column(tabs,
		addonapi.Stepper("servings", "Servings", 4, 1, 12, 1, "people"),
		addonapi.Toggle("warm", "Keep warm", true),
		addonapi.Toggle("alarm", "Ring when done", false),
		rows)
}

// dotsPage is a recipe's step page as the Meals add-on sends it: the step's words, and at the foot Back,
// the page dots between (the overview and seven steps, the third lit) and Next; under it a long recipe's
// dots, more than a row has room for, near their end.
func dotsPage() addonapi.Block {
	words := addonapi.Block{Type: addonapi.BlockText, Text: "Stir the onions until they are soft and golden, about eight minutes.", Size: addonapi.SizeTitle, MaxLines: 3, Weight: 1}
	dots := addonapi.Dots("step_dots", 8, 2)
	dots.Weight = 1
	foot := addonapi.Row(addonapi.Chip("back", "Back", "mdi:arrow-left"), dots,
		addonapi.Block{Type: addonapi.BlockChip, ID: "next", Label: "Next", Icon: "mdi:arrow-right", Selected: true})
	return addonapi.Column(addonapi.Block{Type: addonapi.BlockText, Text: "Step 2 of 7", Size: addonapi.SizeSmall},
		words, foot, addonapi.Dots("long_dots", 40, 37))
}

// overflowPage is a page whose left column holds more than its row's room: a picture, a timer's bar, a
// toggle and a stepper beside a list, over a status line and the way on, as an add-on might well send.
func overflowPage() addonapi.Block {
	left := addonapi.Column(addonapi.ImageNamed("dish"), addonapi.Block{Type: addonapi.BlockProgress, Timer: "local:onions"},
		addonapi.Toggle("warm", "Keep warm", true), addonapi.Stepper("servings", "Servings", 5, 1, 12, 1, ""))
	left.Weight = 2
	var items []addonapi.Block
	for i := 1; i <= 5; i++ {
		r := addonapi.Block{Type: addonapi.BlockRow, ID: fmt.Sprintf("item_%d", i), Children: []addonapi.Block{addonapi.Text(fmt.Sprintf("Item %d", i))}}
		if i%2 == 0 {
			r.Icon = "mdi:food-apple"
		} else {
			r.Name = "thumb"
		}
		items = append(items, r)
	}
	list := addonapi.List(addonapi.Section{Heading: "Tap an item", Items: items})
	list.Weight = 3
	middle := addonapi.Row(left, list)
	middle.Weight = 1
	status := addonapi.Block{Type: addonapi.BlockText, ID: "status", Text: "Last: touch item_2 on page", Size: addonapi.SizeSmall}
	on := addonapi.Spacer()
	on.Weight = 1
	return addonapi.Column(addonapi.Title("Screen demo"),
		addonapi.Row(addonapi.Chip("one", "Chip one", ""), addonapi.Chip("two", "Chip two", ""),
			addonapi.Block{Type: addonapi.BlockChip, ID: "three", Label: "Chip three", Selected: true}),
		middle, status,
		addonapi.Row(addonapi.Button("back", "Back", "mdi:arrow-left"), on, addonapi.Button("next", "Next", "mdi:arrow-right")))
}

// crowdedCard is a card of words, a timer's bar and a chip row, more than a card's third of the screen
// holds on a Show 8.
func crowdedCard() addonapi.Block {
	return addonapi.Column(addonapi.Text("Hello card"), addonapi.Block{Type: addonapi.BlockProgress, Timer: "local:onions"},
		addonapi.Row(addonapi.Chip("chip", "Card chip", "mdi:gesture-tap")))
}

// sampleHost is a host with Meals running, its page and card set, and its images put.
func sampleHost(t *testing.T, page addonapi.Block) *fakeHost {
	t.Helper()
	h := &fakeHost{tiles: []addonhost.ScreenTile{{ID: "meals", Name: "Meals"}, {ID: "plex", Name: "Plex Remote"}},
		images: map[string][]byte{"dish": photo(t, 640, 480), "thumb": photo(t, 96, 96)}}
	at := time.Date(2026, 11, 27, 18, 5, 0, 0, time.Local)
	h.set("meals", addonapi.OnPage, page, at)
	h.set("meals", addonapi.OnCard, cardScene(), at)
	return h
}

// sampleTimers is the onions' timer, 4:12 of 8 minutes left.
func sampleTimers() []timer.Countdown {
	return []timer.Countdown{{ID: "local:onions", Name: "Meals: onions", Left: 4*time.Minute + 12*time.Second, Total: 8 * time.Minute, Active: true, Owner: "meals"}}
}

// addonPageOf is h's page of id as a frame would draw it, its images decoded at once.
func addonPageOf(h *fakeHost, id string) *addonPageView {
	sc, ok := h.Scene(id, addonapi.OnPage)
	full := false
	for _, t := range h.ScreenTiles() {
		full = full || (t.ID == id && t.Full)
	}
	return &addonPageView{id: id, name: addonNameIn(h, id), icon: addonIconIn(h, id), sc: sc, has: ok, held: h.Holding() == id, full: full,
		images: func(b *addonapi.Block) ([]byte, string, bool) { return h.Image(id, b) }, pics: picturesNow}
}

// addonCardOf is h's card of id likewise.
func addonCardOf(h *fakeHost, id string) *addonCardView {
	sc, _ := h.Scene(id, addonapi.OnCard)
	return &addonCardView{id: id, name: addonNameIn(h, id), icon: addonIconIn(h, id), sc: sc,
		images: func(b *addonapi.Block) ([]byte, string, bool) { return h.Image(id, b) }, pics: picturesNow}
}

func addonIconIn(h *fakeHost, id string) string {
	for _, t := range h.ScreenTiles() {
		if t.ID == id {
			return t.Icon
		}
	}
	return ""
}

// withIcon gives h's Meals the icon a catalog reviewer chose for it.
func withIcon(h *fakeHost, icon string) {
	h.mu.Lock()
	h.tiles[0].Icon = icon
	h.mu.Unlock()
	forgetTiles()
}

func addonNameIn(h *fakeHost, id string) string {
	for _, t := range h.ScreenTiles() {
		if t.ID == id {
			return t.Name
		}
	}
	return id
}

// A layout puts every block inside its room, finds what can be tapped, the innermost first, and
// scrolls a list within its view only.
func TestSceneLayout(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 960, 480))
	p := &paint{dst: img, w: 960, h: 480}
	h := sampleHost(t, listPage())
	room := image.Rect(28, 94, 960-28, 480-18)
	sc, _ := h.Scene("meals", addonapi.OnPage)
	lay := p.layoutScene(&sc.Root, room, false, func(b *addonapi.Block) ([]byte, string, bool) { return h.Image("meals", b) })
	if len(lay.lists) != 1 {
		t.Fatalf("lists: %d", len(lay.lists))
	}
	view := lay.lists[0].view
	if !view.In(room) || view.Dy() <= 0 || lay.maxScroll(0) <= 0 {
		t.Fatalf("the list's view %v in %v, scrolling %d", view, room, lay.maxScroll(0))
	}
	for i, b := range lay.boxes {
		if b.list == 0 && !b.r.In(room) {
			t.Errorf("box %d (%s) at %v is outside the room %v", i, b.b.Type, b.r, room)
		}
	}
	var soup, star image.Rectangle
	for i, b := range lay.boxes {
		switch b.tap {
		case "soup":
			_, soup = lay.at(i, nil, image.Point{})
		case "soup_fav":
			_, star = lay.at(i, nil, image.Point{})
		}
	}
	if soup.Empty() || star.Empty() || !star.In(soup) {
		t.Fatalf("the item %v and its chip %v", soup, star)
	}
	mid := func(r image.Rectangle) image.Point { return r.Min.Add(r.Size().Div(2)) }
	if got := lay.tapAt(mid(star), 0, nil, image.Point{}); got != "soup_fav" {
		t.Errorf("a tap on the chip in an item is %q", got)
	}
	if got := lay.tapAt(image.Pt(soup.Min.X+p.s(150), mid(soup).Y), 0, nil, image.Point{}); got != "soup" {
		t.Errorf("a tap on the item is %q", got)
	}
	// Scrolled past it, the item is not tapped, even where it would be under the view's edge.
	scrolls := []int{lay.maxScroll(0)}
	if got := lay.tapAt(mid(soup), 0, scrolls, image.Point{}); got == "soup" {
		t.Error("an item scrolled out of view was tapped")
	}
	if got := lay.tapAt(image.Pt(mid(soup).X, view.Min.Y-5), 0, scrolls, image.Point{}); got != "" {
		t.Errorf("a tap above the list found %q", got)
	}
}

// Page dots are laid out as the device's own: one place to tap for each, at least minTap either way, in
// the middle of the room they have, the lit one among them; with more than the room holds, as many as fit
// around the lit one; with room for fewer than two, none. A tap on a dot finds the dots and its number.
func TestDotsLayout(t *testing.T) {
	for _, p := range []*paint{
		{dst: image.NewRGBA(image.Rect(0, 0, 960, 480)), w: 960, h: 480},
		{dst: image.NewRGBA(image.Rect(0, 0, 1280, 800)), w: 1280, h: 800, sNum: 1280, sDen: 960},
		{dst: image.NewRGBA(image.Rect(0, 0, 480, 480)), w: 480, h: 480, round: true},
	} {
		page := dotsPage()
		room := image.Rect(0, 0, p.w, p.h)
		lay := p.layoutScene(&page, room, false, nil)
		dots := map[string][]int{} // each dots block's boxes, by id
		var back, next image.Rectangle
		for i, b := range lay.boxes {
			switch {
			case b.dot:
				if b.r.Dx() < minTap || b.r.Dy() < minTap || !b.r.In(room) {
					t.Errorf("%dx%d: dot %d of %s at %v, in %v", p.w, p.h, b.step, b.tap, b.r, room)
				}
				dots[b.tap] = append(dots[b.tap], i)
			case b.tap == "back":
				back = b.r
			case b.tap == "next":
				next = b.r
			}
		}
		// All eight between Back and Next on a Show; as many as fit around the lit one on a Spot's face.
		foot := dots["step_dots"]
		if (!p.round && len(foot) != 8) || len(foot) < 2 {
			t.Fatalf("%dx%d: %d of the foot's 8 dots", p.w, p.h, len(foot))
		}
		first, last := lay.boxes[foot[0]].r, lay.boxes[foot[len(foot)-1]].r
		if first.Min.X < back.Max.X || last.Max.X > next.Min.X {
			t.Errorf("%dx%d: the dots %v to %v, not between Back %v and Next %v", p.w, p.h, first, last, back, next)
		}
		if l, r := first.Min.X-back.Max.X, next.Min.X-last.Max.X; abs(l-r) > 2 {
			t.Errorf("%dx%d: the dots are %d from Back and %d from Next, not in the middle", p.w, p.h, l, r)
		}
		for n, i := range foot {
			if want := lay.boxes[foot[0]].step + n; lay.boxes[i].step != want || (n > 0 && lay.boxes[i].r.Min.X != lay.boxes[foot[n-1]].r.Max.X) {
				t.Errorf("%dx%d: dot %d at %v is numbered %d", p.w, p.h, want, lay.boxes[i].r, lay.boxes[i].step)
			}
		}
		if from, to := lay.boxes[foot[0]].step, lay.boxes[foot[len(foot)-1]].step; from > 2 || to < 2 {
			t.Errorf("%dx%d: the foot shows dots %d to %d, not the lit 2", p.w, p.h, from, to)
		}
		// The long recipe: as many as fit, a window around the lit 37 that ends at its last dot.
		long := dots["long_dots"]
		if len(long) < 2 || len(long) >= 40 {
			t.Fatalf("%dx%d: %d of 40 dots in a row of %d", p.w, p.h, len(long), room.Dx())
		}
		from, to := lay.boxes[long[0]].step, lay.boxes[long[len(long)-1]].step
		if to-from != len(long)-1 || from > 37 || to < 37 || to > 39 {
			t.Errorf("%dx%d: dots %d to %d of 40 shown around 37", p.w, p.h, from, to)
		}
		// As tall as the chips beside them, so the foot is no taller for them.
		if h := lay.boxes[foot[0]].r.Dy(); h != back.Dy() && h != minTap {
			t.Errorf("%dx%d: dots %d tall beside Back %d", p.w, p.h, h, back.Dy())
		}
		// A tap on the middle of a dot is that dot.
		at := lay.boxes[foot[1]]
		id, n, b := lay.tapStepAt(at.r.Min.Add(at.r.Size().Div(2)), 0, nil, image.Point{})
		if id != "step_dots" || n != at.step || b == nil || b.Type != addonapi.BlockDots {
			t.Errorf("%dx%d: a tap on dot %d is %q %d", p.w, p.h, at.step, id, n)
		}
		// With a finger's slop, a tap just inside a dot's edge is still that dot, not its neighbor (the dots
		// touch, so the neighbor's slop reaches over it), and the slop still reaches past the outer ends.
		const slop = 12
		for _, k := range []int{1, 2} {
			if k >= len(foot) {
				continue
			}
			at := lay.boxes[foot[k]]
			for _, pt := range []image.Point{{at.r.Max.X - 3, at.r.Min.Y + at.r.Dy()/2}, {at.r.Min.X + 2, at.r.Min.Y + at.r.Dy()/2}} {
				if id, n, _ := lay.tapStepAt(pt, slop, nil, image.Point{}); id != "step_dots" || n != at.step {
					t.Errorf("%dx%d: a tap at %v inside dot %d (%v) is %q %d", p.w, p.h, pt, at.step, at.r, id, n)
				}
			}
		}
		end := lay.boxes[foot[len(foot)-1]]
		if next.Min.X-end.r.Max.X <= slop {
			continue // Next is within a finger's slop of the last dot: the tap past it is fairly Next's
		}
		if id, n, _ := lay.tapStepAt(image.Pt(end.r.Max.X+slop/2, end.r.Min.Y+end.r.Dy()/2), slop, nil, image.Point{}); id != "step_dots" || n != end.step {
			t.Errorf("%dx%d: a tap just past the last dot %d is %q %d", p.w, p.h, end.step, id, n)
		}
	}
	// Room for two of five: none, as the lit one would have no neighbor on one side to go on to.
	p2 := &paint{dst: image.NewRGBA(image.Rect(0, 0, 960, 480)), w: 960, h: 480}
	five := addonapi.Dots("d", 5, 2)
	if lay := p2.layoutScene(&five, image.Rect(0, 0, p2.sceneMetrics().dot*5/2, 200), false, nil); len(lay.boxes) != 0 {
		t.Errorf("%d dots in room for two of five", len(lay.boxes))
	}
	// Room for three of five: the lit one between its neighbors.
	if lay := p2.layoutScene(&five, image.Rect(0, 0, p2.sceneMetrics().dot*3, 200), false, nil); len(lay.boxes) != 3 || lay.boxes[1].step != 2 {
		t.Errorf("three of five around dot 2: %+v", lay.boxes)
	}
	// Page dots that are a list's item: a tap beside them is no dot.
	inList := addonapi.List(addonapi.Section{Items: []addonapi.Block{addonapi.Dots("pages", 3, 1)}})
	lay2 := p2.layoutScene(&inList, image.Rect(0, 0, 900, 300), false, nil)
	if id, _, _ := lay2.tapStepAt(image.Pt(5, lay2.boxes[0].r.Min.Y+lay2.boxes[0].r.Dy()/2), 0, nil, image.Point{}); id != "" {
		t.Errorf("a tap beside page dots in a list is %q", id)
	}
	// Room for one dot: none, as one says nothing.
	p := &paint{dst: image.NewRGBA(image.Rect(0, 0, 960, 480)), w: 960, h: 480}
	one := addonapi.Dots("d", 5, 0)
	lay := p.layoutScene(&one, image.Rect(0, 0, p.sceneMetrics().dot*3/2, 200), false, nil)
	for _, b := range lay.boxes {
		if b.dot {
			t.Errorf("a dot in room for one: %v", b.r)
		}
	}
}

// A card's words are held to three lines, and a card is no taller than what it holds.
func TestCardLayout(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1280, 800))
	p := &paint{dst: img, w: 1280, h: 800, sNum: 1280, sDen: 960}
	long := addonapi.Block{Type: addonapi.BlockText, Text: "one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen sixteen seventeen eighteen nineteen twenty", Size: addonapi.SizeTitle}
	room := image.Rect(60, 500, 400, 800-40)
	lay := p.layoutScene(&long, room, true, nil)
	if n := len(lay.boxes[0].lines); n != addonapi.MaxCardLines {
		t.Errorf("a card's words in %d lines", n)
	}
	if lay.height >= room.Dy() || lay.height <= 0 {
		t.Errorf("a card %d tall in %d", lay.height, room.Dy())
	}
}

// A line card is as tall as the add-on's mark (or a line of its words, if taller) with small padding round
// it, and as wide as what it holds: much less of the screen than the card of the same words. Its words
// are one line each, cut to the room with an ellipsis, and none is left out for want of room.
func TestLineLayout(t *testing.T) {
	h := &fakeHost{tiles: []addonhost.ScreenTile{{ID: "meals", Name: "Meals"}}, images: map[string][]byte{"thumb": photo(t, 96, 96)}}
	at := time.Date(2026, 11, 27, 18, 5, 0, 0, time.Local)
	for _, screen := range []struct {
		name string
		p    *paint
	}{
		{"show5", &paint{dst: image.NewRGBA(image.Rect(0, 0, 960, 480)), w: 960, h: 480, sNum: 960, sDen: 960}},
		{"show8", &paint{dst: image.NewRGBA(image.Rect(0, 0, 1280, 800)), w: 1280, h: 800, sNum: 1280, sDen: 960}},
		{"spot", &paint{dst: image.NewRGBA(image.Rect(0, 0, 480, 480)), w: 480, h: 480, round: true}},
	} {
		p := screen.p
		m := p.sceneMetrics()
		rad, _ := p.addonLineMark()
		tall := 2*m.gap[1] + max(2*rad, lineH(sceneFace(p.faceKey(), m.text[1], true)), lineH(sceneFace(p.faceKey(), m.text[1], false)))
		most := p.w * 8 / 10
		h.setLine("meals", lineScene(), at)
		line := addonCardOf(h, "meals")
		var drawn addonDrawn
		lay, size := p.addonLineLaid(line, most, &drawn, false)
		if size.Y != tall || len(lay.boxes) != 2 {
			t.Errorf("%s: a line %v, its words %d tall in %d boxes, for a mark %d across", screen.name, size, lay.height, len(lay.boxes), 2*rad)
		}
		t.Logf("%s: a line %d by %d", screen.name, size.X, size.Y)
		if lay.width <= 0 || size.X > most || size.X != 2*m.gap[1]+2*rad+m.gap[2]+lay.width {
			t.Errorf("%s: a line %d wide, what it holds %d, in %d", screen.name, size.X, lay.width, most)
		}
		// The card of the same words, with its name over them, is taller.
		h.set("meals", addonapi.OnCard, lineScene(), at)
		card := addonCardOf(h, "meals")
		label := lineH(sceneFace(p.faceKey(), m.text[0], true))
		inner := image.Rect(m.pad, p.h-p.h/3+m.pad+label+m.gap[1], most-m.pad, p.h-m.pad)
		cardLay := p.laidAt(&addonLaid{}, card.id, card.sc, 0, inner, true, false, card.images)
		if ch := cardLay.height + 2*m.pad + label + m.gap[1]; ch <= size.Y {
			t.Errorf("%s: the card is %d tall, the line %d", screen.name, ch, size.Y)
		}

		// Long words in little room: one line, cut with an ellipsis, and no wider than the room.
		long := addonapi.Row(addonapi.ImageNamed("thumb"), addonapi.Block{Type: addonapi.BlockText,
			Text: "Tonight: a lentil soup with a long name that runs on past any room a line has"})
		h.setLine("meals", long, at)
		line = addonCardOf(h, "meals")
		lay, size = p.addonLineLaid(line, p.w/2, &drawn, false)
		if size.X > p.w/2 || size.Y != tall {
			t.Errorf("%s: a long line %v in %d", screen.name, size, p.w/2)
		}
		for _, b := range lay.boxes {
			switch {
			case b.b == nil:
			case b.b.Type == addonapi.BlockText && (len(b.lines) != 1 || !strings.HasSuffix(b.lines[0], "…")):
				t.Errorf("%s: a long line's words are %q", screen.name, b.lines)
			case b.b.Type == addonapi.BlockImage && b.r.Dy() > size.Y-2*m.gap[1]:
				t.Errorf("%s: a line's picture is %d tall, in a line %d", screen.name, b.r.Dy(), size.Y)
			}
		}
		if len(lay.boxes) != 2 {
			t.Errorf("%s: a long line keeps %d of its picture and words", screen.name, len(lay.boxes))
		}

		// A picture or centered words on their own are laid out inside the line's width, by the mark.
		for what, b := range map[string]addonapi.Block{
			"a picture":        addonapi.ImageNamed("thumb"),
			"centered words":   {Type: addonapi.BlockText, Text: "Soup", Align: "center"},
			"words at the end": {Type: addonapi.BlockText, Text: "Soup", Align: "end", Size: addonapi.SizeSmall},
		} {
			h.setLine("meals", b, at)
			lay, _ = p.addonLineLaid(addonCardOf(h, "meals"), most, &drawn, false)
			if len(lay.boxes) != 1 || lay.width <= 0 || lay.boxes[0].r.Min.X != 0 || lay.boxes[0].r.Max.X > lay.width {
				t.Errorf("%s: %s laid out at %v in a line %d wide", screen.name, what, lay.boxes, lay.width)
			}
		}
	}
}

// Over the night clock the card shows only what cannot be pressed, since it takes no finger there: its
// chips go, and a row left with nothing but them goes too, while its words, picture and progress stay.
// The add-on's own scene is untouched.
func TestNightCardShowsNothingPressable(t *testing.T) {
	sc := addonapi.Column(cardScene(),
		addonapi.Row(addonapi.Chip("a", "A", ""), addonapi.Block{Type: addonapi.BlockSpacer}, addonapi.Chip("b", "B", "")))
	got := withoutPressable(sc)
	var walk func(b addonapi.Block, depth int)
	words, pics, bars := 0, 0, 0
	walk = func(b addonapi.Block, depth int) {
		switch {
		case addonapi.Pressable(b.Type):
			t.Errorf("a %s %q is left", b.Type, b.ID)
		case b.Type == addonapi.BlockText:
			words++
		case b.Type == addonapi.BlockImage:
			pics++
		case b.Type == addonapi.BlockProgress:
			bars++
		}
		for _, c := range b.Children {
			walk(c, depth+1)
		}
	}
	walk(got, 0)
	if words != 1 || pics != 1 || bars != 1 || len(got.Children) != 1 {
		t.Errorf("left %d words, %d pictures, %d bars, %d rows: %+v", words, pics, bars, len(got.Children), got)
	}
	if b, ok := sc.Find("next"); !ok || b.Type != addonapi.BlockChip {
		t.Error("the add-on's scene lost its chip")
	}

	// Laid out on a card at night: nothing to tap; by day the chip is there.
	img := image.NewRGBA(image.Rect(0, 0, 1280, 800))
	p := &paint{dst: img, w: 1280, h: 800, sNum: 1280, sDen: 960}
	room := image.Rect(60, 540, 1220, 760)
	hs := hostScene{Root: cardScene(), Rev: 1}
	var kept addonLaid
	taps := func(lay *sceneLayout) (n int) {
		for _, b := range lay.boxes {
			if b.tap != "" {
				n++
			}
		}
		return n
	}
	if n := taps(p.laidAt(&kept, "meals", hs, 0, room, true, false, nil)); n != 1 {
		t.Errorf("by day the card has %d to tap", n)
	}
	if n := taps(p.laidAt(&kept, "meals", hs, 0, room, true, true, nil)); n != 0 {
		t.Errorf("at night the card has %d to tap", n)
	}
}

// An add-on's mark is the icon its catalog entry gives it, drawn in the disc, or its initials without
// one; an icon this build has no glyph for, or one not named as the catalog names them, is its initials,
// never an empty disc.
func TestAddonMarkIsTheIconOrTheInitials(t *testing.T) {
	mark := func(icon string) *image.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, 80, 80))
		p := &paint{dst: img, w: 80, h: 80}
		m := p.sceneMetrics()
		p.addonMark("Meals", icon, 40, 40, 30, themePalette(), sceneFace(p.faceKey(), m.text[0], true))
		return img
	}
	initials, icon := mark(""), mark("mdi:chef-hat")
	if string(initials.Pix) == string(icon.Pix) {
		t.Error("the icon is drawn as the initials")
	}
	for _, bad := range []string{"mdi:no-such-icon-anywhere", "chef-hat", "hass:chef-hat"} {
		if string(mark(bad).Pix) != string(initials.Pix) {
			t.Errorf("%q is not drawn as the initials", bad)
		}
	}
	// The page and the card carry the icon of the add-on's tile, which is the host's (its catalog entry).
	h := sampleHost(t, cookingPage())
	h.tiles[0].Icon = "mdi:chef-hat"
	useHost(t, h)
	d := &Display{poke: make(chan struct{}, 1)}
	if v := d.addonPageNow(h, "meals", "Meals"); v.icon != "mdi:chef-hat" {
		t.Errorf("the page's icon %q", v.icon)
	}
	if v := d.addonPageNow(h, "plex", "Plex Remote"); v.icon != "" {
		t.Errorf("an add-on without one has the icon %q", v.icon)
	}
	if c := addonNewestCard(h, ""); c == nil || c.icon != "mdi:chef-hat" {
		t.Errorf("the card %+v", c)
	}
}

// webpSolid is a lossless WebP of w by h pixels filled with col.
func webpSolid(w, h int, col color.RGBA) []byte {
	var vp8l bytes.Buffer
	vp8l.WriteByte(0x2f)
	_ = binary.Write(&vp8l, binary.LittleEndian, uint32(w-1)|uint32(h-1)<<14)
	var bits uint64
	var n uint
	put := func(v uint64, k uint) {
		bits |= v << n
		n += k
		for n >= 8 {
			vp8l.WriteByte(byte(bits))
			bits >>= 8
			n -= 8
		}
	}
	put(0, 3)
	for _, sym := range []uint64{uint64(col.G), uint64(col.R), uint64(col.B), uint64(col.A), 0} {
		put(0b101, 3)
		put(sym, 8)
	}
	if n > 0 {
		vp8l.WriteByte(byte(bits))
	}
	payload := vp8l.Bytes()
	pad := len(payload) & 1
	var b bytes.Buffer
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(4+8+len(payload)+pad))
	b.WriteString("WEBP")
	b.WriteString("VP8L")
	_ = binary.Write(&b, binary.LittleEndian, uint32(len(payload)))
	b.Write(payload)
	if pad == 1 {
		b.WriteByte(0)
	}
	return b.Bytes()
}

// WebP images decode and scale on every screen build, and list section headings draw in the six named
// colors kept at 4.5:1 contrast or better on both dark and light themes.
func TestAddonWebPAndSectionColors(t *testing.T) {
	want := color.RGBA{40, 150, 210, 255}
	data := webpSolid(64, 48, want)
	scaled, err := scaledPicture(data, 32, 24, false)
	if err != nil {
		t.Fatalf("scaledPicture WebP: %v", err)
	}
	if got := scaled.RGBAAt(16, 12); got != want {
		t.Errorf("WebP pixel = %v, want %v", got, want)
	}

	sc := addonapi.Column(
		addonapi.ImageData(data),
		addonapi.List(
			addonapi.Section{Heading: "Produce", Color: "green", Items: []addonapi.Block{addonapi.Text("Spinach")}},
			addonapi.Section{Heading: "Bakery", Color: "amber", Items: []addonapi.Block{addonapi.Text("Sourdough")}},
		),
	)
	for _, screen := range []string{"show5", "spot"} {
		if _, err := RenderAddonScene(screen, "Meals", addonapi.OnPage, sc, nil, nil); err != nil {
			t.Errorf("RenderAddonScene(%s): %v", screen, err)
		}
	}

	for _, ground := range []color.RGBA{
		{24, 20, 18, 255},    // dark
		{246, 241, 233, 255}, // light
		{118, 118, 118, 255}, // mid-gray
	} {
		pal := scenePalette{ground: ground, accent: color.RGBA{224, 164, 72, 255}, dim: color.RGBA{140, 134, 128, 255}}
		seen := map[color.RGBA]string{}
		for _, name := range []string{"amber", "sky", "green", "rose", "violet", "teal"} {
			got := pal.sectionColor(name)
			if cr := colorContrast(got, ground); cr < 4.5 {
				t.Errorf("%s on %v: contrast %.2f < 4.5 (%v)", name, ground, cr, got)
			}
			if prev, dup := seen[got]; dup {
				t.Errorf("%s and %s collapsed to %v on %v", prev, name, got, ground)
			}
			seen[got] = name
		}
		if pal.sectionColor("") != pal.accent || pal.sectionColor("accent") != pal.accent {
			t.Error("default or accent section color did not use pal.accent")
		}
		if pal.sectionColor("dim") != pal.dim {
			t.Error("dim section color did not use pal.dim")
		}
	}
}

func TestListSpacingAndCompactLeadIcons(t *testing.T) {
	p := &paint{dst: image.NewRGBA(image.Rect(0, 0, 1280, 800)), w: 1280, h: 800, sNum: 1280, sDen: 960}
	room := image.Rect(0, 0, 600, 700)
	iconItem := addonapi.Block{
		Type:     addonapi.BlockRow,
		ID:       "milk",
		Icon:     "mdi:checkbox-blank-outline",
		Spacing:  "small",
		Children: []addonapi.Block{{Type: addonapi.BlockText, Text: "Whole milk", MaxLines: 1, Weight: 1}},
	}
	thumbItem := addonapi.Block{
		Type:     addonapi.BlockRow,
		ID:       "soup",
		Name:     "soup",
		Spacing:  "small",
		Children: []addonapi.Block{{Type: addonapi.BlockText, Text: "Tomato soup", MaxLines: 1, Weight: 1}},
	}
	normalList := addonapi.Block{
		Type:     addonapi.BlockList,
		Sections: []addonapi.Section{{Heading: "Dairy", Items: []addonapi.Block{iconItem}}},
	}
	smallList := addonapi.Block{
		Type:     addonapi.BlockList,
		Spacing:  "small",
		Sections: []addonapi.Section{{Heading: "Dairy", Items: []addonapi.Block{iconItem}}},
	}
	noneTappable := addonapi.Block{
		Type:     addonapi.BlockList,
		Spacing:  "none",
		Sections: []addonapi.Section{{Items: []addonapi.Block{{Type: addonapi.BlockText, ID: "tap", Text: "Salt", Size: addonapi.SizeSmall}}}},
	}
	photoList := addonapi.Block{
		Type:     addonapi.BlockList,
		Spacing:  "small",
		Sections: []addonapi.Section{{Heading: "Dairy", Items: []addonapi.Block{thumbItem}}},
	}

	layNorm := p.layoutScene(&normalList, room, false, nil)
	laySmall := p.layoutScene(&smallList, room, false, nil)
	if laySmall.lists[0].content >= layNorm.lists[0].content {
		t.Fatalf("small list height %d not tighter than normal %d", laySmall.lists[0].content, layNorm.lists[0].content)
	}
	layPhoto := p.layoutScene(&photoList, room, false, nil)
	if laySmall.lists[0].content >= layPhoto.lists[0].content {
		t.Fatalf("icon row height %d should be shorter than thumbnail row %d", laySmall.lists[0].content, layPhoto.lists[0].content)
	}
	layTap := p.layoutScene(&noneTappable, room, false, nil)
	m := p.sceneMetrics()
	if layTap.lists[0].content < m.chip {
		t.Fatalf("tappable item with spacing none shrunk to %d < chip %d", layTap.lists[0].content, m.chip)
	}
}

// A button's or a chip's icon and label start at its padding when it is as wide as they are, and sit
// together in its middle when a weight makes it wider; an icon alone is centered however narrow, and words
// cut to fit start at the padding whatever room the cut left.
func TestPressStart(t *testing.T) {
	p := &paint{dst: image.NewRGBA(image.Rect(0, 0, 960, 480)), w: 960, h: 480}
	m := p.sceneMetrics()
	words := 60
	own := 2*m.padX + m.icon + m.gap[1] + words
	at := func(w int) image.Rectangle { return image.Rect(100, 0, 100+w, m.button) }
	if got := pressStart(at(own), m, true, words, false); got != 100+m.padX {
		t.Errorf("at its own width it starts at %d, want %d", got, 100+m.padX)
	}
	if got := pressStart(at(own+200), m, true, words, false); got != 100+m.padX+100 {
		t.Errorf("200 px wider it starts at %d, want %d", got, 100+m.padX+100)
	}
	if got, want := pressStart(at(300), m, false, words, false), 100+(300-words)/2; got != want {
		t.Errorf("a label alone starts at %d, want %d", got, want)
	}
	for _, w := range []int{m.button, 300} {
		if got, want := pressStart(at(w), m, true, 0, false), 100+(w-m.icon)/2; got != want {
			t.Errorf("an icon alone in %d starts at %d, want %d", w, got, want)
		}
	}
	if got := pressStart(at(own+200), m, true, words, true); got != 100+m.padX {
		t.Errorf("cut words start at %d, want %d", got, 100+m.padX)
	}
}

// inkSpan is where, across r's middle third, pixels differ from the block's own ground (the pixel at the
// same height just inside its rounded end and its outline): the first and last column with ink, -1 for
// none.
func inkSpan(img *image.RGBA, r image.Rectangle) (int, int) {
	first, last := -1, -1
	inset := max(r.Dy()/6, 4)
	for y := r.Min.Y + r.Dy()/3; y < r.Max.Y-r.Dy()/3; y++ {
		ground := img.RGBAAt(r.Min.X+inset, y)
		for x := r.Min.X + inset; x < r.Max.X-inset; x++ {
			c := img.RGBAAt(x, y)
			d := max(absDiff(c.R, ground.R), absDiff(c.G, ground.G), absDiff(c.B, ground.B))
			if d > 40 {
				if first < 0 || x < first {
					first = x
				}
				last = max(last, x)
			}
		}
	}
	return first, last
}

func absDiff(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

// Buttons and chips a weight makes wider than their icon and label are drawn with both in their middle, on
// the Show 5 and the Show 8 alike; one at its own width keeps them at its padding, and a tap anywhere on a
// wide one is still its own.
func TestWidePressesCenterTheirLabels(t *testing.T) {
	for _, sz := range []struct{ w, h int }{{960, 480}, {1280, 800}} {
		img := image.NewRGBA(image.Rect(0, 0, sz.w, sz.h))
		p := &paint{dst: img, w: sz.w, h: sz.h}
		if sz.w != 960 {
			p.sNum, p.sDen = sz.w, 960
		}
		m := p.sceneMetrics()
		back, next := addonapi.Button("back", "Back", "mdi:arrow-left"), addonapi.Button("next", "Next", "mdi:arrow-right")
		back.Weight, next.Weight = 1, 1
		plan := addonapi.Chip("plan", "Plan", "mdi:calendar")
		plan.Weight = 1
		page := addonapi.Column(
			addonapi.Row(back, next),
			addonapi.Row(plan, addonapi.Chip("own", "Own width", "")),
		)
		lay := p.layoutScene(&page, image.Rect(0, 0, sz.w, sz.h), false, nil)
		p.drawScene(lay, nil, image.Point{}, themePalette(), nil, nil)
		seen := 0
		for i, box := range lay.boxes {
			if box.tap == "" {
				continue
			}
			seen++
			_, r := lay.at(i, nil, image.Point{})
			first, last := inkSpan(img, r)
			if first < 0 {
				t.Fatalf("%dx%d %s: nothing drawn in %v", sz.w, sz.h, box.tap, r)
			}
			left, right := first-r.Min.X, r.Max.X-1-last
			if box.tap == "own" {
				if left > m.padX+p.s(4) {
					t.Errorf("%dx%d own-width chip's words start %d in, want about %d", sz.w, sz.h, left, m.padX)
				}
				continue
			}
			if r.Dx() < 3*(last-first) {
				t.Fatalf("%dx%d %s is %d wide for %d of ink: not wide enough to tell", sz.w, sz.h, box.tap, r.Dx(), last-first)
			}
			if d := left - right; d < -p.s(6) || d > p.s(6) {
				t.Errorf("%dx%d %s: ink %d from its start and %d from its end, not centered", sz.w, sz.h, box.tap, left, right)
			}
			mid := r.Min.Add(r.Size().Div(2))
			for _, pt := range []image.Point{{r.Min.X + 2, mid.Y}, {r.Max.X - 3, mid.Y}} {
				if got := lay.tapAt(pt, 0, nil, image.Point{}); got != box.tap {
					t.Errorf("%dx%d a tap at %v on %s is %q", sz.w, sz.h, pt, box.tap, got)
				}
			}
		}
		if seen != 4 {
			t.Fatalf("%dx%d: %d pressable blocks laid out, want 4", sz.w, sz.h, seen)
		}
	}
}

// A small stepper is as tall as a chip, its − and + round buttons of a chip's size, on every screen, where
// one of the default size is as tall as a button. It still takes a finger on − and + (at least 48 px with
// the tap's reach), still sends its steps, and still draws the end of its range faint.
func TestSmallStepper(t *testing.T) {
	for _, screen := range []string{"show5", "show8", "spot"} {
		size := AddonScreens[screen]
		img := image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
		p := &paint{dst: img, w: size.X, h: size.Y, round: screen == "spot"}
		if !p.round {
			p.sNum, p.sDen = size.X, 960
		}
		m := p.sceneMetrics()
		room := image.Rect(0, 0, size.X, size.Y)
		for _, tc := range []struct {
			size string
			side int
		}{{"", m.button}, {addonapi.SizeBody, m.button}, {addonapi.SizeSmall, m.chip}} {
			st := addonapi.Stepper("servings", "Servings", 1, 1, 12, 1, "")
			st.Size = tc.size
			root := addonapi.Column(st)
			if err := addonapi.ValidScene(addonapi.OnPage, root, nil); err != nil {
				t.Fatalf("%s, size %q: %v", screen, tc.size, err)
			}
			lay := p.layoutScene(&root, room, false, nil)
			var whole, minus, plus image.Rectangle
			for _, b := range lay.boxes {
				switch {
				case b.b == nil || b.b.Type != addonapi.BlockStepper:
				case b.step == -1:
					minus = b.r
				case b.step == 1:
					plus = b.r
				default:
					whole = b.r
				}
			}
			if whole.Dy() != tc.side {
				t.Errorf("%s, size %q: the stepper is %d tall, want %d", screen, tc.size, whole.Dy(), tc.side)
			}
			for _, r := range []image.Rectangle{minus, plus} {
				if r.Dx() != tc.side || r.Dy() != tc.side {
					t.Errorf("%s, size %q: − or + is %v, want %d square", screen, tc.size, r.Size(), tc.side)
				}
			}
			slop := p.s(4)
			if reach := plus.Dy() + 2*slop; reach < 48 {
				t.Errorf("%s, size %q: + takes a finger %d px tall", screen, tc.size, reach)
			}
			mid := func(r image.Rectangle) image.Point { return r.Min.Add(r.Size().Div(2)) }
			if id, step, _ := lay.tapStepAt(mid(plus), slop, nil, image.Point{}); id != "servings" || step != 1 {
				t.Errorf("%s, size %q: a tap on + is %q %d", screen, tc.size, id, step)
			}
			if id, step, _ := lay.tapStepAt(image.Pt(mid(minus).X, minus.Max.Y+slop-1), slop, nil, image.Point{}); id != "servings" || step != -1 {
				t.Errorf("%s, size %q: a tap just under − is %q %d", screen, tc.size, id, step)
			}
			// At its min, − is faint and + is not: their fills, off the strokes, differ.
			p.drawScene(lay, nil, image.Point{}, themePalette(), nil, nil)
			off := func(r image.Rectangle) color.RGBA {
				return img.RGBAAt(r.Min.X+r.Dx()/2, r.Min.Y+r.Dy()/5+1)
			}
			if off(minus) == off(plus) {
				t.Errorf("%s, size %q: − at the min is drawn as + is, %v", screen, tc.size, off(minus))
			}
		}
	}
}
