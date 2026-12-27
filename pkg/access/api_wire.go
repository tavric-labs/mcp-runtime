package access

import (
	"bytes"
	"encoding/json"
)

// The grant and session API bodies are snake_case, like every other API
// payload. The manifest types they are built from (SubjectRef, ToolRule and
// the spec types) keep their Kubernetes field names, because users apply those
// as YAML. The shadow types below are the only place the two meet.

// APISubject is SubjectRef as it appears in API bodies.
type APISubject struct {
	HumanID HumanID `json:"human_id,omitempty"`
	AgentID AgentID `json:"agent_id,omitempty"`
	TeamID  TeamID  `json:"team_id,omitempty"`
}

// APIToolRule is ToolRule as it appears in API bodies.
type APIToolRule struct {
	Name          string         `json:"name"`
	Decision      PolicyDecision `json:"decision"`
	RequiredTrust TrustLevel     `json:"required_trust,omitempty"`
}

// APIToolRules converts manifest tool rules to their API form, keeping nil as nil.
func APIToolRules(rules []ToolRule) []APIToolRule {
	if rules == nil {
		return nil
	}
	out := make([]APIToolRule, len(rules))
	for i, rule := range rules {
		out[i] = APIToolRule(rule)
	}
	return out
}

// ToolRulesFromAPI converts API tool rules to their manifest form, keeping nil as nil.
func ToolRulesFromAPI(rules []APIToolRule) []ToolRule {
	if rules == nil {
		return nil
	}
	out := make([]ToolRule, len(rules))
	for i, rule := range rules {
		out[i] = ToolRule(rule)
	}
	return out
}

// decodeStrict rejects fields the API does not define. A body in an earlier
// naming style would otherwise lose its expiry or trust limit without an error.
func decodeStrict(data []byte, into any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode(into)
}

type grantApplyWire struct {
	Mode               *GrantMode       `json:"mode,omitempty"`
	Name               string           `json:"name"`
	Namespace          string           `json:"namespace"`
	ServerRef          ServerReference  `json:"server_ref"`
	Subject            APISubject       `json:"subject"`
	MaxTrust           TrustLevel       `json:"max_trust"`
	AllowedSideEffects []ToolSideEffect `json:"allowed_side_effects"`
	PolicyVersion      string           `json:"policy_version"`
	Disabled           *bool            `json:"disabled,omitempty"`
	ExpiresAt          *Time            `json:"expires_at,omitempty"`
	ToolRules          []APIToolRule    `json:"tool_rules"`
	PrimitiveRules     []PrimitiveRule  `json:"primitive_rules,omitempty"`
}

// MarshalJSON writes the API body.
func (r GrantApplyRequest) MarshalJSON() ([]byte, error) {
	return json.Marshal(grantApplyWire{
		Mode: r.Mode, Name: r.Name, Namespace: r.Namespace, ServerRef: r.ServerRef, Subject: APISubject(r.Subject),
		MaxTrust: r.MaxTrust, AllowedSideEffects: r.AllowedSideEffects, PolicyVersion: r.PolicyVersion,
		Disabled: r.Disabled, ExpiresAt: r.ExpiresAt, ToolRules: APIToolRules(r.ToolRules), PrimitiveRules: r.PrimitiveRules,
	})
}

// UnmarshalJSON reads the API body and rejects unknown fields.
func (r *GrantApplyRequest) UnmarshalJSON(data []byte) error {
	var w grantApplyWire
	if err := decodeStrict(data, &w); err != nil {
		return err
	}
	*r = GrantApplyRequest{
		Mode: w.Mode, Name: w.Name, Namespace: w.Namespace, ServerRef: w.ServerRef, Subject: SubjectRef(w.Subject),
		MaxTrust: w.MaxTrust, AllowedSideEffects: w.AllowedSideEffects, PolicyVersion: w.PolicyVersion,
		Disabled: w.Disabled, ExpiresAt: w.ExpiresAt, ToolRules: ToolRulesFromAPI(w.ToolRules), PrimitiveRules: w.PrimitiveRules,
	}
	return nil
}

type sessionApplyWire struct {
	Name           string          `json:"name"`
	Namespace      string          `json:"namespace"`
	ServerRef      ServerReference `json:"server_ref"`
	Subject        APISubject      `json:"subject"`
	ConsentedTrust TrustLevel      `json:"consented_trust"`
	ExpiresAt      *Time           `json:"expires_at"`
	Revoked        *bool           `json:"revoked,omitempty"`
	PolicyVersion  string          `json:"policy_version"`
	GrantName      string          `json:"grant_name,omitempty"`
	GrantNamespace string          `json:"grant_namespace,omitempty"`
}

// MarshalJSON writes the API body.
func (r SessionApplyRequest) MarshalJSON() ([]byte, error) {
	return json.Marshal(sessionApplyWire{
		Name: r.Name, Namespace: r.Namespace, ServerRef: r.ServerRef, Subject: APISubject(r.Subject),
		ConsentedTrust: r.ConsentedTrust, ExpiresAt: r.ExpiresAt, Revoked: r.Revoked, PolicyVersion: r.PolicyVersion,
		GrantName: r.GrantName, GrantNamespace: r.GrantNamespace,
	})
}

