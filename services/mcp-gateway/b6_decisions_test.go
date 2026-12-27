package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	policypkg "mcp-runtime/pkg/policy"
)

func TestB6MetricReasonLabel(t *testing.T) {
	for _, tc := range []struct {
		name     string
		decision policypkg.Decision
		want     string
	}{
		{"explicit reason is kept", policypkg.Decision{Reason: "tool_not_granted"}, "tool_not_granted"},
		{"reason is trimmed", policypkg.Decision{Reason: "  trust_too_low "}, "trust_too_low"},
		{"allowed without reason", policypkg.Decision{Allowed: true}, "allowed"},
		{"denied without reason", policypkg.Decision{}, "denied"},
		{"blank reason on a deny", policypkg.Decision{Reason: "   "}, "denied"},
		{"blank reason on an allow", policypkg.Decision{Allowed: true, Reason: "  "}, "allowed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := metricReason(tc.decision); got != tc.want {
				t.Fatalf("metricReason() = %q, want %q", got, tc.want)
			}
		})
	}
}

// The outcome label is a closed set: arbitrary reasons must collapse to "other"
// so request data can never become a label value.
func TestB6MetricOAuthOutcomeIsClosedSet(t *testing.T) {
	for _, tc := range []struct {
		name    string
		allowed bool
		reason  string
		want    string
	}{
		{"allowed is success regardless of reason", true, "anything", "success"},
		{"missing token", false, "missing_bearer_token", "missing_bearer_token"},
		{"invalid token", false, "invalid_token", "invalid_token"},
		{"provider unavailable", false, "oauth_provider_unavailable", "oauth_provider_unavailable"},
		{"config missing", false, "oauth_config_missing", "oauth_config_missing"},
		{"issuer missing", false, "oauth_issuer_missing", "oauth_issuer_missing"},
		{"audience missing", false, "oauth_audience_missing", "oauth_audience_missing"},
		{"success reason on a deny is not trusted", false, "success", "other"},
		{"unknown reason", false, "subject=alice@example.com", "other"},
		{"empty reason", false, "", "other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := metricOAuthOutcome(tc.allowed, tc.reason); got != tc.want {
				t.Fatalf("metricOAuthOutcome(%v, %q) = %q, want %q", tc.allowed, tc.reason, got, tc.want)
			}
		})
	}
}

func TestB6ExtractToken(t *testing.T) {
	for _, tc := range []struct {
		name, header, value, want string
	}{
		{"authorization header takes a bearer token", "Authorization", "Bearer abc", "abc"},
		{"authorization header name is case-insensitive", " AUTHORIZATION ", "Bearer abc", "abc"},
		{"authorization header rejects a raw token", "Authorization", "abc", ""},
		{"custom header accepts a bearer token", "X-Token", "Bearer abc", "abc"},
		{"custom header accepts a raw token", "X-Token", "abc", "abc"},
		{"blank value", "X-Token", "   ", ""},
		{"empty value on authorization", "Authorization", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractToken(tc.header, tc.value); got != tc.want {
				t.Fatalf("extractToken(%q, %q) = %q, want %q", tc.header, tc.value, got, tc.want)
			}
		})
	}
}

func TestB6DeniedResponseStatus(t *testing.T) {
	for _, tc := range []struct {
		name     string
		decision policypkg.Decision
		want     int
	}{
		{"no status defaults to 403", policypkg.Decision{Reason: "tool_not_granted"}, http.StatusForbidden},
		{"explicit status is preserved", policypkg.Decision{Reason: "rate_limited", Status: http.StatusTooManyRequests}, http.StatusTooManyRequests},
		{"service unavailable is preserved", policypkg.Decision{Reason: "credential_unavailable", Status: http.StatusServiceUnavailable}, http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			final := writeDeniedResponse(recorder, nil, "", tc.decision)
			if recorder.Code != tc.want || final.Status != tc.want {
				t.Fatalf("status = %d (decision %d), want %d", recorder.Code, final.Status, tc.want)
			}
			var body map[string]any
			if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil || body["error"] != tc.decision.Reason {
				t.Fatalf("body = %s, want {\"error\":%q}", recorder.Body.String(), tc.decision.Reason)
			}
		})
	}
}

func b6ConfigStatus(t *testing.T, s *gatewayServer) configStatus {
	t.Helper()
	recorder := httptest.NewRecorder()
	s.handleConfigStatus(recorder, httptest.NewRequest(http.MethodGet, "/config/status", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("config status code = %d, want 200", recorder.Code)
	}
	if ct := recorder.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
	var status configStatus
	if err := json.Unmarshal(recorder.Body.Bytes(), &status); err != nil {
		t.Fatalf("Unmarshal(%s) error = %v", recorder.Body.String(), err)
	}
	return status
}

func TestB6ConfigStatusReportsReloadState(t *testing.T) {
	t.Run("not ready before the first valid load", func(t *testing.T) {
		s := newCacheTestServer("")
		s.snapshotPolicy(seedSnapshot(s.defaultPolicyDocument()))
		status := b6ConfigStatus(t, s)
		if status.Ready || status.LoadedAt != "" || status.Revision != "" || status.LastReloadError != "" {
			t.Fatalf("status = %+v, want not ready with no load time, revision or error", status)
		}
	})

	t.Run("first load fails", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "policy.json")
		if err := os.WriteFile(file, []byte("{not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		s := newCacheTestServer(file)
		if err := s.reloadPolicy(); err == nil {
			t.Fatal("reloadPolicy() error = nil for a corrupt file")
		}
		status := b6ConfigStatus(t, s)
		if status.Ready || status.LastReloadError == "" {
			t.Fatalf("status = %+v, want not ready with the reload error", status)
		}
	})

	t.Run("later reload fails and last-known-good is retained", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "policy.json")
		good := writeStampedPolicy(t, file, nil)
		s := newCacheTestServer(file)
		if err := s.reloadPolicy(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("{not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := s.reloadPolicy(); err == nil {
			t.Fatal("reloadPolicy() error = nil for a corrupt file")
		}
		status := b6ConfigStatus(t, s)
		if !status.Ready || status.Revision != good.Revision || status.LastReloadError == "" {
			t.Fatalf("status = %+v, want ready on revision %q with the reload error", status, good.Revision)
		}
	})
}
