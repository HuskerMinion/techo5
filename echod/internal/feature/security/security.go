// Package security is what the device lets in besides Home Assistant's own link: an SSH server, the
// camera and screen pages on the web port, talking out of the house's cameras (feature/talkback), and
// recording takes of a word from the setup page (feature/takes). Each is a switch in Home Assistant and
// a row on the settings sheet's Security tab, and each starts off.
//
// SSH keys only ever come from Home Assistant (the ssh_keys action), whose link is encrypted with
// the device key: the screen can open or close the server but cannot let anyone new in, and the
// image carries no key at all.
package security

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
)

func init() {
	component.Register(component.Device, Get(), component.Order(12))
}

// recheck is how often a server that should be running is looked for, so one that died comes back.
const recheck = time.Minute

// Feature is the switches and what they control.
type Feature struct {
	ssh, camera, screen, talk *esphome.Switch
	takes                     *esphome.Switch // recording takes of a word (feature/takes)
	baby                      *esphome.Switch // the baby monitor page (feature/babymon)
	lockSw                    *esphome.Switch // the settings lock (lock.go)
	wake                      chan struct{}
	loggedNoKeys              bool // settleSSH already logged that SSH is on with no authorized keys

	// Changed fires when a setting changes or the keys do; listeners must not block.
	Changed hook.Hook[struct{}]
}

// State is what the Security tab shows.
type State struct {
	SSHAvailable bool // this is a slot boot of the Linux image, with dropbear in it
	SSH          bool
	SSHRunning   bool
	SSHNoKeys    bool     // SSH is on, but there are no authorized keys yet, so nothing listens
	Keys         []string // one label per authorized key: its comment, or its type
	Camera       bool
	Screen       bool
	TalkBack     bool
	Takes        bool
	Baby         bool
	Encrypted    bool // Home Assistant's link has a real key
}

var shared = build()

func Get() *Feature { return shared }

func build() *Feature {
	f := &Feature{wake: make(chan struct{}, 1)}
	sw := func(id, name, icon string, set func(bool)) *esphome.Switch {
		s := &esphome.Switch{Base: esphome.Base{ObjectID: id, Name: name, Icon: icon, Category: esphome.CategoryConfig}}
		s.OnCommand = set
		return s
	}
	f.ssh = sw("ssh", "SSH", "mdi:ssh", f.SetSSH)
	f.camera = sw("camera_web_access", "Camera web access", "mdi:webcam", f.SetCamera)
	f.screen = sw("screen_web_access", "Screen web access", "mdi:monitor-screenshot", f.SetScreen)
	f.talk = sw("talk_back", "Talk through cameras", "mdi:account-voice", f.SetTalkBack)
	f.takes = sw("record_takes", "Record takes of a word", "mdi:microphone-message", f.SetTakes)
	f.baby = sw("baby_monitor", "Baby monitor", "mdi:baby-face-outline", f.SetBaby)
	f.buildLock()
	return f
}

func (f *Feature) Name() string { return "security" }

func (f *Feature) Entities() []esphome.Entity {
	var out []esphome.Entity
	if sshAvailable() {
		out = append(out, f.ssh)
	}
	if webPages && cameraPage {
		out = append(out, f.camera)
	}
	if webPages {
		// Talk through cameras stays on a device with no microphone (the Skylight Calendar 15): the same
		// switch lets it use the cameras' RTSP picture addresses; only the Talk button needs a microphone
		// (talkback.Available).
		out = append(out, f.screen, f.talk, f.lockSw)
	}
	// On a Dot too: its action button is the press that starts each recording.
	if layout.HasMicrophone() {
		out = append(out, f.takes, f.baby)
	}
	return out
}

func (f *Feature) Restore(c config.Config) {
	f.ssh.Set(c.Security.SSH)
	f.camera.Set(c.Security.Camera)
	f.screen.Set(c.Security.Screen)
	// A device that had Screen web access on before /screen.png asked for a key gets one now, so the
	// setup page has the new address to give.
	if webPages && c.Security.Screen && c.Security.ScreenKey == "" {
		if err := config.Set().Security().ScreenKey(NewBabyKey()); err != nil {
			slog.Error("screen web access: saving the page's key failed", "err", err)
		}
	}
	f.talk.Set(c.Security.TalkBack)
	f.takes.Set(c.Security.Takes)
	f.baby.Set(c.Security.Baby)
	f.lockSw.Set(webPages && c.Security.LockPIN != "")
}

// Run keeps the SSH server matching the switch.
func (f *Feature) Run(ctx context.Context) error {
	t := time.NewTicker(recheck)
	defer t.Stop()
	for {
		f.settleSSH()
		select {
		case <-ctx.Done():
			return nil
		case <-f.wake:
		case <-t.C:
		}
	}
}

