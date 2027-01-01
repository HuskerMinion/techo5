// Package mic owns the microphone array: one capture stream, held for the life of the process,
// with 16 kHz mono frames fanned out to whoever is listening.
package mic

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/android/prop"
	"github.com/HuskerMinion/techo5/echod/internal/asp"
	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/privacy"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
	"github.com/HuskerMinion/techo5/echod/internal/lib/audio"
	"github.com/HuskerMinion/techo5/echod/internal/lib/denoise"
	"github.com/HuskerMinion/techo5/echod/internal/lib/spectrum"
	"github.com/HuskerMinion/techo5/echod/internal/service"
)

// The capture codec accepts one format only: 16 kHz, S24_3LE. Channels, Mics, CenterMic and the
// loopback layout are the device's own — see device_dot.go and device_cronos.go.
const (
	Rate = 16000
	Bits = 24

	period  = FrameSamples
	periods = 8
)

// Card is the sound card, the speaker's (speaker.Card): found by its id on a board that names one.
var Card = alsa.CardByID(layout.SoundCard())

// FrameSamples is the frame size handed to listeners, 20 ms at 16 kHz.
const FrameSamples = Rate / 50

const (
	acquireRetry    = 250 * time.Millisecond
	acquireAttempts = 8
)

// Source is the capture stream. Listeners receive mono frames; a listener that cannot keep up
// misses frames rather than stalling the reader.
type Source struct {
	// providerAsk is the request for the capture provider, 0 for none: while Built-in is selected, or the
	// provider is missing or has failed. Each selection of External is a new one, counted in providerAsks, so
	// that what happens to an old one cannot end it. Guarded by mu.
	providerAsk, providerAsks uint64

	// aspState gives the daemon's state flags (asp.State*) for a 0xA6 External helper. It is set by
	// the boot code, which can see the voice and speaker packages this one cannot import.
	aspState atomic.Pointer[func() uint16]

	// seeded is the saved mute applied, once, before the first open. tookAt is when Android's audio service
	// was last stopped to take the device (stopDue), guarded by mu.
	seeded sync.Once
	tookAt time.Time

	// The hardware, taken by Start and let go by Close. Nil in between: the handle outlives the
	// device so that a restart can take it again without every listener being rebuilt.
	devMu sync.Mutex
	pcm   capture

	mu sync.Mutex

	// Resident External session: synchronized with final shared mono publish.
	aspParent        context.Context
	aspCurrent       *aspAttempt
	aspSelected      config.ASPMode
	aspActive        config.ASPMode
	aspLaunchWanted  bool
	aspRetries       int
	aspRetryAfter    time.Time
	aspNow           func() time.Time
	aspStopped       bool
	aspJobs          sync.WaitGroup
	aspOpen          func(context.Context, asp.Descriptor) (aspProcess, error)
	aspActiveChanged func(config.ASPMode)
	aspNotify        chan struct{} // wakes notifyASPActive; made with the first change
	listeners        map[int]*listener
	stamped          map[int]*stampedListener
	raw              map[int]chan []byte
	next             int

	// dropped counts frames a listener was too slow to take. It matters more than it looks: the
	// wake model is streaming, so a missing frame corrupts its state rather than just losing audio.
	dropped atomic.Uint64

	// rewiring says the next read failure is the handover in Rewire rather than a fault, so Run can
	// ask for a restart instead of reporting a crash. See the comment on service.ErrRestart.
	rewiring atomic.Bool

	history history

	// command is the command microphone's stream, nil on a board without one (command.go). Set in New.
	command *commandMic

	// mixer is read by the reader and replaced from Home Assistant, both under mu.
	mixer  Mixer
	mixing config.Mixing

	// cancel belongs to the reader alone. canceling is the switch, which anything may set, and is read
	// under mu with the mixer.
	cancel    *canceller
	canceling bool

	// leveler and wasLeveling belong to the reader alone; leveling is the switch, which anything may
	// set.
	leveler     *leveler
	wasLeveling bool
	leveling    atomic.Bool

	// levelHeld is until when the leveler's gain is held (HoldLevel), in nanoseconds after levelEpoch; the
	// reader compares it on every frame.
	levelHeld atomic.Int64

	// The same shape for the noise estimator, which also has state to throw away when it is turned off.
	denoiser *denoise.Stream
	// denoised is the denoiser's last frame before it was rounded, for the leveler (#662).
	denoised     []float32
	wasDenoising bool
	denoising    atomic.Bool

	// noise measures the room for the ambient noise sensor, while that is on.
	noise noiseMeter
	// standout measures how far speech stands out from the room, while something has asked for it.
	standout standout

	// Which way the loudest sound is, as a beam, or -1 until something asks. finder belongs to the
	// reader; wantFacing is how anything else asks it to look.
	finder *Beamformer
	// arrayFinder replaces finder where the array's geometry was measured (steered.go); facing then
	// holds tenths of a degree clockwise from segment 0 rather than a beam.
	arrayFinder *finder
	facing      atomic.Int32
	wantFacing  atomic.Bool
	// askedAt is when Facing was last asked, in Unix nanoseconds, and keep who keeps the measured
	// array's finder running regardless (KeepFacing).
	askedAt atomic.Int64
	keep    facingDemand
}

