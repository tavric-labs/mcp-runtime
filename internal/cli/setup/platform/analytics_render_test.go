package platform

import (
	"encoding/base64"
	"errors"
	"gopkg.in/yaml.v3"
	"mcp-runtime/internal/cli/core"
	setupplan "mcp-runtime/internal/cli/setup/plan"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderAnalyticsSecretManifestReusesExistingPassword(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte("keep-me"))
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			if contains(spec.Args, "get") && contains(spec.Args, "secret") {
				for _, arg := range spec.Args {
					if strings.Contains(arg, "JWT_") {
						return &core.MockCommand{Args: spec.Args} // setup generates the key pair
					}
				}
				return &core.MockCommand{Args: spec.Args, OutputData: []byte(encoded)}
			}
			return &core.MockCommand{Args: spec.Args}
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	manifest, err := renderAnalyticsSecretManifest(kubectl)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	data := secretStringDataFromManifest(t, manifest)
	if data["GRAFANA_ADMIN_PASSWORD"] != "keep-me" {
		t.Fatalf("expected existing grafana password to be reused, got %q", data["GRAFANA_ADMIN_PASSWORD"])
	}
}

func TestRenderAnalyticsSecretManifestReusesExistingAPIKeys(t *testing.T) {
	apiKeyEncoded := base64.StdEncoding.EncodeToString([]byte("api-key"))
	ingestKeyEncoded := base64.StdEncoding.EncodeToString([]byte("ingest-key"))
	adminKeyEncoded := base64.StdEncoding.EncodeToString([]byte("admin-key"))
	uiKeyEncoded := base64.StdEncoding.EncodeToString([]byte("ui-key"))
	passwordEncoded := base64.StdEncoding.EncodeToString([]byte("grafana-password"))
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			switch {
			case contains(spec.Args, "jsonpath={.data.API_KEYS}"):
				return &core.MockCommand{Args: spec.Args, OutputData: []byte(apiKeyEncoded)}
			case contains(spec.Args, "jsonpath={.data.INGEST_API_KEYS}"):
				return &core.MockCommand{Args: spec.Args, OutputData: []byte(ingestKeyEncoded)}
			case contains(spec.Args, "jsonpath={.data.ADMIN_API_KEYS}"):
				return &core.MockCommand{Args: spec.Args, OutputData: []byte(adminKeyEncoded)}
			case contains(spec.Args, "jsonpath={.data.UI_API_KEY}"):
				return &core.MockCommand{Args: spec.Args, OutputData: []byte(uiKeyEncoded)}
			case contains(spec.Args, "jsonpath={.data.GRAFANA_ADMIN_PASSWORD}"):
				return &core.MockCommand{Args: spec.Args, OutputData: []byte(passwordEncoded)}
			default:
				return &core.MockCommand{Args: spec.Args}
			}
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	manifest, err := renderAnalyticsSecretManifest(kubectl)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	data := secretStringDataFromManifest(t, manifest)
	if data["API_KEYS"] != "api-key,ui-key" {
		t.Fatalf("expected existing API key list to include UI key, got %q", data["API_KEYS"])
	}
	if data["INGEST_API_KEYS"] != "ingest-key" {
		t.Fatalf("expected existing ingest API key list to be reused, got %q", data["INGEST_API_KEYS"])
	}
	if data["ADMIN_API_KEYS"] != "admin-key,ui-key" {
		t.Fatalf("expected existing admin API key list to include UI key, got %q", data["ADMIN_API_KEYS"])
	}
	if data["UI_API_KEY"] != "ui-key" {
		t.Fatalf("expected existing UI API key to be reused, got %q", data["UI_API_KEY"])
	}
	if data["POSTGRES_USER"] != "mcp_runtime" {
		t.Fatalf("expected default postgres user to be rendered, got %q", data["POSTGRES_USER"])
	}
	if data["POSTGRES_DB"] != "mcp_runtime" {
		t.Fatalf("expected default postgres db to be rendered, got %q", data["POSTGRES_DB"])
	}
	if !strings.HasPrefix(data["POSTGRES_DSN"], "postgres://mcp_runtime:") {
		t.Fatalf("expected derived postgres DSN to be rendered, got %q", data["POSTGRES_DSN"])
	}
	if data["GRAFANA_ADMIN_PASSWORD"] != "grafana-password" {
		t.Fatalf("expected existing grafana password to be reused, got %q", data["GRAFANA_ADMIN_PASSWORD"])
	}
}

