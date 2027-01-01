package serve

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// sink is a display that records what it was told.
type sink struct {
	mu    sync.Mutex
	calls []string
}

func (k *sink) note(s string)         { k.mu.Lock(); k.calls = append(k.calls, s); k.mu.Unlock() }
func (k *sink) PageChanged(id string) { k.note("page " + id) }
func (k *sink) CardChanged(id string) { k.note("card " + id) }
func (k *sink) Open(id string)        { k.note("open " + id) }
func (k *sink) OpenAnswer(id string)  { k.note("open-answer " + id) }
func (k *sink) Hold(id string)        { k.note("hold " + id) }
func (k *sink) Release(id string)     { k.note("release " + id) }
func (k *sink) Close(id string)       { k.note("close " + id) }
func (k *sink) Dropped(id string)     { k.note("dropped " + id) }

// touch is a tap on a block of what the display drew of the add-on's scene as it is now.
func touch(r *rig, id, on, block string) bool {
	sc, _ := r.s.Scene(id, on)
	return r.s.Touch(id, on, block, sc.Rev)
}

func (k *sink) count(call string) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	n := 0
	for _, c := range k.calls {
		if c == call {
			n++
		}
	}
	return n
}

func screenRig(t *testing.T) (*rig, *sink, *addonapi.Client) {
	t.Helper()
	r := newRig(t, everything)
	k := &sink{}
	r.s.SetScreen(k)
	return r, k, r.dial()
}

var page = addonapi.Column(
	addonapi.Block{Type: addonapi.BlockText, ID: "step", Text: "Step 1"},
	addonapi.Row(addonapi.Button("back", "Back", ""), addonapi.Button("next", "Next", "mdi:arrow-right")),
)

func TestScreenNeedsTheCapability(t *testing.T) {
	r := newRig(t, func(dir string) Grant {
		g := everything(dir)
		g.Caps = []string{addonapi.CapTimers}
		return g
	})
	r.s.SetScreen(&sink{})
	c := r.dial()
	for op, a := range map[string]any{
		addonapi.OpSceneSet:    addonapi.SceneSet{On: addonapi.OnPage, Scene: page},
		addonapi.OpScenePatch:  addonapi.ScenePatch{On: addonapi.OnPage, ID: "step", Block: addonapi.Text("x")},
		addonapi.OpScreenOpen:  addonapi.None{},
		addonapi.OpScreenClose: addonapi.None{},
		addonapi.OpCardClear:   addonapi.None{},
		addonapi.OpImagePut:    addonapi.ImagePut{Name: "a", Data: pngBytes(t, 2, 2)},
		addonapi.OpImageDrop:   addonapi.ImageDrop{Name: "a"},
	} {
		if err := c.Call(ctx(t), op, a, nil); code(err) != addonapi.CodeDenied {
			t.Errorf("%s without the screen capability: %v", op, err)
		}
	}
	if got := r.s.Screens(); len(got) != 0 {
		t.Errorf("an add-on without the screen has a tile: %v", got)
	}
}

// A device without a screen (a Dot) refuses the screen's ops, whatever was granted.
func TestScreenUnavailableWithoutOne(t *testing.T) {
	r := newRig(t, everything)
	c := r.dial()
	if err := c.SetScene(ctx(t), addonapi.OnPage, page); code(err) != addonapi.CodeUnavailable {
		t.Errorf("a scene on a device without a screen: %v", err)
	}
	if err := c.OpenScreen(ctx(t)); code(err) != addonapi.CodeUnavailable {
		t.Errorf("screen.open on a device without a screen: %v", err)
	}
}

// A device whose server speaks only stage 1 answers the screen's ops unknown_op; here, every op the
// level knows is answered as an op, so a new one cannot be added and forgotten in handle.
func TestEveryScreenOpIsHandled(t *testing.T) {
	_, _, c := screenRig(t)
	for _, op := range []string{addonapi.OpSceneSet, addonapi.OpScenePatch, addonapi.OpScreenOpen, addonapi.OpScreenClose, addonapi.OpCardClear,
		addonapi.OpImagePut, addonapi.OpImageDrop} {
		if err := c.Call(ctx(t), op, nil, nil); code(err) == addonapi.CodeUnknownOp {
			t.Errorf("%s is unknown", op)
		}
	}
}

func TestSceneSetAndPatch(t *testing.T) {
	r, k, c := screenRig(t)
	if err := c.PatchScene(ctx(t), addonapi.OnPage, "step", addonapi.Text("x")); code(err) != addonapi.CodeBadRequest {
		t.Errorf("a patch with no page: %v", err)
	}
	if err := c.SetScene(ctx(t), addonapi.OnPage, page); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the display to be told of the page", func() bool { return k.count("page meals") == 1 })
	sc, ok := r.s.Scene("meals", addonapi.OnPage)
	if !ok || sc.Root.Children[0].Text != "Step 1" {
		t.Fatalf("the page is %+v %v", sc, ok)
	}
	if err := c.PatchScene(ctx(t), addonapi.OnPage, "step", addonapi.Title("Step 2")); err != nil {
		t.Fatal(err)
	}
	after, _ := r.s.Scene("meals", addonapi.OnPage)
	if b, _ := after.Root.Find("step"); b.Text != "Step 2" || b.Size != addonapi.SizeTitle || after.Rev <= sc.Rev {
		t.Errorf("the patched page is %+v", after)
	}
	// What the display held is untouched by the patch.
	if sc.Root.Children[0].Text != "Step 1" {
		t.Error("a patch changed the scene the display was given")
	}
	eventually(t, "the display to be told of the patch", func() bool { return k.count("page meals") == 2 })

	for what, p := range map[string]addonapi.ScenePatch{
		"an unknown id":            {On: addonapi.OnPage, ID: "nothing", Block: addonapi.Text("x")},
		"another id":               {On: addonapi.OnPage, ID: "step", Block: addonapi.Block{Type: addonapi.BlockText, ID: "other", Text: "x"}},
		"a duplicate id":           {On: addonapi.OnPage, ID: "step", Block: addonapi.Column(addonapi.Button("next", "Again", ""))},
		"an unknown type":          {On: addonapi.OnPage, ID: "step", Block: addonapi.Block{Type: "html"}},
		"the card, which has none": {On: addonapi.OnCard, ID: "step", Block: addonapi.Text("x")},
		"nowhere":                  {On: "clock", ID: "step", Block: addonapi.Text("x")},
		"another's timer":          {On: addonapi.OnPage, ID: "step", Block: addonapi.Countdown("local:theirs")},
	} {
		if err := c.Call(ctx(t), addonapi.OpScenePatch, p, nil); code(err) != addonapi.CodeBadRequest {
			t.Errorf("a patch of %s: %v", what, err)
		}
	}
	// A patch that would take the page past its limits is refused, and the page stays as it was.
	long := addonapi.Column()
	for range addonapi.MaxBlocks {
		long.Children = append(long.Children, addonapi.Divider())
	}
	if err := c.PatchScene(ctx(t), addonapi.OnPage, "step", long); code(err) != addonapi.CodeTooLarge {
		t.Errorf("a patch past the blocks: %v", err)
	}
	if now, _ := r.s.Scene("meals", addonapi.OnPage); now.Rev != after.Rev {
		t.Error("a refused patch changed the page")
	}
}