// SetMixing chooses how the microphones are combined. It takes effect on the next frame, and reports
// what it settled on, which differs from the request only when this build cannot do it.
func (s *Source) SetMixing(m config.Mixing) config.Mixing {
	mixer, settled := NewMixer(m)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.mixer, s.mixing = mixer, settled
	return settled
}

// Mixing is the combination in use.
func (s *Source) Mixing() config.Mixing {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mixing
}

// New makes the array without taking the hardware, so listeners can subscribe before there is
// anything to hear. Listen, Recent and the mixing setting work throughout; frames start at Start.
func New() *Source {
	mixer, mixing := NewMixer(config.Get().Microphone.Mixing)
	s := &Source{
		listeners:   map[int]*listener{},
		stamped:     map[int]*stampedListener{},
		aspSelected: config.ASPBuiltin,
		aspActive:   config.ASPBuiltin,
		aspOpen: func(ctx context.Context, d asp.Descriptor) (aspProcess, error) {
			return asp.Start(ctx, d)
		},
		raw:       map[int]chan []byte{},
		mixer:     mixer,
		mixing:    mixing,
		leveler:   newLeveler(),
		finder:    NewBeamformer(),
		cancel:    newBoardCanceller(),
		canceling: config.Get().Microphone.Cancel,
		denoiser:  denoise.NewStream(Rate),
	}
	s.finder.hold = 1
	s.facing.Store(-1)
	s.leveling.Store(config.Get().Microphone.Leveling)
	s.denoising.Store(config.Get().Microphone.Denoise)
	if commandCenter {
		s.command = newCommandMic()
	}
	if config.Get().Microphone.ASP == config.ASPExternal && providerOps.installed() {
		// Before the first open: a DSP may not get the microphones once echod has read them.
		s.aspSelected = config.ASPExternal
		s.askProviderLocked(true)
	}
	return s
}

var (
	once   sync.Once
	shared *Source
)

func init() {
	// After the speaker: both are held for the life of the process, and the playback path is the one
	// the vendor's own services fight over.
	component.Register(component.Hardware, Get(), component.Order(7),
		component.Supervise(service.Restart(time.Second, 30*time.Second), service.RetryStart()))
}

// Get is the array. There is one, and everything that wants frames subscribes to it.
func Get() *Source {
	once.Do(func() { shared = New() })
	return shared
}

func (s *Source) Name() string { return "capture" }

