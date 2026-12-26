package speaker

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
)

// lineInLog records what the line in does to the mixer and its capture, in order.
type lineInLog struct {
	did     []string
	fails   string // the control whose write fails
	noInput bool   // the capture does not open
}

func (l *lineInLog) Find(name string) (alsa.Control, error) { return alsa.Control{}, nil }
func (l *lineInLog) SetBytes(string, []byte) error          { return nil }
func (l *lineInLog) SetEnum(name, item string) error        { return l.wrote(name + "=" + item) }
func (l *lineInLog) SetInt(name string, v uint32) error {
	return l.wrote(name + "=" + string(rune('0'+v)))
}

func (l *lineInLog) wrote(s string) error {
	l.did = append(l.did, s)
	if s == l.fails {
		return errors.New("refused")
	}
	return nil
}

func (l *lineInLog) Read(b []byte) (int, error) { return len(b), nil }
func (l *lineInLog) Close() error               { l.did = append(l.did, "closed"); return nil }

func (l *lineInLog) take() []string {
	did := l.did
	l.did = nil
	return did
}

var testLineIn = &lineInPath{
	mute:    []kctl{{name: "Mute", level: 1}},
	up:      []kctl{{name: "Power", level: 1}, {name: "Route", level: 1}},
	unmute:  []kctl{{name: "Mute", level: 0}},
	quiet:   []kctl{{name: "Mute", level: 1}, {name: "Power", level: 0}},
	unroute: []kctl{{name: "Route", level: 0}},
}

func lineInPlayer(t *testing.T) (*Player, *lineInLog) {
	l := &lineInLog{}
	mixer, open := heldKctlMixer, openLineInCapture
	t.Cleanup(func() { heldKctlMixer, openLineInCapture = mixer, open })
	heldKctlMixer = func(*Player) kctlMixer { return l }
	openLineInCapture = func(int) (lineInCapture, error) {
		if l.noInput {
			return nil, errors.New("no such device")
		}
		l.did = append(l.did, "opened")
		return l, nil
	}
	p := &Player{out: OutputSpeaker, pb: heldStream{}, pbFormat: formatFor(OutputSpeaker)}
	p.outNow.Store(OutputSpeaker)
	p.lineInMode.Store(true)
	return p, l
}

func did(t *testing.T, what string, l *lineInLog, want ...string) {
	t.Helper()
	if got := l.take(); !slices.Equal(got, want) {
		t.Errorf("%s: %v, want %v", what, got, want)
	}
}

// Up, the mute is let go last, once the input runs. Down, the mute is first.
func TestLineInOrder(t *testing.T) {
	p, l := lineInPlayer(t)
	in, err := p.openLineIn(testLineIn)
	if err != nil {
		t.Fatal(err)
	}
	did(t, "up", l, "Mute=1", "Power=1", "Route=1", "opened", "Mute=0")
	if _, err := p.openLineIn(testLineIn); !errors.Is(err, ErrLineInOver) {
		t.Errorf("a second input: %v", err)
	}
	if n, err := in.Read(make([]byte, 8)); n != 8 || err != nil {
		t.Errorf("read %d, %v", n, err)
	}
	_ = in.Close()
	did(t, "down", l, "Mute=1", "Power=0", "closed", "Route=0")
	if _, err := in.Read(make([]byte, 8)); !errors.Is(err, ErrLineInOver) {
		t.Errorf("a read once closed: %v", err)
	}
}

// Whatever fails on the way up, the socket is left muted, without power, and closed.
func TestLineInFailsQuiet(t *testing.T) {
	for _, tc := range []struct {
		fails   string
		noInput bool
	}{{fails: "Power=1"}, {noInput: true}, {fails: "Mute=0"}} {
		p, l := lineInPlayer(t)
		l.fails, l.noInput = tc.fails, tc.noInput
		if _, err := p.openLineIn(testLineIn); err == nil {
			t.Fatalf("%+v: opened", tc)
		}
		got := l.take()
		if !slices.Equal(got[len(got)-3:], []string{"Mute=1", "Power=0", "Route=0"}) {
			t.Errorf("%+v: left at %v", tc, got)
		}
		if slices.Contains(got, "opened") != slices.Contains(got, "closed") {
			t.Errorf("%+v: the capture is left open: %v", tc, got)
		}
	}
}