func (f *Feature) settleSSH() {
	if !sshAvailable() {
		return
	}
	want := config.Get().Security.SSH
	running := sshRunning()
	switch {
	case want && !running:
		if len(readKeys()) == 0 {
			if !f.loggedNoKeys {
				slog.Info("ssh: on, but no authorized keys yet; send one with the ssh_keys action")
				f.loggedNoKeys = true
			}
			return // nobody could log in; opening the port would only be a port
		}
		f.loggedNoKeys = false
		if !encrypted() {
			slog.Warn("ssh: not starting while Home Assistant's link has no device key")
			return
		}
		if err := startSSH(); err != nil {
			slog.Error("ssh: start failed", "err", err)
			return
		}
		slog.Info("ssh: listening", "port", 22)
		f.Changed.Emit(struct{}{})
	case !want && running:
		f.loggedNoKeys = false
		if err := stopSSH(); err != nil {
			slog.Error("ssh: stop failed", "err", err)
			return
		}
		slog.Info("ssh: stopped; open sessions stay until they end")
		f.Changed.Emit(struct{}{})
	default:
		f.loggedNoKeys = false
	}
}

// SetSSH, SetCamera and SetScreen are the switches, from Home Assistant or the screen.
func (f *Feature) SetSSH(on bool) {
	// Without a device key the link is plain text, and anyone on the network who connected first
	// could turn root's SSH on (and send the key, below). Off is always allowed.
	if on && !encrypted() {
		slog.Warn("ssh: refused to switch on while Home Assistant's link has no device key")
		f.ssh.Set(false)
		f.Changed.Emit(struct{}{})
		return
	}
	f.set(f.ssh, on, config.Set().Security().SSH)
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

func (f *Feature) SetCamera(on bool) { f.set(f.camera, on, config.Set().Security().Camera) }

// SetScreen opens /screen.png, or shuts it. The key the page asks for is made the first time the switch
// goes on; the setup page can replace it.
func (f *Feature) SetScreen(on bool) {
	if on && config.Get().Security.ScreenKey == "" {
		if err := config.Set().Security().ScreenKey(NewBabyKey()); err != nil {
			slog.Error("screen web access: saving the page's key failed; staying off", "err", err)
			f.screen.Set(false)
			return
		}
	}
	f.set(f.screen, on, config.Set().Security().Screen)
}

// ScreenPage reports whether this device has /screen.png and its switch: every one with a screen.
func ScreenPage() bool { return webPages }

// ReplaceScreenKey gives /screen.png a new key, so the old address stops working at once.
func (f *Feature) ReplaceScreenKey() error {
	if err := config.Set().Security().ScreenKey(NewBabyKey()); err != nil {
		return err
	}
	slog.Info("security", "setting", "screen_web_access key", "replaced", true)
	f.Changed.Emit(struct{}{})
	return nil
}

// SetTalkBack allows the camera page's Talk, or ends a talk and takes Talk away.
func (f *Feature) SetTalkBack(on bool) { f.set(f.talk, on, config.Set().Security().TalkBack) }

// SetTakes allows the setup page to record takes of a word, or throws away a recording and its takes
// (feature/takes listens for the change) and takes recording away.
func (f *Feature) SetTakes(on bool) { f.set(f.takes, on, config.Set().Security().Takes) }

// SetBaby allows the baby monitor page to play the room's microphones live to a browser given its link
// (feature/babymon, which ends the listening when it sees the change). The link's key is made the first
// time the switch goes on; the setup page can replace it.
func (f *Feature) SetBaby(on bool) {
	if on && config.Get().Security.BabyKey == "" {
		if err := config.Set().Security().BabyKey(NewBabyKey()); err != nil {
			slog.Error("baby monitor: saving the link's key failed; staying off", "err", err)
			f.baby.Set(false)
			return
		}
	}
	f.set(f.baby, on, config.Set().Security().Baby)
}

// NewBabyKey is a new secret for a link, the baby monitor's or /screen.png's: 128 random bits, which
// nobody can guess.
func NewBabyKey() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err) // the system's random source failing is not something to go on from
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// ReplaceBabyKey gives the link a new key, so the old link stops working at once.
func (f *Feature) ReplaceBabyKey() error {
	if err := config.Set().Security().BabyKey(NewBabyKey()); err != nil {
		return err
	}
	slog.Info("security", "setting", "baby_monitor link", "replaced", true)
	f.Changed.Emit(struct{}{})
	return nil
}

func (f *Feature) set(s *esphome.Switch, on bool, save func(bool) error) {
	s.Set(on)
	if err := save(on); err != nil {
		slog.Error("saving a setting failed", "setting", s.ObjectID, "err", err)
	}
	slog.Info("security", "setting", s.ObjectID, "on", on)
	f.Changed.Emit(struct{}{})
}

// State is read by the screen each frame; a few small file reads.
func (f *Feature) State() State {
	c := config.Get().Security
	st := State{SSHAvailable: sshAvailable(), SSH: c.SSH, Camera: c.Camera, Screen: c.Screen, TalkBack: c.TalkBack, Takes: c.Takes, Baby: c.Baby, Encrypted: encrypted()}
	if st.SSHAvailable {
		st.SSHRunning = sshRunning()
		for _, k := range readKeys() {
			st.Keys = append(st.Keys, keyLabel(k))
		}
		st.SSHNoKeys = st.SSH && len(st.Keys) == 0
	}
	return st
}

