package doctor

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"mcp-runtime/internal/cli/core"
)

func probePodSpec(t *testing.T, overrides string) map[string]any {
	t.Helper()
	var pod map[string]any
	if err := json.Unmarshal([]byte(overrides), &pod); err != nil {
		t.Fatalf("overrides are not JSON: %v: %s", err, overrides)
	}
	spec, ok := pod["spec"].(map[string]any)
	if !ok {
		t.Fatalf("overrides have no spec: %s", overrides)
	}
	return spec
}

// Doctor probe pods are throwaway: once a check has its answer, the blocking
// `kubectl delete pod` should not wait out the 30-second default grace period
// for a container that ignores SIGTERM.
func TestRestrictedRunOverridesShortenTerminationGrace(t *testing.T) {
	tests := []struct {
		name string
		env  *string
		want any // nil: field omitted, Kubernetes default applies
	}{
		{name: "default is one second", want: float64(1)},
		{name: "override", env: strPtr("5s"), want: float64(5)},
		{name: "sub-second rounds up and never becomes a force delete", env: strPtr("200ms"), want: float64(1)},
		{name: "fractional rounds up", env: strPtr("2500ms"), want: float64(3)},
		{name: "zero keeps the Kubernetes default", env: strPtr("0s"), want: nil},
		{name: "negative keeps the Kubernetes default", env: strPtr("-1s"), want: nil},
		{name: "unparseable falls back to the doctor default", env: strPtr("soon"), want: float64(1)},
		{name: "empty falls back to the doctor default", env: strPtr(""), want: float64(1)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(doctorEnvProbePodTerminationGrace, "")
			if tc.env != nil {
				t.Setenv(doctorEnvProbePodTerminationGrace, *tc.env)
			} else if err := os.Unsetenv(doctorEnvProbePodTerminationGrace); err != nil {
				t.Fatal(err)
			}
			for label, overrides := range map[string]string{
				"plain":        restrictedRunOverrides("probe", "curlimages/curl:8.7.1", "curl", "-sSI", "http://example.test"),
				"pull secrets": restrictedRunOverridesWithPullSecrets("probe", "registry.local/app:dev", "", []string{"pull"}),
				"labelled":     withOverrideLabels(restrictedRunOverrides("probe", "curlimages/curl:8.7.1", "curl"), map[string]string{"a": "b"}),
			} {
				got, present := probePodSpec(t, overrides)["terminationGracePeriodSeconds"]
				if tc.want == nil {
					if present {
						t.Errorf("%s: terminationGracePeriodSeconds = %v, want the field omitted", label, got)
					}
					continue
				}
				if got != tc.want {
					t.Errorf("%s: terminationGracePeriodSeconds = %v, want %v", label, got, tc.want)
				}
			}
		})
	}
}

func strPtr(s string) *string { return &s }

// The image pull smoke pod is the one probe whose container is still running
// when the check finishes. Its cleanup must stay a plain, blocking, graceful
// delete: later checks list pods and must not see a terminating smoke pod.
func TestImagePullSmokeCreatesShortGracePodAndDeletesItGracefully(t *testing.T) {
	t.Setenv(doctorEnvProbePodTerminationGrace, "1s")
	var runArgs, deleteArgs []string
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			switch {
			case len(spec.Args) > 0 && spec.Args[0] == "run":
				runArgs = append([]string(nil), spec.Args...)
			case len(spec.Args) > 0 && spec.Args[0] == "delete":
				deleteArgs = append([]string(nil), spec.Args...)
			case contains(spec.Args, "get") && argContains(spec.Args, "imageID"):
				return &core.MockCommand{OutputData: []byte("registry.k8s.io/pause@sha256:test")}
			}
			return &core.MockCommand{}
		},
	}
	check := checkMCPServersImagePullSmoke(core.NewTestKubectlClient(mock), "mcp-servers-org")
	if !check.OK {
		t.Fatalf("expected image pull smoke to pass, got detail=%q", check.Detail)
	}
	if len(runArgs) < 2 {
		t.Fatalf("expected a kubectl run call, got %v", runArgs)
	}
	podName := runArgs[1]
	if got := probePodSpec(t, argValueWithPrefix(runArgs, "--overrides="))["terminationGracePeriodSeconds"]; got != float64(1) {
		t.Fatalf("smoke pod terminationGracePeriodSeconds = %v, want 1", got)
	}
	wantDelete := []string{"delete", "pod", podName, "-n", "mcp-servers-org", "--ignore-not-found"}
	if !reflect.DeepEqual(deleteArgs, wantDelete) {
		t.Fatalf("delete args = %v, want %v (no --force, --grace-period or --wait=false)", deleteArgs, wantDelete)
	}
}
