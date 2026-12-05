package realtime

import (
	"encoding/json"
	"slices"
)

// A function's arguments go to Gemini Live as "parameters", its own subset of OpenAPI's schema. Given
// the whole of JSON Schema instead ("parametersJsonSchema") the setup is taken, but the native audio
// model does not read it: it makes up argument names (set_volume got "volume" for "level") and leaves
// required ones out. The subset refuses the setup over a keyword it does not know, so what the tools
// say, Home Assistant's included, is cut down to what it takes.

// geminiParameters is a tool's JSON Schema as "parameters" takes it; nil for a tool with no arguments,
// which is declared without any.
func geminiParameters(schema map[string]any) map[string]any {
	// Through JSON, so that the typed slices and maps the tools are written with read like any other.
	raw, err := json.Marshal(schema)
	if err != nil {
		return nil
	}
	var plain map[string]any
	if json.Unmarshal(raw, &plain) != nil {
		return nil
	}
	if props, _ := plain["properties"].(map[string]any); len(props) == 0 {
		return nil
	}
	return geminiSchema(plain)
}

// geminiSchema is one level of it.
func geminiSchema(in map[string]any) map[string]any {
	out := map[string]any{}
	for _, k := range []string{"description", "nullable", "minimum", "maximum"} {
		if v, ok := in[k]; ok {
			out[k] = v
		}
	}

	kind, _ := in["type"].(string)
	// ["string", "null"] is one type that may be left empty.
	if many, ok := in["type"].([]any); ok {
		for _, t := range many {
			if s, _ := t.(string); s == "null" {
				out["nullable"] = true
			} else if kind == "" {
				kind = s
			}
		}
	}

	var choices []any
	for _, k := range []string{"anyOf", "oneOf"} {
		all, _ := in[k].([]any)
		for _, c := range all {
			if sub, ok := c.(map[string]any); ok {
				choices = append(choices, geminiSchema(sub))
			}
		}
	}
	if len(choices) > 0 {
		out["anyOf"] = choices
		return out
	}

	// Only strings can be listed; a list of anything else is left to the description.
	values, _ := in["enum"].([]any)
	if v, ok := in["const"]; ok {
		values = []any{v}
	}
	if len(values) > 0 && !slices.ContainsFunc(values, func(v any) bool { _, ok := v.(string); return !ok }) {
		out["enum"] = values
		kind = "string"
	}

	props, _ := in["properties"].(map[string]any)
	if kind == "" {
		kind = "string"
		if len(props) > 0 {
			kind = "object"
		}
	}
	out["type"] = kind

	switch kind {
	case "object":
		if len(props) == 0 {
			break
		}
		kept := map[string]any{}
		for name, p := range props {
			sub, _ := p.(map[string]any)
			kept[name] = geminiSchema(sub)
		}
		out["properties"] = kept
		named, _ := in["required"].([]any)
		var required []any
		for _, n := range named {
			if s, _ := n.(string); kept[s] != nil {
				required = append(required, s)
			}
		}
		if len(required) > 0 {
			out["required"] = required
		}
	case "array":
		// An array has to say what it holds.
		items, _ := in["items"].(map[string]any)
		out["items"] = geminiSchema(items)
	}
	return out
}
