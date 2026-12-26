package core

import (
	"bytes"
	"testing"
)

func TestParseListOutput(t *testing.T) {
	for in, want := range map[string]bool{"": false, "text": false, " JSON ": true, "json": true} {
		got, err := ParseListOutput(in)
		if err != nil || got != want {
			t.Fatalf("ParseListOutput(%q) = %v, %v", in, got, err)
		}
	}
	if _, err := ParseListOutput("yaml"); err == nil {
		t.Fatal("yaml must be rejected")
	}
}

func TestWriteJSON(t *testing.T) {
	var b bytes.Buffer
	if err := WriteJSON(&b, []string{"a"}); err != nil || b.String() != "[\n  \"a\"\n]\n" {
		t.Fatalf("got %q, %v", b.String(), err)
	}
}