// A card set in a line (FormLine) keeps its form through its patches, each checked in it, until a
// scene.set of the card without one. Only the card has a form, and a line holds only what a line may.
func TestLineCardForm(t *testing.T) {
	r, k, c := screenRig(t)
	line := addonapi.Row(addonapi.Block{Type: addonapi.BlockText, ID: "dish", Text: "Tonight: Soup", Bold: true},
		addonapi.Block{Type: addonapi.BlockText, ID: "buy", Text: "12 to buy", Size: addonapi.SizeSmall})
	if err := c.SetCardForm(ctx(t), addonapi.FormLine, line); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the display to be told of the card", func() bool { return k.count("card meals") == 1 })
	if sc, ok := r.s.Scene("meals", addonapi.OnCard); !ok || sc.Form != addonapi.FormLine {
		t.Fatalf("the card is %+v %v", sc, ok)
	}
	if err := c.PatchScene(ctx(t), addonapi.OnCard, "buy", addonapi.Block{Type: addonapi.BlockText, Text: "11 to buy", Size: addonapi.SizeSmall}); err != nil {
		t.Fatal(err)
	}
	patched, _ := r.s.Scene("meals", addonapi.OnCard)
	if b, _ := patched.Root.Find("buy"); b.Text != "11 to buy" || patched.Form != addonapi.FormLine {
		t.Errorf("the patched line is %+v", patched)
	}
	// A patch is checked in the card's form: what a card may hold but a line may not is refused, and the
	// line stays as it was.
	for what, b := range map[string]addonapi.Block{
		"a chip":      addonapi.Chip("buy", "Shop", ""),
		"title words": {Type: addonapi.BlockText, Text: "11 to buy", Size: addonapi.SizeTitle},
		"a column":    addonapi.Column(addonapi.Text("11"), addonapi.Text("to buy")),
	} {
		if err := c.PatchScene(ctx(t), addonapi.OnCard, "buy", b); code(err) != addonapi.CodeBadRequest {
			t.Errorf("a patch of the line with %s: %v", what, err)
		}
	}
	if now, _ := r.s.Scene("meals", addonapi.OnCard); now.Rev != patched.Rev {
		t.Error("a refused patch changed the line")
	}
	// By hand, as the client checks first: a line of what a line may not hold, a form on the page, and a
	// form there is not.
	for what, set := range map[string]addonapi.SceneSet{
		"a line with a chip": {On: addonapi.OnCard, Form: addonapi.FormLine, Scene: addonapi.Row(addonapi.Text("x"), addonapi.Chip("go", "Go", ""))},
		"a page in a line":   {On: addonapi.OnPage, Form: addonapi.FormLine, Scene: addonapi.Text("x")},
		"a form there isn't": {On: addonapi.OnCard, Form: "pill", Scene: addonapi.Text("x")},
	} {
		if err := c.Call(ctx(t), addonapi.OpSceneSet, set, nil); code(err) != addonapi.CodeBadRequest {
			t.Errorf("%s: %v", what, err)
		}
	}
	if _, ok := r.s.Scene("meals", addonapi.OnPage); ok {
		t.Error("a page in a line was kept")
	}
	// The card set again with no form is the card it has always been.
	if err := c.SetScene(ctx(t), addonapi.OnCard, addonapi.Column(addonapi.Title("Soup"), addonapi.Chip("go", "Go", ""))); err != nil {
		t.Fatal(err)
	}
	if sc, _ := r.s.Scene("meals", addonapi.OnCard); sc.Form != "" {
		t.Errorf("the card set with no form is in %q", sc.Form)
	}
}

