// Package remind is what a reminder does when it comes due: a chime, the label said aloud once, and
// the label left on the screen until somebody deals with it — here, and on whichever other devices
// it was set to go off on.
//
// A reminder is not a ring. It is said once rather than repeated, so it holds nothing open and has
// nothing to snooze; what it keeps is the card, and stopping it anywhere stops it everywhere it went,
// because whoever heard it has dealt with it.
//
// **Saying it.** A device cannot turn words into speech itself. It asks Home Assistant to announce
// the label on this device, in the voice the house's assistant already uses. Without Home Assistant,
// or with the device not allowed to ask, the chime and the screen are all there is.
package remind

import (
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/activity"
	"github.com/HuskerMinion/techo5/echod/internal/feature/announce"
	"github.com/HuskerMinion/techo5/echod/internal/feature/ring"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// tone is what a reminder arrives with: three notes rising, apart from the alarm's and an
// announcement's two.
var tone = []speaker.Note{{Freq: 523, Ms: 110}, {Freq: 659, Ms: 110}, {Freq: 784, Ms: 200}}

// Reminder is one on the screen: what it says, where it came from, and when it went off.
type Reminder struct {
	ID    string
	Label string
	From  string // the device it was set on; this device's own name for one of its own
	At    time.Time
}

// dest is where else a reminder goes: every device, some by name, or (the zero value) nowhere.
type dest struct {
	all   bool
	names []string
}

func (d dest) any() bool { return d.all || len(d.names) > 0 }

// to is the list SendTo takes, which reads nil as every device.
func (d dest) to() []string {
	if d.all {
		return nil
	}
	return d.names
}

type Feature struct {
	mu      sync.Mutex
	showing *Reminder
	// sentTo is where else a reminder of this device's own went, so stopping it here stops it there.
	sentTo dest

	// Changed fires when a reminder comes up or goes away.
	Changed hook.Hook[struct{}]

	// keep is whether a reminder stays up once said (keeps, for this build).
	keep bool

	// chime, say and send are the sound, the speech and the other devices; replaced in tests.
	chime func()
	say   func(label string)
	send  func(names []string, m announce.Message)
}

// playTone is one round of the reminder's chime at the ring's own volume, which is what somebody set
// for being fetched by something that goes off at a time.
func playTone() { ring.Sample(tone) }

var (
	once   sync.Once
	shared *Feature
)

func Get() *Feature {
	once.Do(func() {
		shared = &Feature{keep: keeps, chime: playTone, say: sayThroughHA, send: announce.Get().SendTo}
		a := announce.Get()
		a.Reminded.Listen(func(m announce.Message) {
			shared.show(Reminder{ID: m.ID, Label: m.Text, From: m.From, At: time.Now()}, dest{})
		})
		a.ReminderStopped.Listen(func(m announce.Message) { shared.dismiss(m.ID) })
	})
	return shared
}

func init() {
	// Built now rather than on first use: Get is what listens for reminders other devices send, and
	// on a Dot, which has no screen to ask for it, nothing else would call it until a reminder of its
	// own came due. One sent to it before then went nowhere, without a sound or a log line.
	Get()
	announce.SetSay(sayThroughHA)

	// The Stop alarm or timer button, and anything else that means "stop", takes a reminder down too.
	ring.Silences(func() bool { return Get().Stop() })
}

// Fire is one of this device's own reminders coming due: it goes off here and on the devices in
// ringOn (config.RingEverywhere for all of them).
func (f *Feature) Fire(label string, ringOn []string) {
	// A reminder is its words. One with none, however it came to be saved, still says something, in
	// the screen's language: it is shown and said here, and the devices it goes to show it as sent.
	if strings.TrimSpace(label) == "" {
		label = locale.Text(config.Get().Screen.Language, "reminder_untitled")
	}
	r := Reminder{ID: newID(), Label: label, From: config.Get().Device.Name, At: time.Now()}
	d := targets(ringOn, r.From)
	f.show(r, d)
	if d.any() {
		safe.Go("reminder", func() {
			f.send(d.to(), announce.Message{Kind: announce.KindReminder, ID: r.ID, Text: r.Label})
		})
	}
}

// show puts a reminder up, chimes, and has it said. One that arrives while another is showing takes
// its place: the newer one is what somebody needs to hear now.
func (f *Feature) show(r Reminder, sentTo dest) {
	slog.Info("reminder", "id", r.ID, "label", activity.Said(r.Label), "from", r.From)
	if f.keep {
		f.mu.Lock()
		f.showing, f.sentTo = &r, sentTo
		f.mu.Unlock()
		f.Changed.Emit(struct{}{})
	}

	// Quiet hours do not hold it back: it was set for this time on purpose, as an alarm is.
	f.chime()
	safe.Go("reminder", func() { f.say(r.Label) })
}

// Showing is the reminder on the screen, if there is one.
func (f *Feature) Showing() (Reminder, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.showing == nil {
		return Reminder{}, false
	}
	return *f.showing, true
}

// Stop takes the reminder down here and on every device it went to, and reports whether there was
// one. For a reminder that came from another device, the others it went to are told as well: every
// device is told, since this one does not know which the sender picked, and a device not showing
// that reminder ignores it.
func (f *Feature) Stop() bool {
	f.mu.Lock()
	r, sentTo := f.showing, f.sentTo
	f.showing, f.sentTo = nil, dest{}
	f.mu.Unlock()
	if r == nil {
		return false
	}
	slog.Info("reminder stopped", "id", r.ID)
	f.Changed.Emit(struct{}{})

	if r.From != config.Get().Device.Name {
		sentTo = dest{all: true}
	}
	if !sentTo.any() {
		return true // it went nowhere else
	}
	stopped := announce.Message{Kind: announce.KindReminderStopped, ID: r.ID}
	safe.Go("reminder", func() { f.send(sentTo.to(), stopped) })
	return true
}

// dismiss takes a reminder down because it was stopped on another device. Nothing is sent on: that
// device has told everyone who needs telling.
func (f *Feature) dismiss(id string) {
	f.mu.Lock()
	match := f.showing != nil && f.showing.ID == id
	if match {
		f.showing, f.sentTo = nil, dest{}
	}
	f.mu.Unlock()
	if match {
		slog.Info("reminder stopped on another device", "id", id)
		f.Changed.Emit(struct{}{})
	}
}

// targets reads a reminder's RingOn: everywhere, or the devices named other than this one, self,
// which goes off anyway.
func targets(ringOn []string, self string) dest {
	var d dest
	for _, n := range ringOn {
		n = strings.TrimSpace(n)
		switch {
		case n == "", strings.EqualFold(n, self):
		case strings.EqualFold(n, config.RingEverywhere):
			return dest{all: true}
		default:
			d.names = append(d.names, n)
		}
	}
	return d
}

// newID is unique enough across a house: this device's name and the moment it went off.
func newID() string {
	return layout.EntitySlug(config.Get().Device.Name) + "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
}

// Say asks Home Assistant to say words on this device, for anything else that goes off with a label:
// an alarm saying what it is for.
func Say(words string) { sayThroughHA(words) }

// SayOr is Say for a caller that needs to know the words went nowhere: unheard is called, before it
// returns, when no Home Assistant was connected to take them (an add-on's speak, feature/addonapi).
func SayOr(words string, unheard func()) { sayVia(words, unheard) }

// sayThroughHA asks Home Assistant to say the label on this device. Its own chime is skipped, since
// the reminder has just played one. preannounce goes as a template: Home Assistant 2026.9 refuses the
// text "false" for it, and a template renders to a real false (#58).
func sayThroughHA(label string) { sayVia(label, nil) }

func sayVia(label string, unheard func()) {
	component.CallService.Emit(component.Call{
		Service:   "assist_satellite.announce",
		Data:      map[string]string{"entity_id": satellite(), "message": label},
		Templates: map[string]string{"preannounce": "{{ false }}"},
		Unheard:   unheard,
	})
}

// satellite is this device's assist satellite in Home Assistant. First the one whose device bears this
// device's name, which holds in any language (#294): Home Assistant names the entity in its own, so on a
// German one it is "Echo Assist-Satellit", and its id follows that wording. Then, for a Home Assistant
// that cannot render templates, the one named for the device in English, found the way the radio finds
// its media player, since an entity id does not follow a renamed device; and last the id it would have.
// A guess is logged, since Home Assistant takes an announcement to an entity it does not have in silence.
func satellite() string {
	name := config.Get().Device.Name
	if id, ok := found.get(name); ok {
		return id
	}
	if t, ok := satelliteTemplate(name); ok {
		// One satellite only: two devices of that name (an Echo and a voice satellite both called
		// "Kitchen") leave it to the lookups below, rather than to whichever Home Assistant lists first.
		if id, err := hass.Get().Render(t); err == nil && strings.HasPrefix(id, "assist_satellite.") && !strings.Contains(id, ",") {
			found.put(name, id)
			return id
		}
	}
	guess := "assist_satellite." + layout.EntitySlug(name) + "_assist_satellite"
	list, err := hass.Get().Entities("assist_satellite")
	if err != nil {
		slog.Warn("say: no assist satellite found for this device; guessing", "entity", guess, "err", err)
		return guess
	}
	if id, ok := matchSatellite(list, name, guess); ok {
		found.put(name, id)
		return id
	}
	slog.Warn("say: no assist satellite found for this device; guessing", "entity", guess)
	return guess
}

// matchSatellite picks this device's satellite out of the assist satellites Home Assistant lists, for a
// token that may not render templates (#294: Home Assistant allows the template API to admins only). The
// states carry no device, only a friendly name, which is the device's name and then the entity's own, in
// Home Assistant's language ("Echo Assist satellite", "Echo Assist-Satellit"). So the English name is
// taken first, then the only entity whose name starts with the device's name and a space. Two such
// entities (a device "Kitchen" and one called "Kitchen Echo") are told apart by the id it would have;
// failing that none is picked, rather than another device's.
func matchSatellite(list []hass.Entity, name, guess string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", false
	}
	var prefixed []string
	for _, e := range list {
		friendly := strings.TrimSpace(e.Name)
		if strings.EqualFold(friendly, name+" Assist satellite") {
			return e.ID, true
		}
		if len(friendly) > len(name) && strings.EqualFold(friendly[:len(name)], name) && friendly[len(name)] == ' ' {
			prefixed = append(prefixed, e.ID)
		}
	}
	if len(prefixed) == 1 {
		return prefixed[0], true
	}
	for _, id := range prefixed {
		if id == guess {
			return id, true
		}
	}
	return "", false
}

