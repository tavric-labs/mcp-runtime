package httperrors_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"mcp-platform-api/internal/httperrors"
)

func TestHelpersWriteStatusEnvelopeAndMessage(t *testing.T) {
	tests := []struct {
		name        string
		write       func(w http.ResponseWriter)
		wantStatus  int
		wantCode    string
		wantMessage string
		wantAllow   string
	}{
		{"Unauthorized", func(w http.ResponseWriter) { httperrors.Unauthorized(w) }, 401, "unauthorized", "unauthorized", ""},
		{"Forbidden", func(w http.ResponseWriter) { httperrors.Forbidden(w, "nope") }, 403, "forbidden", "nope", ""},
		{"NotFound", func(w http.ResponseWriter) { httperrors.NotFound(w, "missing") }, 404, "not_found", "missing", ""},
		{"BadRequest", func(w http.ResponseWriter) { httperrors.BadRequest(w, "bad body") }, 400, "invalid_request_body", "bad body", ""},
		{"InvalidQuery", func(w http.ResponseWriter) { httperrors.InvalidQuery(w, "bad query") }, 400, "invalid_query_param", "bad query", ""},
		{"MethodNotAllowed with allow", func(w http.ResponseWriter) { httperrors.MethodNotAllowed(w, "GET, POST") }, 405, "method_not_allowed", "method not allowed", "GET, POST"},
		{"MethodNotAllowed without allow", func(w http.ResponseWriter) { httperrors.MethodNotAllowed(w, "") }, 405, "method_not_allowed", "method not allowed", ""},
		{"PlatformUnavailable", func(w http.ResponseWriter) { httperrors.PlatformUnavailable(w) }, 503, "service_unavailable", "platform identity database not configured", ""},
		{"UserKeyStoreUnavailable", func(w http.ResponseWriter) { httperrors.UserKeyStoreUnavailable(w) }, 503, "service_unavailable", "user api key store not configured", ""},
		{"OIDCNotConfigured", func(w http.ResponseWriter) { httperrors.OIDCNotConfigured(w) }, 503, "service_unavailable", "oidc not configured", ""},
		// AuthFailed and LoginFailed are server errors (500), not 401, by current contract.
		{"AuthFailed", func(w http.ResponseWriter) { httperrors.AuthFailed(w) }, 500, "auth_failed", "auth failed", ""},
		{"LoginFailed", func(w http.ResponseWriter) { httperrors.LoginFailed(w) }, 500, "auth_failed", "login failed", ""},
		{"QueryFailed", func(w http.ResponseWriter) { httperrors.QueryFailed(w, "query broke") }, 500, "query_failed", "query broke", ""},
		{"Internal", func(w http.ResponseWriter) { httperrors.Internal(w, "boom") }, 500, "internal_error", "boom", ""},
		{"TooManyRequests", func(w http.ResponseWriter) { httperrors.TooManyRequests(w) }, 429, "too_many_requests", "too many requests", ""},
		// InvalidCredentials is 401 with the generic unauthorized code.
		{"InvalidCredentials", func(w http.ResponseWriter) { httperrors.InvalidCredentials(w) }, 401, "unauthorized", "invalid credentials", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			tc.write(rec)
			if rec.Code != tc.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
			var body map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("body is not a JSON envelope: %v (%q)", err, rec.Body.String())
			}
			if body["error"] != tc.wantCode {
				t.Errorf("error code = %q, want %q", body["error"], tc.wantCode)
			}
			if body["message"] != tc.wantMessage {
				t.Errorf("message = %q, want %q", body["message"], tc.wantMessage)
			}
			if got := rec.Header().Get("allow"); got != tc.wantAllow {
				t.Errorf("allow header = %q, want %q", got, tc.wantAllow)
			}
		})
	}
}
