package assistant

import (
	"context"
	"slices"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/lib/llm"
)

// TurnGate is one turn's lockout after reading outside words (webTurn), for whatever runs tools in a turn:
// this package's own loop, and realtime voice (feature/voice), whose model calls the device's tools and
// Home Assistant's. One lockout for both, so a turn that has read the web or a calendar changes nothing,
// whichever model it is.
//
// A turn goes in rounds: the calls a model asks for together are one round, and what a round read holds
// from the next round on (EndRound). A model that asks for one call at a time makes every call a round.
type TurnGate struct {
	ts   []tool
	web  webTurn
	read bool // the turn has read outside words

	// addons is the add-ons' commands the turn may use (addons.go). from is where the outside words read
	// before this round came from: nowhere (""), one add-on's answers, or elsewhere; fromNow has this
	// round's too.
	addons        []addonhost.AssistantCommand
	from, fromNow string
	// home is a round before this one having looked something up that is no add-on's: a timer list, the
	// state of the home. An add-on whose own answer is in the turn is not called again after it, as that
	// answer could have asked for what was found, which the add-on may have no grant to read. homeNow is
	// this round's.
	home, homeNow bool

	ctx context.Context // the turn's, which a wait on an add-on ends with
}

// NewTurnGate is a new turn's.
func NewTurnGate() *TurnGate {
	return &TurnGate{ts: toolList(), addons: addonCommands(), ctx: context.Background()}
}

// Tools is the device's own tools a turn may use, and the add-ons' commands.
func (g *TurnGate) Tools() []llm.Tool {
	out := specs(g.ts)
	for _, c := range g.addons {
		out = append(out, addonSpec(c))
	}
	return out
}

// Run runs one of the device's own tools under the lockout, or an add-on's command, waiting addonWait at
// most, and answers what happened in words the model reads.
func (g *TurnGate) Run(call llm.ToolCall) string {
	if run, refused, ok := g.Addon(call); ok {
		if run == nil {
			return refused
		}
		ctx, cancel := context.WithTimeout(g.ctx, addonWait)
		defer cancel()
		out, failed := run(ctx)
		if failed {
			return "error: " + out
		}
		return out
	}
	result := g.web.check(g.ts, call)
	if allowedAfterWeb[call.Function.Name] { // the tools that look things up; one that acts tells nothing new
		g.homeNow = true
	}
	if readsTheWeb[call.Function.Name] {
		g.readFrom(elsewhere)
	}
	return result
}

// Allow is the lockout for a tool that is not the device's own (Home Assistant's): readOnly is one that
// only looks something up. Anything else is refused in a turn that has read outside words, with what the
// model is told.
func (g *TurnGate) Allow(readOnly bool) (ok bool, refused string) {
	if g.web.from && !readOnly {
		return false, refusedAfterWeb
	}
	if readOnly {
		g.homeNow = true
	}
	return true, ""
}

// Saw notes a tool that is not the device's own having brought outside words into the turn: a calendar's
// events, a search's results.
func (g *TurnGate) Saw(outside bool) {
	if outside {
		g.readFrom(elsewhere)
		g.web.moreNow = true
	}
}

// LooksUp is whether a tool the device runs only looks something up. What an add-on's command does is not
// known here, so each is taken to.
func (g *TurnGate) LooksUp(name string) bool {
	return allowedAfterWeb[name] || !slices.ContainsFunc(g.ts, func(t tool) bool { return t.Name == name })
}

// EndRound is a round of calls done: what it read holds from the next round on.
func (g *TurnGate) EndRound() {
	g.web.endRound(g.read)
	g.from = g.fromNow
	g.home = g.homeNow
}

// Read is whether the turn has read outside words, which decides what of it is kept for a follow-up.
func (g *TurnGate) Read() bool { return g.read }
