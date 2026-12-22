package addonapi

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// pngOf is a PNG of w by h pixels.
func pngOf(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// meals is a page with one of every block, as the Meals add-on's cooking view might be.
func meals(t *testing.T) Block {
	half := 0.5
	return Column(
		Row(Chip("shopping", "Shopping", ""), Chip("plan", "Plan", "mdi:calendar"), Block{Type: BlockChip, ID: "cooking", Label: "Cooking", Selected: true}),
		Block{Type: BlockText, ID: "step", Text: "Step 2 of 5\nStir the onions", Size: SizeTitle, Bold: true, Align: "center", MaxLines: 3},
		Card("accent", Text("Next: add the rice"), Block{Type: BlockProgress, Value: &half}),
		Block{Type: BlockRow, Spacing: "large", Children: []Block{
			{Type: BlockImage, URL: "http://192.168.1.20:9000/api/media/recipes/1/images/min-original.webp", Fit: "cover", Weight: 2},
			{Type: BlockImage, Data: pngOf(t, 64, 48), Weight: 1},
			{Type: BlockSpacer, Weight: 1},
		}},
		Divider(),
		List(Section{Heading: "Ingredients", Items: []Block{Text("1 onion"), Row(Text("2 cups rice"), Button("rice_done", "", "mdi:check"))}},
			Section{Items: []Block{Text("Salt")}}),
		Row(Button("back", "Back", "mdi:arrow-left"), Spacer(), Button("next", "Next", "mdi:arrow-right")),
		Countdown("local:abc"),
	)
}

func refuses(t *testing.T, what, on string, b Block, code string) {
	t.Helper()
	err := ValidScene(on, b, func(id string) bool { return id == "local:abc" })
	if err == nil {
		t.Errorf("%s was taken", what)
		return
	}
	if CodeOf(err) != code {
		t.Errorf("%s: %s, not %s (%v)", what, CodeOf(err), code, err)
	}
}

func TestSceneValid(t *testing.T) {
	if err := ValidScene(OnPage, meals(t), func(id string) bool { return id == "local:abc" }); err != nil {
		t.Fatalf("a page of every block: %v", err)
	}
	card := Row(ImageData(pngOf(t, 32, 32)), Column(Block{Type: BlockText, Text: "Stir", Size: SizeTitle, MaxLines: 2}, Countdown("local:abc")), Chip("timer", "4:12", "mdi:timer"))
	if err := ValidScene(OnCard, card, nil); err != nil {
		t.Fatalf("a card: %v", err)
	}
	if err := ValidScene("clock", card, nil); CodeOf(err) != CodeBadRequest {
		t.Errorf("a scene for nowhere: %v", err)
	}
}

func TestSceneRefusals(t *testing.T) {
	one := 1.0
	for what, b := range map[string]Block{
		"no type":                  {Children: []Block{Text("x")}},
		"an unknown type":          {Type: "webview"},
		"a field not its type's":   {Type: BlockButton, ID: "a", Label: "A", Text: "words"},
		"an accent on a column":    {Type: BlockColumn, Accent: "accent"},
		"an accent not a role":     Card("green", Text("x")),
		"a button with no id":      Column(Block{Type: BlockButton, Label: "Go"}),
		"a chip with no id":        Column(Block{Type: BlockChip, Label: "Go"}),
		"a bad id":                 Column(Button("Next", "Next", "")),
		"an id with a dash":        Column(Button("go-on", "Next", "")),
		"a duplicate id":           Column(Button("next", "Next", ""), Block{Type: BlockText, ID: "next", Text: "x"}),
		"a weight outside a row":   Card("", Block{Type: BlockText, Text: "x", Weight: 1}),
		"a weight too great":       Row(Block{Type: BlockSpacer, Weight: MaxWeight + 1}),
		"a button with nothing":    Button("a", "", ""),
		"an icon not mdi":          Button("a", "", "fa:check"),
		"a control character":      Text("a\x07b"),
		"a bidi override":          Text("abc\u202edef"),
		"a bidi isolate":           Text("abc\u2066def"),
		"a C1 control":             Text("a\u0085b"),
		"DEL":                      Text("a\x7fb"),
		"a zero-width space":       Text("pay\u200bpal"),
		"a lone zero-width joiner": Text("\u200dab"),
		"a joiner by a space":      Text("a \u200cb"),
		"a word joiner":            Text("a\u2060b"),
		"an invisible operator":    Text("f\u2061x"),
		"an invisible plus":        Text("1\u20642"),
		"a soft hyphen":            Text("pay\u00adpal"),
		"a Mongolian separator":    Text("a\u180eb"),
		"a tag character":          Text("a\U000e0041b"),
		"a language tag":           Text("\U000e0001ab"),
		"a byte order mark":        Text("\ufeffhello"),
		"a line separator":         Text("one\u2028two"),
		"a paragraph separator":    Text("one\u2029two"),
		"a hidden label":           Button("a", "O\u200bK", ""),
		"a hidden heading":         List(Section{Heading: "A\u202eB", Items: []Block{Text("x")}}),
		"a stack of marks":         Text("e" + strings.Repeat("\u0301", MaxMarks+1)),
		"a break in a label":       Button("a", "two\nlines", ""),
		"a size not one":           {Type: BlockText, Text: "x", Size: "giant"},
		"too many lines":           {Type: BlockText, Text: "x", MaxLines: MaxLines + 1},
		"a progress past 1":        {Type: BlockProgress, Value: func() *float64 { v := 1.5; return &v }()},
		"a progress of both":       {Type: BlockProgress, Value: &one, Timer: "local:abc"},
		"a progress of neither":    {Type: BlockProgress},
		"another's timer":          Countdown("local:theirs"),
		"a list of nothing":        {Type: BlockList},
		"a list in a list":         List(Section{Items: []Block{List(Section{Items: []Block{Text("x")}})}}),
		"a list deep in a list":    List(Section{Items: []Block{Column(List(Section{Items: []Block{Text("x")}}))}}),
		"an image of both":         {Type: BlockImage, URL: "http://192.168.1.2/a.png", Data: []byte{1}},
		"an image of neither":      {Type: BlockImage},
		"an image by ftp":          Image("ftp://192.168.1.2/a.png"),
		"an image from outside":    Image("http://8.8.8.8/a.png"),
		"an image from loopback":   Image("http://127.0.0.1:8080/a.png"),
		"an image link-local":      Image("http://[fe80::1]/a.png"),
		"an image with a user":     Image("http://me:pw@192.168.1.2/a.png"),
		"an image not an image":    ImageData([]byte("GIF89a......")),
		"a fit not one":            {Type: BlockImage, URL: "http://ha.local/a.png", Fit: "stretch"},
		"an image put and by url":  {Type: BlockImage, URL: "http://192.168.1.2/a.png", Name: "photo"},
		"an image put, bad name":   ImageNamed("Photo 1"),
		"a name on a text":         {Type: BlockText, Text: "x", Name: "photo"},
	} {
		refuses(t, what, OnPage, b, CodeBadRequest)
	}
	for what, b := range map[string]Block{
		"words too long":      Text(strings.Repeat("a", MaxText+1)),
		"a label too long":    Button("a", strings.Repeat("a", MaxBlockLabel+1), ""),
		"an image too wide":   ImageData(pngOf(t, MaxImageLong+1, 10)),
		"an image too tall":   ImageData(pngOf(t, MaxImageShort+1, MaxImageShort+1)),
		"an image too heavy":  ImageData(append(pngOf(t, 8, 8), make([]byte, MaxImage)...)),
		"an address too long": Image("http://ha.local/" + strings.Repeat("a", MaxURL)),
	} {
		refuses(t, what, OnPage, b, CodeTooLarge)
	}
	// Either way up.
	if err := ValidScene(OnPage, ImageData(pngOf(t, MaxImageShort, MaxImageLong)), nil); err != nil {
		t.Errorf("a portrait image within the limits: %v", err)
	}
	// A name is checked when it is fetched, against what it resolves to.
	if err := ValidScene(OnPage, Image("https://homeassistant.local:8123/local/a.jpg"), nil); err != nil {
		t.Errorf("an image by name: %v", err)
	}
	if err := ValidScene(OnPage, Image("http://100.64.0.10/a.jpg"), nil); err != nil {
		t.Errorf("an image over Tailscale: %v", err)
	}
}

// An image put is shown by its name, on a page or a card; whether it is there is the daemon's to say
// when it draws, as an image put may come after the scene that shows it.
func TestImageByName(t *testing.T) {
	if err := ValidScene(OnPage, Column(ImageNamed("photo_1")), nil); err != nil {
		t.Errorf("an image put, on a page: %v", err)
	}
	if err := ValidScene(OnCard, Row(ImageNamed("photo_1"), Text("Soup")), nil); err != nil {
		t.Errorf("an image put, on a card: %v", err)
	}
	b := Column(ImageNamed("a"), List(Section{Items: []Block{ImageNamed("b"), ImageNamed("a")}}))
	if got := b.Images(); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("images shown: %v", got)
	}
}

