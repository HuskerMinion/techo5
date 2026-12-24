package addonhost

import (
	"context"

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
