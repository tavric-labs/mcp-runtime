package server

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestDecodeMCPResponseFramingsB2(t *testing.T) {
	cases := []struct {
		name        string
		contentType string
		body        string
		wantResult  string // raw result JSON; empty when an error is expected
		wantErr     string
	}{
		{name: "plain_json", contentType: "application/json", body: `{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`, wantResult: `{"ok":true}`},
		{name: "unknown_content_type_tries_json", contentType: "", body: `{"jsonrpc":"2.0","id":1,"result":{"ok":1}}`, wantResult: `{"ok":1}`},
		{name: "sse_data_line", contentType: "text/event-stream", body: "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"ok\":2}}\n\n", wantResult: `{"ok":2}`},
		{name: "sse_skips_done_and_garbage_with_crlf", contentType: "text/event-stream; charset=utf-8", body: "data: [DONE]\r\ndata: not-json\r\ndata:{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"ok\":3}}\r\n", wantResult: `{"ok":3}`},
		{name: "sse_without_message", contentType: "text/event-stream", body: ": keepalive\n\n", wantErr: "no JSON-RPC message found in SSE stream"},
		{name: "empty_body", contentType: "application/json", body: "", wantErr: "unexpected end of JSON input"},
		{name: "malformed_body_reports_prefix", contentType: "application/json", body: "<html>bad gateway</html>", wantErr: "body prefix: <html>bad gateway</html>"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{Header: http.Header{"Content-Type": []string{tc.contentType}}, Body: io.NopCloser(strings.NewReader(tc.body))}
			got, err := decodeMCPResponse(resp)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if string(got.Result) != tc.wantResult {
				t.Fatalf("result = %s, want %s", got.Result, tc.wantResult)
			}
		})
	}
}