// Every limit, as the device answers it: the client checks first, so these go by hand.
func TestSceneLimitsOnTheWire(t *testing.T) {
	r, _, c := screenRig(t)
	set := func(on string, b addonapi.Block) error {
		return c.Call(ctx(t), addonapi.OpSceneSet, addonapi.SceneSet{On: on, Scene: b}, nil)
	}
	many := addonapi.Column()
	for range addonapi.MaxBlocks {
		many.Children = append(many.Children, addonapi.Divider())
	}
	deep := addonapi.Text("x")
	for range addonapi.MaxSceneDepth {
		deep = addonapi.Column(deep)
	}
	for what, b := range map[string]addonapi.Block{
		"too many blocks":  many,
		"too deep":         deep,
		"too many words":   addonapi.Text(strings.Repeat("a", addonapi.MaxText+1)),
		"an image too big": addonapi.ImageData(pngBytes(t, addonapi.MaxImageLong+1, 1)),
	} {
		if err := set(addonapi.OnPage, b); code(err) != addonapi.CodeTooLarge {
			t.Errorf("%s: %v", what, err)
		}
	}
	for what, b := range map[string]addonapi.Block{
		"an unknown block":      {Type: "iframe"},
		"a button with no id":   {Type: addonapi.BlockButton, Label: "Go"},
		"a bad id":              addonapi.Button("Go!", "Go", ""),
		"duplicate ids":         addonapi.Row(addonapi.Button("go", "Go", ""), addonapi.Chip("go", "Go", "")),
		"an image from outside": addonapi.Image("https://1.1.1.1/a.png"),
		"another's timer":       addonapi.Countdown("local:theirs"),
	} {
		if err := set(addonapi.OnPage, b); code(err) != addonapi.CodeBadRequest {
			t.Errorf("%s: %v", what, err)
		}
	}
	for what, b := range map[string]addonapi.Block{
		"a button":   addonapi.Row(addonapi.Text("x"), addonapi.Button("go", "Go", "")),
		"a list":     addonapi.List(addonapi.Section{Items: []addonapi.Block{addonapi.Text("x")}}),
		"two images": addonapi.Row(addonapi.Image("http://ha.local/a.png"), addonapi.Image("http://ha.local/b.png")),
	} {
		if err := set(addonapi.OnCard, b); err == nil {
			t.Errorf("a card of %s was taken", what)
		}
	}
	// A scene too big for a message is the message's limit.
	big := addonapi.Column()
	for range addonapi.MaxMessage/addonapi.MaxText + 1 {
		big.Children = append(big.Children, addonapi.Text(strings.Repeat("a", addonapi.MaxText)))
	}
	if err := set(addonapi.OnPage, big); err == nil {
		t.Error("a scene past a message's size was taken")
	}
	// A progress tied to the add-on's own timer is taken.
	tid, err := c.StartTimer(ctx(t), "rice", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := set(addonapi.OnCard, addonapi.Row(addonapi.Text("Rice"), addonapi.Countdown(tid))); err != nil {
		t.Errorf("a card tied to its own timer: %v", err)
	}
	if _, ok := r.s.Scene("meals", addonapi.OnPage); ok {
		t.Error("a refused scene was kept")
	}
}

func pngBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// A sender faster than the screen draws has its frames merged: the display is told at most
// SceneUpdatesPerSecond times a second, and reads the latest.
func TestScenesAreMerged(t *testing.T) {
	r, k, c := screenRig(t)
	start := time.Now()
	const n = 30
	for i := range n {
		p := addonapi.Column(addonapi.Block{Type: addonapi.BlockText, ID: "step", Text: "Step " + string(rune('A'+i))})
		if err := c.SetScene(ctx(t), addonapi.OnPage, p); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(3 * sceneEvery)
	told := k.count("page meals")
	most := int(time.Since(start)/sceneEvery) + 1
	if told == 0 || told > most || told >= n {
		t.Errorf("the display was told %d times for %d scenes in %v (at most %d)", told, n, time.Since(start), most)
	}
	sc, _ := r.s.Scene("meals", addonapi.OnPage)
	if b, _ := sc.Root.Find("step"); b.Text != "Step "+string(rune('A'+n-1)) {
		t.Errorf("the display reads %q, not the latest", b.Text)
	}
}

// One add-on cannot touch another's scenes: whose a scene is comes from the socket, and so the uid.
func TestScenesAreTheAddonsOwn(t *testing.T) {
	r, _, meals := screenRig(t)
	g := everything(r.dir)
	g.ID = "plex"
	path, err := r.s.Open(g)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.s.Close("plex") })
	pctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	plex, err := addonapi.Dial(pctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer plex.Close()
	if err := meals.SetScene(ctx(t), addonapi.OnPage, page); err != nil {
		t.Fatal(err)
	}
	if err := plex.PatchScene(ctx(t), addonapi.OnPage, "step", addonapi.Text("mine now")); code(err) != addonapi.CodeBadRequest {
		t.Errorf("another add-on patched the page: %v", err)
	}
	if err := plex.ClearCard(ctx(t)); err != nil {
		t.Fatal(err)
	}
	if sc, _ := r.s.Scene("meals", addonapi.OnPage); sc.Root.Children[0].Text != "Step 1" {
		t.Error("the page changed")
	}
	if _, ok := r.s.Scene("plex", addonapi.OnPage); ok {
		t.Error("the other add-on has a page")
	}
	r.s.Shown("meals", addonapi.OnPage, true)
	if touch(r, "plex", addonapi.OnPage, "next") {
		t.Error("a tap on one add-on's button went to another")
	}
	if got := r.s.Screens(); !slices.Equal(got, []string{"meals", "plex"}) {
		t.Errorf("tiles %v", got)
	}
}

func nextScreen(t *testing.T, ch <-chan addonapi.ScreenEvent) addonapi.ScreenEvent {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("the connection ended")
		}
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("no screen event")
	}
	return addonapi.ScreenEvent{}
}

func TestScreenEvents(t *testing.T) {
	r, k, c := screenRig(t)
	ev := c.WatchScreen()
	if err := c.OpenScreen(ctx(t)); code(err) != addonapi.CodeBadRequest {
		t.Errorf("screen.open with no page: %v", err)
	}
	if err := c.SetScene(ctx(t), addonapi.OnPage, page); err != nil {
		t.Fatal(err)
	}
	// Nothing reaches the add-on of a page that is not in view.
	if touch(r, "meals", addonapi.OnPage, "next") || r.s.Swipe("meals", addonapi.SwipeLeft) || r.s.Back("meals") {
		t.Error("a page out of view was touched")
	}
	r.s.Asked("meals") // a tap on its tile, say
	if err := c.OpenScreen(ctx(t)); err != nil {
		t.Fatal(err)
	}
	if k.count("open meals") != 1 {
		t.Error("the display was not asked to open the page")
	}
	r.s.Shown("meals", addonapi.OnPage, true)
	r.s.Shown("meals", addonapi.OnPage, true) // said once
	if e := nextScreen(t, ev); e.Event != addonapi.EventScreenState || e.State != (addonapi.ScreenStateEvent{On: addonapi.OnPage, Shown: true}) {
		t.Errorf("shown: %+v", e)
	}
	if !touch(r, "meals", addonapi.OnPage, "next") {
		t.Fatal("a tap on a button in view")
	}
	if e := nextScreen(t, ev); e.Event != addonapi.EventTouch || e.Touch != (addonapi.TouchEvent{ID: "next", On: addonapi.OnPage}) {
		t.Errorf("touch: %+v", e)
	}
	if touch(r, "meals", addonapi.OnPage, "step") || touch(r, "meals", addonapi.OnPage, "nothing") || touch(r, "meals", addonapi.OnCard, "next") {
		t.Error("a tap on what is not a button or chip in view was sent")
	}
	if !r.s.Swipe("meals", addonapi.SwipeLeft) || r.s.Swipe("meals", "up") {
		t.Error("swipes")
	}
	if e := nextScreen(t, ev); e.Event != addonapi.EventSwipe || e.Swipe.Direction != addonapi.SwipeLeft {
		t.Errorf("swipe: %+v", e)
	}
	if !r.s.Back("meals") {
		t.Error("back")
	}
	if e := nextScreen(t, ev); e.Event != addonapi.EventBack {
		t.Errorf("back: %+v", e)
	}
	if err := c.CloseScreen(ctx(t)); err != nil || k.count("close meals") != 1 {
		t.Errorf("screen.close: %v", err)
	}
	r.s.Shown("meals", addonapi.OnPage, false)
	if e := nextScreen(t, ev); e.State.Shown {
		t.Errorf("hidden: %+v", e)
	}

	// The card: shown (which the add-on is not told), tapped, swiped away.
	if err := c.SetScene(ctx(t), addonapi.OnCard, addonapi.Row(addonapi.Text("Stir"), addonapi.Chip("timer", "4:00", "mdi:timer"))); err != nil {
		t.Fatal(err)
	}
	r.s.Shown("meals", addonapi.OnCard, true)
	if !touch(r, "meals", addonapi.OnCard, "timer") {
		t.Error("a tap on the card's chip")
	}
	if e := nextScreen(t, ev); e.Touch.On != addonapi.OnCard {
		t.Errorf("card touch: %+v", e)
	}
	r.s.DismissCard("meals")
	if e := nextScreen(t, ev); e.State != (addonapi.ScreenStateEvent{On: addonapi.OnCard, Dismissed: true}) {
		t.Errorf("dismissed: %+v", e)
	}
	if _, ok := r.s.Scene("meals", addonapi.OnCard); ok {
		t.Error("a dismissed card stayed")
	}
}

