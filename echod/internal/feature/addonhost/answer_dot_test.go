//go:build dot

package addonhost

import (
	"context"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// A Dot sends no answers: what was said is not asked about, and nothing is told of it.
func TestADotSendsNoAnswers(t *testing.T) {
	r, _, c := answerRig(t, addonapi.CapVoiceEvents, addonapi.CapAnswerEntities)
	r.h.answers.wanted = r.h.newAnswers().wanted // as the device has it
	asked := make(chan string, 4)
	r.h.answers.about = func(_ context.Context, heard string) ([]string, error) {
		asked <- heard
		return []string{"light.example"}, nil
	}
	r.h.voiceChanged(voice.State{Phase: addonapi.VoiceThinking, Heard: "the light"})
	r.h.voiceChanged(voice.State{Phase: addonapi.VoiceReplying, Heard: "the light", Reply: "on"})
	noAnswer(t, c)
	if len(asked) != 0 {
		t.Error("the words were asked about")
	}
}