// Actions: ssh_keys replaces the authorized keys, one per line; an empty value removes them all. On a
// device with a screen, settings_lock_pin sets the settings lock's PIN (lock.go).
func (f *Feature) Actions() []*esphome.Action {
	var out []*esphome.Action
	if webPages {
		out = append(out, f.lockAction())
	}
	if !sshAvailable() {
		return out
	}
	return append(out, &esphome.Action{
		Name: "ssh_keys",
		Args: []esphome.Arg{{Name: "keys", Type: esphome.ArgString}},
		Run: func(c esphome.Call) (any, error) {
			if !encrypted() {
				slog.Warn("ssh: keys refused while Home Assistant's link has no device key")
				return nil, errors.New("ssh_keys: the device has no API encryption key; set one first")
			}
			keys, err := parseKeys(c.String("keys"))
			if err != nil {
				slog.Warn("ssh: keys refused, the old ones stay", "err", err)
				return nil, err
			}
			// Before the write, because this is the last moment anything knows which keys the
			// device had: a unit with no record yet gets one from the old set, so that a key
			// taken away in this very call is taken out of root's file too.
			adoptManaged()
			if err := writeKeys(keys); err != nil {
				return nil, err
			}
			slog.Info("ssh: authorized keys replaced", "count", len(keys))
			// The keys are saved and this action has succeeded whatever follows. What it cannot
			// promise on its own is that dropbear reads the file they went into.
			ensureDropbearSees(keys)
			if len(keys) == 0 && sshRunning() {
				_ = stopSSH()
			}
			f.Changed.Emit(struct{}{})
			select {
			case f.wake <- struct{}{}:
			default:
			}
			return nil, nil
		},
	})
}

// keyTypes are the public key formats dropbear accepts.
var keyTypes = []string{"ssh-ed25519", "ssh-rsa", "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521", "sk-ssh-ed25519@openssh.com", "sk-ecdsa-sha2-nistp256@openssh.com"}

// parseKeys checks each non-empty line is a public key and nothing else: no options in front, which
// could run a command, and never a private key pasted by mistake.
func parseKeys(s string) ([]string, error) {
	var out []string
	for _, line := range strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' }) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.Contains(line, "PRIVATE KEY") {
			return nil, errors.New("ssh_keys: that is a private key; send the .pub file's line")
		}
		fields := strings.Fields(line)
		ok := len(fields) >= 2
		if ok {
			ok = false
			for _, t := range keyTypes {
				if fields[0] == t {
					ok = true
				}
			}
		}
		if !ok {
			return nil, fmt.Errorf("ssh_keys: not a public key line: %.24q…", line)
		}
		inside, err := bodyType(fields[1])
		if err != nil {
			return nil, fmt.Errorf("ssh_keys: %v: %.24q…", err, line)
		}
		if inside != fields[0] {
			return nil, fmt.Errorf("ssh_keys: the line says %s but the key in it is %s, so nothing could log in with it; a paste landing after the type it was already next to does this", fields[0], inside)
		}
		out = append(out, strings.Join(fields, " "))
	}
	return out, nil
}

// bodyType is the key type written inside the key itself.
//
// A public key line names its type twice: the word in front, and again in the first field of the
// base64 blob, which is the one an SSH server actually reads. Checking only the word in front lets
// through a line whose body is anything at all - "ssh-ed25519 ssh-ed25519 AAAA…" passes it, because
// the first word is a real type and the second is where the key should have been. That exact line
// was stored on a device here, reported to Home Assistant as installed, and then thrown away by
// dropbear at every login, and the only symptom anybody could see was a refused password-less
// login. A key nobody can log in with is not a key, and the moment to say so is while somebody is
// looking at the screen they pasted it into.
//
// The blob is SSH's own wire format: a four-byte length, then that many bytes of type name.
func bodyType(b64 string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", errors.New("the key itself is not base64")
	}
	if len(raw) < 4 {
		return "", errors.New("the key is too short to be one")
	}
	n := binary.BigEndian.Uint32(raw[:4])
	if n == 0 || n > 64 || int(n) > len(raw)-4 {
		return "", errors.New("the key does not start with a type")
	}
	return string(raw[4 : 4+n]), nil
}

// keyLabel is how a key is named on the screen.
func keyLabel(k string) string {
	fields := strings.Fields(k)
	if len(fields) >= 3 {
		return strings.Join(fields[2:], " ")
	}
	return fields[0]
}

// Encrypted reports whether the Home Assistant link has a key of its own (encrypted).
func Encrypted() bool { return encrypted() }

// encrypted reports whether the Home Assistant link has a key of its own rather than the reserved
// all-zeros one an unprovisioned device answers with. A variable for tests.
var encrypted = defaultEncrypted

func defaultEncrypted() bool {
	b, err := os.ReadFile(layout.KeyPath)
	if err != nil {
		return false
	}
	k, err := esphome.ParsePSK(strings.TrimSpace(string(b)))
	return err == nil && !k.IsZero()
}
