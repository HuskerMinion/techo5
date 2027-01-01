package firmware

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/feature/feedback"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/update"
)

// Making room for an update, on an Echo Dot that keeps Fire OS: Fire OS's voice prompts, which TECHO5 has no
// use for, can go. The owner decides, knowing what it means: one button only says on the update status what
// goes, how much it holds, what stays and that the Dot cannot put it back, and a second one is the yes. A yes
// counts for promptsWait, and only for the prompts it was asked about. Nothing here is ever pressed by the
// daemon.

// promptsWait is how long a yes counts after the owner was told what it means.
const promptsWait = 10 * time.Minute

// Swapped out in tests.
var (
	removePrompts = update.RemoveFireOSPrompts
	offerPrompts  = update.FireOSPromptsOffer
	promptsNow    = time.Now
)

func (u *Firmware) buildPrompts() {
	button := func(id, name, icon string, press func()) *esphome.Button {
		return &esphome.Button{
			Base:    esphome.Base{ObjectID: id, Name: name, Icon: icon, Category: esphome.CategoryDiagnostic},
			OnPress: func() { safe.Go("fire os voice prompts", press) },
		}
	}
	u.prompts = button("remove_fire_os_voice_prompts", update.ButtonRemovePrompts, "mdi:broom", u.AskPrompts)
	u.promptsYes = button("remove_fire_os_voice_prompts_yes", update.ButtonRemovePromptsYes, "mdi:check-bold", u.RemovePrompts)
}

// AskPrompts says on the update status what removing the prompts means, and removes nothing. Only then does a
// yes count. A press while the other button is at work, or this one, does nothing.
func (u *Firmware) AskPrompts() {
	if !u.promptsMu.TryLock() {
		return
	}
	defer u.promptsMu.Unlock()
	u.promptsAsked = ""
	offer, ok := offerPrompts()
	if !ok {
		u.status.Set("There are no Fire OS voice prompts to remove.")
		return
	}
	u.status.Set(component.Fit(promptsText(offer.Size)))
	u.promptsAsked, u.promptsUntil = offer.ID, promptsNow().Add(promptsWait)
}

// promptsText is what the owner reads before a yes. Home Assistant shows 255 characters of it.
func promptsText(size int64) string {
	held := "under 1 MB"
	if mb := (size + 1<<19) >> 20; mb > 0 {
		held = fmt.Sprintf("up to %d MB", mb)
	}
	return fmt.Sprintf("Removes Fire OS's spoken messages (%s). TECHO5 doesn't use them. Wake words and settings stay. "+
		"The Dot can't put them back, so save a copy first if you want one. To go ahead, press %q within %d minutes.",
		held, update.ButtonRemovePromptsYes, int(promptsWait/time.Minute))
}

// promptsAskFirst answers a yes that does not count.
const promptsAskFirst = "No voice prompts were removed. Press \"" + update.ButtonRemovePrompts +
	"\" first. It says what goes and what stays."

// RemovePrompts is the owner's yes. Without having been told first, too late, or when the prompts are not
// the same any more, it removes nothing and names the button that tells. Else it removes them and says on the
// update status what came free, or why it did not. The update is not started: the owner installs it when
// they want to. The buttons go from the list the next time Home Assistant connects; the link is not cut for
// it, since that would hide what the status says.
func (u *Firmware) RemovePrompts() {
	if !u.promptsMu.TryLock() {
		return
	}
	defer u.promptsMu.Unlock()
	asked := u.promptsAsked
	u.promptsAsked = "" // a yes is good once
	if asked == "" || !promptsNow().Before(u.promptsUntil) {
		// A second tap after a removal leaves standing what that one said.
		if _, ok := offerPrompts(); ok {
			u.status.Set(promptsAskFirst)
		}
		return
	}
	freed, err := removePrompts(asked)
	if errors.Is(err, update.ErrPromptsChanged) {
		u.status.Set(promptsAskFirst)
		return
	}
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