// A list's item with an id is tapped as a whole, whatever its type; a block with an id outside a list
// is tapped only when it is a button or a chip.
func TestTapTargets(t *testing.T) {
	b := Column(
		Block{Type: BlockText, ID: "title", Text: "Recipes"},
		Button("add", "Add", "mdi:plus"),
		List(Section{Heading: "Soups", Items: []Block{
			{Type: BlockRow, ID: "soup", Children: []Block{{Type: BlockText, ID: "soup_name", Text: "Soup"}, Chip("soup_fav", "", "mdi:star")}},
			Text("no id"),
			{Type: BlockImage, ID: "bread", Name: "bread"},
		}}),
	)
	if err := ValidScene(OnPage, b, nil); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{
		"title": false, "add": true, "soup": true, "soup_name": false, "soup_fav": true, "bread": true, "": false, "none": false,
	} {
		if got := b.TapTarget(id); got != want {
			t.Errorf("TapTarget(%q) = %v, want %v", id, got, want)
		}
	}
}

// deep is a column that nests n blocks deep.
func deep(n int) Block {
	b := Text("bottom")
	for range n - 1 {
		b = Column(b)
	}
	return b
}

func TestSceneLimits(t *testing.T) {
	if err := ValidScene(OnPage, deep(MaxSceneDepth), nil); err != nil {
		t.Errorf("%d deep: %v", MaxSceneDepth, err)
	}
	refuses(t, "too deep", OnPage, deep(MaxSceneDepth+1), CodeTooLarge)
	// A list's item is two deeper than the list.
	inList := List(Section{Items: []Block{deep(MaxSceneDepth - 2)}})
	if err := ValidScene(OnPage, inList, nil); err != nil {
		t.Errorf("a list's item at the deepest: %v", err)
	}
	refuses(t, "too deep in a list", OnPage, List(Section{Items: []Block{deep(MaxSceneDepth - 1)}}), CodeTooLarge)

	many := Column()
	for range MaxBlocks - 1 {
		many.Children = append(many.Children, Divider())
	}
	if err := ValidScene(OnPage, many, nil); err != nil {
		t.Errorf("%d blocks: %v", MaxBlocks, err)
	}
	many.Children = append(many.Children, Divider())
	refuses(t, "too many blocks", OnPage, many, CodeTooLarge)

	big := Column()
	for range MaxScene/MaxText + 1 {
		big.Children = append(big.Children, Text(strings.Repeat("a", MaxText)))
	}
	refuses(t, "too big", OnPage, big, CodeTooLarge)

	images := Column()
	for range MaxImages + 1 {
		images.Children = append(images.Children, Image("http://ha.local/a.png"))
	}
	refuses(t, "too many images", OnPage, images, CodeTooLarge)
}

// The deepest scene there may be still reads within the message's nesting.
func TestSceneFitsTheNesting(t *testing.T) {
	inList := List(Section{Items: []Block{deep(MaxSceneDepth - 2)}})
	for _, b := range []Block{deep(MaxSceneDepth), inList} {
		if err := ValidScene(OnPage, b, nil); err != nil {
			t.Fatal(err)
		}
		msg, err := Marshal(Request{ID: 1, Op: OpSceneSet, Args: mustMarshal(t, SceneSet{On: OnPage, Scene: b})})
		if err != nil {
			t.Fatal(err)
		}
		var req Request
		if err := Unmarshal(msg, &req); err != nil {
			t.Fatalf("a scene at the deepest does not read: %v", err)
		}
		var set SceneSet
		if err := Unmarshal(req.Args, &set); err != nil {
			t.Fatalf("its arguments do not read: %v", err)
		}
	}
}

