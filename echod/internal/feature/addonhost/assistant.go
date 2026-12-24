package addonhost

import (
	"context"
	"log/slog"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// AssistantCommand is a command the device's own voice assistant may call (assistant1, #1191), of an
// add-on the owner agreed to it for on the setup page.
type AssistantCommand struct {
	ID, Addon   string // the add-on's id, and its name
	Name        string
	Description string // the author's, for the model
	Args        map[string]addonapi.Arg
}

// assistantCommands is the names of g's commands the assistant may call: none where what they send out is
// not what the owner agreed to.
func assistantCommands(g addons.APIGrant) []string {
	if g.Man.Assistant == nil || g.Man.Assistant.Sends != g.Agreed.Sends {
		return nil
	}
	return haGranted(g, addonapi.CapAssistant, g.Man.Assistant.Names(), g.Agreed.Assistant)
}

// AssistantCommands is the commands the assistant may call now, of the add-ons that are connected.
func (h *Host) AssistantCommands() []AssistantCommand {
	var out []AssistantCommand
	for _, g := range h.grants() {
		names := assistantCommands(g)
		if len(names) == 0 || !h.Connected(g.ID) {
			continue
		}
		for _, c := range g.Man.Assistant.Commands {
			cmd, ok := addonapi.FindCommand(g.Man.Commands, c.Name)
			if ok && has(names, c.Name) {
				out = append(out, AssistantCommand{ID: g.ID, Addon: addonapi.StripHidden(g.Name), Name: c.Name,
					Description: c.Description, Args: cmd.Args})
			}
		}
	}
	return out
}

// Assistant calls an add-on's command for the assistant and waits for its answer until ctx ends.
func (h *Host) Assistant(ctx context.Context, id, name string, args map[string]any) (string, error) {
	return h.srv.Assistant(ctx, id, name, args)
}

// AssistantAnswer is Assistant with how long the device is to go on listening once the answer has been
// said, as the add-on asked and its owner allows; zero for not at all.
func (h *Host) AssistantAnswer(ctx context.Context, id, name string, args map[string]any) (text string, listen time.Duration, err error) {
	r, err := h.srv.AssistantAnswer(ctx, id, name, args)
	if err != nil {
		return "", 0, err
	}
	if r.ListenSeconds == 0 || h.PanelOwner() != "" {
		// Not while an add-on draws the whole screen itself: the device's sign has no place there.
		return r.Text, 0, nil
	}
	return r.Text, time.Duration(min(r.ListenSeconds, ListenLimit(id))) * time.Second, nil
}

// ListenLimit is the most seconds add-on id may have the device listen on for: its owner's choice.
func ListenLimit(id string) int {
	n, ok := config.Get().Home.AddonListen[id]
	if !ok {
		n = addonapi.DefaultListenLimit
	}
	return min(max(n, addonapi.MinListenLimit), addonapi.MaxListenSeconds)
}

// ListensLonger is whether add-on id may have the device listen on (listen.longer), so its page is one
// that is talked to: it stays up while somebody does.
func (h *Host) ListensLonger(id string) bool {
	for _, g := range h.grants() {
		if g.ID == id {
			return has(g.Capabilities(), addonapi.CapListenLonger)
		}
	}
	return false
}

// listenForget forgets the owner's choice for an add-on that is gone or no longer asks for it.
func listenForget(id string) {
	if _, ok := config.Get().Home.AddonListen[id]; !ok {
		return
	}
	if err := config.Set().Home().AddonListen(id, 0); err != nil {
		slog.Warn("addonhost: how long an add-on may listen on could not be forgotten", "addon", id, "err", err)
	}
}
