// Package serve is the daemon's end of the add-on API (docs/addon-api.md): a Unix socket for each
// running add-on, the check of who connects, the framing, the limits, and the check of every request
// against what the add-on was granted. What a request does on the device is the Device's: the daemon
// gives it the real one (feature/addonapi), and the fake daemon for authors (cmd/techo5-addon-fake) one
// that logs, so an author tests against this very code.
//
// What it trusts is the kernel. The add-on's id comes from the user the connection's other end runs as
// (SO_PEERCRED), checked against the one its socket was made for, never from anything in a message; the
// socket's folder belongs to that user alone, mode 0700; and root is refused, so a root shell cannot
// pose as an add-on, though nothing could keep it out of the folder.
package serve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// DefaultDir is where the sockets are: /run is RAM, so nothing of the API touches the flash.
const DefaultDir = "/run/techo5-addons"

// SocketName is the socket's name in each add-on's folder.
const SocketName = "api.sock"

// Abuse: an add-on whose requests are refused for its limits this many times within strikeWindow is
// disconnected, and its connections refused, for banFor.
var (
	strikeWindow = time.Minute
	banFor       = time.Minute
)

// strikeLimit is how many refusals within strikeWindow disconnect an add-on. Atomic, as a test changes
// it while the connections of the test before may still be reading it.
var strikeLimit = func() *atomic.Int64 { var n atomic.Int64; n.Store(20); return &n }()

// Deadlines: the rest of a message once its length has arrived, and each write to an add-on. One that
// sends half a message, or stops reading, is dropped rather than holding a goroutine for ever.
var (
	bodyWithin  = 5 * time.Second
	writeWithin = 5 * time.Second
)

// skipMost is the most of an oversized message read and thrown away to answer it too_large and carry
// on; one claiming more is hung up on, as reading it would be the flood the limit is there to stop.
const skipMost = 1 << 20

// outQueue is how many messages may wait to be written to one connection. An add-on that leaves that
// many unread is not reading, and is disconnected rather than letting its queue grow.
const outQueue = 128

// Grant is an installed add-on as the API serves it: who it runs as, and what it was granted when the
// owner agreed to it, with what its addon.json declares for those.
type Grant struct {
	ID       string
	UID      uint32
	Caps     []string
	Commands []addonapi.Command
	// Assistant is the names of the commands the device's voice assistant may call (assistant1).
	Assistant []string
	Entities  []addonapi.Entity
	Settings  *addonapi.Settings
	// Files are its extra files' names, and BinDir the folder they are in: a WAV among them is a sound
	// it may play.
	Files  []string
	BinDir string
	// UploadsDir is the folder the sounds the owner uploaded for it are in, with sound.upload (upload1):
	// one the device alone writes (uploads.go). Empty for an add-on that has none.
	UploadsDir string
	// HARead is what it reads from Home Assistant (entity ids, and entity:attribute), and HACall the
	// actions it may ask Home Assistant to run, as its addon.json lists them and the owner agreed.
	HARead []string
	HACall []string
	// Libraries are the folders the add-on's addon.json asks for with library.read.
	Libraries []addonapi.LibraryUse
	// BLE is the names of the Bluetooth LE devices it may hear of and connect to (ble1), as its
	// addon.json lists them and the owner agreed.
	BLE []string
	// Levels are the API levels its listing requires (device1 and the rest). Some events go only to an
	// add-on listed as using them: the turn and near_miss events need device1 beside voice.events.
	Levels []string
	// FaceTime is true when addon.json sets "face": {"time": true} beside screen.face, so canvas
	// scenes reserve the face's small time overlay when validated.
	FaceTime bool
	// Looks is true when addon.json sets "looks": true (look1), allowing canvas root blocks on a
	// home face (screen.face) or full-screen page (screen.full).
	Looks bool
	// StandsIn names the device's pages the add-on stands in for, as addon.json's "stands_in" says
	// beside screen.standin (standin1): page.show is sent for these only.
	StandsIn []string
}

// Has is whether the grant includes the capability.
func (g Grant) Has(c string) bool { return slices.Contains(g.Caps, c) }