func mustMarshal(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCardRefusals(t *testing.T) {
	img := ImageData(pngOf(t, 16, 16))
	for what, b := range map[string]Block{
		"a button":   Row(Text("x"), Button("go", "Go", "")),
		"a list":     List(Section{Items: []Block{Text("x")}}),
		"a card":     Card("", Text("x")),
		"a divider":  Column(Text("x"), Divider()),
		"two images": Row(img, img),
		"huge words": {Type: BlockText, Text: "12:00", Size: SizeHuge},
		"many lines": {Type: BlockText, Text: "x", MaxLines: MaxCardLines + 1},
		"too deep":   Row(Column(Row(Text("x")))),
		"long words": Text(strings.Repeat("a", MaxCardText+1)),
		"many blocks": Row(Text("1"), Text("2"), Text("3"), Text("4"), Text("5"), Text("6"), Text("7"), Text("8"),
			Text("9"), Text("10"), Text("11"), Text("12")),
	} {
		err := ValidScene(OnCard, b, nil)
		if err == nil {
			t.Errorf("a card of %s was taken", what)
		}
		// Each would be fine on the page.
		if what != "two images" && what != "many lines" && what != "long words" && what != "huge words" {
			if err := ValidScene(OnPage, b, nil); err != nil && what != "too deep" {
				t.Errorf("%s on the page: %v", what, err)
			}
		}
	}
}

// weighted is b taking a share of its row's room.
func weighted(b Block, w float64) Block {
	b.Weight = w
	return b
}

// A line card (FormLine) is words and one picture in one row, a line each in the small or the body size:
// it is drawn as one line by the clock. Only the card has a form, and only the forms there are.
func TestLineCard(t *testing.T) {
	img := ImageData(pngOf(t, 16, 16))
	tonight := Block{Type: BlockText, Text: "Tonight: Lentil soup", Bold: true}
	toBuy := Block{Type: BlockText, Text: "12 to buy", Size: SizeSmall, MaxLines: 1}
	for what, b := range map[string]Block{
		"words":                Text("Tonight: Lentil soup"),
		"a picture":            img,
		"a row":                Row(tonight, toBuy),
		"a row with a picture": Row(img, tonight, Spacer(), toBuy),
		"a row with ids":       {Type: BlockRow, ID: "line", Children: []Block{{Type: BlockText, ID: "dish", Text: "Soup"}}},
	} {
		if err := ValidSceneForm(OnCard, FormLine, b, nil); err != nil {
			t.Errorf("a line of %s: %v", what, err)
		}
	}
	for what, b := range map[string]Block{
		"a chip":         Row(Text("x"), Chip("go", "Go", "")),
		"a stepper":      Row(Text("x"), Stepper("n", "Servings", 4, 1, 12, 1, "")),
		"a toggle":       Toggle("warm", "Warm", true),
		"a progress":     Row(Text("x"), Block{Type: BlockProgress, Value: new(float64)}),
		"a column":       Column(Text("x"), Text("y")),
		"a row in a row": Row(Text("x"), Row(Text("y"))),
		"title words":    Title("Soup"),
		"huge words":     {Type: BlockText, Text: "12:00", Size: SizeHuge},
		"a line break":   Text("Tonight:\nLentil soup"),
		"two lines":      {Type: BlockText, Text: "Soup", MaxLines: 2},
		// A share of the room would draw the line as wide as the card (rowWidths).
		"words that take a share":  Row(Block{Type: BlockText, Text: "Soup", Weight: 1}, toBuy),
		"a spacer that takes one":  Row(tonight, Block{Type: BlockSpacer, Weight: 1}, toBuy),
		"a picture that takes one": Row(weighted(img, 2), tonight),
	} {
		err := ValidSceneForm(OnCard, FormLine, b, nil)
		if CodeOf(err) != CodeBadRequest || strings.Contains(what, "take") && !strings.Contains(err.Error(), "weight") {
			t.Errorf("a line of %s: %v", what, err)
		}
	}
	// The same row is a card's, where a share of the room is the card's to give.
	if err := ValidSceneForm(OnCard, "", Row(weighted(Text("Soup"), 1), toBuy), nil); err != nil {
		t.Errorf("a card's row with a weight: %v", err)
	}
	// What a line holds is a card's anyway: the card's limits still hold.
	for what, b := range map[string]Block{
		"long words": Text(strings.Repeat("a", MaxCardText+1)),
		"two images": Row(img, img),
	} {
		if err := ValidSceneForm(OnCard, FormLine, b, nil); CodeOf(err) != CodeTooLarge {
			t.Errorf("a line of %s: %v", what, err)
		}
	}
	// No form is the card as it has always been, which may hold what a line may not.
	if err := ValidSceneForm(OnCard, "", Column(Title("Soup"), Text("y")), nil); err != nil {
		t.Errorf("a card with no form: %v", err)
	}
	for what, f := range map[string]struct{ on, form string }{
		"a page in a line":   {OnPage, FormLine},
		"a form there isn't": {OnCard, "pill"},
		"a form in capitals": {OnCard, "Line"},
	} {
		if err := ValidSceneForm(f.on, f.form, Text("x"), nil); CodeOf(err) != CodeBadRequest {
			t.Errorf("%s: %v", what, err)
		}
	}

	// On the wire: the form goes with scene.set, and is read back.
	msg := mustMarshal(t, SceneSet{On: OnCard, Form: FormLine, Scene: Text("Soup")})
	if !strings.Contains(string(msg), `"form":"line"`) {
		t.Errorf("scene.set in a line is %s", msg)
	}
	var set SceneSet
	if err := Unmarshal(msg, &set); err != nil || set.Form != FormLine {
		t.Errorf("scene.set in a line reads as %+v, %v", set, err)
	}
	// No form says nothing of one, so a scene.set without it is what it always was.
	if plain := mustMarshal(t, SceneSet{On: OnCard, Scene: Text("Soup")}); strings.Contains(string(plain), "form") {
		t.Errorf("scene.set with no form is %s", plain)
	}
	// A device from before forms reads scene.set strictly, and refuses one with a form.
	var before struct {
		On    string `json:"on"`
		Scene Block  `json:"scene"`
	}
	if err := Unmarshal(msg, &before); err == nil {
		t.Error("scene.set with a form was read as one without")
	}
}

// Nothing in a scene can name a color, a position or a size in pixels, or hide the name bar: a page
// must never pass for one of the questions the device asks (Cast's Accept or Decline, the PIN pad, a
// call), whose colors and place are the daemon's. Block's fields are held to this list, so one cannot
// be added without this test, and its reason, being looked at.
func TestNothingImitatesTheSystem(t *testing.T) {
	want := []string{"type", "id", "weight", "children", "spacing", "sections", "accent", "text", "size", "bold",
		"align", "max_lines", "url", "data", "name", "fit", "label", "icon", "selected", "value", "timer",
		// A stepper's: numbers and words, drawn as the device's own − and +, with no color or place.
		"min", "max", "step", "unit",
		// A toggle's: on or off, drawn as the device's own switch.
		"on",
		// Page dots': how many, drawn as the device's own page dots, in its places and its colors.
		"count",
		// A page's chips for its name bar: chips as any are, in the theme's chip colors, which the daemon
		// places after the name and before the way out (or the device's pill), never over either, so the
		// name still says whose page it is and the way out still leaves.
		"bar",
		// A canvas's (look1): only as the root of a home face (screen.face) or a full-screen page
		// (screen.full), never on a card or an ordinary page. Buttons and chips inside slots keep the
		// device's own theme colors (slot color is allowed only on text slots, never buttons), the
		// device draws its own pill, close button and small time outside any slot, readability at
		// 4.5:1 is enforced with a soft dark backing fallback, and digit-key limits still forbid a
		// PIN pad.
		"image", "font", "slots"}
	var got []string
	bt := reflect.TypeOf(Block{})
	for i := range bt.NumField() {
		name, _, _ := strings.Cut(bt.Field(i).Tag.Get("json"), ",")
		got = append(got, name)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Block's fields are %v; a new one must say why it cannot imitate the device's own screens, here", got)
	}
	// Every field is some block's, and only by blockFields.
	for _, f := range want[3:] {
		found := false
		for _, fs := range blockFields {
			found = found || slices.Contains(fs, f)
		}
		if !found {
			t.Errorf("%s is no block's", f)
		}
	}
	for _, a := range Accents {
		for _, bad := range []string{"green", "red", "accept", "decline", "answer", "#"} {
			if strings.Contains(a, bad) {
				t.Errorf("the accent %q could make an accept or decline pair", a)
			}
		}
	}
	// A button, which is what a question's answer would be, has no color at all.
	refuses(t, "a button with an accent", OnPage, Block{Type: BlockButton, ID: "yes", Label: "Accept", Accent: "accent"}, CodeBadRequest)
	// And what an author might try is not read at all.
	for _, msg := range []string{
		`{"on":"page","scene":{"type":"button","id":"yes","label":"Accept","color":"#2e7d32"}}`,
		`{"on":"page","scene":{"type":"column","background":"#c62828"}}`,
		`{"on":"page","hide_name_bar":true,"scene":{"type":"column"}}`,
		`{"on":"page","fullscreen":true,"scene":{"type":"column"}}`,
		`{"on":"page","scene":{"type":"column","x":0,"y":0,"width":960,"height":480}}`,
		`{"on":"system","scene":{"type":"column"}}`,
	} {
		var s SceneSet
		err := Unmarshal([]byte(msg), &s)
		if err == nil {
			err = ValidScene(s.On, s.Scene, nil)
		}
		if err == nil {
			t.Errorf("%s was taken", msg)
		}
	}
}

// Words are written as people write them, accents and all, but nothing in them hides or reorders what is
// seen: a few combining marks on a character are taken, and a line break in a text.
func TestWordsAsWritten(t *testing.T) {
	for what, text := range map[string]string{
		"accents":                "Crème brûlée, jalapeño",
		"marks within the limit": "e" + strings.Repeat("\u0301", MaxMarks),
		"Devanagari":             "\u0928\u092e\u0938\u094d\u0924\u0947",
		"Arabic":                 "\u0645\u0631\u062d\u0628\u0627",
		"a line break":           "Step 2\nStir",
		"Persian with a ZWNJ":    "\u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645",
		"an emoji sequence":      "\U0001f469\u200d\U0001f4bb and \u2764\ufe0f\u200d\U0001f525",
	} {
		if err := ValidScene(OnPage, Text(text), nil); err != nil {
			t.Errorf("%s: %v", what, err)
		}
	}
	if got := StripHidden("Me\u202eals\u200b\x07 "); got != "Meals " {
		t.Errorf("StripHidden left %q", got)
	}
	if StripHidden("Meals") != "Meals" {
		t.Error("StripHidden changed plain words")
	}
}

// Ten buttons or chips of a digit each, one after another, are a PIN pad, which is the device's own: a
// scene with them is refused, page or card, in rows or not; fewer, or with other keys among them, are
// taken.
func TestNoPINPad(t *testing.T) {
	key := func(d string) Block { return Button("k"+d, d, "") }
	var keys []Block
	for _, d := range []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "0"} {
		keys = append(keys, key(d))
	}
	pad := Column(Row(keys[0:3]...), Row(keys[3:6]...), Row(keys[6:9]...), Row(Spacer(), keys[9], Spacer()))
	refuses(t, "a PIN pad", OnPage, pad, CodeBadRequest)
	refuses(t, "a PIN pad in a row", OnPage, Row(keys...), CodeBadRequest)
	chips := make([]Block, 0, 10)
	for i := range 10 {
		chips = append(chips, Chip(fmt.Sprintf("c%d", i), fmt.Sprintf("%d", i), ""))
	}
	refuses(t, "a PIN pad of chips", OnPage, Column(Row(chips[:5]...), Row(chips[5:]...)), CodeBadRequest)
	refuses(t, "a PIN pad of other digits", OnPage, Row(func() []Block {
		var out []Block
		for i, d := range []rune("\u0661\u0662\u0663\u0664\u0665\u0666\u0667\u0668\u0669\u0660") {
			out = append(out, Button(fmt.Sprintf("a%d", i), string(d), ""))
		}
		return out
	}()...), CodeBadRequest)
	if err := ValidScene(OnPage, Row(keys[:MaxDigitRun-1]...), nil); err != nil {
		t.Errorf("nine digit keys: %v", err)
	}
	// The device's own pad, back and OK among its digits; with words among them; spread over the page.
	dev := Column(Row(keys[0:3]...), Row(keys[3:6]...), Row(keys[6:9]...), Row(Button("back", "", "mdi:backspace"), keys[9], Button("ok", "OK", "")))
	refuses(t, "the device's own PIN pad", OnPage, dev, CodeBadRequest)
	broken := append(append(append([]Block{}, keys[:5]...), Text("and")), keys[5:]...)
	refuses(t, "digit keys with words among them", OnPage, Row(broken...), CodeBadRequest)
	refuses(t, "digit keys spread over a page", OnPage, Column(Row(keys[:5]...), Text("Pick a number"), List(Section{Heading: "More", Items: []Block{Row(keys[5:]...)}})), CodeBadRequest)
	var caps []Block
	for i := range 10 {
		caps = append(caps, Button(fmt.Sprintf("cap%d", i), fmt.Sprintf("%d\ufe0f\u20e3", i), ""))
	}
	refuses(t, "a pad of keycaps", OnPage, Row(caps...), CodeBadRequest)
	if err := ValidScene(OnPage, Row(Button("ten", "10", ""), key("1"), key("2")), nil); err != nil {
		t.Errorf("a few numbered buttons: %v", err)
	}
}

