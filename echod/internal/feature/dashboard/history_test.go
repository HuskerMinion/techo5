//go:build !dot

package dashboard

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/gorilla/websocket"
)

// Each graphed entity is asked for over its own hours, with the others of the same hours: a graph of two
// days does not have the page's other sensors send two days as well. One Home Assistant refuses leaves the
// others their history.
func TestEachGraphLoadsItsOwnHours(t *testing.T) {
	asked := map[string]int{}
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.WriteJSON(map[string]string{"type": "auth_required"})
		var auth map[string]any
		if c.ReadJSON(&auth) != nil {
			return
		}
		_ = c.WriteJSON(map[string]string{"type": "auth_ok"})
		for {
			var cmd struct {
				ID       int       `json:"id"`
				Start    time.Time `json:"start_time"`
				End      time.Time `json:"end_time"`
				Entities []string  `json:"entity_ids"`
			}
			if c.ReadJSON(&cmd) != nil {
				return
			}
			hours := int(math.Round(time.Since(cmd.Start).Hours()))
			states, refused := map[string]any{}, false
			for _, id := range cmd.Entities {
				asked[id] = hours
				refused = refused || id == "sensor.gone"
				if time.Since(cmd.End) < 30*time.Second { // the piece with the newest in it
					states[id] = []map[string]any{{"s": "21.5", "lu": float64(time.Now().Unix() - 60)}}
				}
			}
			_ = c.WriteJSON(map[string]any{"id": cmd.ID, "type": "result", "success": !refused, "result": states})
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	live, err := hass.NewTestClient(srv.URL, "secret", srv.Client()).OpenLive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()

	graphs := map[string]int{"sensor.room": 24, "sensor.attic": 24, "sensor.power": 48, "sensor.gone": 3}
	got := loadHistory(ctx, live.Call, graphs)
	if !reflect.DeepEqual(asked, graphs) {
		t.Errorf("asked for %v hours, want %v", asked, graphs)
	}
	for id, hours := range graphs {
		if want := hours != 3; (len(got[id]) == 1) != want {
			t.Errorf("%s: %d points, history wanted: %v", id, len(got[id]), want)
		}
	}
}
