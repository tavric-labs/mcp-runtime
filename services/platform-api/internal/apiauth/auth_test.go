package apiauth

import (
	"net/http/httptest"
	"testing"
)

func TestRequestIP(t *testing.T) {
	tests := []struct {
		name       string
		trusted    string // MCP_TRUSTED_PROXY_CIDRS
		remoteAddr string
		xff        []string
		want       string
	}{
		{name: "trusted proxy yields forwarded client", trusted: "10.0.0.0/24", remoteAddr: "10.0.0.2:12345", xff: []string{"203.0.113.10, 10.0.0.2"}, want: "203.0.113.10"},
		{name: "untrusted peer ignores spoofed forwarded-for", trusted: "10.0.0.0/24", remoteAddr: "198.51.100.20:54321", xff: []string{"203.0.113.10"}, want: "198.51.100.20"},
		{name: "no trusted proxies configured ignores forwarded-for", trusted: "", remoteAddr: "198.51.100.20:54321", xff: []string{"203.0.113.10"}, want: "198.51.100.20"},
		{name: "blank forwarded hops fall back to peer", remoteAddr: "198.51.100.20:54321", xff: []string{" , "}, want: "198.51.100.20"},
		{name: "blank forwarded hops from trusted peer fall back to peer", trusted: "10.0.0.0/24", remoteAddr: "10.0.0.2:1", xff: []string{" , "}, want: "10.0.0.2"},
		{name: "invalid cidr in config disables forwarded-for", trusted: "10.0.0.0/24,not-a-cidr", remoteAddr: "10.0.0.2:1", xff: []string{"203.0.113.10"}, want: "10.0.0.2"},
		{name: "trust-all cidr is rejected", trusted: "0.0.0.0/0", remoteAddr: "198.51.100.20:1", xff: []string{"203.0.113.10"}, want: "198.51.100.20"},
		{name: "ipv6 untrusted peer ignores spoofed forwarded-for", trusted: "fd00::/64", remoteAddr: "[2001:db8::5]:443", xff: []string{"203.0.113.10"}, want: "2001:db8::5"},
		{name: "ipv6 trusted proxy yields forwarded client", trusted: "fd00::/64", remoteAddr: "[fd00::2]:443", xff: []string{"2001:db8::9, fd00::2"}, want: "2001:db8::9"},
		{name: "ipv4-mapped peer matches ipv4 cidr", trusted: "10.0.0.0/24", remoteAddr: "[::ffff:10.0.0.2]:1", xff: []string{"203.0.113.10"}, want: "203.0.113.10"},
		{name: "multi-hop chain picks first untrusted hop from the right", trusted: "10.0.0.0/24,192.0.2.0/24", remoteAddr: "10.0.0.2:1", xff: []string{"198.51.100.77, 203.0.113.10, 192.0.2.5"}, want: "203.0.113.10"},
		{name: "multi-hop chain across repeated headers", trusted: "10.0.0.0/24", remoteAddr: "10.0.0.2:1", xff: []string{"198.51.100.77", "203.0.113.10, 10.0.0.9"}, want: "203.0.113.10"},
		{name: "all hops trusted returns the leftmost", trusted: "10.0.0.0/24", remoteAddr: "10.0.0.2:1", xff: []string{"10.0.0.9, 10.0.0.2"}, want: "10.0.0.9"},
		{name: "garbage hop falls back to peer", trusted: "10.0.0.0/24", remoteAddr: "10.0.0.2:1", xff: []string{"203.0.113.10, not-an-ip"}, want: "10.0.0.2"},
		{name: "empty remote address is unknown", remoteAddr: "", want: UnknownRequestIP},
		{name: "unparseable remote address is unknown", remoteAddr: "garbage", want: UnknownRequestIP},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MCP_TRUSTED_PROXY_CIDRS", tc.trusted)
			req := httptest.NewRequest("GET", "/", nil)
			req.RemoteAddr = tc.remoteAddr
			for _, v := range tc.xff {
				req.Header.Add("x-forwarded-for", v)
			}
			if got := RequestIP(req); got != tc.want {
				t.Fatalf("RequestIP() = %q, want %q", got, tc.want)
			}
		})
	}
}