func TestRenderAnalyticsSecretManifestUsesAdminEnv(t *testing.T) {
	t.Setenv("MCP_PLATFORM_ADMIN_EMAIL", "admin@example.com")
	t.Setenv("MCP_PLATFORM_ADMIN_PASSWORD", "bootstrap-password")
	t.Setenv("MCP_ADMIN_USERS", "ops@example.com, google-sub-123")
	kubectl := core.NewTestKubectlClient(&core.MockExecutor{})

	manifest, err := renderAnalyticsSecretManifest(kubectl)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	data := secretStringDataFromManifest(t, manifest)
	if data["PLATFORM_ADMIN_EMAIL"] != "admin@example.com" {
		t.Fatalf("expected platform admin email from env, got %q", data["PLATFORM_ADMIN_EMAIL"])
	}
	if data["PLATFORM_ADMIN_PASSWORD"] != "bootstrap-password" {
		t.Fatalf("expected platform admin password from env, got %q", data["PLATFORM_ADMIN_PASSWORD"])
	}
	for _, want := range []string{"ops@example.com", "google-sub-123", "admin@example.com"} {
		if !csvHasValue(data["ADMIN_USERS"], want) {
			t.Fatalf("expected ADMIN_USERS to include %q, got %q", want, data["ADMIN_USERS"])
		}
	}
}

func TestRenderAnalyticsSecretManifestRejectsPartialAdminBeforeReadingSecrets(t *testing.T) {
	for _, field := range []string{"MCP_PLATFORM_ADMIN_EMAIL", "MCP_PLATFORM_ADMIN_PASSWORD"} {
		t.Run(field, func(t *testing.T) {
			for _, key := range []string{"MCP_PLATFORM_ADMIN_EMAIL", "MCP_PLATFORM_ADMIN_PASSWORD", "PLATFORM_ADMIN_EMAIL", "PLATFORM_ADMIN_PASSWORD"} {
				t.Setenv(key, "")
			}
			t.Setenv(field, "test-value")
			reads := 0
			_, err := renderAnalyticsSecretManifestWithReader(func(string, string, string) (string, error) { reads++; return "", nil })
			if err == nil || !strings.Contains(err.Error(), "both") || reads != 0 {
				t.Fatalf("partial admin accepted or secrets read: err=%v reads=%d", err, reads)
			}
		})
	}
}