func TestScreenOpenIsLimited(t *testing.T) {
	// Frozen before the connection is made, so its own rate is counted on the same clock.
	r := newRig(t, everything)
	r.freeze()
	r.s.SetScreen(&sink{})
	c := r.dial()
	if err := c.SetScene(ctx(t), addonapi.OnPage, page); err != nil {
		t.Fatal(err)
	}
	for i := range addonapi.ScreenOpenBurst {
		r.s.Asked("meals")
		if err := c.OpenScreen(ctx(t)); err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
	}
	r.s.Asked("meals")
	if err := c.OpenScreen(ctx(t)); code(err) != addonapi.CodeRateLimited {
		t.Errorf("an open past the burst: %v", err)
	}
	r.advance(addonapi.ScreenOpenEvery)
	r.s.Asked("meals")
	if err := c.OpenScreen(ctx(t)); err != nil {
		t.Errorf("an open after the wait: %v", err)
	}
}

func TestCardClear(t *testing.T) {
	r, k, c := screenRig(t)
	if err := c.SetScene(ctx(t), addonapi.OnCard, addonapi.Text("Stir")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the card", func() bool { return k.count("card meals") == 1 })
	if err := c.ClearCard(ctx(t)); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.s.Scene("meals", addonapi.OnCard); ok {
		t.Error("the card stayed")
	}
	eventually(t, "the card to go", func() bool { return k.count("card meals") == 2 })
}

// The page and the card go when the add-on stops, and when its last connection closes, and the
// display is told.
func TestScenesGoWithTheAddon(t *testing.T) {
	r, k, c := screenRig(t)
	if err := c.SetScene(ctx(t), addonapi.OnPage, page); err != nil {
		t.Fatal(err)
	}
	if err := c.SetScene(ctx(t), addonapi.OnCard, addonapi.Text("Stir")); err != nil {
		t.Fatal(err)
	}
	second := r.dial()
	c.Close()
	time.Sleep(50 * time.Millisecond)
	if _, ok := r.s.Scene("meals", addonapi.OnPage); !ok {
		t.Fatal("the page went while a connection stayed")
	}
	second.Close()
	eventually(t, "the page to go with the last connection", func() bool {
		_, page := r.s.Scene("meals", addonapi.OnPage)
		_, card := r.s.Scene("meals", addonapi.OnCard)
		return !page && !card
	})
	// Told outside the server's lock, just after the scenes go.
	eventually(t, "the display told to close the page", func() bool { return k.count("close meals") == 1 })

	c = r.dial()
	if err := c.SetScene(ctx(t), addonapi.OnPage, page); err != nil {
		t.Fatal(err)
	}
	r.s.Close("meals")
	if _, ok := r.s.Scene("meals", addonapi.OnPage); ok {
		t.Error("the page outlived the add-on")
	}
	if k.count("close meals") != 2 || len(r.s.Screens()) != 0 {
		t.Errorf("after the add-on stopped: %v %v", k.calls, r.s.Screens())
	}
}

// Nothing of a scene is written anywhere: after every screen op, the only thing in the server's folder
// is the socket, and the server writes nowhere else (the device's log aside, which says nothing of a
// scene: TestScreenSaysNothing).
func TestScenesAreNotWritten(t *testing.T) {
	r, _, c := screenRig(t)
	for range 5 {
		_ = c.SetScene(ctx(t), addonapi.OnPage, page)
		_ = c.PatchScene(ctx(t), addonapi.OnPage, "step", addonapi.Text("again"))
		_ = c.SetScene(ctx(t), addonapi.OnCard, addonapi.Text("Stir"))
		_ = c.ClearCard(ctx(t))
		_ = c.SetScene(ctx(t), addonapi.OnPage, addonapi.Block{Type: "bad"})
	}
	var files []string
	_ = filepath.WalkDir(r.dir, func(p string, d fs.DirEntry, err error) error {
		// The sockets are not data: the API's, and the library data socket of an add-on granted it.
		if err == nil && !d.IsDir() && d.Type()&fs.ModeSocket == 0 {
			files = append(files, p)
		}
		return nil
	})
	if len(files) != 0 {
		t.Errorf("the server's folder holds %v", files)
	}
}

// Scenes, good or refused, say nothing in the device's log.
func TestScreenSaysNothing(t *testing.T) {
	r, _, c := screenRig(t)
	l := captureLog(t)
	for range 10 { // within the connection's burst, so no refusal for the rate is logged either
		_ = c.SetScene(ctx(t), addonapi.OnPage, page)
		_ = c.Call(ctx(t), addonapi.OpSceneSet, addonapi.SceneSet{On: addonapi.OnPage, Scene: addonapi.Block{Type: "bad"}}, nil)
		_ = c.PatchScene(ctx(t), addonapi.OnPage, "nothing", addonapi.Text("x"))
	}
	r.s.Shown("meals", addonapi.OnPage, true)
	touch(r, "meals", addonapi.OnPage, "next")
	if n := l.count("addonapi"); n != 0 {
		t.Errorf("the log has %d lines about scenes", n)
	}
}

// A page brought up before the add-on has set one (its tile tapped as it starts, say) is in view the
// moment the page comes: the add-on is told, and its buttons take taps, with nothing more from the
// display, which drew the waiting page and has nothing new to say.
func TestAPageWaitedForIsInViewWhenItComes(t *testing.T) {
	r, _, c := screenRig(t)
	ev := c.WatchScreen()
	r.s.Shown("meals", addonapi.OnPage, true)
	if touch(r, "meals", addonapi.OnPage, "next") {
		t.Fatal("a tap on a page not set yet")
	}
	if err := c.SetScene(ctx(t), addonapi.OnPage, page); err != nil {
		t.Fatal(err)
	}
	if e := nextScreen(t, ev); e.Event != addonapi.EventScreenState || e.State != (addonapi.ScreenStateEvent{On: addonapi.OnPage, Shown: true}) {
		t.Errorf("the page came while it was waited for: %+v", e)
	}
	if !touch(r, "meals", addonapi.OnPage, "next") {
		t.Error("the page that came while it was waited for takes no tap")
	}
	if e := nextScreen(t, ev); e.Event != addonapi.EventTouch {
		t.Errorf("touch: %+v", e)
	}
	// Set again, it is not said again.
	if err := c.SetScene(ctx(t), addonapi.OnPage, page); err != nil {
		t.Fatal(err)
	}
	r.s.Shown("meals", addonapi.OnPage, false)
	if e := nextScreen(t, ev); e.State != (addonapi.ScreenStateEvent{On: addonapi.OnPage, Shown: false}) {
		t.Errorf("after a second set, the next event is %+v, not the page going", e)
	}
}

// The card says nothing to the add-on of when it is in view, which would tell it when the room is looked
// at; only that the owner swiped it away.
func TestTheCardSaysNothingOfBeingSeen(t *testing.T) {
	r, _, c := screenRig(t)
	ev := c.WatchScreen()
	if err := c.SetScene(ctx(t), addonapi.OnCard, addonapi.Row(addonapi.Text("Stir"), addonapi.Chip("timer", "4:00", ""))); err != nil {
		t.Fatal(err)
	}
	for _, on := range []bool{true, false, true} {
		r.s.Shown("meals", addonapi.OnCard, on)
	}
	r.s.DismissCard("meals")
	if e := nextScreen(t, ev); e.State != (addonapi.ScreenStateEvent{On: addonapi.OnCard, Dismissed: true}) {
		t.Errorf("the first event about the card is %+v, not its dismissal", e)
	}
}

// A tap is sent for what the finger was on: one read off a layout from before a new scene, or before a
// patch of the block, of something in it or of something it is in, is not sent for what is there now. A
// patch elsewhere leaves it be.
func TestATapIsForTheSceneItWasOn(t *testing.T) {
	r, _, c := screenRig(t)
	list := addonapi.List(addonapi.Section{Items: []addonapi.Block{
		{Type: addonapi.BlockRow, ID: "soup", Children: []addonapi.Block{{Type: addonapi.BlockText, ID: "soup_name", Text: "Soup"}}},
		{Type: addonapi.BlockRow, ID: "stew", Children: []addonapi.Block{addonapi.Text("Stew")}},
	}})
	if err := c.SetScene(ctx(t), addonapi.OnPage, addonapi.Column(page, list)); err != nil {
		t.Fatal(err)
	}
	r.s.Shown("meals", addonapi.OnPage, true)
	first, _ := r.s.Scene("meals", addonapi.OnPage)
	if err := c.PatchScene(ctx(t), addonapi.OnPage, "step", addonapi.Text("Step 2")); err != nil {
		t.Fatal(err)
	}
	if !r.s.Touch("meals", addonapi.OnPage, "next", first.Rev) {
		t.Error("a tap on a button a patch elsewhere left as it was")
	}
	if err := c.PatchScene(ctx(t), addonapi.OnPage, "next", addonapi.Button("next", "Delete everything", "")); err != nil {
		t.Fatal(err)
	}
	if r.s.Touch("meals", addonapi.OnPage, "next", first.Rev) {
		t.Error("a tap read off the layout before the button was patched was sent")
	}
	now, _ := r.s.Scene("meals", addonapi.OnPage)
	if !r.s.Touch("meals", addonapi.OnPage, "next", now.Rev) || r.s.Touch("meals", addonapi.OnPage, "next", now.Rev+1) {
		t.Error("a tap on the button as it is now, or from a layout yet to come")
	}
	if err := c.PatchScene(ctx(t), addonapi.OnPage, "soup_name", addonapi.Text("Poison")); err != nil {
		t.Fatal(err)
	}
	if r.s.Touch("meals", addonapi.OnPage, "soup", now.Rev) || !r.s.Touch("meals", addonapi.OnPage, "stew", now.Rev) {
		t.Error("an item whose words were patched took a tap off the old layout, or one beside it did not")
	}
	latest, _ := r.s.Scene("meals", addonapi.OnPage)
	if err := c.SetScene(ctx(t), addonapi.OnPage, page); err != nil {
		t.Fatal(err)
	}
	if r.s.Touch("meals", addonapi.OnPage, "back", latest.Rev) {
		t.Error("a tap off the layout of the scene before was sent for a new one")
	}
	set, _ := r.s.Scene("meals", addonapi.OnPage)
	if set.Set != set.Rev || latest.Set != first.Set || latest.Rev == first.Rev {
		t.Errorf("Set: %d/%d, %d/%d, %d/%d", first.Set, first.Rev, latest.Set, latest.Rev, set.Set, set.Rev)
	}
}

// One person's action brings the page up once; and the owner leaving it, by the way out or the back
// gesture, uses up what an earlier tap allowed.
func TestAnOpenIsOncePerAsking(t *testing.T) {
	r, _, c := screenRig(t)
	if err := c.SetScene(ctx(t), addonapi.OnPage, page); err != nil {
		t.Fatal(err)
	}
	r.s.Asked("meals")
	if err := c.OpenScreen(ctx(t)); err != nil {
		t.Fatal(err)
	}
	if err := c.OpenScreen(ctx(t)); code(err) != addonapi.CodeBusy {
		t.Errorf("a second open on one asking: %v", err)
	}
	r.s.Asked("meals")
	r.s.Left("meals")
	if err := c.OpenScreen(ctx(t)); code(err) != addonapi.CodeBusy {
		t.Errorf("an open just after the owner put the page away: %v", err)
	}
	r.s.Shown("meals", addonapi.OnPage, true)
	if !touch(r, "meals", addonapi.OnPage, "next") || !r.s.Back("meals") {
		t.Fatal("the tap and the back gesture")
	}
	if err := c.OpenScreen(ctx(t)); code(err) != addonapi.CodeBusy {
		t.Errorf("an open just after the back gesture: %v", err)
	}
}

// card.clear takes the card out of view at once: a card set after it takes no tap until the display has
// drawn it and said so.
func TestCardClearIsOutOfView(t *testing.T) {
	r, _, c := screenRig(t)
	card := addonapi.Row(addonapi.Text("Stir"), addonapi.Chip("timer", "4:00", ""))
	if err := c.SetScene(ctx(t), addonapi.OnCard, card); err != nil {
		t.Fatal(err)
	}
	r.s.Shown("meals", addonapi.OnCard, true)
	if err := c.ClearCard(ctx(t)); err != nil {
		t.Fatal(err)
	}
	if err := c.SetScene(ctx(t), addonapi.OnCard, card); err != nil {
		t.Fatal(err)
	}
	if touch(r, "meals", addonapi.OnCard, "timer") {
		t.Error("a card set after card.clear took a tap before it was drawn")
	}
	r.s.Shown("meals", addonapi.OnCard, true)
	if !touch(r, "meals", addonapi.OnCard, "timer") {
		t.Error("the card in view")
	}
}

// The display is told when everything of an add-on's is gone, so it lets go of its pictures.
func TestTheDisplayIsToldOfAnAddonGone(t *testing.T) {
	_, k, c := screenRig(t)
	if err := c.SetScene(ctx(t), addonapi.OnPage, page); err != nil {
		t.Fatal(err)
	}
	c.Close()
	eventually(t, "the display told", func() bool { return k.count("dropped meals") == 1 })
}

// A page the display keeps up while the add-on's last connection drops and it connects again is in view
// as soon as it sets its page again: a tap reaches it, and it is told it is shown.
func TestAPageUpAcrossAReconnect(t *testing.T) {
	r, _, c := screenRig(t)
	if err := c.SetScene(ctx(t), addonapi.OnPage, page); err != nil {
		t.Fatal(err)
	}
	r.s.Shown("meals", addonapi.OnPage, true)
	c.Close()
	eventually(t, "the page to go", func() bool { _, ok := r.s.Scene("meals", addonapi.OnPage); return !ok })
	c = r.dial()
	ev := c.WatchScreen()
	if err := c.SetScene(ctx(t), addonapi.OnPage, page); err != nil {
		t.Fatal(err)
	}
	if e := nextScreen(t, ev); e.State != (addonapi.ScreenStateEvent{On: addonapi.OnPage, Shown: true}) {
		t.Errorf("after the reconnect, %+v, not the page shown", e)
	}
	if !touch(r, "meals", addonapi.OnPage, "next") {
		t.Error("the page set again after a reconnect takes no tap")
	}
}

// A tap on a stepper's − or + reaches the add-on as change, with the number it made, held to the
// stepper's range; only for a stepper in view, and only off a layout of the block as it is now.
func TestAStepperChanges(t *testing.T) {
	r, _, c := screenRig(t)
	ev := c.WatchScreen()
	sc := addonapi.Column(addonapi.Stepper("servings", "Servings", 4, 1, 12, 1, ""), addonapi.Button("next", "Next", ""))
	if err := c.SetScene(ctx(t), addonapi.OnPage, sc); err != nil {
		t.Fatal(err)
	}
	cur, _ := r.s.Scene("meals", addonapi.OnPage)
	if r.s.Change("meals", addonapi.OnPage, "servings", cur.Rev, 5.0) {
		t.Error("a change on a page out of view")
	}
	r.s.Shown("meals", addonapi.OnPage, true)
	nextScreen(t, ev)
	if !r.s.Change("meals", addonapi.OnPage, "servings", cur.Rev, 5.0) {
		t.Fatal("a change on a stepper in view")
	}
	if e := nextScreen(t, ev); e.Event != addonapi.EventChange || e.Change != (addonapi.ChangeEvent{ID: "servings", On: addonapi.OnPage, Value: 5.0}) {
		t.Errorf("change: %+v", e)
	}
	r.s.Change("meals", addonapi.OnPage, "servings", cur.Rev, 99.0)
	if e := nextScreen(t, ev); e.Change.Value != 12.0 {
		t.Errorf("a number past the max is sent as %v", e.Change.Value)
	}
	if r.s.Change("meals", addonapi.OnPage, "next", cur.Rev, 1.0) || touch(r, "meals", addonapi.OnPage, "servings") ||
		r.s.Change("meals", addonapi.OnPage, "servings", cur.Rev, true) {
		t.Error("a change on a button, or a touch on a stepper, was sent")
	}
	// The add-on sets the number otherwise: a tap off the layout before is not sent.
	if err := c.PatchScene(ctx(t), addonapi.OnPage, "servings", addonapi.Stepper("servings", "Servings", 6, 1, 12, 1, "")); err != nil {
		t.Fatal(err)
	}
	if r.s.Change("meals", addonapi.OnPage, "servings", cur.Rev, 5.0) {
		t.Error("a change off the layout before the stepper was patched was sent")
	}
	now, _ := r.s.Scene("meals", addonapi.OnPage)
	if !r.s.Change("meals", addonapi.OnPage, "servings", now.Rev, 7.0) {
		t.Error("a change off the layout as it is now")
	}
}

// A tap on one of page dots reaches the add-on as change, with the dot's number, as a stepper's does:
// only a dot there is (a whole number from 0, short of the count), only for dots in view, and only off a
// layout of the block as it is now. The add-on's patch of the dot lit is what a later tap is checked
// against.
func TestPageDotsChange(t *testing.T) {
	r, _, c := screenRig(t)
	ev := c.WatchScreen()
	sc := addonapi.Row(addonapi.Button("back", "Back", ""), addonapi.Dots("step", 5, 1), addonapi.Button("next", "Next", ""))
	if err := c.SetScene(ctx(t), addonapi.OnPage, sc); err != nil {
		t.Fatal(err)
	}
	cur, _ := r.s.Scene("meals", addonapi.OnPage)
	if r.s.Change("meals", addonapi.OnPage, "step", cur.Rev, 3.0) {
		t.Error("a change on a page out of view")
	}
	r.s.Shown("meals", addonapi.OnPage, true)
	nextScreen(t, ev)
	if !r.s.Change("meals", addonapi.OnPage, "step", cur.Rev, 3.0) {
		t.Fatal("a tap on a dot in view")
	}
	e := nextScreen(t, ev)
	if n, ok := e.Change.Number(); e.Event != addonapi.EventChange || !ok || n != 3 || e.Change.ID != "step" || e.Change.On != addonapi.OnPage {
		t.Errorf("change: %+v", e)
	}
	for _, v := range []any{5.0, -1.0, 2.5, true} {
		if r.s.Change("meals", addonapi.OnPage, "step", cur.Rev, v) {
			t.Errorf("a tap on dot %v of five was sent", v)
		}
	}
	if touch(r, "meals", addonapi.OnPage, "step") {
		t.Error("a touch on page dots was sent; they send change")
	}
	// The add-on lights the dot itself (a patch): a tap off the layout before is not sent, one off the
	// layout now is.
	if err := c.PatchScene(ctx(t), addonapi.OnPage, "step", addonapi.Dots("step", 5, 3)); err != nil {
		t.Fatal(err)
	}
	if r.s.Change("meals", addonapi.OnPage, "step", cur.Rev, 0.0) {
		t.Error("a tap off the layout before the dots were patched was sent")
	}
	now, _ := r.s.Scene("meals", addonapi.OnPage)
	if !r.s.Change("meals", addonapi.OnPage, "step", now.Rev, 0.0) {
		t.Error("a tap off the layout as it is now")
	}
	if e := nextScreen(t, ev); e.Change.Value != 0.0 {
		t.Errorf("the first dot is sent as %v", e.Change.Value)
	}
	// A patch to a dot past the count is refused, as any scene that does not check is.
	if err := c.PatchScene(ctx(t), addonapi.OnPage, "step", addonapi.Dots("step", 5, 7)); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Errorf("a patch past the count: %v", err)
	}
}

