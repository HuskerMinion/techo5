package firmware

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/feature/feedback"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/update"
)

// Making room for an update, on an Echo Dot that keeps Fire OS: a press removes Fire OS's voice prompts,
// which TECHO5 has no use for. The update that does not fit names this button and the size; pressing it
// is the owner's consent, and nothing here is ever pressed by the daemon.

// removePrompts is swapped out in tests.
var removePrompts = update.RemoveFireOSPrompts

func (u *Firmware) buildPrompts() {
	u.prompts = &esphome.Button{
		Base: esphome.Base{
			ObjectID: "remove_fire_os_voice_prompts",
			Name:     update.ButtonRemovePrompts,
			Icon:     "mdi:broom",
			Category: esphome.CategoryDiagnostic,
		},
		OnPress: func() { safe.Go("remove fire os voice prompts", u.RemovePrompts) },
	}
}

// RemovePrompts removes them and says on the update status what came free, or why it did not. The
// update is not started: the owner installs it when they want to. The button goes from the list the next
// time Home Assistant connects; the link is not cut for it, since that would hide what the status says.
func (u *Firmware) RemovePrompts() {
	freed, err := removePrompts()
	if err != nil {
		if errors.Is(err, update.ErrInstalling) {
			err = errors.New("update: an update is installing")
		}
		slog.Error("removing Fire OS's voice prompts refused", "err", err)
		u.status.Set(component.Fit("Fire OS voice prompts not removed: " + strings.TrimPrefix(err.Error(), "update: ")))
		feedback.Failure()
		return
	}
	u.status.Set(component.Fit(fmt.Sprintf("Fire OS voice prompts removed, %d MB freed. You can install the update again.", (freed+1<<19)>>20)))
	component.Relist.Emit(struct{}{})
}
