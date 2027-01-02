package tessera

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

// The logged form of a message says how it is written and nothing of what it says.
func TestShapeOfSaysNoWords(t *testing.T) {
	const x = `{"cal":{"ev":[["Dentist for Anna",1798885107,1798888707,0,"Main Street 5"],["Ünï",-3.5,null,true,"2027-01-02T10:00:00+01:00"]],"Anna":1,"more":12,"allDay":true,"d":"2027-01-02","c":"#4285f4","p":"555-1234"}}`
	var v any
	if err := json.Unmarshal([]byte(x), &v); err != nil {
		t.Fatal(err)
	}
	const want = `{cal:{key4:int1 allDay:bool c:text7 d:0000-00-00 ev:2[5[text16 int10 int1 text13] 5[text5 -float1 null bool 0000-00-00T00:00:00+00:00]] more:int2 p:000-0000}}`
	if got := shapeOf(v, 0); got != want {
		t.Errorf("form\n %s\nwant\n %s", got, want)
	}
	deep := strings.Repeat("[", 5000) + strings.Repeat("]", 5000)
	_ = json.Unmarshal([]byte(deep), &v)
	if got := shapeOf(v, 0); len(got) > 100 {
		t.Errorf("a deep message's form is %d long", len(got))
	}
}

func TestShapesAreLoggedAFewTimes(t *testing.T) {
	var out bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	defer slog.SetDefault(old)
	var l shapeLog
	for i := range 20 {
		l.add(json.RawMessage(fmt.Sprintf(`{"cal":[%s]}`, strings.TrimSuffix(strings.Repeat(`"secret",`, i), ","))))
		l.add(json.RawMessage(`{"cal":[]}`))
	}
	l.add(json.RawMessage(`{`))
	if n := strings.Count(out.String(), "\n"); n != shapeForms {
		t.Errorf("%d lines, want %d", n, shapeForms)
	}
	if strings.Contains(out.String(), "secret") {
		t.Error("the log has a word of the message")
	}
}

// A field's name is logged when it is a calendar's ordinary words, and never when it can be the name of a
// person or of a calendar, however it is written.
func TestPlainKey(t *testing.T) {
	for _, k := range []string{"cal", "ev", "s", "allDay", "all_day", "startTime", "moreCount", "start_utc", "events"} {
		if !plainKey(k) {
			t.Errorf("%s is not logged", k)
		}
	}
	for _, k := range []string{"", "_", "__", "anna", "Anna", "jo", "annaWork", "work", "family", "calendarAnna", "anna_calendar",
		"calendar.anna", "calendar.events", "Title", "ünï", "dentist", "allday2", strings.Repeat("day_", 9)} {
		if plainKey(k) {
			t.Errorf("%q is logged", k)
		}
	}
	// Calendars keyed by their names or their entities, in an object or in every item of a list.
	const x = `{"cal":{"anna":[{"title":"x","start":1}],"calendar.mom":[],"days":[{"anna":1,"end":2},{"anna":1,"end":2}]}}`
	var v any
	if err := json.Unmarshal([]byte(x), &v); err != nil {
		t.Fatal(err)
	}
	if got := shapeOf(v, 0); strings.Contains(got, "anna") || strings.Contains(got, "mom") || !strings.Contains(got, "title:text1") {
		t.Errorf("form %s", got)
	}
}

// A calendar's extras are logged from the layout they came with, and from a later state; another tile's
// are not, nor a layout that is not in force.
func TestCalendarExtrasAreLogged(t *testing.T) {
	var out bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	defer slog.SetDefault(old)
	calendarShapes = shapeLog{}
	defer func() { calendarShapes = shapeLog{} }()
	lines := func() int { return strings.Count(out.String(), "calendar tile's extras") }

	r := NewReceiver(Capabilities{MaxTiles: 9, MaxPages: 9}, nil)
	if a := r.Receive(`{"v":2,"op":"hello","request":"q"}`); !strings.HasPrefix(a.Status, sessionPrefix) {
		t.Fatalf("hello: %+v", a)
	}
	seq := 0
	send := func(body string) {
		t.Helper()
		seq++
		if a := r.Receive(fmt.Sprintf(`{"v":2,"session":%q,"seq":%d,"rev":"abc",%s}`, r.session, seq, body)); a.Status != StatusLoading && a.Status != StatusSynced {
			t.Fatalf("%s: %+v", body, a)
		}
	}
	send(`"op":"begin","pages":1,"tiles":3,"home":0`)
	send(`"op":"page","p":0,"id":"a","title":"Home"`)
	send(`"op":"tile","i":0,"slot":0,"entity":"calendar.family","name":"Family","state":"on","x":{"cal":{"ev":[]}}`)
	send(`"op":"tile","i":1,"slot":1,"entity":"weather.home","name":"Home","state":"sunny","x":{"days":[]}`)
	send(`"op":"tile","i":2,"slot":2,"entity":"calendar.work","name":"Work","state":"off"`)
	if n := lines(); n != 0 {
		t.Fatalf("%d lines before the layout is in force", n)
	}
	send(`"op":"commit"`)
	if n := lines(); n != 1 {
		t.Fatalf("%d lines for the layout, want 1:\n%s", n, out.String())
	}
	send(`"op":"state","i":2,"state":"on","x":{"cal":{"more":3}}`)
	send(`"op":"state","i":1,"state":"rainy","x":{"days":[1]}`)
	if n := lines(); n != 2 {
		t.Errorf("%d lines after a state, want 2:\n%s", n, out.String())
	}
}

// A calendar's tile says Free, Busy or All day, never On or Off.
func TestCalendarWords(t *testing.T) {
	for _, c := range []struct{ state, attrs, want string }{
		{"on", `{}`, "Busy"}, {"off", `{}`, "Free"}, {"on", `{"all_day":true}`, "All day"}, {"off", `{"all_day":true}`, "Free"},
		{"unavailable", `{}`, "Unavailable"}, {"on", `{"all_day":"odd"}`, "Busy"},
	} {
		if got := words("", "calendar", c.state, attrs(json.RawMessage(c.attrs))); got != c.want {
			t.Errorf("%s %s says %q, want %q", c.state, c.attrs, got, c.want)
		}
	}
}