// Device is what the API does on the device. Its methods are called outside the server's lock, from
// the goroutine serving the connection, and may take a moment; Say blocks until the words are said.
type Device interface {
	// Info is what hello tells an add-on about the device.
	Info() addonapi.Device
	// Settings is the add-on's settings, as saved.
	Settings(id string) map[string]any
	// Connected is whether Home Assistant is connected to the device.
	Connected() bool
	// Quiet is whether it is quiet hours, when an add-on makes no sound.
	Quiet() bool
	// Say has Home Assistant say text on the device, returning once it has been said (or stopped), or
	// when ctx ends.
	Say(ctx context.Context, id, text string) error
	// PlaySound plays one of addonapi.Sounds by name, or wav when it is not nil.
	PlaySound(id, name string, wav *addonapi.WAV) error
	// StartTimer, CancelTimer and Timers are the device's own timers, owned by the add-on: CancelTimer
	// is false for a timer that is not the add-on's.
	StartTimer(id, name string, d time.Duration) (string, error)
	CancelTimer(id, timer string) bool
	Timers(id string) []addonapi.Timer
	// SetAwake keeps the screen from dimming and going out while held is true.
	SetAwake(held bool)
	// Fire puts esphome.techo5_addon on Home Assistant's bus.
	Fire(id, name string, data map[string]string) error
	// SetEntity sets one of the add-on's entities, checked against its declaration.
	SetEntity(id string, e addonapi.Entity, state any) error
	// Media plays (op media.play, with p), pauses, resumes or stops the add-on's video or audio, and
	// only its own. A play answers the id its media.state events carry.
	Media(id, op string, p addonapi.MediaPlay) (string, error)
	// MediaStatus is what the add-on's latest media is doing: State idle when it started none. It is
	// about the add-on's own media only, never what else plays. The device tells the server when it may
	// have changed (MediaChanged) and when it ends (MediaEnded).
	MediaStatus(id string) addonapi.MediaState
	// NowPlaying takes what an audio.play add-on says it plays, already checked; the zero value clears it.
	NowPlaying(id string, n addonapi.NowPlaying) error
	// The voice is not asked: the device tells the server each state of its voice as it changes (Voice).
}

// Server serves every running add-on's socket.
type Server struct {
	// browseWait, handover and seekHold, when set, shorten the browse and seek timings
	// (browseTimes, seekHoldTime) for tests.
	browseWait, handover, seekHold, waitLeave time.Duration
	libChangeMu                               sync.Mutex // serializes LibraryChanged
	// alarmsMu and alarmsLast are the alarms last sent (AlarmsChanged), so a change the device says
	// twice (an alarm's and a timer's listeners both, say) is sent once.
	alarmsMu   sync.Mutex
	alarmsLast []byte
	// weather is the weather event's state (WeatherChanged).
	weather feed[addonapi.Weather]
	// calendar is the calendar event's state (CalendarChanged).
	calendar feed[addonapi.Calendar]
	// Dir is where each add-on's folder is made (DefaultDir).
	Dir    string
	Device Device
	// Allowed is whether uid is an installed add-on's that is switched on, asked at every connection.
	Allowed func(uid uint32) bool
	// Chown gives a path to the add-on's user; a variable for tests, which cannot.
	Chown func(path string, uid int) error
	// PeerUID is who is at the other end of a connection (SO_PEERCRED); a variable for tests.
	PeerUID func(net.Conn) (uint32, error)
	Now     func() time.Time
	// Trace, when set, is told every request and how it ended: the fake daemon's log of them.
	Trace func(id string, req addonapi.Request, err error)
	// FetchImage gets the bytes an image block's address serves, at most addonapi.MaxImage of them,
	// within ctx: the device's fetches only from the LAN and Home Assistant, through a dialer that
	// refuses the device itself, loopback and link-local. nil shows no image by address.
	FetchImage func(ctx context.Context, url string) ([]byte, error)
	// HA is Home Assistant as add-ons with ha.read and ha.call reach it, through the device: nil answers
	// their ops unavailable.
	HA HA
	// AnswerControl runs an answer.call, and says no to what may not be run: nil answers the op
	// unavailable.
	AnswerControl func(ctx context.Context, call addonapi.AnswerCall) error
	// NoTurnScreen is a device with a light ring and no screen (a Dot): an add-on's turn frames are
	// taken and let go, so one add-on serves every device, and only its pack's ring look is kept.
	NoTurnScreen bool
	// Audio plays an audio.play add-on's PCM, as Panel.AudioStream does; nil gives it no socket. held is
	// called when the device holds the stream or gives it back, for audio.state.
	Audio func(ctx context.Context, id string, r io.Reader, held func(bool))
	// AudioDelay is how long what Audio has read takes to be heard, for audio.state; nil where the server
	// cannot say. AudioDelayChanged tells the add-ons of a new figure.
	AudioDelay func() time.Duration

	mu                sync.Mutex
	addons            map[string]*addon
	idLocks           map[string]*sync.Mutex // one lock per add-on id: see idLock
	holds             int                    // keep-awake holds alive, every add-on's
	screen            Screen                 // the display's side of the add-on screen; nil without one (SetScreen)
	panel             Panel                  // direct panel handoff; nil without one (SetPanel)
	videoStream       VideoStream            // hardware video stream offload; nil without one (SetVideoStream)
	seatOps           seatDeviceOps          // device open/master ioctl hooks for seat.sock (tests override)
	turn              Turn                   // the display's side of add-on turn styles; nil without one (SetTurn)
	skin              Skin                   // the display's side of add-on skins; nil without one (SetSkin)
	faceChosen        string                 // add-on id chosen on Clock style, "" for none
	faceShown         bool                   // whether the chosen face is on the screen now
	faceReason        string                 // addonapi.FaceReason* for faceChosen
	tone              Tone                   // the speaker's side of add-on tone filters; nil without one (SetTone)
	volume            Volume                 // the speaker's side of add-on volume; nil without one (SetVolume)
	toneOwner         string                 // add-on id holding sound.tone, "" when none does
	toneFilters       []addonapi.ToneFilter
	panelTaking       string  // add-on id currently inside Panel.Take
	panelReleasing    int     // count of Panel.Release calls currently in flight
	panelCancelReason string  // preemption recorded while panelTaking was in flight
	library           Library // network libraries; nil without one (SetLibrary)
	radio             Radio   // the device's built-in radio; nil without one (SetRadio)
	radioWatch        radioWatch
	camera            Camera // the device's camera viewer; nil without one (SetCamera)
	ble               BLE    // the device's Bluetooth LE for add-ons; nil without (SetBLE)
	mic               Mic    // room audio; nil without microphones (SetMic)
	micMuted          bool   // true while the device's microphones are muted
	wake              Wake   // add-on wake words; nil without wake1 support (SetWake)
	voice             voiceFeed
	device            deviceFeed

	awakeMu   sync.Mutex
	awakeSent bool
	toneMu    sync.Mutex // serializes Tone.SetTone calls
	volumeMu  sync.Mutex // serializes Volume sink calls
	faceMu    sync.Mutex // serializes SetFaceState compute, flush and face.state emits
	micMu     sync.Mutex // serializes mic state transitions and Mic.ActiveChanged calls
	micActive []string   // last active listener IDs sent to Mic.ActiveChanged
	trackMu   sync.Mutex // serializes nowplaying.set and the drop of a track on disconnect
	wakeMu    sync.Mutex // serializes wake.register, wake.unregister, and disconnect Drop calls

	logs logLimit
}

