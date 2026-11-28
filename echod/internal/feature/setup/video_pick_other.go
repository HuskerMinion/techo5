//go:build dot || spot

package setup

import "net/http"

// The Dot has no screen and the Spot's face has no room for a list of posters, so the Video Assistant
// picker is not offered there (feature/vapick): no fields to fill and nothing to save.

func vaFields(http.ResponseWriter) {}

func saveVideoPick(*http.Request) string { return "" }
