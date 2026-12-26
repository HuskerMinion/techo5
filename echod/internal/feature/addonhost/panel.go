package addonhost

import (
	"bufio"
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// PanelDisplay is what the display implements for direct panel handoff ("panel1") and hardware
// video stream offload ("videostream1").
type PanelDisplay interface {
	TakePanel(id string, uid uint32) (addonapi.PanelLease, error)
	RevokePanel(id string)
	ReleasePanel(id string)
	SuspendPanelForVideo(id string, allow func() bool) error
	ResumePanelFromVideo(id string, allow func() bool)
	PanelVideoSuspendedFor(id string) bool
}

// SetPanel gives the host the display's side of direct panel handoff; on a device without a screen
// (a Dot), panel ops stay unavailable.
func (h *Host) SetPanel(pd PanelDisplay) {
	if pd == nil {
		h.srv.SetPanel(nil)
		h.srv.SetVideoStream(nil)
		return
	}
	if !hasScreen() {
		slog.Warn("addonhost: a panel was given to a device without a screen; add-ons are refused it")
		h.srv.SetPanel(nil)
		h.srv.SetVideoStream(nil)
		return
	}
	h.srv.SetPanel(&panelBridge{host: h, disp: pd})
	h.srv.SetVideoStream(&videoStreamBridge{disp: pd})
	voice.SetScreenTaken(func() bool { return h.PanelOwner() != "" || h.PanelTaking() != "" })
}

// PanelOwner is the id of the add-on that currently owns the display panel (panel.take), or "".
func (h *Host) PanelOwner() string { return h.srv.PanelOwner() }

// PanelTaking is the id of the add-on currently midway through panel.take, or "".
func (h *Host) PanelTaking() string { return h.srv.PanelTaking() }

// PanelReleasing reports whether a panel release is currently in flight.
func (h *Host) PanelReleasing() bool { return h.srv.PanelReleasing() }

// Occupying is the id of the add-on holding the screen (screen.hold) or owning the panel (panel.take),
// or "" when none does.
func (h *Host) Occupying() string {
	if id := h.srv.Holding(); id != "" {
		return id
	}
	return h.srv.PanelOwner()
}

// ReleasePanel ends an add-on's panel lease from the device side (id "" ends whichever add-on owns
// the panel), answering the id whose lease ended, or "".
func (h *Host) ReleasePanel(id, reason string) string {
	return h.srv.ReleasePanel(id, reason)
}

// PanelTouch forwards a calibrated touch contact in upright visible coordinates to id while it owns
// the panel.
func (h *Host) PanelTouch(id string, finger int, phase string, x, y int) bool {
	return h.srv.PanelTouch(id, finger, phase, x, y)
}

// PanelKey forwards a mapped hardware button ("back") to id while it owns the panel.
func (h *Host) PanelKey(id, key string) bool {
	return h.srv.PanelKey(id, key)
}

// PanelInput forwards the updated list of lent Bluetooth HID event nodes to id while it owns the panel.
func (h *Host) PanelInput(id string, inputs []addonapi.PanelInput) bool {
	return h.srv.PanelInput(id, inputs)
}

// actionClaimed reports whether an Action button event is claimed for an add-on owning the panel:
// a short tap becomes PanelKeyBack, while a hold stays the device's voice button.
func (h *Host) actionClaimed(e buttons.Event) bool {
	return e.Name == buttons.Action && e.Kind == buttons.Tap && h.PanelOwner() != ""
}

type panelBridge struct {
	host *Host
	disp PanelDisplay
}

var _ serve.Panel = (*panelBridge)(nil)

func (b *panelBridge) Take(id string, uid uint32) (addonapi.PanelLease, error) {
	if !addons.IsAddonUID(uid) {
		return addonapi.PanelLease{}, addonapi.Errorf(addonapi.CodeDenied, "panel.take requires an unprivileged add-on user")
	}
	return b.disp.TakePanel(id, uid)
}

var (
	preemptGrace = 500 * time.Millisecond
	preemptPoll  = 25 * time.Millisecond
	drmWaitAfter = 200 * time.Millisecond
	panelProcDir = "/proc"
)

func (b *panelBridge) Release(id string, uid uint32, _ bool) {
	// Restore root ownership on /dev/dri/* and /dev/fb* before closing/killing any lingering descriptors
	// so a child loop cannot reopen a panel node mid-cleanup, and enforce descriptor release on voluntary
	// panel.release as well as preemption.
	b.disp.RevokePanel(id)
	if addons.IsAddonUID(uid) {
		ensurePanelReleased(uid)
	}
	b.disp.ReleasePanel(id)
}

func (b *panelBridge) AudioStream(ctx context.Context, id string, r io.Reader) {
	runPanelAudio(ctx, id, r, panelQuiet, 0, nil)
}

var panelQuiet = func() bool { return config.Quiet() }

// ensurePanelReleased waits up to preemptGrace for uid's processes to close /dev/dri/card* and
// /dev/fb* (and unmap any shared framebuffer mappings), and kills any process of uid still holding
// one after that so neither DRM master nor a MAP_SHARED fbdev client survives release.
func ensurePanelReleased(uid uint32) {
	if !addons.IsAddonUID(uid) {
		return
	}
	pids := panelHolderPIDs(uid)
	if len(pids) == 0 {
		return
	}
	deadline := time.Now().Add(preemptGrace)
	for time.Now().Before(deadline) {
		time.Sleep(preemptPoll)
		pids = panelHolderPIDs(uid)
		if len(pids) == 0 {
			return
		}
	}
	for _, pid := range pids {
		if !procHasUID(filepath.Join(panelProcDir, strconv.Itoa(pid), "status"), uid) {
			continue
		}
		slog.Warn("addonhost: killing process still holding panel device on preemption", "uid", uid, "pid", pid)
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	end := time.Now().Add(drmWaitAfter)
	for time.Now().Before(end) && len(panelHolderPIDs(uid)) > 0 {
		time.Sleep(preemptPoll)
	}
}

// isPanelDeviceTarget is whether target is a node Yield hands an add-on (screen/handoff.go): a DRM card,
// a render node (renderD*, the GPU's on a Skylight with panfrost), a framebuffer or an input node, so
// a process still holding one after Reclaim is stopped.
func isPanelDeviceTarget(target string) bool {
	return strings.HasPrefix(target, "/dev/dri/card") ||
		strings.HasPrefix(target, "/dev/dri/renderD") ||
		strings.HasPrefix(target, "/dev/fb") ||
		strings.HasPrefix(target, "/dev/graphics/fb") ||
		strings.HasPrefix(target, "/dev/input/event")
}

func panelHolderPIDs(uid uint32) []int {
	if !addons.IsAddonUID(uid) {
		return nil
	}
	entries, err := os.ReadDir(panelProcDir)
	if err != nil {
		return nil
	}
	var out []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 1 {
			continue
		}
		dir := filepath.Join(panelProcDir, e.Name())
		if !procHasUID(filepath.Join(dir, "status"), uid) {
			continue
		}
		if procHoldsPanelFD(filepath.Join(dir, "fd")) || procMapsPanelDevice(filepath.Join(dir, "maps")) {
			out = append(out, pid)
		}
	}
	return out
}

func procHoldsPanelFD(fdDir string) bool {
	fds, err := os.ReadDir(fdDir)
	if err != nil {
		return false
	}
	for _, fd := range fds {
		target, err := os.Readlink(filepath.Join(fdDir, fd.Name()))
		if err == nil && isPanelDeviceTarget(target) {
			return true
		}
	}
	return false
}

func procMapsPanelDevice(mapsPath string) bool {
	f, err := os.Open(mapsPath)
	if err != nil {
		return false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 6 && isPanelDeviceTarget(fields[len(fields)-1]) {
			return true
		}
	}
	return false
}

func procHasUID(statusPath string, want uint32) bool {
	f, err := os.Open(statusPath)
	if err != nil {
		return false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok || k != "Uid" {
			continue
		}
		for _, field := range strings.Fields(v) {
			if n, err := strconv.ParseUint(field, 10, 32); err == nil && uint32(n) == want {
				return true
			}
		}
		return false
	}
	return false
}

// panelRingFrames is ~85 ms of 48 kHz stereo PCM (4096 stereo frames = 8192 int16 samples), keeping
// A/V latency tight while absorbing scheduler jitter.
const (
	panelRingFrames  = 4096
	panelRingSamples = panelRingFrames * speaker.Channels
	panelChunkFrames = speaker.Rate / 50 // 20 ms = 960 stereo frames
)

type panelAudio struct {
	quiet func() bool
	// tell is audio.play's: it hears whether the stream is held (audio.state). nil for a panel's audio.
	tell   func(held bool)
	tellMu sync.Mutex // keeps what tell hears in the order it happened
	told   bool

	mu         sync.Mutex
	ring       [panelRingSamples]int16
	rpos       int
	count      int
	held       bool
	paused     bool // held for a turn or a ring, Music during a turn set to Pause
	duckDB     int
	lowerDB    int
	gainVal    float32
	lastRender time.Time
	closed     bool

	// track is audio.play's: what the add-on says it plays, which follows who has the speaker, and whose
	// silence holds the stream back (nowplaying.go). nil for a panel's audio.
	track *track

	space chan struct{}
}

var (
	_ speaker.Producer = (*panelAudio)(nil)
	_ speaker.Lowerer  = (*panelAudio)(nil)
	_ speaker.Source   = (*panelAudio)(nil)
)

var (
	attachPanelAudio = func(pa *panelAudio) {
		speaker.Sound().Backgrounds().Took(pa)
		pa.mu.Lock()
		held := pa.held || pa.closed
		pa.mu.Unlock()
		if !held {
			speaker.Get().Attach(pa)
		}
	}
	detachPanelAudio = func(pa *panelAudio) {
		speaker.Get().Detach(pa)
		speaker.Sound().Backgrounds().Gave(pa)
	}
)

func newPanelAudio(quiet func() bool) *panelAudio {
	return &panelAudio{
		quiet:   quiet,
		gainVal: 1,
		space:   make(chan struct{}, 1),
	}
}

// runPanelAudio plays r until it ends. With idle above 0, a stream that sends nothing for that long
// gives the speaker back, so what it stood down carries on, and takes it again with its next audio.
// With tell set, a held stream keeps its place however long it is quiet: it was asked to wait.
func runPanelAudio(ctx context.Context, _ string, r io.Reader, quiet func() bool, idle time.Duration, tell func(bool)) {
	pa := newPanelAudio(quiet)
	pa.tell = tell
	pa.run(ctx, r, idle)
}

func (pa *panelAudio) run(ctx context.Context, r io.Reader, idle time.Duration) {
	var mu sync.Mutex // attached and reads, between this loop and the idle timer
	attached, draining := false, false
	reads := 0
	done := make(chan struct{})
	var release func(read int, waited bool)
	release = func(read int, waited bool) {
		mu.Lock()
		told := false
		defer func() {
			mu.Unlock()
			if told {
				// After the lock, as the stream's end does: telling the add-on never holds up the reads.
				pa.report()
			}
		}()
		if !attached || read != reads {
			return
		}
		if pa.tell != nil {
			// Held, or just given back: a full idle time again before the place is given up.
			if held := pa.isHeld(); held || waited {
				time.AfterFunc(idle, func() { release(read, held) })
				return
			}
		}
		attached = false
		detachPanelAudio(pa)
		// Off the arbiter's stack, a hold on it is never lifted; a retake during one is stood down anew.
		pa.mu.Lock()
		pa.held, pa.paused = false, false
		pa.mu.Unlock()
		// Within the lock: audio that comes just now takes the speaker after this, not before.
		pa.track.quiet(false)
		// A hold that came between the check above and the detach was told; nothing will lift it now
		// the stream is off the stack, so the add-on is told it is not held.
		told = true
	}
	defer func() {
		close(done)
		pa.mu.Lock()
		pa.closed = true
		pa.mu.Unlock()
		defer pa.track.quiet(true)
		defer pa.report()
		mu.Lock()
		defer mu.Unlock()
		reads++
		if attached {
			detachPanelAudio(pa)
		}
	}()

	startFallbackDrain := func() {
		// If the speaker hardware loop is not running (e.g. in tests), drain at 48 kHz wall-clock pace
		// so writers never stall indefinitely.
		go func() {
			tick := time.NewTicker(20 * time.Millisecond)
			defer tick.Stop()
			var discard [panelChunkFrames * speaker.Channels]int16
			for {
				select {
				case <-done:
					return
				case <-ctx.Done():
					return
				case <-tick.C:
					pa.mu.Lock()
					idle := pa.lastRender.IsZero() || time.Since(pa.lastRender) > 60*time.Millisecond
					pa.mu.Unlock()
					if idle {
						pa.drain(discard[:], true)
					}
				}
			}
		}()
	}

	raw := make([]byte, panelChunkFrames*speaker.Channels*2)
	samples := make([]int16, panelChunkFrames*speaker.Channels)
	for {
		var quietFor *time.Timer
		if idle > 0 {
			read := reads
			quietFor = time.AfterFunc(idle, func() { release(read, false) })
		}
		n, err := readPCMChunk(r, raw)
		if quietFor != nil {
			quietFor.Stop()
		}
		if n > 0 {
			mu.Lock()
			reads++ // a timer that already fired is for the read before
			if !attached {
				attached = true
				pa.track.adopt()
				attachPanelAudio(pa)
				pa.track.look()
			}
			mu.Unlock()
			if !draining {
				draining = true
				startFallbackDrain()
			}
			ns := n / 2
			for i := range ns {
				samples[i] = int16(binary.LittleEndian.Uint16(raw[2*i:]))
			}
			if !pa.writeSamples(ctx, samples[:ns]) {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// readPCMChunk reads a whole multiple of 4 bytes (one stereo S16_LE frame) up to len(buf).
func readPCMChunk(r io.Reader, buf []byte) (int, error) {
	n, err := r.Read(buf)
	rem := n % 4
	if rem == 0 || err != nil {
		return n - rem, err
	}
	need := 4 - rem
	m, err2 := io.ReadFull(r, buf[n:n+need])
	n += m
	return n - (n % 4), err2
}

func (pa *panelAudio) writeSamples(ctx context.Context, samples []int16) bool {
	for len(samples) > 0 {
		pa.mu.Lock()
		if pa.closed {
			pa.mu.Unlock()
			return false
		}
		free := panelRingSamples - pa.count
		// Keep stereo pairs aligned.
		free &^= 1
		if free > 0 {
			take := min(free, len(samples))
			wpos := (pa.rpos + pa.count) % panelRingSamples
			first := min(take, panelRingSamples-wpos)
			copy(pa.ring[wpos:wpos+first], samples[:first])
			if first < take {
				copy(pa.ring[:take-first], samples[first:take])
			}
			pa.count += take
			samples = samples[take:]
			pa.mu.Unlock()
			continue
		}
		pa.mu.Unlock()

		select {
		case <-ctx.Done():
			return false
		case <-pa.space:
		}
	}
	return true
}

func (pa *panelAudio) Render(_ uint64, out []int16) {
	pa.mu.Lock()
	pa.lastRender = time.Now()
	pa.mu.Unlock()
	pa.drain(out, false)
}

func (pa *panelAudio) drain(out []int16, silentOnly bool) {
	silent := silentOnly || (pa.quiet != nil && pa.quiet())
	pa.mu.Lock()
	if pa.held || pa.paused || (pa.track != nil && pa.track.silenced.Load()) {
		silent = true
	}
	gain := pa.gainVal
	take := min(len(out)&^1, pa.count)
	if take > 0 {
		first := min(take, panelRingSamples-pa.rpos)
		if !silent {
			copyScaled(out[:first], pa.ring[pa.rpos:pa.rpos+first], gain)
			if first < take {
				copyScaled(out[first:take], pa.ring[:take-first], gain)
			}
		}
		pa.rpos = (pa.rpos + take) % panelRingSamples
		pa.count -= take
	}
	pa.mu.Unlock()

	if silent {
		clear(out)
	} else if take < len(out) {
		clear(out[take:])
	}
	if take > 0 {
		select {
		case pa.space <- struct{}{}:
		default:
		}
	}
}

func copyScaled(dst, src []int16, gain float32) {
	if gain == 1 {
		copy(dst, src)
		return
	}
	for i, s := range src {
		dst[i] = int16(max(math.MinInt16, min(float64(s)*float64(gain), math.MaxInt16)))
	}
}

func (pa *panelAudio) Suspend() {
	pa.mu.Lock()
	pa.held = true
	pa.mu.Unlock()
	pa.report()
	pa.track.look()
}

func (pa *panelAudio) Resume() {
	pa.mu.Lock()
	pa.held = false
	closed := pa.closed
	pa.mu.Unlock()
	pa.report()
	if !closed {
		resumePanelAudio(pa)
	}
	pa.track.look()
}

var resumePanelAudio = func(pa *panelAudio) { speaker.Get().Attach(pa) }

// Duck lowers the stream. An audio.play add-on set to pause under a turn is held instead, as the
// device's own stream is (media.Stream.Duck).
func (pa *panelAudio) Duck(db int) {
	pa.mu.Lock()
	switch {
	case db >= 0:
		pa.paused, pa.duckDB = false, 0
	case pa.tell != nil && config.Get().Media.OnTurn == config.OnTurnPause:
		pa.paused = true
	default:
		pa.duckDB = db
	}
	pa.updateGainLocked()
	pa.mu.Unlock()
	pa.report()
}

func (pa *panelAudio) isHeld() bool {
	pa.mu.Lock()
	defer pa.mu.Unlock()
	return !pa.closed && (pa.held || pa.paused)
}

// report passes a change of held on to tell.
func (pa *panelAudio) report() {
	if pa.tell == nil {
		return
	}
	pa.tellMu.Lock()
	defer pa.tellMu.Unlock()
	if held := pa.isHeld(); held != pa.told {
		pa.told = held
		pa.tell(held)
	}
}

func (pa *panelAudio) Lower(db int) {
	pa.mu.Lock()
	pa.lowerDB = min(db, 0)
	pa.updateGainLocked()
	pa.mu.Unlock()
}

func (pa *panelAudio) updateGainLocked() {
	total := pa.duckDB + pa.lowerDB
	if total >= 0 {
		pa.gainVal = 1
		return
	}
	pa.gainVal = float32(math.Pow(10, float64(total)/20))
}

func (pa *panelAudio) Requeue() {}