// A tap on a toggle reaches the add-on as change, with true or false; a tap on a chip is a touch, and does
// not select it: that is the add-on's to do, by a patch.
func TestAToggleChanges(t *testing.T) {
	r, _, c := screenRig(t)
	ev := c.WatchScreen()
	sc := addonapi.Column(addonapi.Toggle("warm", "Keep warm", false), addonapi.Chip("plan", "Plan", ""))
	if err := c.SetScene(ctx(t), addonapi.OnPage, sc); err != nil {
		t.Fatal(err)
	}
	r.s.Shown("meals", addonapi.OnPage, true)
	nextScreen(t, ev)
	cur, _ := r.s.Scene("meals", addonapi.OnPage)
	if !r.s.Change("meals", addonapi.OnPage, "warm", cur.Rev, true) {
		t.Fatal("a toggle flipped")
	}
	e := nextScreen(t, ev)
	if on, ok := e.Change.Bool(); e.Event != addonapi.EventChange || !ok || !on || e.Change.ID != "warm" {
		t.Errorf("change: %+v", e)
	}
	if r.s.Change("meals", addonapi.OnPage, "warm", cur.Rev, 3.0) || touch(r, "meals", addonapi.OnPage, "warm") {
		t.Error("a number for a toggle, or a touch on one, was sent")
	}
	if !touch(r, "meals", addonapi.OnPage, "plan") {
		t.Fatal("a tap on a chip")
	}
	nextScreen(t, ev)
	if now, _ := r.s.Scene("meals", addonapi.OnPage); now.Root.Children[1].Selected {
		t.Error("a tap selected the chip; that is the add-on's to do")
	}
}