// Start takes the capture device, off Android if it got there first, the same way the speaker does.
func (s *Source) Start(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	stopped := s.aspStopped
	s.mu.Unlock()
	if stopped {
		return context.Canceled
	}
	// Before the device is opened, so that a unit whose mute is the daemon's own is already cutting
	// when the first frame arrives. The mute feature restores the same value later in the Device
	// phase; this is only about the frames captured before it gets there. See privacy.Seed.
	// Once: a start tried again later must not undo what the mute feature has set by then.
	s.seeded.Do(func() {
		saved := config.Get().Microphone
		privacy.Seed(saved.Muted || saved.MutedByButton)
	})

	err := s.open()
	if err == nil || !errors.Is(err, alsa.ErrBusy) || !s.mayTakeFromAndroid(time.Now()) {
		return err
	}

	slog.Warn("capture device busy, stopping "+MediaService+" to take it", "err", err)
	if err := prop.Stop(MediaService); err != nil {
		return err
	}
	defer func() {
		if err := prop.Start(MediaService); err != nil {
			slog.Error("restarting "+MediaService+" failed", "err", err)
		}
	}()

	for range acquireAttempts {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.mu.Lock()
		stopped := s.aspStopped
		s.mu.Unlock()
		if stopped {
			return context.Canceled
		}
		time.Sleep(acquireRetry)

		err = s.open()
		if err == nil {
			slog.Info("capture device acquired")
			return nil
		}
		if !errors.Is(err, alsa.ErrBusy) {
			return err
		}
	}
	return err
}

// androidStopEvery is the shortest time between two stops of Android's audio service to take the capture
// device from it. A start that keeps failing is tried again every 30 s (service.RetryStart), and each
// stop takes the vendor's audio down for the speaker too.
const androidStopEvery = time.Hour

// mayTakeFromAndroid is whether a busy device may be taken by stopping Android's audio service at now:
// only on Android, where there is such a service, and once in androidStopEvery.
func (s *Source) mayTakeFromAndroid(now time.Time) bool {
	return MediaService != "" && layout.OnAndroid() && s.stopDue(now)
}

// stopDue is whether androidStopEvery has gone by since it last said so.
func (s *Source) stopDue(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.tookAt.IsZero() && now.Sub(s.tookAt) < androidStopEvery {
		return false
	}
	s.tookAt = now
	return true
}

// Acquire is New and Start together, for a tool that wants the array for the length of one command.
func Acquire() (*Source, error) {
	s := New()
	if err := s.Start(context.Background()); err != nil {
		return nil, err
	}
	return s, nil
}

// capture is the hardware as the reader sees it: whole frames of Channels at Rate in S24_3LE, the
// microphones and then the loopback. On every board but one that is a single capture device as it
// comes (openPlain); see openDevice in the device files.
type capture interface {
	Read(buf []byte) (int, error)
	Close() error
}

func (s *Source) open() error {
	pcm, err := s.openProvider()
	provided := pcm != nil
	if err == nil && !provided {
		pcm, err = openDevice()
	}
	if err != nil {
		return fmt.Errorf("mic: opening capture: %w", err)
	}

	s.mu.Lock()
	if s.aspStopped {
		s.mu.Unlock()
		_ = pcm.Close()
		return context.Canceled
	}
	s.devMu.Lock()
	s.pcm = pcm
	s.devMu.Unlock()
	s.mu.Unlock()

	if !provided { // a provider sets up the converter itself
		afterOpen()
		s.atGain(config.Get().Microphone.Gain) // it may have been changed under a provider
	}
	s.startRawDump()
	s.reopenForProvider() // the selection may have changed meanwhile
	return nil
}

// device is the hardware, or nil when it is not held.
func (s *Source) device() capture {
	s.devMu.Lock()
	defer s.devMu.Unlock()
	return s.pcm
}

type listener struct {
	name    string
	ch      chan []int16
	dropped uint64
	told    uint64

	// fromMain is whether the next frame goes over from the main stream to the command microphone's
	// (wakeFromMain).
	fromMain bool
}

type stampedListener struct {
	name    string
	ch      chan StampedFrame
	dropped uint64
	told    uint64
}

