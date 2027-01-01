package echod

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/HuskerMinion/techo5/echod/internal/android/logd"
	"github.com/HuskerMinion/techo5/echod/internal/boot"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/privacy"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hwdog"
	"github.com/HuskerMinion/techo5/echod/internal/lib/panelctl"
	"github.com/HuskerMinion/techo5/echod/internal/lib/profile"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/update"
)

func newRunCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "run",
		Short: "Run the device agent",
		Long: "Plays the boot animation, then stays resident. echod is installed in place of\n" +
			"Amazon's ledcontroller service, so init starts it from on post-fs-data and\n" +
			"restarts it if it exits, and nothing else drives the ring.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			h := logd.NewHandler(layout.LogTag, cmd.ErrOrStderr())
			defer h.Close()
			slog.SetDefault(slog.New(h))
			// Every package has initialized by now: the panel's control line may hand on what the app
			// has said (panelctl.Ready). On a device that is not a panel nothing ever dialed it.
			panelctl.Ready()
			// The board's codename for the login banner (/etc/profile.d/techo5-banner.sh): the kernel
			// does not name every board (the Spot's says only mt8163). In /run, so nothing is written
			// to flash; not on Android, which has no login shell of ours.
			if !layout.OnAndroid() {
				_ = os.MkdirAll("/run/techo5", 0o755)
				_ = os.WriteFile("/run/techo5/board", []byte(layout.Board+"\n"), 0o644)
			}

			// init discards our stderr, so a panic would otherwise vanish and look like a silent
			// restart. Log it, then let it kill the process as it would have.
			defer func() {
				if r := recover(); r != nil {
					slog.Error("panic", "panic", r, "stack", string(debug.Stack()))
					h.Close()
					panic(r)
				}
			}()

			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			signal.Ignore(syscall.SIGHUP)

			// The hardware watchdog is fed from here on the MediaTek screen boards, so a daemon that
			// freezes restarts the board (hwdog). Released on purpose below, after the daemon stops.
			// Not under the rescue boot (TECHO5_RESCUE, tools/linux/init): it starts the daemon once with
			// nothing to start it again, so a crash would reset the board and close the rescue's SSH.
			if !layout.OnAndroid() && hwdogBoard(layout.Board) && os.Getenv("TECHO5_RESCUE") == "" {
				stopDog, secs, err := hwdog.Start()
				if err != nil {
					slog.Warn("hardware watchdog not fed", "err", err)
				} else {
					slog.Info("hardware watchdog fed by the daemon", "timeout_s", secs)
					defer stopDog()
				}
			}

			safe.Go("profile", func() { profile.Watch(ctx) })
			// This process holds the mute; the CLI's tools that open the capture do not.
			privacy.HoldTheMute()
			// Amazon's wake files an update has in memory go back to the store before the daemon ends: begun as
			// it is told to, and waited for below.
			context.AfterFunc(ctx, update.FinishWakeAside)
			err := boot.Run(ctx)
			update.FinishWakeAside()
			// A stepper held on the screen as the daemon stops keeps its steps (config.HoldWrites).
			config.Flush()
			return err
		},
	}

	return c
}

// hwdogBoard is whether the daemon feeds board's hardware watchdog: the MT8163 screen boards, whose
// vendor kernel lets the watchdog go on a magic close (nowayout off), amber, whose kernel has the
// msm8953 APSS watchdog (qcom_wdt, 31 s at most, nowayout off), and lidar on mainline (mtk_wdt, 31 s,
// nowayout off). Others keep the kernel feeding.
func hwdogBoard(board string) bool {
	switch board {
	case "cronos", "checkers", "crown", "rook", "amber", "lidar":
		return true
	}
	return false
}