// screen.hold brings the page up and holds the screen only within ScreenOpenWindow of Home Assistant
// calling one of the add-on's commands or switches — never unprompted, never from a tap on the screen,
// and never from a button entity. While held, swipes and back go nowhere, touches still work, and
// screen.release, screen.close, a dropped connection or the owner's ReleaseScreen always ends the hold.
func TestScreenHold(t *testing.T) {
	r := newRig(t, everything)
	r.freeze()
	k := &sink{}
	r.s.SetScreen(k)
	c := r.dial()
	ev := c.WatchScreen()

	// No page set yet: bad_request even after Home Assistant calls a command.
	if _, err := r.s.Command(ctx(t), "meals", "next", nil, "button", false); err != nil {
		t.Fatal(err)
	}
	if err := c.HoldScreen(ctx(t)); code(err) != addonapi.CodeBadRequest {
		t.Fatalf("hold with no page: %v", err)
	}

	if err := c.SetScene(ctx(t), addonapi.OnPage, page); err != nil {
		t.Fatal(err)
	}
	// Unprompted on boot (previous command's window moved past): busy.
	r.advance(addonapi.ScreenOpenWindow + time.Second)
	if err := c.HoldScreen(ctx(t)); code(err) != addonapi.CodeBusy {
		t.Fatalf("unprompted hold: %v", err)
	}
	// A screen tap (Asked) allows screen.open, never screen.hold.
	r.s.Asked("meals")
	if err := c.HoldScreen(ctx(t)); code(err) != addonapi.CodeBusy {
		t.Fatalf("hold from a screen tap: %v", err)
	}
	// A button entity is not a switch: refused.
	r.s.EntityCommand("meals", addonapi.EntityCommand{ID: "go", Press: true})
	if err := c.HoldScreen(ctx(t)); code(err) != addonapi.CodeBusy {
		t.Fatalf("hold from a button entity: %v", err)
	}

	// Home Assistant calls a command: hold succeeds once, brings the page up, and reports held=true.
	if _, err := r.s.Command(ctx(t), "meals", "next", nil, "button", false); err != nil {
		t.Fatal(err)
	}
	if err := c.HoldScreen(ctx(t)); err != nil {
		t.Fatalf("hold after command: %v", err)
	}
	if k.count("hold meals") != 1 || r.s.Holding() != "meals" {
		t.Fatalf("sink=%v holding=%q", k.calls, r.s.Holding())
	}
	r.s.Shown("meals", addonapi.OnPage, true)
	if e := nextScreen(t, ev); e.State != (addonapi.ScreenStateEvent{On: addonapi.OnPage, Shown: true, Held: true}) {
		t.Fatalf("state when held: %+v", e)
	}
	// One command allows one hold.
	if err := c.HoldScreen(ctx(t)); code(err) != addonapi.CodeBusy {
		t.Fatalf("second hold on one command: %v", err)
	}

	// While held: swipes and back go nowhere, touches still reach the add-on.
	if r.s.Swipe("meals", addonapi.SwipeLeft) || r.s.Back("meals") {
		t.Error("swipe or back went through while held")
	}
	if !touch(r, "meals", addonapi.OnPage, "next") {
		t.Error("a tap on the held page was refused")
	}
	if e := nextScreen(t, ev); e.Event != addonapi.EventTouch || e.Touch.ID != "next" {
		t.Errorf("touch while held: %+v", e)
	}

	// Covered by a ring, the hold stays; when the ring ends, it comes back held.
	r.s.Shown("meals", addonapi.OnPage, false)
	if e := nextScreen(t, ev); e.State != (addonapi.ScreenStateEvent{On: addonapi.OnPage, Shown: false, Held: true}) {
		t.Fatalf("state while covered: %+v", e)
	}
	r.s.Shown("meals", addonapi.OnPage, true)
	if e := nextScreen(t, ev); e.State != (addonapi.ScreenStateEvent{On: addonapi.OnPage, Shown: true, Held: true}) {
		t.Fatalf("state back in view: %+v", e)
	}

	// screen.release lets go without needing Home Assistant, leaving the page in view with held=false.
	if err := c.ReleaseScreen(ctx(t)); err != nil {
		t.Fatalf("release: %v", err)
	}
	if r.s.Holding() != "" || k.count("release meals") != 1 {
		t.Fatalf("still holding=%q sink=%v", r.s.Holding(), k.calls)
	}
	if e := nextScreen(t, ev); e.State != (addonapi.ScreenStateEvent{On: addonapi.OnPage, Shown: true, Held: false}) {
		t.Fatalf("state after release: %+v", e)
	}
	if !r.s.Swipe("meals", addonapi.SwipeRight) {
		t.Error("swipe still blocked after release")
	}
	nextScreen(t, ev)

	// A Home Assistant switch also allows screen.hold, even while the page is already up.
	r.s.EntityCommand("meals", addonapi.EntityCommand{ID: "lock", State: true})
	if err := c.HoldScreen(ctx(t)); err != nil {
		t.Fatalf("hold after switch: %v", err)
	}
	if e := nextScreen(t, ev); e.State != (addonapi.ScreenStateEvent{On: addonapi.OnPage, Shown: true, Held: true}) {
		t.Fatalf("state on re-hold: %+v", e)
	}

	// Owner escape (volume buttons or setup page) ends the hold, puts the page away, and tells the add-on,
	// even if a ring was covering the page at that moment.
	r.s.Shown("meals", addonapi.OnPage, false)
	nextScreen(t, ev) // shown=false, held=true
	if got := r.s.ReleaseScreen(""); got != "meals" || r.s.Holding() != "" {
		t.Fatalf("ReleaseScreen=%q holding=%q", got, r.s.Holding())
	}
	if e := nextScreen(t, ev); e.State != (addonapi.ScreenStateEvent{On: addonapi.OnPage, Shown: false, Held: false}) {
		t.Fatalf("state after owner escape: %+v", e)
	}
	if k.count("close meals") != 1 {
		t.Errorf("owner escape did not close the page: %v", k.calls)
	}

	// Disconnecting drops any hold so a dead add-on never locks the screen.
	r.s.EntityCommand("meals", addonapi.EntityCommand{ID: "lock", State: true})
	if err := c.HoldScreen(ctx(t)); err != nil {
		t.Fatal(err)
	}
	c.Close()
	eventually(t, "the hold to end with the connection", func() bool { return r.s.Holding() == "" })
}

