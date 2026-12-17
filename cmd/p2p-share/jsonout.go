package main

import (
	"encoding/json"
	"io"
)

// writeJSON prints v as one indented JSON document. Commands that
// accept -json print exactly this and nothing else on stdout, so a
// script can parse the whole stream; human progress and errors stay
// on stderr (main prints the returned error there). Field names are
// snake_case and stable: new fields may be added, existing ones are
// never renamed or repurposed. See docs/json-output.md.
func writeJSON(out io.Writer, v any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// orEmpty keeps JSON arrays as [] rather than null for list fields,
// so consumers never need a null check before ranging.
func orEmpty(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}