// ListenStamped returns a channel of mono frames tagged with their monotonic history sample position
// and capture time, plus a function that stops the subscription.
func (s *Source) ListenStamped(name string) (<-chan StampedFrame, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := &stampedListener{name: name, ch: make(chan StampedFrame, 8)}
	id := s.next
	s.next++
	if s.stamped == nil {
		s.stamped = map[int]*stampedListener{}
	}
	s.stamped[id] = l

	return l.ch, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if was, ok := s.stamped[id]; ok {
			delete(s.stamped, id)
			close(was.ch)
			if lost := was.dropped - was.told; lost > 0 {
				slog.Warn("listener behind", "who", was.name, "frames", lost, "total", was.dropped)
			}
		}
	}
}

// Listen returns a channel of mono frames and a function that stops the subscription. The name is
// what a dropped frame is reported against.
func (s *Source) Listen(name string) (<-chan []int16, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listenLocked(name)
}

// listenLocked registers a listener with mu held, including while history is copied.
func (s *Source) listenLocked(name string) (<-chan []int16, func()) {
	l := &listener{name: name, ch: make(chan []int16, 8)}
	id := s.next
	s.next++
	s.listeners[id] = l

	return l.ch, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if was, ok := s.listeners[id]; ok {
			delete(s.listeners, id)
			close(was.ch)
			// A turn lasts seconds, so anything it lost would otherwise go unsaid.
			if lost := was.dropped - was.told; lost > 0 {
				slog.Warn("listener behind", "who", was.name, "frames", lost, "total", was.dropped)
			}
		}
	}
}

// ListenRaw returns a channel of interleaved frames, all nine channels as the hardware gives them.
// For characterising the array; the mono path is what detection and the pipeline use.
func (s *Source) ListenRaw() (<-chan []byte, func()) {
	ch := make(chan []byte, 8)

	s.mu.Lock()
	id := s.next
	s.next++
	s.raw[id] = ch
	s.mu.Unlock()

	return ch, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if c, ok := s.raw[id]; ok {
			delete(s.raw, id)
			close(c)
		}
	}
}

// Decode splits an interleaved frame into one slice per microphone, narrowed to 16 bits.
func Decode(raw []byte) [][]int16 { return decode(raw, 0, Mics) }

// Reference is the playback loopback, left and right. It is what was sent to the DAC rather than
// anything the microphones heard: bit exact, and decimated by the same hardware that decimates them,
// so it arrives already aligned with the microphones at their rate.
func Reference(raw []byte) [][]int16 { return decode(raw, RefFirst, Refs) }

func decode(raw []byte, first, n int) [][]int16 {
	frameBytes := Channels * Bits / 8

	frames := len(raw) / frameBytes
	out := make([][]int16, n)
	for c := range out {
		out[c] = make([]int16, frames)
	}
	for f := range frames {
		off := f * frameBytes
		for c := range out {
			at := off + (first+c)*3
			out[c][f] = int16(audio.DecodeS24LE3(raw[at:at+3]) >> 8)
		}
	}
	return out
}