// New is a server with the device given, sockets in dir.
func New(dir string, d Device, allowed func(uint32) bool) *Server {
	return &Server{Dir: dir, Device: d, Allowed: allowed, Chown: chown, PeerUID: peerUID, Now: time.Now,
		addons: map[string]*addon{}}
}

// chown gives a path to an add-on's user and its group, which has the same number (feature/addons,
// credFor).
func chown(path string, uid int) error { return os.Lchown(path, uid, uid) }

// addon is one add-on's socket and everything the server holds for it, guarded by the server's mu.
type addon struct {
	grant     Grant
	ln        net.Listener
	dir       string
	conns     map[*conn]bool
	trackConn *conn // the connection of the last nowplaying.set; under mu
	nextID    uint64
	ctx       context.Context
	cancel    context.CancelFunc

	strikes []time.Time
	banned  time.Time

	speech   []string
	speaking bool

	assisting bool // a command the assistant called has not been answered yet

	soundAt                   time.Time
	events                    bucket
	tracks                    bucket                   // nowplaying.set
	states                    bucket                   // every entity's sets together
	sets                      map[string]*bucket       // each entity's
	shown                     map[string]string        // each entity's last state, as JSON, so one set again is not sent on
	timerOp                   bucket                   // timer.start and timer.cancel together
	plays                     bucket                   // media.play
	radioPlays                bucket                   // radio.play
	cameraOpens, cameraStills bucket                   // camera.open and camera.still
	ble                       bleState                 // its Bluetooth LE devices (ble.go)
	toneSets                  bucket                   // tone.set
	volumeSets                bucket                   // volume.set
	claimSets                 bucket                   // buttons.claim
	claims                    []addonapi.ButtonGesture // what buttons.claim took; under mu
	wakeReg                   bucket                   // wake.register and wake.unregister together
	wakeRep                   bucket                   // wake.report
	wakeStop                  bucket                   // wake.report with stop
	timerMu                   sync.Mutex               // held across the count and the start, so connections cannot pass MaxTimers together

	holds    map[string]*hold
	calls    map[uint64]*pending
	nextCall uint64

	media mediaWatch

	screen             screenState
	panel              panelState
	videoStream        *videoStreamSession // open video.stream session (at most one per add-on); under mu
	videoStreamOpening bool                // true while video.stream.open is setting up video.sock; under mu
	// videoSeekUntil is set when the device's controls sent a seek: the add-on's player then
	// restarts its stream from the new place, and a stream it stops before this keeps the screen
	// (videoHeld) for its next one instead of handing it back (videoStreamHoldForSeek). Under mu.
	videoSeekUntil time.Time
	videoSeekTo    time.Duration // where that seek goes; under mu
	videoSeekPlay  uint64        // the playback the seek went to: only its stop is the restart; under mu
	// videoHeldPlay and videoHeldStream are the playback and stream a seek hold keeps the place of
	// (VideoStream.StopForSeek), for its hand-back and the controls meanwhile. Under mu.
	videoHeldPlay   uint64
	videoHeldStream string
	// videoHeldLeaving is Back or Home sent meanwhile: no other control goes for that wait. Under mu.
	videoHeldLeaving bool
	videoHeld        *time.Timer
	// videoHoldMu makes a held screen's hand-back (videoStreamReleaseHold) and a stream taking the
	// screen (videoStreamShow's seat disable and panel suspend) one after the other: a hand-back
	// that saw no stream coming can then never give the screen back under one that has begun.
	videoHoldMu    sync.Mutex
	videoHeldGen   uint64     // which hold videoHeld is, so a timer that ran out late does nothing
	videoStreamSeq uint64     // monotonic id counter for video.stream.open; under mu
	sceneMu        sync.Mutex // held across reading a scene and keeping the next, so a patch cannot be lost
	images         imageStore // under mu
	turn           turnStore  // under mu
	skin           skinStore  // under mu
	face           faceState  // under mu

	ha   haWatch      // ha.state events waiting their turn, and calls waiting for Home Assistant; under mu
	lib  libraryState // open library handles and data socket; under mu
	mic  micState     // room audio socket, ring and state (mic1); under mu
	talk talkState    // live voice (talk1); under mu

	audioMu   sync.Mutex // keeps audio.state events in order; taken before Server.mu
	audioHeld bool       // the last audio.state; under audioMu
	audioMs   int        // the delay_ms it told; under audioMu
}

