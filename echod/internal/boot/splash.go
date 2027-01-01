package boot

import (
	"context"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// waitWalk is how long the ring walks after a start while Home Assistant has not connected: long
// enough to say "starting, not connected yet", not so long that a device used without Home Assistant
// walks for as long as it is on (techo5-dot#39).
const waitWalk = 5 * time.Minute

// walkFor is waitWalk, or none at all when the setup page's switch has left it out.
func walkFor() time.Duration {
	if config.Get().Ring.NoWaitWalk {
		return 0
	}
	return waitWalk
}

// Some boards can pair a phone before Home Assistant connects.
var watchPhonePairing func(stop context.CancelFunc) func()

// startSplash runs the boot animation and lets go of the ring once the device can actually answer.
//
// Not a service: it finishes, and nothing waits on it or restarts it. It holds the boot claim, which
// outranks everything, so nothing has to be withheld while it runs — the light entity and the saved
// volume can arrive whenever they like and sit underneath until the claim goes away.
//
// It follows the ring effects as the update ring does (splashLook): with every one of them None there
// is no splash and no claim at all, unless the device still needs setting up.
func startSplash(ctx context.Context, leds *led.Driver, ready, setup func() bool) {
	look := splashLook(config.Get(), leds.Quiet)
	if !showSplash(look, setup) {
		return
	}
	safe.Go("splash", func() {
		if watchPhonePairing != nil {
			wait, stop := context.WithCancel(ctx)
			defer stop()
			unsubscribe := watchPhonePairing(stop)
			defer unsubscribe()
			ctx = wait
		}
		claim := leds.Claim(led.PriorityBoot)
		defer claim.Release()

		// Buffered and sent to without blocking, so finishing cannot wedge the driver.
		done := make(chan struct{}, 1)
		claim.Show(led.Content{Animate: func(actx context.Context, r *led.Ring) error {
			err := led.Splash(actx, r, ready, setup, walkFor(), look)
			select {
			case done <- struct{}{}:
			default:
			}
			return err
		}})

		select {
		case <-done:
		case <-ctx.Done():
		}
	})
}

// splashLook is what the ring effects chosen make of the boot splash (techo5-dot#134), as for the
// update ring: dark, with neither the walk nor the comet, when every ring effect is None
// (config.RingEffectsNone), and dimmed in quiet hours, which quiet reports, at the scale every status
// indication dims to.
func splashLook(c config.Config, quiet func() bool) led.SplashLook {
	return led.SplashLook{Dark: wakeword.RingEffectsNone(c), Quiet: quiet}
}

// showSplash is whether the splash has anything to show: always, unless it is dark, when only first
// run's orange is left, for a device that needs setting up.
func showSplash(look led.SplashLook, setup func() bool) bool {
	return !look.Dark || (setup != nil && setup())
}
