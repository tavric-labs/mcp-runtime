package controlplane

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
)

// ServerStatusInvalid is the ServerInfo status of an MCPServer whose stored
// object could not be decoded. Such an entry carries object metadata only: no
// field derived from the spec is set, and Message says the spec was unreadable.
const ServerStatusInvalid = "Invalid"

// ServerInfo is the control-plane projection of an MCPServer and its backing
// workload status.
type ServerInfo struct {
	Name        string            `json:"name"`
	Namespace   string            `json:"namespace"`
	UID         string            `json:"uid,omitempty"`
	TeamID      string            `json:"team_id,omitempty"`
	Image       string            `json:"image,omitempty"`
	ImageTag    string            `json:"image_tag,omitempty"`
	Description string            `json:"description,omitempty"`
	Ready       string            `json:"ready"`
	Status      string            `json:"status"`
	Message     string            `json:"message,omitempty"`
	Conditions  []ServerCondition `json:"conditions,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	CreatedAt   string            `json:"created_at"`
	Endpoint    string            `json:"endpoint,omitempty"`
	// AuthMode is "header" when the server delegates credential checks to
	// upstream headers, or "oauth" when OAuth support is configured.
	// Empty means authentication support is not reported.
	AuthMode string `json:"auth_mode,omitempty"`
	// AuthHeaders are credential header names for header auth. Values are
	// never copied onto this summary.
	AuthHeaders []string `json:"auth_headers,omitempty"`
	// CredentialPresence is "any" or "all" for header auth.
	CredentialPresence string                      `json:"credential_presence,omitempty"`
	GatewayEnabled     bool                        `json:"gateway_enabled"`
	ServicePort        int32                       `json:"service_port,omitempty"`
	Generation         int64                       `json:"generation,omitempty"`
	Tools              []ServerTool                `json:"tools,omitempty"`
	Prompts            []mcpv1alpha1.InventoryItem `json:"prompts"`
	Resources          []mcpv1alpha1.InventoryItem `json:"resources"`
	Tasks              []mcpv1alpha1.InventoryItem `json:"tasks"`
	RuntimeStatus      ServerRuntimeStatus         `json:"runtime_status"`
	// Egress reports the declared external egress and whether an administrator
	// approved it. Nil when the server declares none.
	Egress *ServerEgressInfo `json:"egress,omitempty"`
}

// ServerTool is the API view of a declared tool. It carries the same values as
// the MCPServer spec's ToolConfig with snake_case field names, because API
// responses are snake_case while Kubernetes manifests keep their own style.
type ServerTool struct {
	Name          string                     `json:"name"`
	Description   string                     `json:"description,omitempty"`
	RequiredTrust mcpv1alpha1.TrustLevel     `json:"required_trust,omitempty"`
	SideEffect    mcpv1alpha1.ToolSideEffect `json:"side_effect"`
	RiskLevel     mcpv1alpha1.ToolRiskLevel  `json:"risk_level,omitempty"`
	Labels        map[string]string          `json:"labels,omitempty"`
}

// ServerCondition is the API view of a Kubernetes status condition.
type ServerCondition struct {
	Type               string                 `json:"type"`
	Status             metav1.ConditionStatus `json:"status"`
	ObservedGeneration int64                  `json:"observed_generation,omitempty"`
	LastTransitionTime metav1.Time            `json:"last_transition_time"`
	Reason             string                 `json:"reason"`
	Message            string                 `json:"message"`
}

// ServerErrorEvent is the API view of the last observed server error. The
// operator keeps the error after the server recovers, so Resolved says whether
// it is history: it is set once the server is Ready again. ResolvedAt is the
// condition transition that followed the error, when one is recorded.
type ServerErrorEvent struct {
	Reason     string       `json:"reason"`
	Message    string       `json:"message"`
	ObservedAt metav1.Time  `json:"observed_at"`
	Resolved   bool         `json:"resolved,omitempty"`
	ResolvedAt *metav1.Time `json:"resolved_at,omitempty"`
}

// ServerEgressInfo summarizes spec.egress and its admin approval.
type ServerEgressInfo struct {
	Hosts    []string `json:"hosts"`
	Ports    []int32  `json:"ports"`
	Approved bool     `json:"approved"`
}

// ServerRuntimeStatus combines operator-owned rollout state with observations
// available from the runtime API. Session details are populated only for
// callers allowed to inspect server activity.
type ServerRuntimeStatus struct {
	Transport        string             `json:"transport,omitempty"`
	ConnectionState  string             `json:"connection_state,omitempty"`
	AuthSource       string             `json:"auth_source,omitempty"`
	LastError        *ServerErrorEvent  `json:"last_error,omitempty"`
	LastProbeTime    string             `json:"last_probe_time,omitempty"`
	LastSession      *ServerLastSession `json:"last_session,omitempty"`
	LastSessionState string             `json:"last_session_state,omitempty"`
}

// ServerLastSession identifies the latest observed gateway call using an MCP
// session. It deliberately omits caller identity and request payloads.
type ServerLastSession struct {
	ID        string `json:"id"`
	Namespace string `json:"namespace,omitempty"`
	UsedAt    string `json:"used_at"`
	ToolName  string `json:"tool_name,omitempty"`
}

// ServerDeploymentStatus summarizes readiness for the Deployment that backs an
// MCPServer.
type ServerDeploymentStatus struct {
	Ready  string
	Status string
}

// ListServersResult contains MCPServer summaries and metadata about fallback
// behavior used while reading them.
type ListServersResult struct {
	Servers                []ServerInfo
	CRDError               error
	UsedDeploymentFallback bool
}
