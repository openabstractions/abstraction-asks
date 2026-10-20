package client

import (
	"strings"
	"testing"
)

// Both published projections refuse adding this grammar to Answer.id in this
// window. The compatibility reader's field guard keeps the request-key grammar
// of the asks application book: 1..128 UTF-8 bytes with no control character.
func TestPermissionRequestKeyCompatibilityBounds(t *testing.T) {
	for key, want := range map[string]bool{
		"":                       false,
		"valid":                  true,
		strings.Repeat("x", 128): true,
		strings.Repeat("x", 129): false,
		"control\n":              false,
		"\u0085":                 false,
		string([]byte{255}):      false,
	} {
		if operatorWord(key) != want {
			t.Fatalf("request-key grammar drift for %q", key)
		}
	}
}