// Nine digit keys and a tenth drawn like a digit are a PIN pad all the same: a letter O or l, a digit
// in brackets, a fullwidth or circled one. Nine short keys in three columns, six or more of them
// digit-like, are a keypad too. Grids of letters, a game, emoji, arrows or icons, words, fewer keys, or
// rows of other widths are taken.
func TestNoPINPadOfLookalikes(t *testing.T) {
	refusesPad := func(t *testing.T, what, on string, b Block) {
		t.Helper()
		err := ValidScene(on, b, nil)
		if err == nil || CodeOf(err) != CodeBadRequest || !strings.Contains(err.Error(), "PIN pad") {
			t.Errorf("%s: %v, want refused as a PIN pad", what, err)
		}
	}
	var nine []Block
	for i := 1; i <= 9; i++ {
		nine = append(nine, Button(fmt.Sprintf("k%d", i), fmt.Sprintf("%d", i), ""))
	}
	for _, tenth := range []string{"O", "o", "Q", "D", "l", "I", "|", "(0)", "[0]", "( 0 )", "\uff10", "\u24ea", "\u2460", "\u2474", "\u041e", "0\ufe0f\u20e3"} {
		// Not in rows of three, so the count of digits is what refuses them.
		keys := append(append([]Block{}, nine...), Chip("tenth", tenth, ""))
		refusesPad(t, "nine digits and "+tenth, OnPage, Row(keys...))
	}
	var bracketed []Block
	for i := range 10 {
		bracketed = append(bracketed, Button(fmt.Sprintf("b%d", i), fmt.Sprintf("[%d]", i), ""))
	}
	refusesPad(t, "bracketed digits", OnPage, Row(bracketed...))
	var wide []Block
	for i, d := range []rune("\uff11\uff12\uff13\uff14\uff15\uff16\uff17\uff18\uff19\uff10") {
		wide = append(wide, Button(fmt.Sprintf("w%d", i), string(d), ""))
	}
	refusesPad(t, "fullwidth digits", OnPage, Row(wide...))

	letters := func(labels ...string) []Block {
		var out []Block
		for i, l := range labels {
			out = append(out, Button(fmt.Sprintf("g%d", i), l, ""))
		}
		return out
	}
	// A keypad of mostly digits is a PIN pad, short of ten digits and wherever its rows are.
	g := letters("1", "2", "3", "4", "5", "\uff16", "A", "B", "C")
	refusesPad(t, "a keypad of six digits and three letters", OnPage, Column(Row(g[0:3]...), Row(g[3:6]...), Row(Spacer(), g[6], g[7], g[8])))
	refusesPad(t, "a keypad of digits in a card", OnPage, Card("", Row(g[0:3]...), Row(g[3:6]...), Row(g[6:9]...)))
	refusesPad(t, "a keypad of digits in a list", OnPage, List(Section{Items: []Block{Row(g[0:3]...), Row(g[3:6]...), Row(g[6:9]...)}}))
	refusesPad(t, "a keypad's rows apart", OnPage, Column(Row(g[0:3]...), Text("and"), Row(g[3:6]...), Text("then"), Row(g[6:9]...)))
	refusesPad(t, "nine digits in three rows", OnPage, Column(Row(nine[0:3]...), Row(nine[3:6]...), Row(nine[6:9]...)))
	o := letters("O", "l", "I", "o", "D", "Q", "A", "B", "C")
	refusesPad(t, "a keypad of look-alikes", OnPage, Column(Row(o[0:3]...), Row(o[3:6]...), Row(o[6:9]...)))

	// What else is laid out in threes is taken: letters, a game, emoji, arrows and icons.
	for name, labels := range map[string][]string{
		"letters":     {"A", "B", "C", "D", "E", "F", "G", "H", "IJ"},
		"tic-tac-toe": {"X", "O", "X", "O", "X", "O", "X", "O", "X"},
		"emoji":       {"\U0001F941", "\U0001F3BA", "\U0001F514", "\U0001F44F", "\U0001F389", "\U0001F3B8", "\U0001F4EF", "\U0001F3B9", "\U0001F918"},
		"five digits": {"1", "2", "3", "4", "5", "A", "B", "C", "E"},
	} {
		k := letters(labels...)
		if err := ValidScene(OnPage, Column(Row(k[0:3]...), Row(k[3:6]...), Row(k[6:9]...)), nil); err != nil {
			t.Errorf("a grid of %s: %v", name, err)
		}
	}
	icon := func(id, i string) Block { return Button(id, "", i) }
	var drawn []Block
	for i := range 10 {
		drawn = append(drawn, icon(fmt.Sprintf("n%d", i), fmt.Sprintf("mdi:numeric-%d-circle-outline", i)))
	}
	refusesPad(t, "ten digit icons", OnPage, Row(drawn...))
	refusesPad(t, "a keypad of digit icons", OnPage, Column(Row(drawn[0:3]...), Row(drawn[3:6]...), Row(drawn[6:9]...)))
	var plain []Block
	for i := range 9 {
		plain = append(plain, icon(fmt.Sprintf("p%d", i), "mdi:circle"))
	}
	if err := ValidScene(OnPage, Column(Row(plain[0:3]...), Row(plain[3:6]...), Row(plain[6:9]...)), nil); err != nil {
		t.Errorf("a grid of icons that are not digits: %v", err)
	}
	dpad := Column(Row(icon("a", "mdi:blank"), Button("up", "\u2191", ""), icon("b", "mdi:blank")),
		Row(Button("left", "\u2190", ""), Button("ok", "OK", ""), Button("right", "\u2192", "")),
		Row(icon("c", "mdi:blank"), Button("down", "\u2193", ""), icon("d", "mdi:blank")))
	if err := ValidScene(OnPage, dpad, nil); err != nil {
		t.Errorf("a D-pad: %v", err)
	}
	var remote []Block
	for i, ic := range []string{"mdi:power", "mdi:home", "mdi:menu", "mdi:rewind", "mdi:play", "mdi:fast-forward", "mdi:volume-minus", "mdi:volume-off", "mdi:volume-plus"} {
		remote = append(remote, icon(fmt.Sprintf("r%d", i), ic))
	}
	if err := ValidScene(OnPage, Column(Row(remote[0:3]...), Row(remote[3:6]...), Row(remote[6:9]...)), nil); err != nil {
		t.Errorf("a remote of icons: %v", err)
	}

	// Two rows of three, rows of four, or keys with words, are no keypad.
	if err := ValidScene(OnPage, Column(Row(g[0:3]...), Row(g[3:6]...)), nil); err != nil {
		t.Errorf("two rows of three: %v", err)
	}
	four := letters("A", "B", "C", "E", "F", "G", "H", "J", "K", "L", "M", "N")
	if err := ValidScene(OnPage, Column(Row(four[0:4]...), Row(four[4:8]...), Row(four[8:12]...)), nil); err != nil {
		t.Errorf("rows of four: %v", err)
	}
	w := letters("Kitchen", "Hall", "Porch", "Den", "Attic", "Yard", "Garage", "Office", "Bath")
	if err := ValidScene(OnPage, Column(Row(w[0:3]...), Row(w[3:6]...), Row(w[6:9]...)), nil); err != nil {
		t.Errorf("a grid of rooms: %v", err)
	}
	if err := ValidScene(OnPage, Row(append(append([]Block{}, nine...), Button("go", "Go", ""))...), nil); err != nil {
		t.Errorf("nine digits and a word: %v", err)
	}
}

