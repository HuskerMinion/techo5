//go:build dot && lidar

package speaker

import (
	"log/slog"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
	"github.com/HuskerMinion/techo5/echod/internal/lib/bootreason"
)

// lidar's kernel driver leaves the speaker amplifier powered through a restart, and the codec resetting
// under it pops loudly. Routing the output away from the speaker powers the amplifier down first, muted,
// as the driver does on any change of route.
func init() {
	bootreason.BeforeReboot(func() {
		m, err := alsa.OpenMixer(Card)
		if err != nil {
			slog.Warn("speaker: no mixer to quiet the amplifier before restarting", "err", err)
			return
		}
		defer m.Close()
		if err := m.SetEnum("Output Route", "Line Out"); err != nil {
			slog.Warn("speaker: could not quiet the amplifier before restarting", "err", err)
			return
		}
		time.Sleep(200 * time.Millisecond)
	})
}