// pending is a call waiting for the add-on's reply, and the op that answers it: command.reply,
// settings.reply or transport.reply.
type pending struct {
	ch chan addonapi.CommandReply
	op string
	// long is a call of the assistant's, whose answer may be past addonapi.MaxAnswer: it is cut, not refused.
	long bool
}

// ErrRoot is a grant for an add-on that runs as root, which the API never serves: a root shell
// could pose as it.
var ErrRoot = errors.New("serve: an add-on that runs as root cannot use the API")

// ErrNoID is a grant with no id: the id is what everything is filed under — the socket's folder, the
// events, the entities — and a grant that names no add-on serves nothing. Open would make its
// sockets in the API's own folder; ServePipe would register an add-on under the empty name.
var ErrNoID = errors.New("serve: a grant with no id names no add-on")

// ErrNotAllowed is a grant whose user is not an installed add-on that is switched on. The socket
// path asks Allowed of every connection (admit); a stream is one connection that cannot be asked
// once it is here, so ServePipe asks it at the door.
var ErrNotAllowed = errors.New("serve: the add-on's user is not an installed add-on that is switched on")

// idLock is the lock of one add-on id, made the first time it is asked for. The whole lifecycle of
// one id — Open making its folder and binding its socket, closeAddon taking them away — is held
// under it, so two starts of one add-on (Open and ServePipe, or two Opens) cannot interleave: no
// start unlinks a socket another one has bound or is about to bind, and the last to finish is the
// one whose socket answers a dial. The lock lives as long as the server's: an id is an installed
// add-on's, a bounded set, and a lock is a word.
func (s *Server) idLock(id string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.idLocks == nil {
		s.idLocks = map[string]*sync.Mutex{}
	}
	l := s.idLocks[id]
	if l == nil {
		l = &sync.Mutex{}
		s.idLocks[id] = l
	}
	return l
}

// Open makes the add-on's folder and socket and starts serving it, and answers the socket's path for
// TECHO5_ADDON_API. An add-on already open is closed first, its connections with it. The whole
// lifecycle of one id — this folder and bind, and the cleanup that takes them away — is one start's
// at a time under the id's lock (see idLock): two starts of one add-on queue rather than race, the
// last to finish is the one serving, and a losing start never keeps serving a grant that has been
// replaced, nor leaves a socket at the path that answers no dial.
func (s *Server) Open(g Grant) (string, error) {
	if g.UID == 0 {
		return "", ErrRoot
	}
	if g.ID == "" {
		return "", ErrNoID
	}
	l := s.idLock(g.ID)
	l.Lock()
	defer l.Unlock()
	s.closeIDLocked(g.ID)
	s.wakeDropID(g.ID)
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return "", err
	}
	_ = os.Chmod(s.Dir, 0o755)
	dir := filepath.Join(s.Dir, g.ID)
	// The folder stays root's, 0711: the add-on can reach its socket (and its tmpfs at tmp/, when
	// mounted) through it and can put nothing in dir itself, so it cannot fill /run.
	if err := os.MkdirAll(dir, 0o711); err != nil {
		return "", err
	}
	_ = os.Chmod(dir, 0o711)
	path := filepath.Join(dir, SocketName)
	_ = os.Remove(path)
	_ = os.Remove(filepath.Join(dir, AudioSocketName))
	_ = os.Remove(filepath.Join(dir, SeatSocketName))
	_ = os.Remove(filepath.Join(dir, addonapi.VideoStreamSocketName))
	_ = os.Remove(filepath.Join(dir, addonapi.LibrarySocketName))
	_ = os.Remove(filepath.Join(dir, addonapi.MicSocketName))
	ln, err := net.Listen("unix", path)
	if err != nil {
		_ = os.Remove(dir)
		return "", err
	}
	// The socket is the add-on's user's alone, mode 0600: nobody else but root can connect to it, and
	// root is refused at the door.
	err = os.Chmod(path, 0o600)
	if err == nil {
		err = s.Chown(path, int(g.UID))
	}
	if err != nil {
		ln.Close()
		_ = os.Remove(path)
		_ = os.Remove(dir)
		return "", fmt.Errorf("serve: giving the socket to the add-on's user: %w", err)
	}
	var libLn net.Listener
	if g.Has(addonapi.CapLibraryRead) {
		libLn, err = s.openLibrarySocket(dir, g.UID)
		if err != nil {
			ln.Close()
			_ = os.Remove(path)
			_ = os.Remove(dir)
			return "", fmt.Errorf("serve: making the library data socket: %w", err)
		}
	}
	var micLn net.Listener
	if g.Has(addonapi.CapMicListen) {
		micLn, err = s.openMicSocket(dir, g.UID)
		if err != nil {
			if libLn != nil {
				libLn.Close()
				_ = os.Remove(filepath.Join(dir, addonapi.LibrarySocketName))
			}
			ln.Close()
			_ = os.Remove(path)
			_ = os.Remove(dir)
			return "", fmt.Errorf("serve: making the mic audio socket: %w", err)
		}
	}
	a := s.newAddon(g)
	a.ln, a.dir = ln, dir
	a.lib.ln, a.mic.ln = libLn, micLn
	if g.Has(addonapi.CapAudioPlay) && s.Audio != nil {
		aln, _, err := s.openPanelSocket(a)
		if err != nil {
			a.cancel()
			if micLn != nil {
				micLn.Close()
				_ = os.Remove(filepath.Join(dir, addonapi.MicSocketName))
			}
			if libLn != nil {
				libLn.Close()
				_ = os.Remove(filepath.Join(dir, addonapi.LibrarySocketName))
			}
			ln.Close()
			_ = os.Remove(path)
			_ = os.Remove(dir)
			return "", fmt.Errorf("serve: making the audio socket: %w", err)
		}
		a.panel.audioLn = aln
	}
	s.mu.Lock()
	if s.addons == nil {
		s.addons = map[string]*addon{}
	}
	if g.Has(addonapi.CapScreenFace) {
		a.face.status = s.faceStatusForLocked(g.ID)
	}
	// The id's lock has been this start's since before closeIDLocked, and no other start of the
	// id can register under it: what stood here when Open began is already ended, and nothing
	// else can stand here now.
	s.addons[g.ID] = a
	s.mu.Unlock()
	go s.accept(a)
	if libLn != nil {
		go s.acceptLibrary(a, libLn)
	}
	if micLn != nil {
		go s.acceptMic(a, micLn)
	}
	return path, nil
}

