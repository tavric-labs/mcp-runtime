package runtimeapi

import (
	"net/http"
	"regexp"
)

// Grant and session validators are shared with manifests, so their messages
// name manifest fields (serverRef, maxTrust). API bodies are snake_case, and an
// API caller must be told about the names it sent. The translation happens
// here, at the API boundary, so manifest validation keeps its own wording.
var apiFieldNameByManifestName = map[string]string{
	"serverRef":          "server_ref",
	"maxTrust":           "max_trust",
	"allowedSideEffects": "allowed_side_effects",
	"policyVersion":      "policy_version",
	"expiresAt":          "expires_at",
	"toolRules":          "tool_rules",
	"primitiveRules":     "primitive_rules",
	"requiredTrust":      "required_trust",
	"consentedTrust":     "consented_trust",
	"humanID":            "human_id",
	"agentID":            "agent_id",
	"teamID":             "team_id",
	"grantName":          "grant_name",
	"grantNamespace":     "grant_namespace",
}

var manifestFieldName = regexp.MustCompile(`\b(serverRef|maxTrust|allowedSideEffects|policyVersion|expiresAt|toolRules|primitiveRules|requiredTrust|consentedTrust|humanID|agentID|teamID|grantName|grantNamespace)\b`)

// apiFieldNames rewrites whole-word manifest field names to their API names.
func apiFieldNames(message string) string {
	return manifestFieldName.ReplaceAllStringFunc(message, func(name string) string {
		return apiFieldNameByManifestName[name]
	})
}

// writeAccessError is writeAPIError for the grant, session and adapter
// endpoints, whose bodies are snake_case.
func writeAccessError(w http.ResponseWriter, status int, message string, cause ...error) {
	writeAPIError(w, status, apiFieldNames(message), cause...)
}
