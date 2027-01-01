// Package boot brings the device up.
//
// It owns what echod is made of and in what order: which hardware is taken, which parts are
// supervised, and what is only needed once at start-up. The command line's job is to parse flags and
// call Run.
package boot

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/android/prop"
	"github.com/HuskerMinion/techo5/echod/internal/android/setup"
	"github.com/HuskerMinion/techo5/echod/internal/asp"
	"github.com/HuskerMinion/techo5/echod/internal/component"
	_ "github.com/HuskerMinion/techo5/echod/internal/component/all"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/firstrun"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/notify"
	"github.com/HuskerMinion/techo5/echod/internal/feature/ring"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/camera"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
	"github.com/HuskerMinion/techo5/echod/internal/lib/tlsskip"
	"github.com/HuskerMinion/techo5/echod/internal/service"
	"github.com/HuskerMinion/techo5/echod/internal/update"
)

// Run brings everything up and stays until ctx is canceled.
//
// Hardware that cannot be taken is logged and left out: a device with no speaker still answers, and
// nothing here is worth refusing to start over.
func Run(ctx context.Context) error {
	slog.Info("echod starting", "version", layout.Version, "board", layout.Board,
		"pid", os.Getpid(), "uid", os.Getuid(), "context", selinuxContext())
	if layout.BoardDoubt != "" {
		slog.Error(layout.BoardDoubt)
	}

	_ = prop.Set(layout.StartedProp, fmt.Sprintf("%.2f", metrics.Uptime()))
	_ = prop.Set(layout.StateProp, "starting")

	// What this process was told, put where everything else reads its settings from, so nothing has to
	// be handed a struct to find out what the device is called or where it listens. Before anything
	// else: the components were built during init and read this the moment they are asked to restore.
	// A reset for someone else asked for at the last run wipes the name first, so the device comes
	// back named from its MAC rather than announcing the old home's name until the next restart.
	firstrun.BeforeConfig()
	config.Started(config.Device{
		Name: name(),
		Addr: listenAddr(),
	})
	if err := config.LoadError(); err != nil {
		slog.Error("reading the saved config failed, continuing with defaults", "err", err)
	}
	// Whether this device was set up before first run existed, looked at once, before anything asks
	// whether first run is pending.
	firstrun.Settle()
	// Where the root certificates are found, before anything can connect: crypto/x509 reads them at the
	// first certificate checked and never again, and restoring the components below can already reach
	// out. After Settle, whose wipe is the one a gift install gets, so a certificate authority the last
	// home saved is not trusted on the new home's first start. Nothing above connects.
	setup.ApplyRoots()

	// Before any hardware: an update that was installed and never settled either gets its turn here or
	// sends the device round for another boot, where something outside this binary can put the old one
	// back.
	_, rebooting := update.Start()
	if rebooting {
		slog.Warn("waiting for the reboot rather than taking the hardware")
		return nil
	}

	// The boot hooks are what undoes a bad update, so they are kept current by the running binary rather
	// than only by an install. Writes nothing when nothing differs.
	update.Ensure()

	// A Dot 4 on 6.18 keeps its slots as images: an update cut between its durable writes is classified under
	// the update lock (a pending switch is left for the owner to resume or cancel, never decided here). Does
	// nothing on any other board or store.
	update.ReconcileImage(ctx)

	// restarting is the reason echod is going away, and empty means it is not.
	var restarting string

	// The boot animation runs until Home Assistant has a pipeline listening, which is the point the
	// device can actually answer. It only takes a claim, so it can be asked for before the ring is up.
	startSplash(ctx, led.Get(), voice.Get().Ready, firstrun.Pending)

	// Everything the device remembers, put back in the order the components registered and before
	// anything is listening: how the device behaves is not Home Assistant's business. Silent —
	// restoring is not an event, so nothing chimes and nothing reaches the logbook.
	restoreComponents(component.Default(), config.Get())
	// After the restore, which can settle a saved effect this version no longer has to None.
	keepRingDarkFile()
	slog.Info("state restored")

	// A language split into variants left its devices saved under the old key: whoever set it chose
	// the old content on purpose, and wakes up in it under the variant's own key. Since many set it
	// taking the closest thing on the menu, the device says once, in the language it woke up in,
	// that the menu's new one can be chosen too — and waits to be tapped rather than spending its
	// one telling on an empty room: a device that updated through the night says it in the morning,
	// when the card waits dark until somebody wakes the screen. The move is put on disk with it, so
	// no second boot says it again.
	if announce := config.LanguageAnnounce(); announce != "" {
		lang := config.Get().Screen.Language
		if err := notify.Get().Notify(fmt.Sprintf(locale.Text(lang, "screen_language_now_variant_s"), announce),
			locale.Text(lang, "screen_language"), "mdi:translate", "off", "", "", 0); err != nil {
			slog.Warn("the new-variant notice could not go up", "err", err)
		}
		if err := config.Set().Screen().LanguageMoved(true); err != nil {
			slog.Warn("the language move could not be saved", "err", err)
		}
	}

	group := service.New()
	component.Default().AddTo(group)

	slog.Info("resident")
	_ = prop.Set(layout.StateProp, "resident")

	err := run(ctx, group, &restarting)

	slog.Info("stopping", "restarting", restarting)
	// A stop on purpose is not a failed trial; a crash never reaches here.
	update.Stopped()
	_ = prop.Set(layout.StateProp, "stopped")
	return err
}