// newAddon is one add-on's record as the server holds it: its grant and its buckets, with no socket
// yet. Open gives it one; ServePipe serves it over a stream instead.
func (s *Server) newAddon(g Grant) *addon {
	ctx, cancel := context.WithCancel(context.Background())
	return &addon{grant: g, conns: map[*conn]bool{}, ctx: ctx, cancel: cancel,
		events:       bucket{rate: addonapi.EventsPerSecond, burst: addonapi.EventsPerSecond},
		tracks:       bucket{rate: addonapi.NowPlayingSetsPerSecond, burst: addonapi.NowPlayingSetBurst},
		states:       bucket{rate: addonapi.StatesPerSecond, burst: addonapi.StatesPerSecond},
		timerOp:      bucket{rate: 1 / addonapi.TimerOpEvery.Seconds(), burst: addonapi.TimerOpBurst},
		plays:        bucket{rate: 1 / addonapi.MediaPlayEvery.Seconds(), burst: addonapi.MediaPlayBurst},
		radioPlays:   bucket{rate: 1 / addonapi.RadioPlayEvery.Seconds(), burst: addonapi.RadioPlayBurst},
		cameraOpens:  bucket{rate: 1 / addonapi.CameraOpenEvery.Seconds(), burst: addonapi.CameraOpenBurst},
		cameraStills: bucket{rate: 1 / addonapi.CameraStillEvery.Seconds(), burst: 1},
		ble:          newBLEState(),
		toneSets:     bucket{rate: addonapi.ToneSetsPerSecond, burst: addonapi.ToneSetBurst},
		volumeSets:   bucket{rate: addonapi.VolumeSetsPerSecond, burst: addonapi.VolumeSetBurst},
		claimSets:    bucket{rate: addonapi.ClaimsPerSecond, burst: addonapi.ClaimBurst},
		wakeReg:      bucket{rate: 1 / addonapi.WakeRegisterEvery.Seconds(), burst: addonapi.WakeRegisterBurst},
		wakeRep:      bucket{rate: 1 / addonapi.WakeReportEvery.Seconds(), burst: addonapi.WakeReportBurst},
		wakeStop:     bucket{rate: 1 / addonapi.WakeStopEvery.Seconds(), burst: addonapi.WakeStopBurst},
		screen:       screenState{opens: bucket{rate: 1 / addonapi.ScreenOpenEvery.Seconds(), burst: addonapi.ScreenOpenBurst}},
		ha:           haWatch{calls: bucket{rate: 1 / addonapi.HACallEvery.Seconds(), burst: addonapi.HACallBurst}},
		sets:         map[string]*bucket{}, shown: map[string]string{}, holds: map[string]*hold{}, calls: map[uint64]*pending{}}
}

// newConn is one connection of a's, not yet started: the caller holds s.mu and starts its writer,
// its worker and its reader.
func (s *Server) newConn(a *addon, nc net.Conn) *conn {
	a.nextID++
	return &conn{s: s, a: a, nc: nc, id: a.nextID, out: make(chan []byte, outQueue),
		work: make(chan job, addonapi.MaxOutstanding), gone: make(chan struct{}), big: make(chan struct{}, 1),
		tokens: bucket{rate: addonapi.Rate, burst: addonapi.Burst}}
}

