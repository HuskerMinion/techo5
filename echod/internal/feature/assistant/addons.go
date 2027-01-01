package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/lib/llm"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Add-ons' commands as tools (assistant1, #1191): those an add-on gives the assistant and the owner agreed
// to on the setup page. Each acts, whatever it is called, so none runs once the turn has read outside
// words; and what it answers is outside words too. The one exception is the add-on's own: after its answer
// its commands still run, as a second look or another camera needs, while nothing else outside was read.

// addonWait is how long direct voice waits for an add-on's answer: it has no way to tell one that comes
// after the reply, as realtime voice has. A variable for the tests.
var addonWait = 30 * time.Second

// addonCommands is what the add-ons give the assistant now, and runAddon calls one of them; variables for
// the tests.
var (
	addonCommands = func() []addonhost.AssistantCommand {
		if !addons.Supported() {
			return nil
		}
		return addonhost.Get().AssistantCommands()
	}
	runAddon = func(ctx context.Context, id, name string, args map[string]any) (string, time.Duration, error) {
		return addonhost.Get().AssistantAnswer(ctx, id, name, args)
	}
)

// addonSpec is an add-on's command as the model is told of it.
func addonSpec(c addonhost.AssistantCommand) llm.Tool {
	props := map[string]any{}
	var required []string
	for name, a := range c.Args {
		switch a.Type {
		case addonapi.TypeNumber:
			props[name] = map[string]any{"type": "number"}
		case addonapi.TypeBool:
			props[name] = map[string]any{"type": "boolean"}
		default:
			most := a.Max
			if most == 0 {
				most = addonapi.MaxStringLength
			}
			props[name] = str(fmt.Sprintf("At most %d characters.", most))
		}
		if a.Required {
			required = append(required, name)
		}
	}
	slices.Sort(required)
	return llm.Tool{Name: addonapi.AssistantTool(c.ID, c.Name),
		Description: fmt.Sprintf("From the add-on %q: %s", c.Addon, c.Description), Parameters: object(props, required...)}
}

// elsewhere is where outside words came from that are not one add-on's answers: no add-on's id.
const elsewhere = "*"

// readFrom notes outside words read in this round, from an add-on by its id or from elsewhere.
func (g *TurnGate) readFrom(where string) {
	g.read = true
	if g.fromNow == "" {
		g.fromNow = where
	} else if g.fromNow != where {
		g.fromNow = elsewhere
	}
}

// Addon is a call to an add-on's command, held to the lockout: ok is whether it is one, and run runs it
// until ctx ends. Without run the call was refused, and refused is what the model is told.
func (g *TurnGate) Addon(call llm.ToolCall) (run func(ctx context.Context) (out string, failed bool), refused string, ok bool) {
	i := slices.IndexFunc(g.addons, func(c addonhost.AssistantCommand) bool {
		return addonapi.AssistantTool(c.ID, c.Name) == call.Function.Name
	})
	if i < 0 {
		return nil, "", false
	}
	c := g.addons[i]
	if g.web.from && (g.from != c.ID || g.home) {
		slog.Warn("assistant: an add-on's command refused after reading outside words", "addon", c.ID, "command", c.Name)
		return nil, refusedAfterWeb, true
	}
	args := map[string]any{}
	if a := strings.TrimSpace(call.Function.Arguments); a != "" {
		if err := json.Unmarshal([]byte(a), &args); err != nil {
			return nil, "error: the arguments were not JSON", true
		}
	}
	// Counted as it is called, not as it answers: realtime voice can be told the answer later.
	g.readFrom(c.ID)
	g.web.moreNow = true
	return func(ctx context.Context) (string, bool) {
		out, listen, err := runAddon(ctx, c.ID, c.Name, args)
		if err != nil {
			return err.Error(), true
		}
		if listen > 0 {
			voice.AskLonger(ctx, voice.Longer{Addon: c.Addon, For: listen})
		}
		return out, false
	}, "", true
}