// Without the screen.hold capability, screen.hold and screen.release are denied even when screen is granted.
func TestScreenHoldNeedsItsCapability(t *testing.T) {
	r := newRig(t, func(dir string) Grant {
		g := everything(dir)
		g.Caps = slices.DeleteFunc(slices.Clone(g.Caps), func(s string) bool { return s == addonapi.CapScreenHold })
		return g
	})
	r.s.SetScreen(&sink{})
	c := r.dial()
	if err := c.SetScene(ctx(t), addonapi.OnPage, page); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.Command(ctx(t), "meals", "next", nil, "button", false); err != nil {
		t.Fatal(err)
	}
	if err := c.HoldScreen(ctx(t)); code(err) != addonapi.CodeDenied {
		t.Errorf("hold without screen.hold: %v", err)
	}
	if err := c.ReleaseScreen(ctx(t)); code(err) != addonapi.CodeDenied {
		t.Errorf("release without screen.hold: %v", err)
	}
}

// While one add-on holds the screen, another add-on's screen.open is refused as busy; and a successful
// screen.open consumes homeAskedAt as well as askedAt so one Home Assistant command cannot both open and
// hold the screen.
func TestScreenOpenVsScreenHold(t *testing.T) {
	r := newRig(t, everything)
	r.freeze()
	k := &sink{}
	r.s.SetScreen(k)
	meals := r.dial()

	otherGrant := everything(r.dir)
	otherGrant.ID = "kiosk"
	otherPath, err := r.s.Open(otherGrant)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.s.Close("kiosk") })
	kiosk, err := addonapi.Dial(ctx(t), otherPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { kiosk.Close() })

	if err := meals.SetScene(ctx(t), addonapi.OnPage, page); err != nil {
		t.Fatal(err)
	}
	if err := kiosk.SetScene(ctx(t), addonapi.OnPage, page); err != nil {
		t.Fatal(err)
	}

	// One HA command used by screen.open cannot also be used by screen.hold.
	if _, err := r.s.Command(ctx(t), "meals", "next", nil, "button", false); err != nil {
		t.Fatal(err)
	}
	if err := meals.OpenScreen(ctx(t)); err != nil {
		t.Fatalf("OpenScreen after command: %v", err)
	}
	if err := meals.HoldScreen(ctx(t)); code(err) != addonapi.CodeBusy {
		t.Fatalf("HoldScreen after OpenScreen consumed the same HA command: %v", err)
	}

	// Kiosk holds the screen; meals' screen.open is refused with CodeBusy even after a fresh command.
	if _, err := r.s.Command(ctx(t), "kiosk", "next", nil, "button", false); err != nil {
		t.Fatal(err)
	}
	if err := kiosk.HoldScreen(ctx(t)); err != nil {
		t.Fatalf("kiosk HoldScreen: %v", err)
	}
	if _, err := r.s.Command(ctx(t), "meals", "next", nil, "button", false); err != nil {
		t.Fatal(err)
	}
	if err := meals.OpenScreen(ctx(t)); code(err) != addonapi.CodeBusy {
		t.Fatalf("meals OpenScreen while kiosk holds: %v", err)
	}
}

