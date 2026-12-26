package adapter

import "testing"

func TestClientURLUsesLoopbackForWildcardListen(t *testing.T) {
	for listen, want := range map[string]string{
		"127.0.0.1:8099": "http://127.0.0.1:8099/mcp",
		":8099":          "http://127.0.0.1:8099/mcp",
		"0.0.0.0:9000":   "http://127.0.0.1:9000/mcp",
		"[::]:9000":      "http://127.0.0.1:9000/mcp",
		"[::1]:9000":     "http://[::1]:9000/mcp",
	} {
		if got := clientURL(listen); got != want {
			t.Errorf("clientURL(%q) = %q, want %q", listen, got, want)
		}
	}
}