// Close stops serving an add-on: its socket and folder go, its connections are dropped, its keep-awake
// holds end, its words not yet said are dropped, and its page and card go. Its timers are the device's
// and stay. It ends the id under the id's lock (see idLock), so a close never passes between another
// start's bind and its registration.
func (s *Server) Close(id string) {
	l := s.idLock(id)
	l.Lock()
	defer l.Unlock()
	s.closeIDLocked(id)
}

// closeIDLocked takes the id's record out of the map and ends it. The id's lock is held: Close calls
// it under that lock, and Open calls it as its first word, so a start never binds a socket beside one
// it is about to replace.
func (s *Server) closeIDLocked(id string) {
	s.mu.Lock()
	a := s.addons[id]
	delete(s.addons, id)
	s.mu.Unlock()
	s.closeAddon(a)
}

// closeAddon ends one add-on's record and everything it holds. The id's lock is held (see idLock):
// the socket goes and the folder with it, and no bind of the same id is mid-flight beside this
// cleanup. Close takes the record out of the map first; ServePipe's cleanup calls it under the same
// check that the record is still the one that stream was serving, so a stream that outlived its
// grant leaves the newer one alone.
func (s *Server) closeAddon(a *addon) {
	if a == nil {
		return
	}
	s.mu.Lock()
	var conns []*conn
	for c := range a.conns {
		conns = append(conns, c)
	}
	a.speech = nil
	s.mu.Unlock()
	a.cancel()
	s.mediaClose(a)
	if a.ln != nil {
		a.ln.Close()
	}
	for _, c := range conns {
		c.close()
	}
	s.releaseAll(a)
	s.panelDrop(a, true)
	s.screenDrop(a)
	s.cameraDrop(a)
	s.bleDrop(a)
	s.turnDrop(a)
	s.skinDrop(a)
	s.toneDrop(a)
	s.haClose(a)
	s.libraryClose(a)
	s.radioClose()
	s.wakeDrop(a, true)
	s.micClose(a)
	s.talkDrop(a)
	if a.dir != "" { // a stream-served add-on (ServePipe) has no folder of its own
		s.mu.Lock()
		// A newer socket start of the same id owns this very folder now — its sockets are in it,
		// and taking it away would unlink a live add-on's socket. Close and ServePipe's cleanup
		// take the record out of the map first, so the map says who, if anyone, replaced this one.
		replaced := s.addons[a.grant.ID] != nil && s.addons[a.grant.ID].dir == a.dir
		s.mu.Unlock()
		if !replaced {
			_ = os.Remove(filepath.Join(a.dir, SocketName))
			_ = os.Remove(filepath.Join(a.dir, AudioSocketName))
			_ = os.Remove(filepath.Join(a.dir, SeatSocketName))
			_ = os.Remove(filepath.Join(a.dir, addonapi.VideoStreamSocketName))
			_ = os.Remove(filepath.Join(a.dir, addonapi.LibrarySocketName))
			_ = os.Remove(filepath.Join(a.dir, addonapi.MicSocketName))
			_ = os.Remove(a.dir)
		}
	}
}

// Grant is what an open add-on was granted.
func (s *Server) Grant(id string) (Grant, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.addons[id]
	if !ok {
		return Grant{}, false
	}
	return a.grant, true
}

// Connected is how many connections of the add-on have said hello.
func (s *Server) Connected(id string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.addons[id]
	if !ok {
		return 0
	}
	n := 0
	for c := range a.conns {
		if c.greeted() {
			n++
		}
	}
	return n
}

// Banned is until when an add-on is disconnected for abusing the API, when it is now.
func (s *Server) Banned(id string) (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.addons[id]
	if !ok || !s.Now().Before(a.banned) {
		return time.Time{}, false
	}
	return a.banned, true
}

func (s *Server) accept(a *addon) {
	for {
		nc, err := a.ln.Accept()
		if err != nil {
			return // closed
		}
		if why := s.admit(a, nc); why != "" {
			nc.Close()
			if why != quietly {
				s.warn(a.grant.ID, "refused", "addonapi: a connection was refused", "why", why)
			}
			continue
		}
	}
}

// quietly is admit's answer for a connection refused without a word: one from an add-on that is
// disconnected for a minute, or already has all its connections, which said so once already.
const quietly = "\x00"