// A chip in the name bar is tapped as any chip: the add-on is told its id, and a tap read off the layout
// from before the chip (or the root it is on) was patched is not sent.
func TestABarChipIsTapped(t *testing.T) {
	r, _, c := screenRig(t)
	root := addonapi.Column(addonapi.Text("Milk"))
	root.Bar = []addonapi.Block{addonapi.Chip("view_shopping", "Shopping", ""), addonapi.Chip("view_plan", "Plan", "")}
	if err := c.SetScene(ctx(t), addonapi.OnPage, root); err != nil {
		t.Fatal(err)
	}
	r.s.Shown("meals", addonapi.OnPage, true)
	first, _ := r.s.Scene("meals", addonapi.OnPage)
	if !r.s.Touch("meals", addonapi.OnPage, "view_plan", first.Rev) {
		t.Fatal("a tap on a bar chip was not sent")
	}
	picked := addonapi.Chip("view_plan", "Plan", "")
	picked.Selected = true
	if err := c.PatchScene(ctx(t), addonapi.OnPage, "view_plan", picked); err != nil {
		t.Fatalf("a patch of a bar chip: %v", err)
	}
	if r.s.Touch("meals", addonapi.OnPage, "view_plan", first.Rev) {
		t.Error("a tap read off the layout before the bar chip was patched was sent")
	}
	if !r.s.Touch("meals", addonapi.OnPage, "view_shopping", first.Rev) {
		t.Error("a tap on the bar chip beside the patched one was not sent")
	}
	now, _ := r.s.Scene("meals", addonapi.OnPage)
	if b, ok := now.Root.Find("view_plan"); !ok || !b.Selected {
		t.Errorf("the patched bar chip is %+v", b)
	}
	if err := c.PatchScene(ctx(t), addonapi.OnPage, "view_plan", addonapi.Button("view_plan", "Plan", "")); code(err) != addonapi.CodeBadRequest {
		t.Errorf("a bar chip patched into a button: %v", err)
	}
}