// Run reads until ctx is canceled. It reads whether or not anyone is listening, because a stream
// left unread overruns and the hardware ring is only 160 ms deep.
func (s *Source) Run(ctx context.Context) error {
	pcm := s.device()
	if pcm == nil {
		if s.rewiring.Swap(false) {
			return fmt.Errorf("%w: the capture device was handed back on purpose", service.ErrRestart)
		}
		return errors.New("mic: the capture device is not held")
	}
	raw := make([]byte, FrameSamples*Channels*Bits/8)

	var overruns uint64
	report := time.NewTicker(dropReport)
	defer report.Stop()

	for {
		if err := ctx.Err(); err != nil {
			return nil
		}

		select {
		case <-report.C:
			s.reportDrops()
		default:
		}

		// The optional native tap is synchronous and finishes IPC before next Read.
		// Startup itself is asynchronous: stock frames continue while READY waits.
		s.mu.Lock()
		wantNative := !s.aspStopped && s.aspSelected == config.ASPExternal &&
			(s.aspCurrent != nil || (s.aspLaunchWanted && !s.aspClock().Before(s.aspRetryAfter)))
		s.mu.Unlock()
		var external *aspResponse
		var visit func(NativeBlock)
		if wantNative {
			_, paired := pcm.(captureReadWithNative)
			_, plain := pcm.(interface{ Config() alsa.Config })
			if !paired && !plain {
				s.failNative(errors.New("native capture unavailable on backend"))
			} else {
				visit = func(b NativeBlock) { external = s.captureNative(b) }
			}
		}
		// One SoftwareCut policy decision at the shared native/stock boundary.
		n, cut, err := readCaptured(pcm, raw, privacy.SoftwareCut, visit)
		if err != nil {
			// An invalid native descriptor must fail only External, not stock.
			// readCaptured returns an already valid stock frame if n > 0.
			if visit != nil && n > 0 && errors.Is(err, errNativeGeometry) {
				s.failNative(err)
				s.broadcastSelected(raw[:n], cut, nil)
				continue
			}
			if errors.Is(err, alsa.ErrOverrun) {
				if overruns++; overruns == 1 || overruns%100 == 0 {
					slog.Warn("capture overrun", "times", overruns)
				}
				continue
			}
			// The device was handed back on purpose and this read died with it, so ask to be
			// started again rather than reporting the handover as a failure.
			if s.rewiring.Swap(false) {
				return fmt.Errorf("%w: the capture device was handed back on purpose", service.ErrRestart)
			}
			if p, ok := pcm.(*providerCapture); ok {
				s.failProvider(p, err)
				return fmt.Errorf("%w: the capture provider stopped", service.ErrRestart)
			}
			return err
		}
		if p, ok := pcm.(*providerCapture); ok {
			external = p.response()
		}
		s.broadcastSelected(raw[:n], cut, external)
	}
}

// dropReport is how often a listener losing frames is said out loud. Nothing is logged while nothing
// is being lost.
const dropReport = 30 * time.Second

func (s *Source) reportDrops() {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, l := range s.listeners {
		since := l.dropped - l.told
		if since == 0 {
			continue
		}
		l.told = l.dropped
		slog.Warn("listener behind", "who", l.name, "frames", since,
			"per_second", float64(since)/dropReport.Seconds(), "total", l.dropped)
	}
	for _, l := range s.stamped {
		since := l.dropped - l.told
		if since == 0 {
			continue
		}
		l.told = l.dropped
		slog.Warn("listener behind", "who", l.name, "frames", since,
			"per_second", float64(since)/dropReport.Seconds(), "total", l.dropped)
	}
	s.command.reportDrops()
}

// broadcast hands the frame to every listener, dropping it for any that is behind. The mono mix is
// only computed when something wants it.
func (s *Source) broadcast(raw []byte) {
	s.broadcastWithCut(raw, privacy.SoftwareCut())
}

// broadcastWithCut shares the capture block's single SoftwareCut decision.
func (s *Source) broadcastWithCut(raw []byte, cut bool) {
	s.broadcastSelected(raw, cut, nil)
}