// A stepper is a number in a range, in steps: each is finite, of at most two decimal places, the value
// within the range, the step above nothing, and at most MaxStepperSteps steps across it. It needs an id,
// and it is no digit key.
func TestStepper(t *testing.T) {
	ok := Stepper("servings", "Servings", 4, 1, 12, 1, "people")
	if err := ValidScene(OnPage, Column(ok), nil); err != nil {
		t.Fatalf("a stepper: %v", err)
	}
	if err := ValidScene(OnCard, Row(ok), nil); err != nil {
		t.Errorf("a stepper on a card: %v", err)
	}
	if err := ValidScene(OnPage, Block{Type: BlockStepper, ID: "s", Value: ptr(0.5), Min: ptr(0), Max: ptr(2)}, nil); err != nil {
		t.Errorf("a stepper with no step, label or unit: %v", err)
	}
	with := func(f func(*Block)) Block { b := Stepper("s", "Servings", 4, 1, 12, 1, ""); f(&b); return b }
	for what, b := range map[string]Block{
		"no id":           with(func(b *Block) { b.ID = "" }),
		"no value":        with(func(b *Block) { b.Value = nil }),
		"no min":          with(func(b *Block) { b.Min = nil }),
		"no max":          with(func(b *Block) { b.Max = nil }),
		"min above max":   with(func(b *Block) { b.Min, b.Max = ptr(12), ptr(1) }),
		"min at max":      with(func(b *Block) { b.Min, b.Max, b.Value = ptr(3), ptr(3), ptr(3) }),
		"value below":     with(func(b *Block) { b.Value = ptr(0) }),
		"value above":     with(func(b *Block) { b.Value = ptr(13) }),
		"a step of 0":     with(func(b *Block) { b.Step = ptr(0) }),
		"a step below 0":  with(func(b *Block) { b.Step = ptr(-1) }),
		"NaN":             with(func(b *Block) { b.Value = ptr(math.NaN()) }),
		"infinity":        with(func(b *Block) { b.Max = ptr(math.Inf(1)) }),
		"huge":            with(func(b *Block) { b.Max = ptr(1e12) }),
		"three decimals":  with(func(b *Block) { b.Step = ptr(0.125) }),
		"a hidden label":  with(func(b *Block) { b.Label = "Serv\u202eings" }),
		"a unit too long": with(func(b *Block) { b.Unit = strings.Repeat("u", MaxUnit+1) }),
		"a field not its": with(func(b *Block) { b.Icon = "mdi:plus" }),
		"a color, say":    with(func(b *Block) { b.Accent = "accent" }),
	} {
		code := CodeBadRequest
		if what == "a unit too long" {
			code = CodeTooLarge
		}
		refuses(t, "a stepper with "+what, OnPage, b, code)
	}
	refuses(t, "a stepper of too many steps", OnPage, with(func(b *Block) { b.Max, b.Step = ptr(1002), ptr(1) }), CodeTooLarge)
	if err := ValidScene(OnPage, with(func(b *Block) { b.Min, b.Max, b.Step, b.Value = ptr(0), ptr(10), ptr(0.01), ptr(0.25) }), nil); err != nil {
		t.Errorf("a stepper of exactly 1000 steps: %v", err)
	}
	// Steppers labeled with a digit are not digit keys: ten of them are not a PIN pad.
	var many []Block
	for i := range 10 {
		many = append(many, Stepper(fmt.Sprintf("s%d", i), fmt.Sprintf("%d", i), 1, 0, 9, 1, ""))
	}
	if err := ValidScene(OnPage, Column(many...), nil); err != nil {
		t.Errorf("ten steppers: %v", err)
	}
	// A stepper is the default size or small, a chip's height; no other size, and no size of its own.
	for _, size := range StepperSizes {
		if err := ValidScene(OnPage, with(func(b *Block) { b.Size = size }), nil); err != nil {
			t.Errorf("a %s stepper: %v", size, err)
		}
		if err := ValidScene(OnCard, with(func(b *Block) { b.Size = size }), nil); err != nil {
			t.Errorf("a %s stepper on a card: %v", size, err)
		}
	}
	for _, size := range []string{SizeTitle, SizeHuge, "large", "compact", "61"} {
		refuses(t, "a stepper of size "+size, OnPage, with(func(b *Block) { b.Size = size }), CodeBadRequest)
	}
	// A touch is not a stepper's: it sends change.
	if col := Column(ok); col.TapTarget("servings") {
		t.Error("a stepper is a touch target")
	}
}

