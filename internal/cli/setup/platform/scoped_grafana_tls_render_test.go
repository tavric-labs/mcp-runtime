package platform

import (
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func grafanaAuthEnv(t *testing.T, rendered string) map[string]string {
	t.Helper()
	deployment, ok := transportObjects(t, rendered)["Deployment/grafana"]
	if !ok {
		t.Fatal("rendered manifest has no Grafana Deployment")
	}
	containers, _, _ := unstructured.NestedSlice(deployment.Object, "spec", "template", "spec", "containers")
	env := map[string]string{}
	for _, c := range containers {
		entries, _, _ := unstructured.NestedSlice(c.(map[string]any), "env")
		for _, e := range entries {
			entry := e.(map[string]any)
			if value, ok := entry["value"].(string); ok {
				env[entry["name"].(string)] = value
			}
		}
	}
	return env
}

// Strict production renders the Grafana manifest through the internal analytics
// TLS pass first, which re-serialises the YAML. Platform sign-in for Grafana
// must still be switched on afterwards, or the scoped route points at a
// Grafana that ignores the platform identity and shows its own login form.
func TestScopedGrafanaAccessSurvivesAnalyticsTLSRendering(t *testing.T) {
	scopedNames := []string{"GF_AUTH_PROXY_ENABLED", "GF_AUTH_DISABLE_LOGIN_FORM", "GF_AUTH_DISABLE_SIGNOUT_MENU", "GF_USERS_VIEWERS_CAN_EDIT"}
	plain := transportManifest(t, "k8s/12-grafana.yaml")
	secured, err := renderAnalyticsTransportManifest(plain)
	if err != nil {
		t.Fatal(err)
	}
	for name, manifest := range map[string]string{"plain": plain, "analytics TLS": secured} {
		t.Run(name, func(t *testing.T) {
			scoped := grafanaAuthEnv(t, renderGrafanaDeploymentAccess(manifest, true))
			adminOnly := grafanaAuthEnv(t, renderGrafanaDeploymentAccess(manifest, false))
			for _, key := range scopedNames {
				if scoped[key] != "true" {
					t.Errorf("scoped %s = %q, want true", key, scoped[key])
				}
				if adminOnly[key] != "false" {
					t.Errorf("admin-only %s = %q, want false", key, adminOnly[key])
				}
			}
		})
	}
}
