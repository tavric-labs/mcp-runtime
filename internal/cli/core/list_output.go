package core

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// ParseListOutput validates the --output value of a list command. It returns
// true for json. An empty value means the default human text.
func ParseListOutput(value string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "text":
		return false, nil
	case "json":
		return true, nil
	default:
		return false, fmt.Errorf("unsupported --output %q; use text or json", value)
	}
}

// WriteJSON writes v as indented JSON followed by a newline.
func WriteJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
