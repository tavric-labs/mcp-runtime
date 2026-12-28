package update

import (
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	"mcp-runtime/internal/cli/core"
	"mcp-runtime/internal/platformrelease"
)

// scopedRegistryInstall is a v0.4.0 install whose bundled registry enforces
// repository-scoped pull credentials. recorded is the mcp-platform pull
// credential's recorded scope; "" leaves it unrecorded, as credentials issued
// by earlier releases are.
func scopedRegistryInstall(recorded string) *fake.Clientset {
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "mcp-runtime-registry-pull", Namespace: "mcp-platform", Labels: map[string]string{"mcpruntime.org/registry-auth": "pull"}, Annotations: map[string]string{"mcpruntime.org/registry-credential-id": "rp_1"}},
		Type:       corev1.SecretTypeDockerConfigJson,
	}
	if recorded != "" {
		secret.Annotations["mcpruntime.org/registry-credential-repositories"] = recorded
		secret.Annotations["mcpruntime.org/registry-credential-repositories-for"] = "rp_1"
	}
	objects := append(installed("v0.4.0"),
		deployment("registry", "registry", "registry", "registry:3", nil, corev1.EnvVar{Name: "REGISTRY_AUTH", Value: "token"}),
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "registry", Namespace: "registry"}},
		&networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "registry", Namespace: "registry"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "mcp-platform"}},
		secret,
	)
	return fake.NewSimpleClientset(append([]runtime.Object{}, objects...)...)
}

type pullScopeCall struct {
	required map[string][]string
	patched  int
}

func recordPullScope(cs *fake.Clientset, calls *[]pullScopeCall, err error) func(context.Context, kubernetes.Interface, map[string][]string) error {
	return func(_ context.Context, _ kubernetes.Interface, required map[string][]string) error {
		*calls = append(*calls, pullScopeCall{required: required, patched: len(patchedDeployments(cs))})
		return err
	}
}

const platformScopeV040 = "mcp-gateway,mcp-platform-api,mcp-runtime-api,mcp-runtime-doctor-smoke,mcp-ui"

// Regression for #1098: a release moves a platform workload to a repository
// the namespace's scoped pull credential does not cover.
func TestUpdateWidensPullScopeBeforeRollingANewRepository(t *testing.T) {
	cs := scopedRegistryInstall(platformScopeV040)
	d := testDeps(cs, manifest(t, "v0.5.0", setComponent("ui", "mcp-console", "v0.5.0", "")), nil)
	var calls []pullScopeCall
	d.ensurePullScope = recordPullScope(cs, &calls, nil)

	out, err := execute(t, d, "--to", "v0.5.0", "--dry-run", "--only", "ui")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "mcp-platform registry pull credential does not cover mcp-console") {
		t.Fatalf("dry-run must report the uncovered repository:\n%s", out)
	}
	if len(calls) != 0 {
		t.Fatal("dry-run must not issue credentials")
	}

	out, err = execute(t, d, "--to", "v0.5.0", "--yes", "--only", "ui")
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	want := map[string][]string{"mcp-platform": {reg + "/mcp-console:v0.5.0"}}
	if len(calls) != 1 || !reflect.DeepEqual(calls[0].required, want) {
		t.Fatalf("pull scope calls = %+v, want one for %v", calls, want)
	}
	if calls[0].patched != 0 {
		t.Fatal("the credential must be widened before any workload is patched")
	}
	if got := patchedDeployments(cs); len(got) != 1 || got[0] != "mcp-ui" {
		t.Fatalf("patched = %v", got)
	}
}

func TestUpdateFailsBeforeChangesWhenPullScopeCannotBeWidened(t *testing.T) {
	cs := scopedRegistryInstall(platformScopeV040)
	d := testDeps(cs, manifest(t, "v0.5.0", setComponent("ui", "mcp-console", "v0.5.0", "")), nil)
	var calls []pullScopeCall
	d.ensurePullScope = recordPullScope(cs, &calls, errors.New("run `mcp-runtime registry enable-auth --realm https://p.example.com/api/v1/registry/token --pull-namespace mcp-platform`"))

	_, err := execute(t, d, "--to", "v0.5.0", "--yes")
	if err == nil || !errors.Is(err, core.ErrUpdatePullScopeFailed) || !strings.Contains(err.Error(), "registry enable-auth") || !strings.Contains(err.Error(), "--pull-namespace mcp-platform") {
		t.Fatalf("expected a pull scope failure naming the rotation command, got %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("pull scope calls = %d", len(calls))
	}
	assertNoWrites(t, cs)
}

func TestUpdateIssuesNoCredentialWhenScopeCovers(t *testing.T) {
	for name, tc := range map[string]struct {
		recorded string
	}{
		"recorded scope covers the release":             {recorded: platformScopeV040},
		"unrecorded scope and unchanged repositories":   {recorded: ""},
		"recorded scope already has the new repository": {recorded: platformScopeV040 + ",mcp-console"},
	} {
		t.Run(name, func(t *testing.T) {
			cs := scopedRegistryInstall(tc.recorded)
			mutations := []func(*platformrelease.Manifest){}
			if strings.Contains(tc.recorded, "mcp-console") {
				mutations = append(mutations, setComponent("ui", "mcp-console", "v0.5.0", ""))
			}
			d := testDeps(cs, manifest(t, "v0.5.0", mutations...), func(io.Reader, io.Writer, ClusterInfo) (bool, error) { return true, nil })
			var calls []pullScopeCall
			d.ensurePullScope = recordPullScope(cs, &calls, nil)
			out, err := execute(t, d, "--to", "v0.5.0", "--yes", "--only", "ui")
			if err != nil {
				t.Fatalf("apply: %v\n%s", err, out)
			}
			if len(calls) != 0 || strings.Contains(out, "pull credential") {
				t.Fatalf("a covered scope must not be widened: %d calls\n%s", len(calls), out)
			}
		})
	}
}

func assertNoWrites(t *testing.T, cs *fake.Clientset) {
	t.Helper()
	for _, action := range cs.Actions() {
		switch action.GetVerb() {
		case "get", "list", "watch":
		default:
			t.Fatalf("no cluster change expected, got %s %s", action.GetVerb(), action.GetResource().Resource)
		}
	}
}
