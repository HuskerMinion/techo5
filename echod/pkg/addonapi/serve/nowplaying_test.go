package serve

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// nowplaying.set reaches the device checked, a transport command is asked and answered, and the track goes
// with the add-on's last connection.
func TestNowPlaying(t *testing.T) {
	r := newRig(t, func(string) Grant {
		return Grant{ID: "meals", UID: 30000, Caps: []string{addonapi.CapAudioPlay, addonapi.CapNowPlaying}}
	})
	// The rig's peer is this test's own user, not the grant's.
	r.setPeer(func(net.Conn) (uint32, error) { return 30000, nil })
	c := r.dial()

	for _, bad := range []addonapi.NowPlaying{
		{Art: "http://lms/cover.jpg"},
		{Art: "https://x/a.jpg", ArtData: []byte{1}},
		{Position: -1},
	} {
		if err := c.SetNowPlaying(ctx(t), bad); code(err) != addonapi.CodeBadRequest {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	// A cover longer than an ordinary message goes through.
	if err := c.SetNowPlaying(ctx(t), addonapi.NowPlaying{Title: "Song", ArtData: make([]byte, addonapi.MaxMessage)}); err != nil {
		t.Fatal(err)
	}

	answer := make(chan bool, 1)
	go func() { answer <- r.s.Transport("meals", addonapi.TransportPause) }()
	select {
	case e := <-c.Events():
		var te addonapi.TransportEvent
		if err := json.Unmarshal(e.Data, &te); err != nil || e.Event != addonapi.EventTransport || te.Command != addonapi.TransportPause {
			t.Fatalf("%s %s: %v", e.Event, e.Data, err)
		}
		if err := c.ReplyTransport(ctx(t), te.Call, true); err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no transport event")
	}
	if !<-answer {
		t.Fatal("ok was not heard")
	}

	was := transportWithin
	transportWithin = 20 * time.Millisecond
	defer func() { transportWithin = was }()
	if r.s.Transport("meals", addonapi.TransportPause) {
		t.Fatal("no answer counted as ok")
	}

	c.Close()
	eventually(t, "the track to be dropped", func() bool {
		r.d.mu.Lock()
		defer r.d.mu.Unlock()
		n := r.d.nowPlaying
		return len(n) == 2 && n[1].Empty()
	})
}

// The drop of a connection that closed, run late, leaves the track the add-on has set since on a new one.
func TestNowPlayingLateDrop(t *testing.T) {
	r := newRig(t, func(string) Grant {
		return Grant{ID: "meals", UID: 30000, Caps: []string{addonapi.CapAudioPlay, addonapi.CapNowPlaying}}
	})
	r.setPeer(func(net.Conn) (uint32, error) { return 30000, nil })
	c := r.dial()
	last := func() addonapi.NowPlaying {
		r.d.mu.Lock()
		defer r.d.mu.Unlock()
		return r.d.nowPlaying[len(r.d.nowPlaying)-1]
	}
	if err := c.SetNowPlaying(ctx(t), addonapi.NowPlaying{Title: "Song"}); err != nil {
		t.Fatal(err)
	}
	r.s.mu.Lock()
	a := r.s.addons["meals"]
	r.s.mu.Unlock()
	r.s.nowPlayingDrop(a)
	if n := last(); n.Title != "Song" {
		t.Fatalf("a late drop left %+v, want the track set on the open connection", n)
	}
	c.Close()
	eventually(t, "the track to be dropped", func() bool { return last().Empty() })
}

// nowplaying.set is rate-limited per add-on, and going past the limit is a strike.
func TestNowPlayingSetRateLimit(t *testing.T) {
	r := newRig(t, func(string) Grant {
		return Grant{ID: "meals", UID: 30000, Caps: []string{addonapi.CapAudioPlay, addonapi.CapNowPlaying}}
	})
	r.setPeer(func(net.Conn) (uint32, error) { return 30000, nil })
	r.freeze()
	c := r.dial()
	for i := range addonapi.NowPlayingSetBurst {
		if err := c.SetNowPlaying(ctx(t), addonapi.NowPlaying{Title: fmt.Sprint("Song ", i)}); err != nil {
			t.Fatalf("nowplaying.set #%d within the burst: %v", i+1, err)
		}
	}
	if err := c.SetNowPlaying(ctx(t), addonapi.NowPlaying{Title: "one more"}); code(err) != addonapi.CodeRateLimited {
		t.Fatalf("nowplaying.set past the burst: err=%v, want CodeRateLimited", err)
	}
	r.s.mu.Lock()
	strikes := len(r.s.addons["meals"].strikes)
	r.s.mu.Unlock()
	if strikes != 1 {
		t.Errorf("%d strikes, want 1", strikes)
	}
	r.d.mu.Lock()
	got := len(r.d.nowPlaying)
	r.d.mu.Unlock()
	if got != addonapi.NowPlayingSetBurst {
		t.Errorf("%d sets reached the device, want %d", got, addonapi.NowPlayingSetBurst)
	}
	r.advance(time.Second)
	if err := c.SetNowPlaying(ctx(t), addonapi.NowPlaying{Title: "a second on"}); err != nil {
		t.Errorf("nowplaying.set a second on: %v", err)
	}
}

// Everything an add-on can put into nowplaying.set and transport.reply, as raw JSON: what is refused and
// with which code, and what reaches the device of what is taken.
func TestNowPlayingBoundaries(t *testing.T) {
	was := transportWithin
	defer func() { transportWithin = was }()

	// open is a connection of an add-on with these capabilities that has said hello. ask sends one request,
	// padded with spaces to size bytes when size is given, and says its answer's code, "" for ok; event is
	// the call of the next event, which is of this kind.
	type frame struct {
		Event string          `json:"event"`
		Data  json.RawMessage `json:"data"`
		Error *addonapi.Error `json:"error"`
	}
	type link struct {
		r     *rig
		ask   func(op, args string, size int) string
		event func(kind string) uint64
	}
	open := func(caps []string) link {
		r := newRig(t, func(dir string) Grant {
			g := everything(dir)
			if caps != nil {
				g.Caps = caps
			}
			return g
		})
		r.freeze()
		w := r.raw()
		next := func() frame {
			t.Helper()
			var f frame
			if got := w.read(); json.Unmarshal([]byte(got), &f) != nil {
				t.Fatalf("no answer: %q", got)
			}
			return f
		}
		id := 0
		ask := func(op, args string, size int) string {
			t.Helper()
			// A minute on: each request has its token, and no refusal adds up to a ban.
			r.advance(time.Minute)
			id++
			msg := fmt.Sprintf(`{"id":%d,"op":%q`, id, op)
			if args != "" {
				msg += `,"args":` + args
			}
			if size > len(msg)+1 {
				msg += strings.Repeat(" ", size-len(msg)-1)
			}
			msg += "}"
			// By hand: WriteFrame would not send one past the longest message.
			b := binary.BigEndian.AppendUint32(nil, uint32(len(msg)))
			if _, err := w.nc.Write(append(b, msg...)); err != nil {
				t.Fatal(err)
			}
			f := next()
			for f.Event != "" {
				f = next()
			}
			if f.Error != nil {
				return f.Error.Code
			}
			return ""
		}
		event := func(kind string) uint64 {
			t.Helper()
			f := next()
			var d struct {
				Call uint64 `json:"call"`
			}
			if f.Event != kind || json.Unmarshal(f.Data, &d) != nil {
				t.Fatalf("want a %s event, have %+v", kind, f)
			}
			return d.Call
		}
		if c := ask(addonapi.OpHello, `{"api":1}`, 0); c != "" {
			t.Fatal(c)
		}
		eventually(t, "the connection to be filed", func() bool { return r.s.Connected("meals") == 1 })
		return link{r, ask, event}
	}
	all := open(nil)
	r := all.r

	// A transport or a command asked of the add-on, for the transport.reply cases.
	var call uint64
	var heard chan bool
	press := func() {
		t.Helper()
		heard = make(chan bool, 1)
		go func(c chan bool) { c <- r.s.Transport("meals", addonapi.TransportPause) }(heard)
		call = all.event(addonapi.EventTransport)
	}
	var said chan string
	reply := func(format string) func() string {
		return func() string { return fmt.Sprintf(format, call) }
	}

	const (
		set     = addonapi.OpNowPlayingSet
		answer  = addonapi.OpTransportReply
		refused = addonapi.CodeBadRequest
		large   = addonapi.CodeTooLarge
		denied  = addonapi.CodeDenied
	)
	type np = addonapi.NowPlaying
	e256 := strings.Repeat("é", addonapi.MaxNowPlayingText) // 512 bytes: the limit counts characters
	url := func(n int) string { return "https://" + strings.Repeat("a", n-len("https://")) }
	b64 := func(n int) string { return base64.StdEncoding.EncodeToString(make([]byte, n)) }

	for _, c := range []struct {
		name string
		op   string // nowplaying.set when empty
		args string
		make func() string // the arguments, where they depend on what was asked
		size int           // the message's length, when it matters
		caps []string      // an add-on with only these, on a connection of its own
		want string        // the code, "" for taken
		is   *np           // what reached the device, for a set that was taken
		then func()
	}{
		// Missing, null and of the wrong type.
		{name: "no arguments", is: &np{}},
		{name: "every field missing", args: `{}`, is: &np{}},
		{name: "null arguments", args: `null`, is: &np{}},
		{name: "every field null", args: `{"source":null,"title":null,"artist":null,"album":null,"playing":null,"position":null,"duration":null,"art":null,"art_data":null}`, is: &np{}},
		{name: "arguments in a list", args: `[]`, want: refused},
		{name: "playing a string", args: `{"playing":"true"}`, want: refused},
		{name: "playing a number", args: `{"playing":1}`, want: refused},
		{name: "title a number", args: `{"title":5}`, want: refused},
		{name: "source a list", args: `{"source":["a"]}`, want: refused},
		{name: "position a string", args: `{"position":"12"}`, want: refused},
		{name: "duration a boolean", args: `{"duration":true}`, want: refused},
		{name: "art an object", args: `{"art":{}}`, want: refused},
		{name: "art_data a number", args: `{"art_data":5}`, want: refused},
		{name: "an unknown field", args: `{"title":"a","cover":"x"}`, want: refused},
		{name: "a field in capitals", args: `{"Title":"a"}`, want: refused},
		{name: "a field twice", args: `{"title":"a","title":"b"}`, want: refused},

		// The names: counted in characters, cleaned of what is not seen.
		{name: "names of 256 characters", args: fmt.Sprintf(`{"source":%q,"title":%[1]q,"artist":%[1]q,"album":%[1]q}`, e256),
			is: &np{Source: e256, Title: e256, Artist: e256, Album: e256}},
		{name: "source of 257", args: fmt.Sprintf(`{"source":%q}`, e256+"é"), want: large},
		{name: "title of 257", args: fmt.Sprintf(`{"title":%q}`, e256+"é"), want: large},
		{name: "artist of 257", args: fmt.Sprintf(`{"artist":%q}`, e256+"é"), want: large},
		{name: "album of 257", args: fmt.Sprintf(`{"album":%q}`, e256+"é"), want: large},
		{name: "257 with one not seen", args: `{"title":"` + e256 + `\u200b"}`, is: &np{Title: e256}},
		{name: "not UTF-8", args: "{\"title\":\"a\xffb\"}", is: &np{Title: "a\ufffdb"}},
		{name: "control characters", args: `{"source":"S\u001b[2J","title":"a\nb","artist":"c\u0000d","album":"e\u202ef\u007f"}`,
			is: &np{Source: "S[2J", Title: "ab", Artist: "cd", Album: "ef"}},
		{name: "nothing seen", args: `{"title":"\u200b\r\n"}`, is: &np{}},
		{name: "a line break as it is", args: "{\"title\":\"a\nb\"}", want: refused},

		// The cover.
		{name: "art over http", args: `{"art":"http://lms/cover.jpg"}`, want: refused},
		{name: "art in capitals", args: `{"art":"HTTPS://x/a.jpg"}`, want: refused},
		{name: "art of 2048 bytes", args: fmt.Sprintf(`{"art":%q}`, url(2048)), is: &np{Art: url(2048)}},
		{name: "art of 2049 bytes", args: fmt.Sprintf(`{"art":%q}`, url(2049)), want: refused},
		{name: "art empty", args: `{"art":""}`, is: &np{}},
		{name: "art and art_data", args: `{"art":"https://x/a.jpg","art_data":"aGVsbG8="}`, want: refused},
		// No address at all, which is the fetch's to fail on.
		{name: "art that is no address", args: `{"art":"https://"}`, want: refused},
		{name: "art with a space and a line break", args: `{"art":"https://no address\n"}`, want: refused},
		{name: "art with a login in it", args: `{"art":"https://user:pass@x/a.jpg"}`, want: refused},
		{name: "art_data of 256 KB", args: `{"art_data":"` + b64(addonapi.MaxImage) + `"}`, is: &np{ArtData: make([]byte, addonapi.MaxImage)}},
		{name: "art_data a byte over", args: `{"art_data":"` + b64(addonapi.MaxImage+1) + `"}`, want: large},
		{name: "art_data not base64", args: `{"art_data":"!!!"}`, want: refused},
		// Whether it is a picture is the host's to find.
		{name: "art_data no picture", args: `{"art_data":"aGVsbG8="}`, is: &np{ArtData: []byte("hello")}},

		// The times.
		{name: "position negative", args: `{"position":-1}`, want: refused},
		{name: "duration negative", args: `{"duration":-0.5}`, want: refused},
		{name: "both zero", args: `{"title":"a","position":0,"duration":0}`, is: &np{Title: "a"}},
		{name: "position past duration", args: `{"position":10,"duration":5}`, is: &np{Position: 10, Duration: 5}},
		{name: "the longest time", args: `{"position":1e7,"duration":1e7}`, is: &np{Position: 1e7, Duration: 1e7}},
		{name: "a second longer", args: `{"duration":10000001}`, want: refused},
		{name: "position 1e300", args: `{"position":1e300}`, want: refused},
		{name: "duration past a float", args: `{"duration":1e999}`, want: refused},
		{name: "NaN, which JSON has not", args: `{"position":NaN}`, want: refused},

		// The message's length.
		{name: "a set a byte past an ordinary message", args: `{"title":"a"}`, size: addonapi.MaxMessage + 1, is: &np{Title: "a"}},
		{name: "a set of the longest message", args: `{"art_data":"` + b64(addonapi.MaxImage) + `"}`, size: addonapi.MaxImageMessage,
			is: &np{ArtData: make([]byte, addonapi.MaxImage)}},
		{name: "a set a byte past the longest", args: `{"art_data":"` + b64(addonapi.MaxImage) + `"}`, size: addonapi.MaxImageMessage + 1, want: large},
		{name: "a reply a byte past an ordinary message", op: answer, args: `{"call":1,"ok":true}`, size: addonapi.MaxMessage + 1, want: large},

		// The capabilities. nowplaying without audio.play is not a grant an add-on can have (its manifest is
		// refused); the op itself asks only for nowplaying.
		{name: "a set without nowplaying", caps: []string{addonapi.CapAudioPlay}, args: `{"title":"a"}`, want: denied},
		{name: "a reply without nowplaying", caps: []string{addonapi.CapAudioPlay}, op: answer, args: `{"call":1,"ok":true}`, want: denied},
		{name: "a set without audio.play", caps: []string{addonapi.CapNowPlaying}, args: `{"title":"a"}`, is: &np{Title: "a"}},
		{name: "a reply without audio.play", caps: []string{addonapi.CapNowPlaying}, op: answer, args: `{"call":1,"ok":true}`, want: refused},

		// transport.reply.
		{name: "a call never asked", op: answer, args: `{"call":999,"ok":true}`, want: refused},
		{name: "no call", op: answer, args: `{"ok":true}`, want: refused},
		{name: "ok a string", op: answer, make: func() string { press(); return reply(`{"call":%d,"ok":"true"}`)() }, want: refused},
		{name: "call a string", op: answer, make: reply(`{"call":"%d","ok":true}`), want: refused},
		{name: "call negative", op: answer, args: `{"call":-1,"ok":true}`, want: refused},
		{name: "an unknown field in a reply", op: answer, make: reply(`{"call":%d,"ok":true,"text":"x"}`), want: refused},
		// None of those answered it: this does, and a missing ok is false.
		{name: "ok missing", op: answer, make: reply(`{"call":%d}`), then: func() {
			if <-heard {
				t.Error("a reply without ok counted as ok")
			}
		}},
		{name: "a second reply", op: answer, make: reply(`{"call":%d,"ok":true}`), want: refused},
		{name: "ok null", op: answer, make: func() string { press(); return reply(`{"call":%d,"ok":null}`)() }, then: func() {
			if <-heard {
				t.Error("ok null counted as ok")
			}
		}},
		{name: "ok true", op: answer, make: func() string { press(); return reply(`{"call":%d,"ok":true}`)() }, then: func() {
			if !<-heard {
				t.Error("ok was not heard")
			}
		}},
		{name: "a reply after its time ran out", op: answer, make: func() string {
			transportWithin = 20 * time.Millisecond
			press()
			if <-heard {
				t.Error("no answer counted as ok")
			}
			transportWithin = was
			return reply(`{"call":%d,"ok":true}`)()
		}, want: refused},
		{name: "a reply to a command's call", op: answer, make: func() string {
			said = make(chan string, 1)
			go func() {
				text, err := r.s.Command(ctx(t), "meals", "next", nil, "action", true)
				said <- fmt.Sprint(text, " ", err)
			}()
			call = all.event(addonapi.EventCommand)
			return reply(`{"call":%d,"ok":true}`)()
		}, want: refused},
		// The command still waits, for its own reply.
		{name: "the command's own reply", op: addonapi.OpCommandReply, make: reply(`{"call":%d,"ok":true,"text":"done"}`), then: func() {
			if got := <-said; got != "done <nil>" {
				t.Errorf("the command heard %q", got)
			}
		}},
		{name: "a command's reply to a transport", op: addonapi.OpCommandReply, make: func() string { press(); return reply(`{"call":%d,"ok":true}`)() }, want: refused},
		{name: "the transport's own reply", op: answer, make: reply(`{"call":%d,"ok":true}`), then: func() {
			if !<-heard {
				t.Error("ok was not heard")
			}
		}},
	} {
		l := all
		if c.caps != nil {
			l = open(c.caps)
		}
		op, args := c.op, c.args
		if op == "" {
			op = set
		}
		if c.make != nil {
			args = c.make()
		}
		sets := func() []np {
			l.r.d.mu.Lock()
			defer l.r.d.mu.Unlock()
			return l.r.d.nowPlaying
		}
		before := len(sets())
		if got := l.ask(op, args, c.size); got != c.want {
			t.Errorf("%s: answered %q, want %q", c.name, got, c.want)
		}
		after := sets()
		switch {
		case c.is == nil && len(after) != before:
			t.Errorf("%s: reached the device: %+v", c.name, after[len(after)-1])
		case c.is != nil && (len(after) != before+1 || !reflect.DeepEqual(after[len(after)-1], *c.is)):
			got := np{Title: "nothing"}
			if len(after) > before {
				got = after[len(after)-1]
				got.ArtData = got.ArtData[:min(len(got.ArtData), 8)]
			}
			t.Errorf("%s: the device has %+v", c.name, got)
		}
		if c.then != nil {
			c.then()
		}
	}
}
