package runtimeapi

import (
	"encoding/json"
	"regexp"
	"testing"
	"time"
)

var camelCaseJSONKey = regexp.MustCompile(`"[a-z0-9]+[A-Z][A-Za-z0-9]*":`)

// Adapter bodies are API payloads, so they follow the API's snake_case rule.
// An installed adapter and the platform must agree on these names.
func TestAdapterWireFormatIsSnakeCase(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	for name, value := range map[string]any{
		"session request":      adapterSessionRequest{ServerName: "s", Namespace: "n", AgentID: "a", RequestedTrust: "low", RequestedTTL: "1h"},
		"session response":     adapterSessionResponse{Name: "x", HumanID: "h", AgentID: "a", TeamID: "t", ServerName: "s", ConsentedTrust: "low", PolicyVersion: "v1", ExpiresAt: now, TrustDomain: "d"},
		"preflight request":    adapterPreflightRequest{ServerName: "s", Namespace: "n", AgentID: "a"},
		"preflight response":   adapterPreflightResponse{Ready: true, AdapterCertificates: true, IssuerReady: true, TrustDomain: "d", RouteEligible: true, RouteReady: true},
		"certificate response": adapterCertificateResponse{Certificate: "c", CABundle: "b", SPIFFEID: "spiffe://d/x", ExpiresAt: now},
	} {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if key := camelCaseJSONKey.Find(raw); key != nil {
			t.Errorf("%s has camelCase key %s in %s", name, key, raw)
		}
	}
	raw, _ := json.Marshal(adapterSessionResponse{HumanID: "h", AgentID: "a", ServerName: "s", ConsentedTrust: "low"})
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"human_id": "h", "agent_id": "a", "server_name": "s", "consented_trust": "low"} {
		if got[key] != want {
			t.Errorf("%s = %v, want %q in %s", key, got[key], want, raw)
		}
	}
}