func TestRenderAnalyticsSecretManifestOmitsUnsetAdminPair(t *testing.T) {
	for _, key := range []string{"MCP_PLATFORM_ADMIN_EMAIL", "MCP_PLATFORM_ADMIN_PASSWORD", "PLATFORM_ADMIN_EMAIL", "PLATFORM_ADMIN_PASSWORD"} {
		t.Setenv(key, "")
	}
	manifest, err := renderAnalyticsSecretManifestWithReader(func(string, string, string) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	data := secretStringDataFromManifest(t, manifest)
	for _, key := range []string{"PLATFORM_ADMIN_EMAIL", "PLATFORM_ADMIN_PASSWORD"} {
		if _, exists := data[key]; exists {
			t.Fatalf("unset admin key %s was rendered", key)
		}
	}
}

func TestRenderAnalyticsSecretManifestPreservesExistingAdminPairOnRerun(t *testing.T) {
	for _, key := range []string{"MCP_PLATFORM_ADMIN_EMAIL", "MCP_PLATFORM_ADMIN_PASSWORD", "PLATFORM_ADMIN_EMAIL", "PLATFORM_ADMIN_PASSWORD"} {
		t.Setenv(key, "")
	}
	manifest, err := renderAnalyticsSecretManifestWithReader(func(_, _, key string) (string, error) {
		switch key {
		case "PLATFORM_ADMIN_EMAIL":
			return "admin@example.com", nil
		case "PLATFORM_ADMIN_PASSWORD":
			return "existing-password", nil
		}
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	data := secretStringDataFromManifest(t, manifest)
	if data["PLATFORM_ADMIN_EMAIL"] != "admin@example.com" || data["PLATFORM_ADMIN_PASSWORD"] != "existing-password" {
		t.Fatal("existing bootstrap pair was not retained")
	}
}

func TestRenderAnalyticsSecretManifestEscapesPostgresCredentialsInDSN(t *testing.T) {
	postgresUserEncoded := base64.StdEncoding.EncodeToString([]byte("user@runtime"))
	postgresPasswordEncoded := base64.StdEncoding.EncodeToString([]byte(`pa:ss?/#[%]`))
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			switch {
			case contains(spec.Args, "jsonpath={.data.POSTGRES_USER}"):
				return &core.MockCommand{Args: spec.Args, OutputData: []byte(postgresUserEncoded)}
			case contains(spec.Args, "jsonpath={.data.POSTGRES_PASSWORD}"):
				return &core.MockCommand{Args: spec.Args, OutputData: []byte(postgresPasswordEncoded)}
			default:
				return &core.MockCommand{Args: spec.Args}
			}
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	manifest, err := renderAnalyticsSecretManifest(kubectl)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	data := secretStringDataFromManifest(t, manifest)

	encodedUserInfo := url.UserPassword("user@runtime", `pa:ss?/#[%]`).String()
	want := "postgres://" + encodedUserInfo + "@mcp-postgres.mcp-platform.svc.cluster.local:5432/mcp_runtime?sslmode=disable"
	if data["POSTGRES_DSN"] != want {
		t.Fatalf("expected encoded postgres DSN %q, got %q", want, data["POSTGRES_DSN"])
	}
}

func TestRenderAnalyticsSecretManifestGeneratesKeysWhenMissing(t *testing.T) {
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			if contains(spec.Args, "get") && contains(spec.Args, "secret") {
				return &core.MockCommand{
					Args:       spec.Args,
					OutputData: []byte("Error from server (NotFound): secrets \"mcp-platform-api-credentials\" not found"),
					OutputErr:  errors.New("not found"),
				}
			}
			return &core.MockCommand{Args: spec.Args}
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	manifest, err := renderAnalyticsSecretManifest(kubectl)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	data := secretStringDataFromManifest(t, manifest)
	if data["API_KEYS"] == "" {
		t.Fatalf("expected generated API key, got %q", manifest)
	}
	if data["UI_API_KEY"] == "" {
		t.Fatalf("expected generated UI API key, got %q", manifest)
	}
	if data["INGEST_API_KEYS"] == "" {
		t.Fatalf("expected generated ingest API key, got %q", manifest)
	}
	if data["ADMIN_API_KEYS"] == "" {
		t.Fatalf("expected admin API key list, got %q", manifest)
	}
	if !csvHasValue(data["API_KEYS"], data["UI_API_KEY"]) {
		t.Fatalf("expected UI_API_KEY to be included in API_KEYS, got API_KEYS=%q UI_API_KEY=%q", data["API_KEYS"], data["UI_API_KEY"])
	}
	if !csvHasValue(data["ADMIN_API_KEYS"], data["UI_API_KEY"]) {
		t.Fatalf("expected UI_API_KEY to be included in ADMIN_API_KEYS, got ADMIN_API_KEYS=%q UI_API_KEY=%q", data["ADMIN_API_KEYS"], data["UI_API_KEY"])
	}
	if data["GRAFANA_ADMIN_PASSWORD"] == "" {
		t.Fatalf("expected generated grafana password, got %q", manifest)
	}
	if data["POSTGRES_PASSWORD"] == "" {
		t.Fatalf("expected generated postgres password, got %q", manifest)
	}
	if data["POSTGRES_DSN"] == "" {
		t.Fatalf("expected generated postgres DSN, got %q", manifest)
	}
	if data["JWT_SIGNING_KEY"] == "" || data["JWT_VERIFY_KEY"] == "" {
		t.Fatalf("expected generated jwt key pair, got %q", manifest)
	}
	if _, ok := data["JWT_SECRET"]; ok {
		t.Fatalf("the shared JWT_SECRET must no longer be generated, got %q", manifest)
	}
	if data["INTERNAL_AUTH_TOKEN"] == "" {
		t.Fatalf("expected generated internal auth token, got %q", manifest)
	}
}

func TestRenderAnalyticsSecretManifestSeedsDevLoginsInTestMode(t *testing.T) {
	t.Setenv("MCP_RUNTIME_TEST_MODE", "1")
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			if contains(spec.Args, "get") && contains(spec.Args, "secret") {
				return &core.MockCommand{
					Args:       spec.Args,
					OutputData: []byte("Error from server (NotFound): secrets \"mcp-platform-api-credentials\" not found"),
					OutputErr:  errors.New("not found"),
				}
			}
			return &core.MockCommand{Args: spec.Args}
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	manifest, err := renderAnalyticsSecretManifest(kubectl)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	data := secretStringDataFromManifest(t, manifest)
	if data["PLATFORM_DEV_LOGIN_ENABLED"] != "true" {
		t.Fatalf("expected dev login seed to be enabled, got %q", data["PLATFORM_DEV_LOGIN_ENABLED"])
	}
	if data["PLATFORM_DEV_USER_EMAIL"] != defaultDevUserEmail || data["PLATFORM_DEV_USER_PASSWORD"] != defaultDevUserPassword {
		t.Fatalf("unexpected dev user credentials: email=%q password=%q", data["PLATFORM_DEV_USER_EMAIL"], data["PLATFORM_DEV_USER_PASSWORD"])
	}
	if data["PLATFORM_DEV_ADMIN_EMAIL"] != defaultDevAdminEmail || data["PLATFORM_DEV_ADMIN_PASSWORD"] != defaultDevAdminPassword {
		t.Fatalf("unexpected dev admin credentials: email=%q password=%q", data["PLATFORM_DEV_ADMIN_EMAIL"], data["PLATFORM_DEV_ADMIN_PASSWORD"])
	}
}

func TestRenderAnalyticsSecretManifestDisablesExistingDevLoginsOutsideTestMode(t *testing.T) {
	encoded := func(value string) []byte {
		return []byte(base64.StdEncoding.EncodeToString([]byte(value)))
	}
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			switch {
			case contains(spec.Args, "jsonpath={.data.PLATFORM_DEV_LOGIN_ENABLED}"):
				return &core.MockCommand{Args: spec.Args, OutputData: encoded("true")}
			case contains(spec.Args, "jsonpath={.data.PLATFORM_DEV_USER_EMAIL}"):
				return &core.MockCommand{Args: spec.Args, OutputData: encoded(defaultDevUserEmail)}
			case contains(spec.Args, "jsonpath={.data.PLATFORM_DEV_USER_PASSWORD}"):
				return &core.MockCommand{Args: spec.Args, OutputData: encoded(defaultDevUserPassword)}
			case contains(spec.Args, "jsonpath={.data.PLATFORM_DEV_ADMIN_EMAIL}"):
				return &core.MockCommand{Args: spec.Args, OutputData: encoded(defaultDevAdminEmail)}
			case contains(spec.Args, "jsonpath={.data.PLATFORM_DEV_ADMIN_PASSWORD}"):
				return &core.MockCommand{Args: spec.Args, OutputData: encoded(defaultDevAdminPassword)}
			default:
				return &core.MockCommand{Args: spec.Args}
			}
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	manifest, err := renderAnalyticsSecretManifest(kubectl)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	data := secretStringDataFromManifest(t, manifest)
	if data["PLATFORM_DEV_LOGIN_ENABLED"] != "false" {
		t.Fatalf("expected dev login seed to be disabled outside test mode, got %q", data["PLATFORM_DEV_LOGIN_ENABLED"])
	}
	for _, key := range []string{
		"PLATFORM_DEV_USER_EMAIL",
		"PLATFORM_DEV_USER_PASSWORD",
		"PLATFORM_DEV_ADMIN_EMAIL",
		"PLATFORM_DEV_ADMIN_PASSWORD",
	} {
		if data[key] != "" {
			t.Fatalf("expected %s to be cleared outside test mode, got %q", key, data[key])
		}
	}
}

func TestRenderAnalyticsConfigManifestInjectsMTLSClusterIssuer(t *testing.T) {
	t.Setenv("MCP_MTLS_CLUSTER_ISSUER", "mcp-runtime-ca")
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			return &core.MockCommand{Args: spec.Args}
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	rendered, err := renderAnalyticsConfigManifest(kubectl, `apiVersion: v1
kind: ConfigMap
metadata:
  name: mcp-shared-config
  namespace: mcp-platform
data:
  MCP_MTLS_CLUSTER_ISSUER: ""
  PLATFORM_MODE: "org"
`, setupplan.PlatformModeOrg, AnalyticsImageSet{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var payload struct {
		Data map[string]string `yaml:"data"`
	}
	if err := yaml.Unmarshal([]byte(rendered), &payload); err != nil {
		t.Fatalf("unmarshal rendered config: %v", err)
	}
	if got := payload.Data["MCP_MTLS_CLUSTER_ISSUER"]; got != "mcp-runtime-ca" {
		t.Fatalf("expected MCP_MTLS_CLUSTER_ISSUER to be injected into the platform ConfigMap, got %q", got)
	}
}

func TestRenderAnalyticsConfigManifestPreservesExistingPublicOAuthConfig(t *testing.T) {
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			if commandHasArgs(spec, "get", "configmap", "mcp-shared-config", "-n", core.ComponentNamespace("platform-api"), "-o", "json") {
				return &core.MockCommand{
					Args:       spec.Args,
					OutputData: []byte(`{"data":{"GOOGLE_CLIENT_ID":"client.apps.googleusercontent.com","OIDC_ISSUER":"https://accounts.google.com","OIDC_AUDIENCE":"client.apps.googleusercontent.com","OIDC_JWKS_URL":"https://www.googleapis.com/oauth2/v3/certs","PLATFORM_MODE":"public"}}`),
				}
			}
			return &core.MockCommand{Args: spec.Args}
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	rendered, err := renderAnalyticsConfigManifest(kubectl, `apiVersion: v1
kind: ConfigMap
metadata:
  name: mcp-shared-config
  namespace: mcp-platform
data:
  GOOGLE_CLIENT_ID: ""
  OIDC_ISSUER: ""
  OIDC_AUDIENCE: ""
  OIDC_JWKS_URL: ""
  PLATFORM_MODE: "org"
`, "", AnalyticsImageSet{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var payload struct {
		APIVersion string            `yaml:"apiVersion"`
		Kind       string            `yaml:"kind"`
		Metadata   map[string]any    `yaml:"metadata"`
		Data       map[string]string `yaml:"data"`
	}
	if err := yaml.Unmarshal([]byte(rendered), &payload); err != nil {
		t.Fatalf("unmarshal rendered config: %v", err)
	}
	if payload.APIVersion != "v1" || payload.Kind != "ConfigMap" {
		t.Fatalf("expected manifest envelope to be preserved, got apiVersion=%q kind=%q", payload.APIVersion, payload.Kind)
	}
	if got := payload.Metadata["name"]; got != "mcp-shared-config" {
		t.Fatalf("expected metadata.name to be preserved, got %#v", got)
	}
	if got := payload.Data["GOOGLE_CLIENT_ID"]; got != "client.apps.googleusercontent.com" {
		t.Fatalf("expected GOOGLE_CLIENT_ID to be preserved, got %q", got)
	}
	if got := payload.Data["PLATFORM_MODE"]; got != setupplan.PlatformModePublic {
		t.Fatalf("expected PLATFORM_MODE to stay public, got %q", got)
	}
}

func TestRenderAnalyticsConfigManifestUsesGoogleEnvOnCleanInstall(t *testing.T) {
	t.Setenv("GOOGLE_CLIENT_ID", "env-client.apps.googleusercontent.com")
	kubectl := core.NewTestKubectlClient(&core.MockExecutor{})

	rendered, err := renderAnalyticsConfigManifest(kubectl, `apiVersion: v1
kind: ConfigMap
metadata:
  name: mcp-shared-config
  namespace: mcp-platform
data:
  GOOGLE_CLIENT_ID: ""
  OIDC_ISSUER: ""
  OIDC_AUDIENCE: ""
  OIDC_JWKS_URL: ""
  PLATFORM_MODE: "public"
`, setupplan.PlatformModePublic, AnalyticsImageSet{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var payload struct {
		Data map[string]string `yaml:"data"`
	}
	if err := yaml.Unmarshal([]byte(rendered), &payload); err != nil {
		t.Fatalf("unmarshal rendered config: %v", err)
	}
	if got := payload.Data["GOOGLE_CLIENT_ID"]; got != "env-client.apps.googleusercontent.com" {
		t.Fatalf("expected GOOGLE_CLIENT_ID from env, got %q", got)
	}
	if got := payload.Data["OIDC_ISSUER"]; got != "https://accounts.google.com" {
		t.Fatalf("expected Google issuer default, got %q", got)
	}
	if got := payload.Data["OIDC_AUDIENCE"]; got != "env-client.apps.googleusercontent.com" {
		t.Fatalf("expected OIDC_AUDIENCE to default to Google client ID, got %q", got)
	}
	if got := payload.Data["OIDC_JWKS_URL"]; got != "https://www.googleapis.com/oauth2/v3/certs" {
		t.Fatalf("expected Google JWKS default, got %q", got)
	}
}

func TestRenderAnalyticsConfigManifestDetectsK3sTraefikNamespace(t *testing.T) {
	swapKubernetesClientsForTest(t, platformTestClientsWithTraefikDeployment("kube-system"))
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			if commandHasArgs(spec, "get", "deployment", "-A", "--no-headers") {
				return &core.MockCommand{
					Args:       spec.Args,
					OutputData: []byte("kube-system traefik\n"),
				}
			}
			return &core.MockCommand{Args: spec.Args}
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	rendered, err := renderAnalyticsConfigManifest(kubectl, `apiVersion: v1
kind: ConfigMap
metadata:
  name: mcp-shared-config
  namespace: mcp-platform
data:
  PLATFORM_TRAEFIK_NAMESPACE: ""
`, setupplan.PlatformModePublic, AnalyticsImageSet{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var payload struct {
		Data map[string]string `yaml:"data"`
	}
	if err := yaml.Unmarshal([]byte(rendered), &payload); err != nil {
		t.Fatalf("unmarshal rendered config: %v", err)
	}
	if got := payload.Data["PLATFORM_TRAEFIK_NAMESPACE"]; got != "kube-system" {
		t.Fatalf("PLATFORM_TRAEFIK_NAMESPACE = %q, want kube-system", got)
	}
	if got := payload.Data["PLATFORM_TEAM_TRAEFIK_WATCH"]; got != "disabled" {
		t.Fatalf("PLATFORM_TEAM_TRAEFIK_WATCH = %q, want disabled", got)
	}
}

func TestRenderAnalyticsConfigManifestPreservesExplicitTeamTraefikWatch(t *testing.T) {
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			return &core.MockCommand{Args: spec.Args}
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	rendered, err := renderAnalyticsConfigManifest(kubectl, `apiVersion: v1
kind: ConfigMap
metadata:
  name: mcp-shared-config
  namespace: mcp-platform
data:
  PLATFORM_TRAEFIK_NAMESPACE: kube-system
  PLATFORM_TEAM_TRAEFIK_WATCH: required
`, setupplan.PlatformModeOrg, AnalyticsImageSet{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var payload struct {
		Data map[string]string `yaml:"data"`
	}
	if err := yaml.Unmarshal([]byte(rendered), &payload); err != nil {
		t.Fatalf("unmarshal rendered config: %v", err)
	}
	if got := payload.Data["PLATFORM_TEAM_TRAEFIK_WATCH"]; got != "required" {
		t.Fatalf("PLATFORM_TEAM_TRAEFIK_WATCH = %q, want required", got)
	}
}

func TestRenderAnalyticsConfigManifestAppliesExplicitPlatformMode(t *testing.T) {
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			if commandHasArgs(spec, "get", "configmap", "mcp-shared-config", "-n", core.ComponentNamespace("platform-api"), "-o", "json") {
				return &core.MockCommand{
					Args:       spec.Args,
					OutputData: []byte(`{"data":{"PLATFORM_MODE":"public"}}`),
				}
			}
			return &core.MockCommand{Args: spec.Args}
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	rendered, err := renderAnalyticsConfigManifest(kubectl, `apiVersion: v1
kind: ConfigMap
metadata:
  name: mcp-shared-config
  namespace: mcp-platform
data:
  PLATFORM_MODE: "org"
`, setupplan.PlatformModeOrg, AnalyticsImageSet{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var payload struct {
		Data map[string]string `yaml:"data"`
	}
	if err := yaml.Unmarshal([]byte(rendered), &payload); err != nil {
		t.Fatalf("unmarshal rendered config: %v", err)
	}
	if got := payload.Data["PLATFORM_MODE"]; got != setupplan.PlatformModeOrg {
		t.Fatalf("expected explicit platform mode to win, got %q", got)
	}
}

func TestRenderAnalyticsConfigManifestSetsRegistryResolutionEnv(t *testing.T) {
	orig := core.DefaultCLIConfig
	t.Cleanup(func() { core.DefaultCLIConfig = orig })
	core.DefaultCLIConfig = &core.CLIConfig{
		RegistryEndpoint:    "10.96.223.152:5000",
		RegistryIngressHost: "registry.mcpruntime.org",
	}
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			if commandHasArgs(spec, "get", "configmap", "mcp-shared-config", "-n", core.ComponentNamespace("platform-api"), "-o", "json") {
				return &core.MockCommand{Args: spec.Args, OutputData: []byte(`{"data":{}}`)}
			}
			return &core.MockCommand{Args: spec.Args}
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	rendered, err := renderAnalyticsConfigManifest(kubectl, `apiVersion: v1
kind: ConfigMap
metadata:
  name: mcp-shared-config
  namespace: mcp-platform
data:
  PLATFORM_MODE: "org"
  PLATFORM_REGISTRY_URL: ""
  MCP_REGISTRY_ENDPOINT: ""
  MCP_REGISTRY_INGRESS_HOST: ""
`, setupplan.PlatformModePublic, AnalyticsImageSet{PlatformAPI: "10.96.223.152:5000/mcp-platform-api:a1f967c"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var payload struct {
		Data map[string]string `yaml:"data"`
	}
	if err := yaml.Unmarshal([]byte(rendered), &payload); err != nil {
		t.Fatalf("unmarshal rendered config: %v", err)
	}
	if got := payload.Data["MCP_REGISTRY_ENDPOINT"]; got != "registry.mcpruntime.org" {
		t.Fatalf("MCP_REGISTRY_ENDPOINT = %q, want public registry ingress host", got)
	}
	if got := payload.Data["MCP_REGISTRY_INGRESS_HOST"]; got != "registry.mcpruntime.org" {
		t.Fatalf("MCP_REGISTRY_INGRESS_HOST = %q, want public host", got)
	}
	if got := payload.Data["PLATFORM_REGISTRY_URL"]; got != "registry.mcpruntime.org" {
		t.Fatalf("PLATFORM_REGISTRY_URL = %q, want public registry host", got)
	}
}

func TestRenderAnalyticsConfigManifestHandlesMissingConfigMap(t *testing.T) {
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			if commandHasArgs(spec, "get", "configmap", "mcp-shared-config", "-n", core.ComponentNamespace("platform-api"), "-o", "json") {
				return &core.MockCommand{
					Args:       spec.Args,
					OutputData: []byte("Error from server (NotFound): configmaps \"mcp-shared-config\" not found"),
					OutputErr:  errors.New("exit status 1"),
				}
			}
			return &core.MockCommand{Args: spec.Args}
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	rendered, err := renderAnalyticsConfigManifest(kubectl, `apiVersion: v1
kind: ConfigMap
metadata:
  name: mcp-shared-config
  namespace: mcp-platform
data:
  PLATFORM_MODE: "org"
`, setupplan.PlatformModeOrg, AnalyticsImageSet{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var payload struct {
		Data map[string]string `yaml:"data"`
	}
	if err := yaml.Unmarshal([]byte(rendered), &payload); err != nil {
		t.Fatalf("unmarshal rendered config: %v", err)
	}
	if got := payload.Data["PLATFORM_MODE"]; got != setupplan.PlatformModeOrg {
		t.Fatalf("expected org mode on fresh install, got %q", got)
	}
}

func TestRenderAnalyticsConfigManifestHandlesEmptyConfigMapOutput(t *testing.T) {
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if commandHasArgs(spec, "get", "configmap", "mcp-shared-config", "-n", core.ComponentNamespace("platform-api"), "-o", "json") {
				cmd.OutputData = []byte("")
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	rendered, err := renderAnalyticsConfigManifest(kubectl, `apiVersion: v1
kind: ConfigMap
metadata:
  name: mcp-shared-config
data:
  PLATFORM_MODE: "org"
`, setupplan.PlatformModeOrg, AnalyticsImageSet{})
	if err != nil {
		t.Fatalf("renderAnalyticsConfigManifest returned error: %v", err)
	}
	if !strings.Contains(rendered, `PLATFORM_MODE: org`) {
		t.Fatalf("expected rendered config to preserve platform mode, got %q", rendered)
	}
}

func TestEnsureCSVIncludes(t *testing.T) {
	tests := []struct {
		name  string
		csv   string
		value string
		want  string
	}{
		{name: "appends missing value", csv: "api-key", value: "ui-key", want: "api-key,ui-key"},
		{name: "preserves existing value", csv: "api-key, ui-key", value: "ui-key", want: "api-key,ui-key"},
		{name: "uses value when csv empty", csv: "", value: "ui-key", want: "ui-key"},
		{name: "trims empty value", csv: "api-key", value: " ", want: "api-key"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ensureCSVIncludes(tt.csv, tt.value); got != tt.want {
				t.Fatalf("ensureCSVIncludes(%q, %q) = %q, want %q", tt.csv, tt.value, got, tt.want)
			}
		})
	}
}

func TestRenderAnalyticsManifestInjectsImagePullSecrets(t *testing.T) {
	content := `# keep deployment comment
apiVersion: apps/v1
kind: Deployment
metadata:
  name: mcp-ingest
spec:
  template:
    spec:
      # keep containers comment
      containers:
        - name: ingest
          image: mcp-ingest:latest
---
apiVersion: apps/v1
kind: DaemonSet
metadata:
  name: promtail
spec:
  template:
    spec:
      containers:
        - name: promtail
          image: grafana/promtail:2.9.4
`

	rendered, err := renderAnalyticsManifest(content, AnalyticsImageSet{Ingest: "registry.example.com/mcp-ingest:latest"}, defaultRegistrySecretName, setupplan.PlatformModeOrg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(rendered, "image: registry.example.com/mcp-ingest:latest") {
		t.Fatalf("expected image replacement, got %s", rendered)
	}
	if !strings.Contains(rendered, "imagePullSecrets:") || !strings.Contains(rendered, "name: "+defaultRegistrySecretName) {
		t.Fatalf("expected injected imagePullSecrets, got %s", rendered)
	}
	if !strings.Contains(rendered, "# keep deployment comment") || !strings.Contains(rendered, "# keep containers comment") {
		t.Fatalf("expected imagePullSecrets injection to preserve manifest comments, got %s", rendered)
	}
}

func TestRenderAnalyticsManifestPullsRepublishedLatestUI(t *testing.T) {
	content := "          image: mcp-ui:latest\n          imagePullPolicy: IfNotPresent\n"
	for _, tc := range []struct {
		image, wantPolicy string
	}{
		{"registry.registry.svc.cluster.local:5000/mcp-ui:latest", "Always"},
		{"registry.registry.svc.cluster.local:5000/mcp-ui@sha256:abc123", "IfNotPresent"},
	} {
		rendered, err := renderAnalyticsManifest(content, AnalyticsImageSet{UI: tc.image}, "", setupplan.PlatformModeOrg)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(rendered, "image: "+tc.image+"\n          imagePullPolicy: "+tc.wantPolicy) {
			t.Fatalf("image %q rendered with wrong pull policy: %q", tc.image, rendered)
		}
	}
}

func TestRenderAnalyticsManifestUsesConfigurableKubernetesAPIPort(t *testing.T) {
	original := core.DefaultCLIConfig
	t.Cleanup(func() { core.DefaultCLIConfig = original })
	core.DefaultCLIConfig = &core.CLIConfig{KubernetesAPIPort: 9443}
	content := "egress:\n- ports:\n  - protocol: TCP\n    port: 6443 # MCP_KUBERNETES_API_PORT\n"
	rendered, err := renderAnalyticsManifest(content, AnalyticsImageSet{}, "", setupplan.PlatformModeOrg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(rendered, "port: 9443 # MCP_KUBERNETES_API_PORT") {
		t.Fatalf("expected configured Kubernetes API port, got %q", rendered)
	}
}

func TestRenderAnalyticsManifestRejectsInvalidKubernetesAPIPort(t *testing.T) {
	original := core.DefaultCLIConfig
	t.Cleanup(func() { core.DefaultCLIConfig = original })
	core.DefaultCLIConfig = &core.CLIConfig{KubernetesAPIPort: 70000}
	_, err := renderAnalyticsManifest("port: 6443 # MCP_KUBERNETES_API_PORT\n", AnalyticsImageSet{}, "", setupplan.PlatformModeOrg)
	if err == nil || !strings.Contains(err.Error(), "MCP_KUBERNETES_API_PORT") {
		t.Fatalf("expected invalid port error, got %v", err)
	}
}

func TestRenderAnalyticsManifestPullsRepublishedLatestIngestAndProcessor(t *testing.T) {
	for _, tc := range []struct {
		manifest, repo string
		set            func(string) AnalyticsImageSet
	}{
		{"k8s/06-ingest.yaml", "mcp-ingest", func(i string) AnalyticsImageSet { return AnalyticsImageSet{Ingest: i} }},
		{"k8s/07-processor.yaml", "mcp-processor", func(i string) AnalyticsImageSet { return AnalyticsImageSet{Processor: i} }},
	} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", tc.manifest))
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct{ image, wantPolicy string }{
			{"registry.registry.svc.cluster.local:5000/" + tc.repo + ":latest", "Always"},
			{"registry.registry.svc.cluster.local:5000/" + tc.repo + "@sha256:abc123", "IfNotPresent"},
		} {
			rendered, err := renderAnalyticsManifest(string(raw), tc.set(c.image), "", setupplan.PlatformModeOrg)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(rendered, "image: "+c.image+"\n          imagePullPolicy: "+c.wantPolicy) {
				t.Fatalf("%s image %q rendered with wrong pull policy", tc.manifest, c.image)
			}
		}
	}
}