// UnmarshalJSON reads the API body and rejects unknown fields.
func (r *SessionApplyRequest) UnmarshalJSON(data []byte) error {
	var w sessionApplyWire
	if err := decodeStrict(data, &w); err != nil {
		return err
	}
	*r = SessionApplyRequest{
		Name: w.Name, Namespace: w.Namespace, ServerRef: w.ServerRef, Subject: SubjectRef(w.Subject),
		ConsentedTrust: w.ConsentedTrust, ExpiresAt: w.ExpiresAt, Revoked: w.Revoked, PolicyVersion: w.PolicyVersion,
		GrantName: w.GrantName, GrantNamespace: w.GrantNamespace,
	}
	return nil
}

type grantSummaryWire struct {
	Mode               GrantMode        `json:"mode,omitempty"`
	Name               string           `json:"name"`
	Namespace          string           `json:"namespace"`
	ServerRef          ServerReference  `json:"server_ref"`
	Subject            APISubject       `json:"subject"`
	MaxTrust           TrustLevel       `json:"max_trust"`
	AllowedSideEffects []ToolSideEffect `json:"allowed_side_effects,omitempty"`
	ExpiresAt          *Time            `json:"expires_at,omitempty"`
	Disabled           bool             `json:"disabled"`
	CreatedAt          string           `json:"created_at"`
	PolicyVersion      string           `json:"policy_version,omitempty"`
	ToolRules          []APIToolRule    `json:"tool_rules,omitempty"`
}

// MarshalJSON writes the API body.
func (s GrantSummary) MarshalJSON() ([]byte, error) {
	return json.Marshal(grantSummaryWire{
		Mode: s.Mode, Name: s.Name, Namespace: s.Namespace, ServerRef: s.ServerRef, Subject: APISubject(s.Subject),
		MaxTrust: s.MaxTrust, AllowedSideEffects: s.AllowedSideEffects, ExpiresAt: s.ExpiresAt, Disabled: s.Disabled,
		CreatedAt: s.CreatedAt, PolicyVersion: s.PolicyVersion, ToolRules: APIToolRules(s.ToolRules),
	})
}

// UnmarshalJSON reads the API body. Responses stay tolerant of added fields.
func (s *GrantSummary) UnmarshalJSON(data []byte) error {
	var w grantSummaryWire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	*s = GrantSummary{
		Mode: w.Mode, Name: w.Name, Namespace: w.Namespace, ServerRef: w.ServerRef, Subject: SubjectRef(w.Subject),
		MaxTrust: w.MaxTrust, AllowedSideEffects: w.AllowedSideEffects, ExpiresAt: w.ExpiresAt, Disabled: w.Disabled,
		CreatedAt: w.CreatedAt, PolicyVersion: w.PolicyVersion, ToolRules: ToolRulesFromAPI(w.ToolRules),
	}
	return nil
}

type sessionSummaryWire struct {
	Name            string          `json:"name"`
	Namespace       string          `json:"namespace"`
	ServerRef       ServerReference `json:"server_ref"`
	Subject         APISubject      `json:"subject"`
	ConsentedTrust  TrustLevel      `json:"consented_trust"`
	Revoked         bool            `json:"revoked"`
	ExpiresAt       *Time           `json:"expires_at,omitempty"`
	CreatedAt       string          `json:"created_at"`
	PolicyVersion   string          `json:"policy_version,omitempty"`
	ServerUID       string          `json:"server_uid,omitempty"`
	GrantName       string          `json:"grant_name,omitempty"`
	GrantNamespace  string          `json:"grant_namespace,omitempty"`
	RevokedAt       string          `json:"revoked_at,omitempty"`
	RevocationCause string          `json:"revocation_cause,omitempty"`
}

// MarshalJSON writes the API body.
func (s SessionSummary) MarshalJSON() ([]byte, error) {
	return json.Marshal(sessionSummaryWire{
		Name: s.Name, Namespace: s.Namespace, ServerRef: s.ServerRef, Subject: APISubject(s.Subject),
		ConsentedTrust: s.ConsentedTrust, Revoked: s.Revoked, ExpiresAt: s.ExpiresAt, CreatedAt: s.CreatedAt,
		PolicyVersion: s.PolicyVersion, ServerUID: s.ServerUID, GrantName: s.GrantName, GrantNamespace: s.GrantNamespace,
		RevokedAt: s.RevokedAt, RevocationCause: s.RevocationCause,
	})
}

// UnmarshalJSON reads the API body. Responses stay tolerant of added fields.
func (s *SessionSummary) UnmarshalJSON(data []byte) error {
	var w sessionSummaryWire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	*s = SessionSummary{
		Name: w.Name, Namespace: w.Namespace, ServerRef: w.ServerRef, Subject: SubjectRef(w.Subject),
		ConsentedTrust: w.ConsentedTrust, Revoked: w.Revoked, ExpiresAt: w.ExpiresAt, CreatedAt: w.CreatedAt,
		PolicyVersion: w.PolicyVersion, ServerUID: w.ServerUID, GrantName: w.GrantName, GrantNamespace: w.GrantNamespace,
		RevokedAt: w.RevokedAt, RevocationCause: w.RevocationCause,
	}
	return nil
}
