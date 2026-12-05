package realtime

import (
	"encoding/json"
	"testing"
)

// A keyword Gemini's "parameters" does not know refuses the whole setup, and with it every tool.
func TestGeminiParametersKeepsOnlyWhatGeminiTakes(t *testing.T) {
	got, err := json.Marshal(geminiParameters(map[string]any{
		"type": "object", "additionalProperties": false, "$schema": "x",
		"properties": map[string]any{
			"kind":  map[string]any{"type": "string", "enum": []string{"song", "mix"}, "default": "song"},
			"name":  map[string]any{"type": []string{"string", "null"}, "format": "hostname"},
			"areas": map[string]any{"type": "array"},
			"level": map[string]any{"oneOf": []any{map[string]any{"type": "integer"}, map[string]any{"const": "max"}}},
		},
		"required": []string{"kind", "gone"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"properties":{` +
		`"areas":{"items":{"type":"string"},"type":"array"},` +
		`"kind":{"enum":["song","mix"],"type":"string"},` +
		`"level":{"anyOf":[{"type":"integer"},{"enum":["max"],"type":"string"}]},` +
		`"name":{"nullable":true,"type":"string"}},` +
		`"required":["kind"],"type":"object"}`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if p := geminiParameters(map[string]any{"type": "object", "properties": map[string]any{}}); p != nil {
		t.Errorf("a tool with no arguments was given %v", p)
	}
}