// A tap moves a stepper by its step, held to its range and its decimal places.
func TestStepped(t *testing.T) {
	b := Stepper("s", "", 4, 1, 5, 1, "")
	if b.Stepped(1) != 5 || b.Stepped(-1) != 3 {
		t.Errorf("4 in steps of 1: %v %v", b.Stepped(1), b.Stepped(-1))
	}
	top := Stepper("s", "", 5, 1, 5, 1, "")
	bottom := Stepper("s", "", 1, 1, 5, 1, "")
	if top.Stepped(1) != 5 || bottom.Stepped(-1) != 1 {
		t.Error("a stepper went past its range")
	}
	tenths := Stepper("s", "", 0.3, 0, 1, 0.1, "")
	if got := tenths.Stepped(1); got != 0.4 {
		t.Errorf("0.3 + 0.1 is %v", got)
	}
	odd := Stepper("s", "", 9, 0, 10, 3, "")
	if odd.Stepped(1) != 10 {
		t.Errorf("a step past the max is held to it: %v", odd.Stepped(1))
	}
}

func ptr(x float64) *float64 { return &x }

// Page dots are from MinDots to MaxDots of them, with an id, and a value that is one of them, counted from
// 0. They turn an add-on's pages, which a card has none of, so a card holds none; and they are no digit
// keys and no touch target, as a tap on one sends change.
func TestDots(t *testing.T) {
	ok := Dots("step", 6, 2)
	if err := ValidScene(OnPage, Row(Button("back", "Back", ""), ok, Button("next", "Next", "")), nil); err != nil {
		t.Fatalf("page dots: %v", err)
	}
	for _, n := range []int{MinDots, MaxDots} {
		if err := ValidScene(OnPage, Dots("d", n, n-1), nil); err != nil {
			t.Errorf("%d dots, the last lit: %v", n, err)
		}
	}
	with := func(f func(*Block)) Block { b := Dots("d", 6, 2); f(&b); return b }
	for what, b := range map[string]Block{
		"no id":              with(func(b *Block) { b.ID = "" }),
		"no count":           with(func(b *Block) { b.Count = 0 }),
		"one dot":            with(func(b *Block) { b.Count, b.Value = 1, ptr(0) }),
		"a count below 0":    with(func(b *Block) { b.Count = -3 }),
		"no value":           with(func(b *Block) { b.Value = nil }),
		"a value below 0":    with(func(b *Block) { b.Value = ptr(-1) }),
		"a value past them":  with(func(b *Block) { b.Value = ptr(6) }),
		"half a dot":         with(func(b *Block) { b.Value = ptr(1.5) }),
		"NaN":                with(func(b *Block) { b.Value = ptr(math.NaN()) }),
		"infinity":           with(func(b *Block) { b.Value = ptr(math.Inf(1)) }),
		"a label":            with(func(b *Block) { b.Label = "Steps" }),
		"a min":              with(func(b *Block) { b.Min = ptr(0) }),
		"a color, say":       with(func(b *Block) { b.Accent = "accent" }),
		"a weight in a list": List(Section{Items: []Block{with(func(b *Block) { b.Weight = 1 })}}),
	} {
		refuses(t, "page dots with "+what, OnPage, b, CodeBadRequest)
	}
	refuses(t, "too many page dots", OnPage, with(func(b *Block) { b.Count = MaxDots + 1 }), CodeTooLarge)
	refuses(t, "page dots on a card", OnCard, Row(Text("Step 3"), ok), CodeBadRequest)
	refuses(t, "a count on a chip", OnPage, Block{Type: BlockChip, ID: "c", Label: "Plan", Count: 3}, CodeBadRequest)
	if col := Row(ok); col.TapTarget("step") {
		t.Error("page dots are a touch target; they send change")
	}
	if !Pressable(BlockDots) || !Changes(BlockDots) {
		t.Error("page dots are pressed and changed by a tap")
	}
	// Ten rows of dots are no PIN pad.
	var many []Block
	for i := range 10 {
		many = append(many, Dots(fmt.Sprintf("d%d", i), 10, i))
	}
	if err := ValidScene(OnPage, Column(many...), nil); err != nil {
		t.Errorf("ten rows of dots: %v", err)
	}
	// A dot is a whole number from 0 to count - 1.
	for x, want := range map[float64]bool{0: true, 5: true, 6: false, -1: false, 2.5: false, math.NaN(): false} {
		if _, got := ok.Dot(x); got != want {
			t.Errorf("Dot(%v) is %v", x, got)
		}
	}
	text := Text("x")
	if _, got := text.Dot(0); got {
		t.Error("a text has a dot")
	}
	// A patch sets the dot lit, as for any block, and the patched scene is checked as any scene is.
	page := Row(Button("back", "Back", ""), ok)
	out, found, err := page.Patched("step", Dots("step", 6, 4))
	if err != nil || !found {
		t.Fatalf("a patch of page dots: %v %v", found, err)
	}
	if b, _ := out.Find("step"); *b.Value != 4 || b.Count != 6 {
		t.Errorf("patched to %+v", b)
	}
	if b, _ := page.Find("step"); *b.Value != 2 {
		t.Error("the scene patched changed under the display")
	}
	bad, _, _ := page.Patched("step", Dots("step", 6, 9))
	refuses(t, "page dots patched past their count", OnPage, bad, CodeBadRequest)
}

// A toggle has an id and a label, and is on or off; it is no digit key. A chip may be selected, which is
// the add-on's to set: it is drawn as the theme's picked chip, and a tap on it is still a touch.
func TestToggleAndSelected(t *testing.T) {
	if err := ValidScene(OnPage, Column(Toggle("wifi", "Keep warm", true), Toggle("timer", "Timer sound", false)), nil); err != nil {
		t.Fatalf("toggles: %v", err)
	}
	if err := ValidScene(OnCard, Row(Toggle("warm", "Warm", true)), nil); err != nil {
		t.Errorf("a toggle on a card: %v", err)
	}
	refuses(t, "a toggle with no id", OnPage, Block{Type: BlockToggle, Label: "Warm"}, CodeBadRequest)
	refuses(t, "a toggle with no label", OnPage, Block{Type: BlockToggle, ID: "w"}, CodeBadRequest)
	refuses(t, "a toggle with a hidden label", OnPage, Toggle("w", "W\u202earm", false), CodeBadRequest)
	refuses(t, "a toggle with an icon", OnPage, Block{Type: BlockToggle, ID: "w", Label: "Warm", Icon: "mdi:fire"}, CodeBadRequest)
	var ten []Block
	for i := range 10 {
		ten = append(ten, Toggle(fmt.Sprintf("t%d", i), fmt.Sprintf("%d", i), false))
	}
	if err := ValidScene(OnPage, Column(ten...), nil); err != nil {
		t.Errorf("ten toggles labeled with digits are not a PIN pad: %v", err)
	}
	tabs := Row(Block{Type: BlockChip, ID: "a", Label: "Shopping", Selected: true}, Chip("b", "Plan", ""))
	if err := ValidScene(OnPage, tabs, nil); err != nil {
		t.Errorf("a selected chip: %v", err)
	}
	if !tabs.TapTarget("a") || !tabs.TapTarget("b") {
		t.Error("a chip, selected or not, is a touch target")
	}
	if col := Column(Toggle("w", "Warm", true)); col.TapTarget("w") {
		t.Error("a toggle is a touch target; it sends change")
	}
	refuses(t, "a selected button", OnPage, Block{Type: BlockButton, ID: "b", Label: "OK", Selected: true}, CodeBadRequest)
}

