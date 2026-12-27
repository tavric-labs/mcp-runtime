// Internal package test: the helpers under test are unexported pure functions
// that shape the adapter's JSON-RPC error wire format, with no exported route
// that isolates each branch.
package agentadapter

import (
	"bytes"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func b3Decode(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("body %q is not a JSON object: %v", body, err)
	}
	return out
}

func TestB3ParseRPCRequestMetadata(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name         string
		payload      string
		wantID       string // raw JSON, as echoed in errors
		wantMethod   string
		wantTool     string
		wantHasID    bool
		wantIDOrNull string
	}{
		{name: "malformed json yields empty metadata", payload: `{"method":`, wantIDOrNull: "null"},
		{name: "batch array is not an envelope", payload: `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, wantIDOrNull: "null"},
		{name: "numeric id echoed raw", payload: `{"id":42,"method":"ping"}`, wantID: "42", wantHasID: true, wantMethod: "ping", wantIDOrNull: "42"},
		{name: "string id echoed raw", payload: `{"id":"abc","method":"ping"}`, wantID: `"abc"`, wantHasID: true, wantMethod: "ping", wantIDOrNull: `"abc"`},
		{name: "null id is a present id that echoes null", payload: `{"id":null,"method":"ping"}`, wantID: "null", wantHasID: true, wantMethod: "ping", wantIDOrNull: "null"},
		{name: "absent id is a notification", payload: `{"method":"notifications/initialized"}`, wantMethod: "notifications/initialized", wantIDOrNull: "null"},
		{name: "tools/call tool name is trimmed", payload: `{"id":1,"method":"tools/call","params":{"name":"  refund  "}}`, wantID: "1", wantHasID: true, wantMethod: "tools/call", wantTool: "refund", wantIDOrNull: "1"},
		{name: "tool name ignored for other methods", payload: `{"id":1,"method":"tools/list","params":{"name":"refund"}}`, wantID: "1", wantHasID: true, wantMethod: "tools/list", wantIDOrNull: "1"},
		{name: "tools/call with unparsable params has no tool", payload: `{"id":1,"method":"tools/call","params":[1]}`, wantID: "1", wantHasID: true, wantMethod: "tools/call", wantIDOrNull: "1"},
		{name: "tools/call without params has no tool", payload: `{"id":1,"method":"tools/call"}`, wantID: "1", wantHasID: true, wantMethod: "tools/call", wantIDOrNull: "1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			meta := parseRPCRequestMetadata([]byte(tc.payload))
			if string(meta.ID) != tc.wantID || meta.HasID != tc.wantHasID || meta.Method != tc.wantMethod || meta.ToolName != tc.wantTool {
				t.Fatalf("metadata = id %q hasID %v method %q tool %q; want id %q hasID %v method %q tool %q",
					meta.ID, meta.HasID, meta.Method, meta.ToolName, tc.wantID, tc.wantHasID, tc.wantMethod, tc.wantTool)
			}
			if got := string(rpcIDOrNull(meta)); got != tc.wantIDOrNull {
				t.Fatalf("rpcIDOrNull = %s, want %s", got, tc.wantIDOrNull)
			}
		})
	}
}

func TestB3RPCIDOrNullIgnoresIDWithoutHasID(t *testing.T) {
	t.Parallel()
	if got := string(rpcIDOrNull(rpcRequestMetadata{ID: json.RawMessage("7")})); got != "null" {
		t.Fatalf("rpcIDOrNull = %s, want null when HasID is false", got)
	}
	if got := string(rpcIDOrNull(rpcRequestMetadata{HasID: true})); got != "null" {
		t.Fatalf("rpcIDOrNull = %s, want null when ID is empty", got)
	}
}

func TestB3ExtractHTTPErrorMessage(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 500)
	cases := []struct {
		name    string
		status  int
		payload string
		want    string
	}{
		{name: "json error string", status: 403, payload: `{"error":"denied by policy"}`, want: "denied by policy"},
		{name: "json error object message", status: 403, payload: `{"error":{"message":"no grant"}}`, want: "no grant"},
		{name: "blank json error falls back to raw text", status: 403, payload: `{"error":"  "}`, want: `{"error":"  "}`},
		{name: "plain text body", status: 502, payload: "  upstream down \n", want: "upstream down"},
		{name: "text of exactly 240 bytes kept whole", status: 500, payload: long[:240], want: long[:240]},
		{name: "long text truncated to 240 bytes", status: 500, payload: long[:241], want: long[:240]},
		{name: "empty body uses status text", status: 404, want: "Not Found"},
		{name: "whitespace body uses status text", status: 404, payload: " \n ", want: "Not Found"},
		{name: "unknown status without body", status: 599, want: "upstream HTTP 599"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := extractHTTPErrorMessage(tc.status, []byte(tc.payload)); got != tc.want {
				t.Fatalf("extractHTTPErrorMessage = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestB3JSONRPCHTTPError(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name         string
		payload      string
		wantUpstream bool
	}{
		{name: "small body is attached", payload: "boom", wantUpstream: true},
		{name: "body at the 4096 byte limit is attached", payload: strings.Repeat("a", 4096), wantUpstream: true},
		{name: "body over the limit is dropped", payload: strings.Repeat("a", 4097)},
		{name: "empty body is omitted"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := b3Decode(t, jsonRPCHTTPError(json.RawMessage(`"req-1"`), http.StatusBadGateway, "bad gateway", []byte(tc.payload)))
			if got["jsonrpc"] != "2.0" || got["id"] != "req-1" {
				t.Fatalf("envelope = %v, want jsonrpc 2.0 and echoed id", got)
			}
			errObj := got["error"].(map[string]any)
			if errObj["code"] != float64(-32000) || errObj["message"] != "bad gateway" {
				t.Fatalf("error = %v, want code -32000 and message", errObj)
			}
			data := errObj["data"].(map[string]any)
			if data["http_status"] != float64(http.StatusBadGateway) {
				t.Fatalf("data = %v, want http_status 502", data)
			}
			body, has := data["upstream_body"]
			if has != tc.wantUpstream || (has && body != tc.payload) {
				t.Fatalf("upstream_body present=%v, want %v", has, tc.wantUpstream)
			}
		})
	}
}

func TestB3JSONRPCParseError(t *testing.T) {
	t.Parallel()
	got := b3Decode(t, jsonRPCParseError("unexpected EOF"))
	want := map[string]any{
		"jsonrpc": "2.0",
		"id":      nil,
		"error": map[string]any{
			"code":    float64(-32700),
			"message": "parse error",
			"data":    map[string]any{"detail": "unexpected EOF"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parse error = %v, want %v", got, want)
	}
}

func TestB3IsSessionExpiredBody(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		body string
		want bool
	}{
		{name: "empty body", want: false},
		{name: "not json", body: "session_expired", want: false},
		{name: "string error session_expired", body: `{"error":"session_expired"}`, want: true},
		{name: "string error is case-insensitive", body: `{"error":"Session_Not_Found"}`, want: true},
		{name: "object message", body: `{"error":{"message":"session_not_found for id"}}`, want: true},
		{name: "object string code", body: `{"error":{"message":"denied","code":"session_expired"}}`, want: true},
		{name: "unrelated denial", body: `{"error":"forbidden"}`, want: false},
		{name: "numeric code is ignored", body: `{"error":{"message":"denied","code":-32000}}`, want: false},
		{name: "missing error", body: `{"result":{}}`, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := isSessionExpiredBody([]byte(tc.body)); got != tc.want {
				t.Fatalf("isSessionExpiredBody(%s) = %v, want %v", tc.body, got, tc.want)
			}
		})
	}
}

func TestB3InjectRuntimeStatus(t *testing.T) {
	t.Parallel()
	unchanged := []struct{ name, body string }{
		{name: "not json", body: "plain"},
		{name: "non-object json", body: `[1,2]`},
		{name: "success response", body: `{"jsonrpc":"2.0","id":1,"result":{}}`},
		{name: "wrong jsonrpc version", body: `{"jsonrpc":"1.0","id":1,"error":{"code":1,"message":"m"}}`},
		{name: "null error", body: `{"jsonrpc":"2.0","id":1,"error":null}`},
		{name: "string error is not a rpc error object", body: `{"jsonrpc":"2.0","id":1,"error":"boom"}`},
	}
	for _, tc := range unchanged {
		t.Run("unchanged/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if got := injectRuntimeStatus([]byte(tc.body), "session_expired"); !bytes.Equal(got, []byte(tc.body)) {
				t.Fatalf("body changed to %s", got)
			}
		})
	}

	injected := []struct {
		name     string
		body     string
		wantData map[string]any
	}{
		{name: "error without data gets a data object", body: `{"jsonrpc":"2.0","id":"a","error":{"code":-32000,"message":"gone"}}`,
			wantData: map[string]any{"runtime_status": "session_expired"}},
		{name: "existing data is preserved", body: `{"jsonrpc":"2.0","id":"a","error":{"code":-32000,"message":"gone","data":{"http_status":401}}}`,
			wantData: map[string]any{"http_status": float64(401), "runtime_status": "session_expired"}},
		{name: "existing runtime_status is overwritten", body: `{"jsonrpc":"2.0","id":"a","error":{"code":-32000,"message":"gone","data":{"runtime_status":"old"}}}`,
			wantData: map[string]any{"runtime_status": "session_expired"}},
	}
	for _, tc := range injected {
		t.Run("injected/"+tc.name, func(t *testing.T) {
			t.Parallel()
			got := b3Decode(t, injectRuntimeStatus([]byte(tc.body), "session_expired"))
			if got["id"] != "a" || got["jsonrpc"] != "2.0" {
				t.Fatalf("envelope = %v, want id and jsonrpc preserved", got)
			}
			errObj := got["error"].(map[string]any)
			if errObj["code"] != float64(-32000) || errObj["message"] != "gone" {
				t.Fatalf("error = %v, want code and message preserved", errObj)
			}
			if !reflect.DeepEqual(errObj["data"], tc.wantData) {
				t.Fatalf("data = %v, want %v", errObj["data"], tc.wantData)
			}
		})
	}
}

func TestB3LogRuntimeDenial(t *testing.T) {
	t.Parallel()
	meta := rpcRequestMetadata{Method: "tools/call", ToolName: "refund"}
	cases := []struct {
		name    string
		level   string
		status  int
		message string
		meta    rpcRequestMetadata
		want    string // exact output, empty means nothing logged
	}{
		{name: "4xx at info level logs method and tool", level: " INFO ", status: 403, message: "denied", meta: meta, want: "adapter: 403 denied method=tools/call tool=refund\n"},
		{name: "non-info level is silent", level: "error", status: 403, message: "denied", meta: meta},
		{name: "empty level is silent", status: 403, message: "denied", meta: meta},
		{name: "5xx is not a denial", level: "info", status: 500, message: "bad gateway", meta: meta},
		{name: "2xx is not a denial", level: "info", status: 200, message: "ok", meta: meta},
		{name: "399 is not a denial", level: "info", status: 399, message: "redirect"},
		{name: "400 is the first denial", level: "info", status: 400, message: "bad", want: "adapter: 400 bad\n"},
		{name: "no method or tool omits those fields", level: "info", status: 401, message: "unauthorized", want: "adapter: 401 unauthorized\n"},
		{name: "newlines cannot split the line", level: "info", status: 403, message: "denied\nforged: 200 ok\r\nmore",
			meta: rpcRequestMetadata{Method: "tools/call\nx", ToolName: "a\rb"}, want: "adapter: 403 denied_forged:_200_ok_more method=tools/call_x tool=a_b\n"},
		{name: "blank message is unknown", level: "info", status: 403, message: " \n ", want: "adapter: 403 unknown\n"},
		{name: "long field truncated to 120 bytes", level: "info", status: 403, message: strings.Repeat("m", 300), want: "adapter: 403 " + strings.Repeat("m", 120) + "\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			logRuntimeDenial(tc.level, &buf, "adapter", tc.status, tc.message, tc.meta)
			if buf.String() != tc.want {
				t.Fatalf("log output = %q, want %q", buf.String(), tc.want)
			}
		})
	}
}