func (s *Source) broadcastSelected(raw []byte, cut bool, external *aspResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// A software-only mute cuts here, before anything reads the frame: what is not handed on cannot
	// be heard, kept or streamed.
	if cut {
		clear(raw)
	}

	// Everything downstream reads the same single channel, whichever way it was made: wake detection
	// and what Home Assistant transcribes should never disagree about what was heard.
	//
	// The recent history is kept whether or not anyone is listening: a wake word is only recognized
	// once it has been said, so by the time a turn starts, the words after it are already past.
	mics := Decode(raw)
	frame := mixFrame(s.mixer, raw, mics)

	// While something is playing, an echo canceled fixed path replaces the mix (cancelInput): the filter
	// learns a single acoustic path, and the beamformer would steer at the loudest thing in the room,
	// which during playback is the speaker being canceled. It runs whichever output is playing: the jack
	// is as often a powered speaker in the same room (AUX) as headphones, and where nothing in the room
	// hears the playback the filter finds no echo and passes the microphone through.
	echoing := false
	if s.canceling && s.cancel != nil {
		if canceled := s.cancel.apply(raw, cancelInput(s.mixer, mics, frame)); canceled != nil {
			echoing = true
			frame = canceled
			// The canceller still runs on a cut frame, but raw was cleared before it, the loopback
			// channel with it, so it soon goes idle; whatever it hands on there is never the
			// microphone (at most -estimate, the playback itself): a muted mic hands on silence.
			if cut {
				clear(frame)
			}
		}
	}

	// From here the frame belongs to whoever is handed it, so it is copied out of whatever produced
	// it. Both the canceller and the vendor beamformer return a buffer they overwrite on the next
	// frame, and the denoiser and the leveler below work in place, so without this a listener holding
	// a frame would find it turn into a later one: its channel is eight deep, and a wake engine a
	// frame or two behind would score the newest frame twice over and never see what it missed. That
	// is the wake word going unheard while music is playing, since canceling is on by default.
	//
	// One buffer a frame, shared by every listener, because listeners only read what they are given.
	// It is 640 bytes every 20 ms, next to the one Decode already allocates per microphone, so
	// a pool or a ring would save nothing worth measuring — and a ring would have to be sized against
	// how far behind a listener may fall, which is the thing this is fixing.
	frame = append([]int16(nil), frame...)

	// Before the noise reduction and the leveling, which would take the room out and put gain back on.
	s.noise.add(raw, frame)
	// Before the noise reduction, which would lower the floor it is measured against.
	held := s.LevelHeld()
	s.standout.add(frame, standoutLeast(s.leveler.leastNow()), held)

	s.findFacing(raw, mics)

	// After the echo canceller, so the estimator is not asked to learn the speaker as part of the
	// room, and before leveling, so the gain is not put back on a floor that has just been removed.
	var exact []float32
	if quiet := s.denoising.Load(); quiet {
		if cap(s.denoised) < len(frame) {
			s.denoised = make([]float32, len(frame))
		}
		exact = s.denoised[:len(frame)]
		s.denoiser.ApplyKeeping(frame, exact)
		s.wasDenoising = true
	} else if s.wasDenoising {
		s.denoiser.Forget()
		s.wasDenoising = false
	}

	// Turning leveling off throws away what it learned, so a room it has adapted badly to is
	// recovered by switching it off and on rather than by restarting anything.
	on := s.leveling.Load()
	if s.leveler.echoing && !echoing && on {
		slog.Info("mic leveler: echo canceling ended", "gain_db", fmt.Sprintf("%.1f", s.leveler.gainDB()),
			"speech_gain_db", fmt.Sprintf("%.1f", s.leveler.speechGainDB()), "held", held)
	}
	s.leveler.echoing, s.leveler.held = echoing, held
	switch {
	case on:
		s.leveler.applyFrom(frame, exact)
	default:
		// Measured even with the gain switched off, because how loud the room is has watchers of its
		// own: the ring can be set to react to it, and that should not depend on a setting about what
		// Home Assistant hears.
		if s.wasLeveling {
			s.leveler.forget()
		}
		if len(frame) > 0 {
			s.leveler.observe(frame)
		}
	}
	s.wasLeveling = on
	// Stock DSP and sensors above always process stock data; one final
	// synchronized selection governs all history, wake, STT and mono listeners.
	stock := frame
	frame = s.aspFrameLocked(external, frame)
	pos := s.remember(frame)
	spectrum.Mic.Push(frame)

	for _, l := range s.listeners {
		select {
		case l.ch <- frame:
		default:
			l.dropped++
			s.dropped.Add(1)
		}
	}
	if len(s.stamped) > 0 {
		sf := StampedFrame{Samples: frame, SamplePos: pos, At: time.Now()}
		for _, l := range s.stamped {
			select {
			case l.ch <- sf:
			default:
				l.dropped++
				s.dropped.Add(1)
			}
		}
	}

	if s.command != nil {
		_, beam := s.mixer.(*steered)
		own := beam && len(frame) > 0 && len(stock) > 0 && &frame[0] == &stock[0]
		s.publishCommand(raw, mics, cut, frame, own)
	}

	if len(s.raw) == 0 {
		return
	}

	// The reader reuses its buffer, so raw listeners get their own copy.
	interleaved := make([]byte, len(raw))
	copy(interleaved, raw)
	for _, ch := range s.raw {
		select {
		case ch <- interleaved:
		default:
		}
	}
}

