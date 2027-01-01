package home

import (
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// Another Home Assistant's address: what realtime voice had for the last one is not the next one's. The
// token would be sent to it, and the house tools would let its tools of the same names run after one
// another on the word of somebody who never saw them.
func TestAnotherHomeAssistantGetsNeitherTheTokenNorTheHouseTools(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	_ = config.Set().Realtime().Set("openai", "", "", "", 20)
	_ = config.Set().Realtime().SetKey("sk-test")
	_ = config.Set().Realtime().SetMCPToken("ha-token")
	if err := config.Set().Realtime().SetHouseTools([]string{"script__movie_night"}); err != nil {
		t.Fatal(err)
	}

	ForgetRealtimeAccess()
	rt := config.Get().Realtime
	if rt.MCPToken != "" || len(rt.HouseTools) != 0 {
		t.Errorf("kept for another Home Assistant: token %v, house tools %v", rt.MCPToken != "", rt.HouseTools)
	}
	// The provider and its key are not Home Assistant's, and stay.
	if rt.Provider != "openai" || rt.Key != "sk-test" || rt.Daily() != 20 {
		t.Errorf("more than Home Assistant's went: %s, key %v, %d minutes", rt.Provider, rt.Key != "", rt.Daily())
	}
	ForgetRealtimeAccess() // with nothing left to forget
}