// restoreComponents puts the saved "Skip certificate checks" switch in force before any component is
// restored: diag restores late (Network phase, order 90), and earlier ones such as home (Device phase,
// order 36) start downloads from their Restore (#953).
func restoreComponents(reg *component.Registry, c config.Config) {
	tlsskip.Set(c.Diag.InsecureTLS)
	reg.Restore(c)
}

// closeCamera puts the camera's sensor away before the daemon goes; a variable so a test can watch it.
var closeCamera = func() { camera.Get().Close(2 * time.Second) }

// run keeps everything going until the context is done or something asks to be restarted, and reports
// which it was through restarting.
//
// A restart cancels the same context a shutdown does, so the services unwind the way they always do:
// the speaker gating the amplifier before it lets go of the device is what keeps a restart from ending
// in a pop, and there is no separate path here that could forget to do it.
//
// The camera goes before all of them, which is why their context does not follow ctx by itself: a screen
// being let go of can log memory faults of its own, and a camera still streaming then takes them for its.
func run(ctx context.Context, group *service.Group, restarting *string) error {
	inner, stop := context.WithCancel(context.WithoutCancel(ctx))
	defer stop()
	resident := mic.Get()
	resident.BindASP(inner)
	resident.SetASPState(aspStateFlags)
	// Required-service early errors enter Group.stop without ctx cancellation;
	// the hook cancels a blocked exchange BEFORE Group waits for Run.
	group.SetBeforeWait(resident.StopASP)
	defer resident.WaitASP() // only after Group's capture wait

	done := make(chan error, 1)
	go func() { done <- group.Run(inner) }()

	select {
	case err := <-done:
		closeCamera()
		resident.StopASP()
		return err
	case <-ctx.Done():
		closeCamera()
		stop()
		resident.StopASP()
		return <-done
	case why := <-update.Wanted():
		*restarting = why
		slog.Info("restarting", "why", why)

		// Something is coming back, so the ring says so rather than going dark for the gap.
		led.Get().HoldOnStop(restartHold(config.Get()))

		closeCamera()
		stop()
		resident.StopASP()
		return <-done
	}
}

// restartHold is the color the ring holds while echod is gone for a restart: the update teal, or dark
// when every ring effect is None (config.RingEffectsNone), so a ring kept dark on purpose is not lit by
// a restart (techo5-dot#134). In quiet hours the driver dims what is held.
func restartHold(c config.Config) led.Color {
	if wakeword.RingEffectsNone(c) {
		return led.Color{}
	}
	return led.UpdateColor
}

// selinuxContext is the domain echod is running in, which decides what it may touch. Logging it makes
// a permission failure obvious: as the ledcontroller service it runs in init's domain, and anywhere
// else it will not reach the hardware.
func selinuxContext() string {
	b, err := os.ReadFile("/proc/self/attr/current")
	if err != nil {
		return "unknown"
	}
	return strings.TrimRight(string(b), "\x00\n")
}

// aspStateFlags is what a 0xA6 External ASP helper is told with each exchange. It lives here because
// the mic package cannot import the voice, media and speaker packages that know. The first two bits
// are the add-on mic frame's (addonhost micFrameFlags); replying is the turn's reply phase or an
// answer or announcement being said.
func aspStateFlags() uint16 {
	var f uint16
	if speaker.Get().Sounding() || speaker.Sound().Busy() || ring.IsSounding() {
		f |= asp.StateSpeakerPlaying
	}
	v := voice.Get()
	if v.Busy() {
		f |= asp.StateVoiceTurn
	}
	if v.Listening() {
		f |= asp.StateListening
	}
	if v.Replying() || media.Get().Speaking() {
		f |= asp.StateReplying
	}
	return f
}
