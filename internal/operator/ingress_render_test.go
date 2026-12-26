package operator

import "testing"

func TestNormalizeIngressPath(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "empty", input: "", want: "/"},
		{name: "whitespace only", input: "  \t", want: "/"},
		{name: "root", input: "/", want: "/"},
		{name: "root with whitespace", input: " / ", want: "/"},
		{name: "missing leading slash", input: "team/demo/mcp", want: "/team/demo/mcp"},
		{name: "already absolute", input: "/team/demo/mcp", want: "/team/demo/mcp"},
		{name: "surrounding whitespace is trimmed", input: "  /team/demo/mcp\n", want: "/team/demo/mcp"},
		{name: "trailing slash is preserved", input: "/team/demo/", want: "/team/demo/"},
		{name: "double leading slash is preserved", input: "//team", want: "//team"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizeIngressPath(tc.input); got != tc.want {
				t.Fatalf("normalizeIngressPath(%q) = %q; want %q", tc.input, got, tc.want)
			}
		})
	}
}