// The jack is an input only where it was chosen, and never while it plays.
func TestLineInOnlyWhereChosen(t *testing.T) {
	p, l := lineInPlayer(t)
	p.lineInMode.Store(false)
	if _, err := p.openLineIn(testLineIn); !errors.Is(err, ErrLineInOver) {
		t.Errorf("not chosen: %v", err)
	}
	p.lineInMode.Store(true)
	p.out = OutputHeadphone
	p.outNow.Store(OutputHeadphone)
	if _, err := p.openLineIn(testLineIn); !errors.Is(err, ErrLineInOver) {
		t.Errorf("the jack plays: %v", err)
	}
	if _, err := p.openLineIn(nil); err == nil {
		t.Error("a board with none opened one")
	}
	did(t, "nothing written", l)
	if got := (&Player{outputMode: OutputModeLineIn}).desiredOutput(OutputHeadphone); got != OutputSpeaker {
		t.Errorf("with the jack an input the output is %s", got)
	}
}

// The jack taken for headphones mutes the input and takes its power off before the output's path, and the
// input's reader finds out at its next read. Its close then leaves the jack's mute to the output.
func TestTheJackTakenFromLineIn(t *testing.T) {
	p, l := lineInPlayer(t)
	in, err := p.openLineIn(testLineIn)
	if err != nil {
		t.Fatal(err)
	}
	l.take()
	p.lineInMode.Store(false)
	p.setOutput(OutputHeadphone)
	if got := l.take(); len(got) < 2 || !slices.Equal(got[:2], []string{"Mute=1", "Power=0"}) {
		t.Errorf("the jack as an output began with %v", got)
	}
	if _, err := in.Read(make([]byte, 8)); !errors.Is(err, ErrLineInOver) {
		t.Errorf("read on: %v", err)
	}
	_ = in.Close()
	did(t, "the late close", l, "closed", "Route=0")
}

// The speaker's path written again leaves an open input up, its mute never taken: only the choice gone
// mutes it.
func TestTheSpeakersPathKeepsLineIn(t *testing.T) {
	p, l := lineInPlayer(t)
	in, err := p.openLineIn(testLineIn)
	if err != nil {
		t.Fatal(err)
	}
	l.take()
	p.route()
	muted := func(s string) bool { return strings.HasSuffix(s, "Mute=1") } // the board's own control too
	if got := l.take(); slices.ContainsFunc(got, muted) || !p.lineInUp.Load() {
		t.Errorf("a path written again muted the input: %v", got)
	}
	p.lineInMode.Store(false)
	p.route()
	if got := l.take(); len(got) < 2 || !slices.Equal(got[:2], []string{"Mute=1", "Power=0"}) || slices.Contains(got, "Mute=0") {
		t.Errorf("with the choice gone: %v", got)
	}
	_ = in.Close()
}

// heldStream is a playback stream that takes everything.
type heldStream struct{}

func (heldStream) Write(b []byte) (int, error) { return len(b), nil }
func (heldStream) Delay() (int, error)         { return 0, nil }
func (heldStream) Close() error                { return nil }

// Coming from the headphones, the input waits for the stream to be the speaker's again.
func TestLineInWaitsForTheSpeakersStream(t *testing.T) {
	for what, unsettle := range map[string]func(p *Player){
		"the jack's stream is still open": func(p *Player) { p.pbFormat.rate++ },
		"no stream is open":               func(p *Player) { p.pb = nil },
		"it is being opened again":        func(p *Player) { p.reforming.Store(true) },
	} {
		p, l := lineInPlayer(t)
		if !p.speakerSettled() {
			t.Fatal("the speaker's own stream does not count")
		}
		unsettle(p)
		if p.speakerSettled() {
			t.Errorf("%s: settled", what)
		}
		if _, err := p.openLineIn(testLineIn); !errors.Is(err, ErrLineInOver) {
			t.Errorf("%s: %v", what, err)
		}
		did(t, what, l)
	}
}

// Another choice made while the input settles is found before its mute is let go.
func TestLineInChosenAwayWhileItOpens(t *testing.T) {
	p, l := lineInPlayer(t)
	open := openLineInCapture
	openLineInCapture = func(d int) (lineInCapture, error) {
		p.lineInMode.Store(false)
		return open(d)
	}
	if _, err := p.openLineIn(testLineIn); !errors.Is(err, ErrLineInOver) {
		t.Errorf("opened: %v", err)
	}
	did(t, "chosen away", l, "Mute=1", "Power=1", "Route=1", "opened", "closed", "Mute=1", "Power=0", "Route=0")
}

// The player closing mutes the input and takes its power off while it still has the mixer.
func TestTheSpeakerClosingTakesLineInDown(t *testing.T) {
	p, l := lineInPlayer(t)
	in, err := p.openLineIn(testLineIn)
	if err != nil {
		t.Fatal(err)
	}
	l.take()
	_ = p.Close()
	if got := l.take(); !slices.Contains(got, "Power=0") || !slices.Contains(got, "Mute=1") {
		t.Errorf("closing wrote %v", got)
	}
	if _, err := in.Read(make([]byte, 8)); !errors.Is(err, ErrLineInOver) {
		t.Errorf("read on: %v", err)
	}
	_ = in.Close()
}