// A row that is a list's item may have a picture (an image put, or an address, by the image's rules) or
// an icon at its start; a row anywhere else may not, and not both.
func TestListRowPictures(t *testing.T) {
	item := func(f func(*Block)) Block {
		b := Block{Type: BlockRow, ID: "soup", Children: []Block{Text("Soup")}}
		f(&b)
		return List(Section{Items: []Block{b}})
	}
	for what, b := range map[string]Block{
		"an image put":      item(func(b *Block) { b.Name = "soup_photo" }),
		"an image by url":   item(func(b *Block) { b.URL = "http://192.168.1.20/soup.jpg" }),
		"an icon":           item(func(b *Block) { b.Icon = "mdi:pot-steam" }),
		"an unknown icon":   item(func(b *Block) { b.Icon = "mdi:no-such-icon-at-all" }),
		"a plain list item": item(func(b *Block) {}),
	} {
		if err := ValidScene(OnPage, b, nil); err != nil {
			t.Errorf("%s: %v", what, err)
		}
	}
	for what, b := range map[string]Block{
		"a picture and an icon": item(func(b *Block) { b.Name, b.Icon = "soup_photo", "mdi:pot-steam" }),
		"an image from outside": item(func(b *Block) { b.URL = "http://8.8.8.8/soup.jpg" }),
		"a bad name":            item(func(b *Block) { b.Name = "Soup Photo" }),
		"an icon not mdi":       item(func(b *Block) { b.Icon = "fa:soup" }),
		"a picture on a row":    Column(Block{Type: BlockRow, Name: "soup_photo", Children: []Block{Text("x")}}),
		"an icon on a row":      Column(Block{Type: BlockRow, Icon: "mdi:lock", Children: []Block{Text("x")}}),
		"a picture on a column": List(Section{Items: []Block{{Type: BlockColumn, Name: "x", Children: []Block{Text("x")}}}}),
	} {
		refuses(t, what, OnPage, b, CodeBadRequest)
	}
	sc := item(func(b *Block) { b.URL = "http://192.168.1.20/soup.jpg" })
	if got := sc.URLs(); len(got) != 1 {
		t.Errorf("a row's picture is not among the scene's addresses: %v", got)
	}
	row := sc.Sections[0].Items[0]
	if th, ok := row.Thumb(); !ok || th.Type != BlockImage || th.URL == "" || th.Fit != "cover" {
		t.Errorf("Thumb %+v %v", th, ok)
	}
	// The row's pictures count among the page's images.
	var items []Block
	for i := range MaxImages + 1 {
		items = append(items, Block{Type: BlockRow, ID: fmt.Sprintf("r%d", i), Name: "p", Children: []Block{Text("x")}})
	}
	refuses(t, "more rows with pictures than a page's images", OnPage, List(Section{Items: items}), CodeTooLarge)
}

func TestURLs(t *testing.T) {
	sc := Column(Image("http://192.168.1.2/a.png"), List(Section{Items: []Block{Image("http://192.168.1.2/b.png"), Image("http://192.168.1.2/a.png")}}), ImageNamed("x"))
	if got := sc.URLs(); !slices.Equal(got, []string{"http://192.168.1.2/a.png", "http://192.168.1.2/b.png"}) {
		t.Errorf("URLs %v", got)
	}
}

func TestPatched(t *testing.T) {
	page := meals(t)
	out, ok, err := page.Patched("step", Text("Step 3 of 5"))
	if err != nil || !ok {
		t.Fatalf("patch: %v %v", ok, err)
	}
	if b, _ := out.Find("step"); b.Text != "Step 3 of 5" || b.ID != "step" {
		t.Errorf("the patched block is %+v", b)
	}
	// The scene it was made from is untouched, so the one being drawn never changes under the display.
	if b, _ := page.Find("step"); !strings.HasPrefix(b.Text, "Step 2") {
		t.Errorf("the original changed: %q", b.Text)
	}
	if _, ok, _ := page.Patched("nothing", Text("x")); ok {
		t.Error("a patch of no block was found")
	}
	if _, _, err := page.Patched("step", Block{Type: BlockText, ID: "other", Text: "x"}); CodeOf(err) != CodeBadRequest {
		t.Errorf("a patch that changes the id: %v", err)
	}
	// Inside a list, too.
	out, ok, _ = page.Patched("rice_done", Button("rice_done", "", "mdi:check-bold"))
	if b, _ := out.Find("rice_done"); !ok || b.Icon != "mdi:check-bold" {
		t.Error("a patch inside a list")
	}
	if !out.TapTarget("rice_done") || out.TapTarget("step") || out.TapTarget("nothing") {
		t.Error("TapTarget")
	}
	if got := page.Timers(); !slices.Equal(got, []string{"local:abc"}) {
		t.Errorf("timers %v", got)
	}
}

// webpVP8L is a valid lossless WebP header (and 1-symbol Huffman trees) of w by h pixels.
func webpVP8L(w, h int) []byte {
	var vp8l bytes.Buffer
	vp8l.WriteByte(0x2f)
	_ = binary.Write(&vp8l, binary.LittleEndian, uint32(w-1)|uint32(h-1)<<14)
	// 3 zero bits (transforms, color cache, meta codes), then five 1-symbol trees (0b101 + 8 bits each).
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
	for _, sym := range []uint64{0, 0, 0, 255, 0} {
		put(0b101, 3)
		put(sym, 8)
	}
	if n > 0 {
		vp8l.WriteByte(byte(bits))
	}
	return riffWebP("VP8L", vp8l.Bytes())
}

func riffWebP(fourCC string, payload []byte) []byte {
	pad := len(payload) & 1
	var b bytes.Buffer
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(4+8+len(payload)+pad))
	b.WriteString("WEBP")
	b.WriteString(fourCC)
	_ = binary.Write(&b, binary.LittleEndian, uint32(len(payload)))
	b.Write(payload)
	if pad == 1 {
		b.WriteByte(0)
	}
	return b.Bytes()
}

func TestWebPImages(t *testing.T) {
	vp8 := riffWebP("VP8 ", []byte{0x10, 0x00, 0x00, 0x9d, 0x01, 0x2a, 64, 0, 48, 0})
	if w, h, err := ImageDimensions(vp8); err != nil || w != 64 || h != 48 {
		t.Fatalf("lossy WebP: %dx%d %v", w, h, err)
	}
	lossless := webpVP8L(120, 90)
	if w, h, err := ImageDimensions(lossless); err != nil || w != 120 || h != 90 {
		t.Fatalf("lossless WebP: %dx%d %v", w, h, err)
	}
	if err := ValidScene(OnPage, ImageData(lossless), nil); err != nil {
		t.Errorf("WebP in a scene: %v", err)
	}
	// Extended WebP (VP8X + VP8L) with matching canvas dimensions.
	vp8x := []byte{'V', 'P', '8', 'X', 10, 0, 0, 0, 0, 0, 0, 0, 119, 0, 0, 89, 0, 0}
	inner := lossless[12:]
	var ext bytes.Buffer
	ext.WriteString("RIFF")
	_ = binary.Write(&ext, binary.LittleEndian, uint32(4+len(vp8x)+len(inner)))
	ext.WriteString("WEBP")
	ext.Write(vp8x)
	ext.Write(inner)
	if w, h, err := ImageDimensions(ext.Bytes()); err != nil || w != 120 || h != 90 {
		t.Fatalf("extended WebP: %dx%d %v", w, h, err)
	}

	// Oversized WebP is too_large; animated, mismatched, or truncated WebP is bad_request.
	refuses(t, "a WebP too wide", OnPage, ImageData(webpVP8L(MaxImageLong+1, 32)), CodeTooLarge)
	anim := slices.Clone(ext.Bytes())
	anim[20] = 0x02 // VP8X animation bit
	refuses(t, "an animated WebP", OnPage, ImageData(anim), CodeBadRequest)
	mismatch := slices.Clone(ext.Bytes())
	mismatch[24] = 10 // VP8X width-1 = 10 != 119
	refuses(t, "a VP8X mismatch", OnPage, ImageData(mismatch), CodeBadRequest)
	refuses(t, "a VP8X with no frame", OnPage, ImageData(riffWebP("VP8X", []byte{0, 0, 0, 0, 9, 0, 0, 9, 0, 0})), CodeBadRequest)
	refuses(t, "a truncated RIFF WEBP", OnPage, ImageData([]byte("RIFF\xff\x00\x00\x00WEBP")), CodeBadRequest)
}

