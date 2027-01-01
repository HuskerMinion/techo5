package hass

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/websocket"
)

// The question carries a language only when one is given: without the field Home Assistant takes its own.
func TestRecognizeSendsALanguageOnlyWhenGiven(t *testing.T) {
	asked := make(chan map[string]any, 1)
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer c.Close()
		_ = c.WriteJSON(map[string]string{"type": "auth_required"})
		var auth, cmd map[string]any
		if err := c.ReadJSON(&auth); err != nil {
			return
		}
		_ = c.WriteJSON(map[string]string{"type": "auth_ok"})
		if err := c.ReadJSON(&cmd); err != nil {
			return
		}
		asked <- cmd
		_ = c.WriteJSON(map[string]any{"id": cmd["id"], "type": "result", "success": true,
			"result": map[string]any{"results": []any{nil}}})
	}))
	defer srv.Close()

	c := &Client{acc: access{URL: srv.URL, Token: "secret"}}
	for _, language := range []string{"", "de"} {
		if _, err := c.Recognize(context.Background(), "the light", "", language); err != nil {
			t.Fatal(err)
		}
		got, has := (<-asked)["language"]
		if has != (language != "") || has && got != language {
			t.Errorf("language %q: sent %v (present %v)", language, got, has)
		}
	}
}
