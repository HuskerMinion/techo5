package remote

import (
	"encoding/json"
	"math"
	"net/http"
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"
)

func TestRemoteNonFiniteState(t *testing.T) {
	for _, kind := range []string{"sensor", "number"} {
		t.Run(kind, func(t *testing.T) {
			for _, tc := range []struct {
				name  string
				value float32
				want  string
			}{
				{"Normal", 25.5, "25.5"},
				{"Zero", 0, "0"},
				{"NaN", float32(math.NaN()), "null"},
				{"PositiveInf", float32(math.Inf(1)), "null"},
				{"NegativeInf", float32(math.Inf(-1)), "null"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					f, es, _ := testRemote(t)

					const id = "test_numeric_state"

					switch kind {
					case "sensor":
						s := &esphome.Sensor{
							Base: esphome.Base{ObjectID: id},
						}
						s.Set(tc.value)
						es[id] = s
					case "number":
						n := &esphome.Number{
							Base: esphome.Base{ObjectID: id},
							Min:  0, Max: 100, Step: 0.5,
						}
						n.Set(tc.value)
						es[id] = n
					}

					w := call(f, "GET", "/api/v1/entities", "", true)

					if w.Code != http.StatusOK {
						t.Fatalf("status: %d, want %d", w.Code, http.StatusOK)
					}

					var list []struct {
						ID    string          `json:"id"`
						State json.RawMessage `json:"state"`
					}

					if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
						t.Fatalf("invalid JSON: %v", err)
					}

					for _, e := range list {
						if e.ID == id {
							if string(e.State) != tc.want {
								t.Fatalf("state: %s, want %s", e.State, tc.want)
							}
							return
						}
					}

					t.Fatal("test entity missing")
				})
			}
		})
	}
}