func TestSectionColors(t *testing.T) {
	for _, c := range append([]string{""}, SectionColors...) {
		sc := List(Section{Heading: "Produce", Color: c, Items: []Block{Text("Spinach")}})
		if err := ValidScene(OnPage, sc, nil); err != nil {
			t.Errorf("section color %q: %v", c, err)
		}
		if cp := sc.Clone(); cp.Sections[0].Color != c {
			t.Errorf("Clone dropped section color %q: got %q", c, cp.Sections[0].Color)
		}
	}
	for _, bad := range []string{"red", "accept", "#2e7d32", "rules", "Amber"} {
		sc := List(Section{Heading: "Produce", Color: bad, Items: []Block{Text("Spinach")}})
		refuses(t, "section color "+bad, OnPage, sc, CodeBadRequest)
	}
}

// A page's root may hand the daemon a few chips for its name bar: chips as any, tapped and patched by
// their ids, counted among the scene's blocks and its digit keys, and nowhere else but on a page's root.
func TestBarChips(t *testing.T) {
	tabs := []Block{Chip("view_shopping", "Shopping", "mdi:cart"), Chip("view_plan", "Plan", ""),
		{Type: BlockChip, ID: "view_cooking", Label: "Cooking", Selected: true}}
	page := Column(Text("Step 2 of 5"), Button("next", "Next", ""))
	page.Bar = tabs
	if err := ValidScene(OnPage, page, nil); err != nil {
		t.Fatalf("a page's column with bar chips: %v", err)
	}
	list := List(Section{Items: []Block{Text("Milk")}})
	list.Bar = tabs[:1]
	if err := ValidScene(OnPage, list, nil); err != nil {
		t.Fatalf("a page's list with bar chips: %v", err)
	}

	with := func(b Block, bar ...Block) Block { b.Bar = bar; return b }
	refuses(t, "bar chips on a card", OnCard, with(Column(Text("Tonight")), tabs[0]), CodeBadRequest)
	refuses(t, "bar chips below the root", OnPage, Column(with(Column(Text("x")), tabs[0])), CodeBadRequest)
	refuses(t, "bar chips on a row", OnPage, with(Row(Text("x")), tabs[0]), CodeBadRequest)
	refuses(t, "a button in the bar", OnPage, with(Column(), Button("go", "Go", "")), CodeBadRequest)
	refuses(t, "words in the bar", OnPage, with(Column(), Text("Meals")), CodeBadRequest)
	refuses(t, "a bar chip without an id", OnPage, with(Column(), Block{Type: BlockChip, Label: "Plan"}), CodeBadRequest)
	refuses(t, "a bar chip with neither label nor icon", OnPage, with(Column(), Block{Type: BlockChip, ID: "x"}), CodeBadRequest)
	refuses(t, "a bar chip with a weight", OnPage, with(Column(), Block{Type: BlockChip, ID: "x", Label: "x", Weight: 1}), CodeBadRequest)
	refuses(t, "a bar chip's id given again on the page", OnPage, with(Column(Button("view_plan", "Plan", "")), tabs[1]), CodeBadRequest)
	refuses(t, "a bar chip with a hidden character", OnPage, with(Column(), Chip("x", "Pl\u202ean", "")), CodeBadRequest)
	refuses(t, "a bar chip's label past 40", OnPage, with(Column(), Chip("x", strings.Repeat("a", MaxBlockLabel+1), "")), CodeTooLarge)
	five := []Block{Chip("a", "A", ""), Chip("b", "B", ""), Chip("c", "C", ""), Chip("d", "D", ""), Chip("e", "E", "")}
	refuses(t, "five bar chips", OnPage, with(Column(), five...), CodeTooLarge)
	if err := ValidScene(OnPage, with(Column(), five[:MaxBarChips]...), nil); err != nil {
		t.Errorf("%d bar chips: %v", MaxBarChips, err)
	}

	// Digits in the bar count toward the PIN pad's ten, as anywhere in the scene.
	var keys []Block
	for i := range 6 {
		keys = append(keys, Button(fmt.Sprintf("k%d", i), fmt.Sprint(i), ""))
	}
	refuses(t, "four digit chips in the bar and six digit buttons", OnPage,
		with(Column(keys...), Chip("d6", "6", ""), Chip("d7", "7", ""), Chip("d8", "8", ""), Chip("d9", "9", "")), CodeBadRequest)

	// The bar falls back to a row at the top of the page, so it is a row of a keypad too: three digit
	// chips in it and two rows of three digit keys under them are nine digits laid out as a PIN pad,
	// short of the ten. In a list, the bar is over each of its sections.
	pad := func(b Block) Block { return with(b, Chip("d7", "7", ""), Chip("d8", "8", ""), Chip("d9", "9", "")) }
	refuses(t, "three digit chips in the bar over two rows of three digits", OnPage,
		pad(Column(Row(keys[0:3]...), Row(keys[3:6]...))), CodeBadRequest)
	refuses(t, "three digit chips in a list's bar over two rows of three digits", OnPage,
		pad(List(Section{Items: []Block{Text("Milk")}}, Section{Items: []Block{Row(keys[0:3]...), Row(keys[3:6]...)}})), CodeBadRequest)
	if err := ValidScene(OnPage, pad(Column(Row(keys[0:3]...))), nil); err != nil {
		t.Errorf("three digit chips in the bar over one row of three digits: %v", err)
	}
	if err := ValidScene(OnPage, with(Column(Row(keys[0:3]...), Row(keys[3:6]...)), tabs...), nil); err != nil {
		t.Errorf("view chips in the bar over two rows of three digits: %v", err)
	}

	// Every block counts toward the page's 500, the bar's chips with the rest.
	var many []Block
	for i := range MaxBlocks - 1 {
		many = append(many, Block{Type: BlockSpacer, ID: fmt.Sprintf("s%d", i)})
	}
	refuses(t, "a page of 500 blocks and a bar chip", OnPage, with(Column(many...), tabs[0]), CodeTooLarge)

	// Tapped and patched as any chip: picking another view is a patch of the bar's chips.
	if !page.TapTarget("view_plan") || !page.TapTarget("view_cooking") {
		t.Error("a bar chip is not a tap target")
	}
	out, ok, err := page.Patched("view_plan", Block{Type: BlockChip, Label: "Plan", Selected: true})
	if err != nil || !ok {
		t.Fatalf("a patch of a bar chip: %v %v", ok, err)
	}
	if b, _ := out.Find("view_plan"); !b.Selected || b.ID != "view_plan" {
		t.Errorf("the patched bar chip is %+v", b)
	}
	if page.Bar[1].Selected {
		t.Error("the patch changed the scene it was made from")
	}
	// The server checks the patched scene whole: a bar chip patched into a button is refused.
	if bad, _, _ := page.Patched("view_plan", Button("view_plan", "Plan", "")); ValidScene(OnPage, bad, nil) == nil {
		t.Error("a bar chip patched into a button was taken")
	}
	c := page.Clone()
	c.Bar[0].Label = "changed"
	if page.Bar[0].Label != "Shopping" {
		t.Error("a clone shares its bar chips")
	}
}