// admit decides about one connection, and serves it when it may stay: "" or why not.
func (s *Server) admit(a *addon, nc net.Conn) string {
	uid, err := s.PeerUID(nc)
	switch {
	case err != nil:
		return "its user cannot be told: " + err.Error()
	case uid == 0:
		return "it is root, which never speaks for an add-on"
	case uid != a.grant.UID:
		return fmt.Sprintf("it is user %d, not the add-on's", uid)
	case s.Allowed != nil && !s.Allowed(uid):
		return "its user is not an installed add-on that is switched on"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.addons[a.grant.ID] != a {
		return "the add-on has stopped"
	}
	if s.Now().Before(a.banned) {
		return quietly
	}
	if len(a.conns) >= addonapi.MaxConns {
		return quietly
	}
	c := s.newConn(a, nc)
	a.conns[c] = true
	go c.writer()
	go c.worker()
	go c.reader()
	return ""
}

// strike counts a request refused for the add-on's limits, and disconnects it once there are too many.
func (s *Server) strike(a *addon) {
	now := s.Now()
	s.mu.Lock()
	kept := a.strikes[:0]
	for _, t := range a.strikes {
		if now.Sub(t) < strikeWindow {
			kept = append(kept, t)
		}
	}
	a.strikes = append(kept, now)
	ban := int64(len(a.strikes)) >= strikeLimit.Load()
	var conns []*conn
	if ban {
		a.banned, a.strikes = now.Add(banFor), nil
		for c := range a.conns {
			conns = append(conns, c)
		}
	}
	s.mu.Unlock()
	if ban {
		s.warn(a.grant.ID, "banned", "addonapi: an add-on kept going past its limits and is disconnected for a minute")
		for _, c := range conns {
			c.close()
		}
	}
}

// job is a request waiting for the worker, and whether it is an image.put holding the connection's big.
type job struct {
	req addonapi.Request
	big bool
}

// conn is one connection of an add-on's.
type conn struct {
	s  *Server
	a  *addon
	nc net.Conn
	id uint64

	out      chan []byte
	work     chan job
	gone     chan struct{}
	once     sync.Once
	dropping atomic.Bool
	// big is held while an image.put, the one message longer than addonapi.MaxMessage, is read and
	// answered: the reader takes the next only once it is done, so a connection holds one at a time
	// rather than MaxOutstanding of them.
	big chan struct{}

	tokens bucket // touched by the reader alone

	mu    sync.Mutex
	hello bool
}

func (c *conn) greeted() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hello
}

// close drops the connection, and with it everything it held: its keep-awake holds, and, when it was
// the add-on's last, its page and card.
func (c *conn) close() {
	c.once.Do(func() {
		close(c.gone)
		c.nc.Close()
		c.s.mu.Lock()
		delete(c.a.conns, c)
		last := len(c.a.conns) == 0
		var micConn net.Conn
		var micRing *micRing
		var talk *TalkTurn
		if last {
			micConn, micRing = c.s.micClearLocked(c.a)
			// Under the lock that takes the connection out, not with the drops below: by then the add-on
			// may be back on a new connection, with claims of its own.
			c.a.claims = nil
			c.a.talk.ready, c.a.talk.reason = false, ""
			talk = c.a.talk.turn // the same: not one the add-on takes on a new connection
		}
		c.s.mu.Unlock()
		if micRing != nil {
			micRing.close()
		}
		if micConn != nil {
			_ = micConn.Close()
		}
		c.s.releaseConn(c)
		if last {
			c.s.panelDrop(c.a, false)
			c.s.screenDrop(c.a)
			c.s.cameraDrop(c.a)
			c.s.bleDrop(c.a)
			c.s.turnDrop(c.a)
			c.s.skinDrop(c.a)
			c.s.toneDrop(c.a)
			c.s.libraryDrop(c.a)
			c.s.wakeDrop(c.a, false)
			c.s.micDrop(c.a)
			if talk != nil {
				talk.fail("the add-on went away")
			}
			c.s.nowPlayingDrop(c.a)
			c.s.volumeDrop()
		}
	})
}

// send queues a message for the add-on; one that has stopped reading is dropped.
func (c *conn) send(v any) {
	b, err := addonapi.Marshal(v)
	if err != nil {
		slog.Error("addonapi: a message would not encode", "err", err)
		return
	}
	select {
	case <-c.gone:
	case c.out <- b:
	default:
		// Close asynchronously so a slow reader can never re-enter close/drop hooks (such as
		// wakeDrop taking s.wakeMu) synchronously on the caller's goroutine.
		if c.dropping.CompareAndSwap(false, true) {
			c.s.warn(c.a.grant.ID, "unread", "addonapi: an add-on is not reading what is sent to it; disconnected")
			go c.close()
		}
	}
}

func (c *conn) refuse(id uint64, e *addonapi.Error) {
	c.send(addonapi.Response{ID: id, Error: e})
}

func (c *conn) writer() {
	for {
		select {
		case <-c.gone:
			return
		case b := <-c.out:
			_ = c.nc.SetWriteDeadline(time.Now().Add(writeWithin))
			if err := addonapi.WriteFrame(c.nc, b); err != nil {
				c.close()
				return
			}
		}
	}
}

