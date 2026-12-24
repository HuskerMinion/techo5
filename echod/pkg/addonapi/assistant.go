package addonapi

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// The assistant's commands (assistant1, #1191): commands of the add-on that the device's own voice
// assistant, direct or realtime, may call by itself. Home Assistant's pipeline is not given them.

// LevelAssistant1 is the catalog requires level for commands the assistant may call (assistant).
const LevelAssistant1 = "assistant1"

// CapAssistant lets the device's voice assistant call the commands addon.json's "assistant" lists. It is
// in bold: what a command answers goes to the AI service the assistant uses, and "sends" says what else
// leaves the house. It needs CapCommands.
const CapAssistant = "assistant"

// FromAssistant is a command event's From when the assistant called it.
const FromAssistant = "assistant"

const (
	// MaxAssistantCommands is how many commands the assistant may be given, as every one is told to the
	// model in every turn; MaxAssistantDescription and MaxAssistantSends the longest its words may be.
	MaxAssistantCommands    = 8
	MaxAssistantDescription = 500
	MaxAssistantSends       = 160
	// MaxAssistantAnswer is the most of an answer the assistant is given, in bytes; a longer one is cut.
	MaxAssistantAnswer = 4 << 10
	// maxAssistantTool is the longest a tool's name may be at the AI services.
	maxAssistantTool = 64
)

// Assistant is what addon.json's "assistant" says: the commands the assistant may call, and what they
// send out of the house and to whom, which the consent screen shows in the author's words.
type Assistant struct {
	Commands []AssistantCommand `json:"commands"`
	Sends    string             `json:"sends"`
}

// AssistantCommand is one of the add-on's commands, and what it does in words for the model.
type AssistantCommand struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// Names is the commands' names, as listed.
func (a *Assistant) Names() []string {
	if a == nil {
		return nil
	}
	out := make([]string, 0, len(a.Commands))
	for _, c := range a.Commands {
		out = append(out, c.Name)
	}
	return out
}

// Valid checks the assistant's commands against the names of the commands the add-on declares.
func (a *Assistant) Valid(commands []string) error {
	if a == nil {
		return nil
	}
	if len(a.Commands) == 0 || len(a.Commands) > MaxAssistantCommands {
		return fmt.Errorf("it gives the assistant %d commands, not 1 to %d", len(a.Commands), MaxAssistantCommands)
	}
	for i, c := range a.Commands {
		switch {
		case !slices.Contains(commands, c.Name):
			return fmt.Errorf("it gives the assistant the command %q, which it does not declare", c.Name)
		case slices.ContainsFunc(a.Commands[:i], func(o AssistantCommand) bool { return o.Name == c.Name }):
			return fmt.Errorf("it gives the assistant the command %s twice", c.Name)
		}
		if err := assistantWords(c.Description, MaxAssistantDescription); err != nil {
			return fmt.Errorf("the description of the assistant's command %s %w", c.Name, err)
		}
	}
	if err := assistantWords(a.Sends, MaxAssistantSends); err != nil {
		return fmt.Errorf(`the assistant's "sends", what leaves the house and to whom, %w`, err)
	}
	return nil
}

func assistantWords(s string, most int) error {
	switch {
	case strings.TrimSpace(s) == "":
		return errors.New("is empty")
	case !utf8.ValidString(s) || HasHidden(s):
		return errors.New("holds a control or hidden character")
	case utf8.RuneCountInString(s) > most:
		return fmt.Errorf("is longer than %d characters", most)
	}
	return nil
}

// AssistantTool is the name the model calls an add-on's command by. An id has no underscore, so no two
// commands of any add-ons share one.
func AssistantTool(id, command string) string { return "addon_" + id + "_" + command }

// ValidAssistantTools checks that each of the commands has a name the AI services take.
func (a *Assistant) ValidAssistantTools(id string) error {
	for _, n := range a.Names() {
		if t := AssistantTool(id, n); len(t) > maxAssistantTool {
			return fmt.Errorf("the assistant's name for the command %s, %s, is longer than %d characters", n, t, maxAssistantTool)
		}
	}
	return nil
}
