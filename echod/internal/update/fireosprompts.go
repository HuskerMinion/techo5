package update

import "errors"

// The two buttons that remove Fire OS's voice prompts: the first only says what it means, the second does
// it. The refusal for room names the first.
const (
	ButtonRemovePrompts    = "Remove Fire OS voice prompts"
	ButtonRemovePromptsYes = "Yes, remove voice prompts"
)

// PromptsOffer is what the owner is told before the prompts go: Size is what they hold, and ID is what a yes
// is good for.
type PromptsOffer struct {
	Size int64
	ID   string
}

// ErrPromptsChanged is a yes to prompts that are not the ones there now.
var ErrPromptsChanged = errors.New("update: the voice prompts changed since you were asked")