func (c *conn) reader() {
	defer c.close()
	for {
		n, err := addonapi.ReadHeader(c.nc)
		if err != nil {
			return
		}
		_ = c.nc.SetReadDeadline(time.Now().Add(bodyWithin))
		// The request's token is taken here, before anything of it is read or parsed: a flood of
		// messages that never parse costs the add-on its rate as much as one of good ones.
		allowed := c.tokens.take(c.s.Now())
		big := n > addonapi.MaxMessage && n <= addonapi.MaxImageMessage &&
			(c.a.grant.Has(addonapi.CapScreen) || c.a.grant.Has(addonapi.CapTurnStyle) || c.a.grant.Has(addonapi.CapScreenSkin) ||
				c.a.grant.Has(addonapi.CapNowPlaying))
		if big {
			// One at a time: wait for the last to be answered before reading this one.
			_ = c.nc.SetReadDeadline(time.Time{})
			select {
			case c.big <- struct{}{}:
			case <-c.gone:
				return
			}
			_ = c.nc.SetReadDeadline(time.Now().Add(bodyWithin))
		}
		if n > addonapi.MaxMessage && !big {
			if n > skipMost {
				c.s.warn(c.a.grant.ID, "huge", "addonapi: an add-on sent a message far past the limit; disconnected", "bytes", n)
				c.s.strike(c.a)
				return
			}
			if _, err := io.CopyN(io.Discard, c.nc, int64(n)); err != nil {
				return
			}
			_ = c.nc.SetReadDeadline(time.Time{})
			c.refuse(0, addonapi.Errorf(addonapi.CodeTooLarge, "a message is at most %d bytes", addonapi.MaxMessage))
			c.s.strike(c.a)
			continue
		}
		b := make([]byte, n)
		if _, err := io.ReadFull(c.nc, b); err != nil {
			return
		}
		_ = c.nc.SetReadDeadline(time.Time{})
		done := func() {}
		if big {
			done = func() { <-c.big }
		}
		if !allowed {
			done()
			// Its id alone is read, so the add-on can tell which request was refused: a plain decode of
			// one field, which costs no more than the message is long.
			var head struct {
				ID uint64 `json:"id"`
			}
			_ = json.Unmarshal(b, &head)
			c.refuse(head.ID, addonapi.Errorf(addonapi.CodeRateLimited, "at most %d requests a second", addonapi.Rate))
			c.s.strike(c.a)
			continue
		}
		var req addonapi.Request
		err = addonapi.Unmarshal(b, &req)
		if big && (err != nil || (req.Op != addonapi.OpImagePut && req.Op != addonapi.OpTurnFrame && req.Op != addonapi.OpSkinFile && req.Op != addonapi.OpNowPlayingSet)) {
			done()
			c.refuse(req.ID, addonapi.Errorf(addonapi.CodeTooLarge, "a message is at most %d bytes; only image.put, turn.frame, skin.file and nowplaying.set may be longer", addonapi.MaxMessage))
			c.s.strike(c.a)
			continue
		}
		if err != nil {
			c.refuse(0, addonapi.Errorf(addonapi.CodeBadRequest, "the message does not read: %v", err))
			c.s.strike(c.a)
			continue
		}
		select {
		case c.work <- job{req, big}:
		default:
			done()
			c.refuse(req.ID, addonapi.Errorf(addonapi.CodeRateLimited, "at most %d requests may wait for an answer", addonapi.MaxOutstanding))
			c.s.strike(c.a)
		}
	}
}

func (c *conn) worker() {
	for {
		select {
		case <-c.gone:
			return
		case j := <-c.work:
			req := j.req
			result, err := c.s.handle(c, req)
			if j.big {
				<-c.big
			}
			if c.s.Trace != nil {
				c.s.Trace(c.a.grant.ID, req, err)
			}
			if err != nil {
				var e *addonapi.Error
				if !errors.As(err, &e) {
					// The device's own words stay in its log, and the add-on is told only that it failed:
					// an error can carry a path, an address or a name the add-on has no business with.
					c.s.warn(c.a.grant.ID, "failed "+req.Op, "addonapi: a request failed", "op", req.Op, "err", err)
					e = addonapi.Errorf(addonapi.CodeInternal, "the device could not do it")
				}
				c.refuse(req.ID, e)
				continue
			}
			resp := addonapi.Response{ID: req.ID, OK: true}
			if result != nil {
				b, err := addonapi.Marshal(result)
				if err != nil {
					c.refuse(req.ID, addonapi.Errorf(addonapi.CodeInternal, "the answer would not encode"))
					continue
				}
				resp.Result = b
			}
			c.send(resp)
			if req.Op == addonapi.OpHello && c.a.grant.Has(addonapi.CapAudioPlay) && c.s.Audio != nil {
				c.a.audioMu.Lock()
				st := c.s.audioState(c.a.audioHeld)
				if st.DelayMs != c.a.audioMs {
					// Not told yet (AudioDelayChanged is still on its way): the other connections hear it now too.
					c.a.audioMs = st.DelayMs
					c.s.Emit(c.a.grant.ID, addonapi.EventAudioState, st)
				} else {
					c.send(addonapi.Event{Event: addonapi.EventAudioState, Data: mustJSON(st)})
				}
				c.a.audioMu.Unlock()
			}
		}
	}
}

// bucket is a token bucket: rate a second, at most burst at once.
type bucket struct {
	rate, burst float64
	tokens      float64
	last        time.Time
	started     bool
}

func (b *bucket) take(now time.Time) bool {
	if !b.started {
		b.tokens, b.last, b.started = b.burst, now, true
	}
	b.tokens = min(b.burst, b.tokens+now.Sub(b.last).Seconds()*b.rate)
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func (b *bucket) give() {
	if b.started {
		b.tokens = min(b.burst, b.tokens+1)
	}
}
