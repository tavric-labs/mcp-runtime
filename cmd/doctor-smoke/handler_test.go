package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestParsePort(t *testing.T) {
	for _, tc := range []struct {
		name    string
		env     string
		want    int
		wantErr bool
	}{
		{name: "empty uses the default MCP server port", env: "", want: 8088},
		{name: "lowest valid port", env: "1", want: 1},
		{name: "typical port", env: "9000", want: 9000},
		{name: "highest valid port", env: "65535", want: 65535},
		{name: "zero is rejected", env: "0", wantErr: true},
		{name: "above the range is rejected", env: "65536", wantErr: true},
		{name: "negative is rejected", env: "-1", wantErr: true},
		{name: "non numeric is rejected", env: "x", wantErr: true},
		{name: "padded value is rejected", env: " 80", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parsePort(tc.env)
			if (err != nil) != tc.wantErr {
				t.Fatalf("parsePort(%q) error = %v, wantErr %v", tc.env, err, tc.wantErr)
			}
			if got != tc.want {
				t.Fatalf("parsePort(%q) = %d, want %d", tc.env, got, tc.want)
			}
		})
	}
}

func TestNewHandlerAnswersOKEverywhere(t *testing.T) {
	h := newHandler()
	for _, path := range []string{"/health", "/ready", "/", "/anything/else"} {
		t.Run(path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s status = %d, want 200", path, rec.Code)
			}
		})
	}
}