// Dropped is how many frames a listener has missed.
func (s *Source) Dropped() uint64 {
	if s == nil {
		return 0
	}
	return s.dropped.Load()
}

// DroppedBy is how many frames the listeners of that name have missed, while they listen: another
// listener falling behind (a baby monitor on a slow link) is no hole in this one's frames.
func (s *Source) DroppedBy(name string) uint64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var n uint64
	for _, l := range s.listeners {
		if l.name == name {
			n += l.dropped
		}
	}
	for _, l := range s.stamped {
		if l.name == name {
			n += l.dropped
		}
	}
	if s.command != nil {
		for _, l := range s.command.listeners {
			if l.name == name {
				n += l.dropped
			}
		}
	}
	return n
}

// Close lets the device go. The Source stays usable and its listeners stay subscribed: Start can take
// the hardware again, which is how a restart works.
func (s *Source) Close() error {
	s.devMu.Lock()
	pcm := s.pcm
	s.pcm = nil
	s.devMu.Unlock()

	if pcm == nil {
		return nil
	}
	return pcm.Close()
}

// Mono takes the center microphone alone, narrowed from 24 bits to 16. The beamformed mix is what
// listeners get; this is for tools that need one microphone as it comes off the hardware.
func Mono(raw []byte) []int16 {
	frameBytes := Channels * Bits / 8

	out := make([]int16, len(raw)/frameBytes)
	for i := range out {
		o := i*frameBytes + CenterMic*3
		out[i] = int16(audio.DecodeS24LE3(raw[o:o+3]) >> 8)
	}
	return out
}

func captureDevice() (int, int, alsa.Config, error) {
	cfg := alsa.Config{Channels: Channels, Rate: Rate, Format: alsa.FormatS24_3LE,
		Bits: Bits, PeriodSize: period, Periods: periods}
	if layout.Octave() {
		// amzn-mt-spi-pcm requires the FPGA's 513-frame minimum period (period_bytes_min=13851),
		// 1..10 periods. The Source still consumes 20 ms application frames from this stream.
		cfg.PeriodSize, cfg.Periods = 513, 2
	}
	if id := namedCaptureCard(layout.Board, layout.CheckersMainline(), layout.SpotMainline(), layout.CrownMainline()); id != "" {
		card, device, found, err := alsa.FindPCM(id, "Microphones", true)
		if err != nil {
			return 0, 0, cfg, fmt.Errorf("mic: selecting capture: %w", err)
		}
		if found {
			// Match the FPGA's complete ring; application frames remain 20 ms. The Spot's 6.18
			// capture is the same amzn-spi driver as the Show 5's.
			cfg.PeriodSize, cfg.Periods = 257, 10
			return card, device, cfg, nil
		}
	}
	return Card, fallbackDevice(layout.ShowMainline() || layout.SpotMainline()), cfg, nil
}

// namedCaptureCard is the id of the card whose "Microphones" stream captureDevice finds by name, or
// empty where the board's own device number is used. The 2nd gen Show 5 looks on either kernel (only
// 6.18 names its card mt8163cronos); the Echo Spot only on 6.18, where its card is mt8163rook and the
// stream is hw:0,1 (on 4.9 it is device 22). The 1st gen Show 5 likewise only on 6.18, as
// mt8163checkers, and the 1st gen Show 8 as mt8163crown.
func namedCaptureCard(board string, checkersMainline, spotMainline, crownMainline bool) string {
	switch {
	case board == "cronos":
		return "mt8163cronos"
	case board == "checkers" && checkersMainline:
		return "mt8163checkers"
	case board == "rook" && spotMainline:
		return "mt8163rook"
	case board == "crown" && crownMainline:
		return "mt8163crown"
	}
	return ""
}