// found keeps the satellite last found, for foundFor: each lookup is a round trip to Home Assistant, up to
// two when the first finds nothing, and an alarm's words or a notification wait on it. A guess is not kept.
var found satelliteCache

const foundFor = 10 * time.Minute

type satelliteCache struct {
	mu       sync.Mutex
	name, id string
	at       time.Time
}

func (c *satelliteCache) get(name string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.id, c.id != "" && c.name == name && time.Since(c.at) < foundFor
}

func (c *satelliteCache) put(name, id string) {
	c.mu.Lock()
	c.name, c.id, c.at = name, id, time.Now()
	c.mu.Unlock()
}

// satelliteTemplate asks Home Assistant for the assist satellites on devices named name, comma-separated.
// Home Assistant's templates take no escapes in a string, so the name goes in single quotes, or double ones
// when it has an apostrophe ("Kids' Room"); a name with a backslash, or with both kinds of quote, is
// not asked for (false).
func satelliteTemplate(name string) (string, bool) {
	var lit string
	switch {
	case !strings.ContainsAny(name, `'\`):
		lit = "'" + name + "'"
	case !strings.ContainsAny(name, `"\`):
		lit = `"` + name + `"`
	default:
		return "", false
	}
	return "{{ states.assist_satellite | map(attribute='entity_id') | select('is_device_attr', 'name', " + lit +
		") | join(',') }}", true
}
