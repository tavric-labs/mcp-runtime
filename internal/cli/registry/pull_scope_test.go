package registry

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"

	"mcp-runtime/internal/cli/platformapi"
	"mcp-runtime/pkg/registryauth"
)

const pullScopeTestHost = "registry.example.com"

type scopeCredentialCreator struct {
	scopes []registryauth.PullScope
	err    error
}

func (c *scopeCredentialCreator) CheckRegistryAdmin(context.Context) error { return c.err }
func (c *scopeCredentialCreator) WaitRegistryAdminReady(context.Context, func(string)) error {
	return c.err
}
func (c *scopeCredentialCreator) CreateRegistryPullCredential(_ context.Context, scope registryauth.PullScope) (platformapi.RegistryPullCredential, error) {
	c.scopes = append(c.scopes, scope)
	return platformapi.RegistryPullCredential{ID: "rp_new", Username: scope.Namespace, Password: "mcpp_new", ExpiresAt: time.Unix(1900000000, 0).UTC()}, nil
}

func pullScopeDeployment(namespace, name, image string) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec:       appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: name, Image: image}}}}},
	}
}

// pullScopeCluster is an install whose registry enforces tokens (unless
// tokenAuth is false) and whose mcp-platform namespace runs platform-api from
// the bundled registry. recorded is the pull Secret's scope annotation; "-"
// leaves the Secret without one, as credentials from earlier releases are.
func pullScopeCluster(tokenAuth bool, recorded string) *fake.Clientset {
	registryDeployment := pullScopeDeployment("registry", "registry", "registry:3")
	registryDeployment.Spec.Template.Spec.Containers[0].Name = "registry"
	if tokenAuth {
		registryDeployment.Spec.Template.Spec.Containers[0].Env = []corev1.EnvVar{{Name: "REGISTRY_AUTH", Value: "token"}}
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: nativePullSecret, Namespace: "mcp-platform", Labels: map[string]string{nativeManagedLabel: "pull"}, Annotations: map[string]string{"mcpruntime.org/registry-credential-id": "rp_old"}},
		Type:       corev1.SecretTypeDockerConfigJson,
		Data:       map[string][]byte{corev1.DockerConfigJsonKey: []byte(`{"auths":{}}`)},
	}
	if recorded != "-" {
		secret.Annotations[pullScopeAnnotation] = recorded
		secret.Annotations[pullScopeCredentialAnnotation] = "rp_old"
	}
	objects := []runtime.Object{
		registryDeployment,
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "registry", Namespace: "registry"}, Spec: corev1.ServiceSpec{ClusterIP: "10.0.0.5"}},
		&networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "registry", Namespace: "registry"}, Spec: networkingv1.IngressSpec{Rules: []networkingv1.IngressRule{{Host: pullScopeTestHost}}}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "mcp-platform"}},
		pullScopeDeployment("mcp-platform", "mcp-platform-api", pullScopeTestHost+"/mcp-platform-api:v1"),
		secret,
	}
	return fake.NewSimpleClientset(objects...)
}

func pullScopeAPI(creator *scopeCredentialCreator, opened *int) func() (registryCredentialCreator, error) {
	return func() (registryCredentialCreator, error) {
		*opened++
		return creator, nil
	}
}

// Regression for #1098: a release adds mcp-central-gateway to mcp-platform on
// an install whose pull credential was scoped before that repository existed.
// The Deployment does not exist yet.
func TestEnsurePullScopeWidensScopedCredentialForNewPlatformRepository(t *testing.T) {
	ctx := context.Background()
	cs := pullScopeCluster(true, "mcp-gateway,mcp-platform-api,mcp-runtime-doctor-smoke")
	creator := &scopeCredentialCreator{}
	opened := 0
	required := map[string][]string{"mcp-platform": {
		pullScopeTestHost + "/mcp-platform-api:v2",
		"registry.registry.svc.cluster.local:5000/mcp-central-gateway:v2",
		"docker.io/grafana/grafana:11", // not served by the bundled registry
	}}

	widened, err := ensurePullScope(ctx, cs, pullScopeAPI(creator, &opened), required, PullScopeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(widened) != 1 || widened[0].Namespace != "mcp-platform" || !reflect.DeepEqual(widened[0].Missing, []string{"mcp-central-gateway"}) {
		t.Fatalf("widened = %+v", widened)
	}
	want := []string{"mcp-central-gateway", "mcp-gateway", "mcp-platform-api", "mcp-runtime-doctor-smoke"}
	if len(creator.scopes) != 1 || creator.scopes[0].Namespace != "mcp-platform" || !reflect.DeepEqual(creator.scopes[0].Repositories, want) {
		t.Fatalf("issued scopes = %+v, want one credential for %v", creator.scopes, want)
	}
	secret, err := cs.CoreV1().Secrets("mcp-platform").Get(ctx, nativePullSecret, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := secret.Annotations[pullScopeAnnotation]; got != strings.Join(want, ",") {
		t.Fatalf("recorded scope = %q", got)
	}
	if secret.Annotations["mcpruntime.org/registry-credential-id"] != "rp_new" || secret.Annotations[pullScopeCredentialAnnotation] != "rp_new" || !strings.Contains(string(secret.Data[corev1.DockerConfigJsonKey]), "mcpp_new") {
		t.Fatal("the new credential was not installed")
	}
	for _, action := range cs.Actions() {
		if action.GetNamespace() == "registry" && action.GetVerb() != "get" {
			t.Fatalf("pull scope widening must not change the registry namespace: %s %s", action.GetVerb(), action.GetResource().Resource)
		}
	}

	// A second run finds the recorded scope and issues nothing.
	if _, err := ensurePullScope(ctx, cs, pullScopeAPI(creator, &opened), required, PullScopeOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(creator.scopes) != 1 || opened != 1 {
		t.Fatalf("rerun issued another credential: %d issued, %d API clients", len(creator.scopes), opened)
	}
}

func TestEnsurePullScopeIssuesNothingWhenScopeCovers(t *testing.T) {
	cs := pullScopeCluster(true, "mcp-central-gateway,mcp-gateway,mcp-platform-api,mcp-runtime-doctor-smoke")
	creator := &scopeCredentialCreator{}
	opened := 0
	required := map[string][]string{
		"mcp-platform": {pullScopeTestHost + "/mcp-central-gateway:v2", pullScopeTestHost + "/mcp-gateway@sha256:abc"},
		"default":      {pullScopeTestHost + "/mcp-ui:v2"}, // not a Runtime-managed namespace
		"mcp-runtime":  {"ghcr.io/example/operator:v2"},    // nothing from the bundled registry
	}
	widened, err := ensurePullScope(context.Background(), cs, pullScopeAPI(creator, &opened), required, PullScopeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(widened) != 0 || len(creator.scopes) != 0 || opened != 0 {
		t.Fatalf("covered scope must not issue: widened=%+v issued=%d clients=%d", widened, len(creator.scopes), opened)
	}
	for _, action := range cs.Actions() {
		if verb := action.GetVerb(); verb != "get" && verb != "list" {
			t.Fatalf("covered scope must be read-only, got %s %s", verb, action.GetResource().Resource)
		}
	}
}

func TestEnsurePullScopeNoOpWhenNativeAuthInactive(t *testing.T) {
	required := map[string][]string{"mcp-platform": {pullScopeTestHost + "/mcp-central-gateway:v2"}}
	for name, cs := range map[string]*fake.Clientset{
		"unauthenticated registry": pullScopeCluster(false, "-"),
		"no registry":              fake.NewSimpleClientset(),
	} {
		t.Run(name, func(t *testing.T) {
			creator := &scopeCredentialCreator{}
			opened := 0
			widened, err := ensurePullScope(context.Background(), cs, pullScopeAPI(creator, &opened), required, PullScopeOptions{})
			if err != nil || len(widened) != 0 || opened != 0 || len(creator.scopes) != 0 {
				t.Fatalf("inactive registry authentication must be a no-op: widened=%+v err=%v clients=%d", widened, err, opened)
			}
			for _, action := range cs.Actions() {
				if action.GetVerb() != "get" {
					t.Fatalf("unexpected %s %s", action.GetVerb(), action.GetResource().Resource)
				}
			}
		})
	}
}

func TestEnsurePullScopeUnrecordedScope(t *testing.T) {
	deployed := map[string][]string{"mcp-platform": {pullScopeTestHost + "/mcp-platform-api:v2"}}
	added := map[string][]string{"mcp-platform": {pullScopeTestHost + "/mcp-central-gateway:v2"}}
	for _, tc := range []struct {
		name     string
		required map[string][]string
		opts     PullScopeOptions
		issued   int
	}{
		{"setup cannot trust an unrecorded scope", deployed, PullScopeOptions{}, 1},
		{"update keeps a repository the workloads already run", deployed, PullScopeOptions{UnrecordedCoversWorkloads: true}, 0},
		{"update widens for a repository no workload runs", added, PullScopeOptions{UnrecordedCoversWorkloads: true}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cs := pullScopeCluster(true, "-")
			creator := &scopeCredentialCreator{}
			opened := 0
			if _, err := ensurePullScope(context.Background(), cs, pullScopeAPI(creator, &opened), tc.required, tc.opts); err != nil {
				t.Fatal(err)
			}
			if len(creator.scopes) != tc.issued {
				t.Fatalf("issued %d credentials, want %d", len(creator.scopes), tc.issued)
			}
		})
	}
}

// runtime-api replaces a namespace credential near expiry and keeps the
// Secret's other annotations. A scope recorded for the replaced credential
// says nothing about the new one.
func TestEnsurePullScopeIgnoresScopeRecordedForAnotherCredential(t *testing.T) {
	ctx := context.Background()
	cs := pullScopeCluster(true, "mcp-central-gateway,mcp-gateway,mcp-platform-api,mcp-runtime-doctor-smoke")
	secret, err := cs.CoreV1().Secrets("mcp-platform").Get(ctx, nativePullSecret, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	secret.Annotations["mcpruntime.org/registry-credential-id"] = "rp_reissued"
	if _, err := cs.CoreV1().Secrets("mcp-platform").Update(ctx, secret, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	creator := &scopeCredentialCreator{}
	opened := 0
	required := map[string][]string{"mcp-platform": {pullScopeTestHost + "/mcp-central-gateway:v2"}}
	if _, err := ensurePullScope(ctx, cs, pullScopeAPI(creator, &opened), required, PullScopeOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(creator.scopes) != 1 {
		t.Fatalf("a scope recorded for another credential must not be trusted: issued %d", len(creator.scopes))
	}
}

func TestEnsurePullScopeFailureNamesRotationCommand(t *testing.T) {
	cs := pullScopeCluster(true, "mcp-gateway,mcp-platform-api")
	creator := &scopeCredentialCreator{err: errors.New("platform API unavailable")}
	opened := 0
	required := map[string][]string{"mcp-platform": {pullScopeTestHost + "/mcp-central-gateway:v2"}}
	_, err := ensurePullScope(context.Background(), cs, pullScopeAPI(creator, &opened), required, PullScopeOptions{})
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, want := range []string{"mcp-central-gateway", "mcp-runtime registry enable-auth --realm", "--pull-namespace mcp-platform", "platform API unavailable"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not mention %q", err, want)
		}
	}
	if len(creator.scopes) != 0 {
		t.Fatal("a credential was issued after the administrator preflight failed")
	}
}

func TestPullScopeGapsIsReadOnly(t *testing.T) {
	cs := pullScopeCluster(true, "mcp-gateway,mcp-platform-api")
	gaps, err := PullScopeGaps(context.Background(), cs, map[string][]string{"mcp-platform": {pullScopeTestHost + "/mcp-central-gateway:v2"}}, PullScopeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(gaps) != 1 || gaps[0].Namespace != "mcp-platform" || !reflect.DeepEqual(gaps[0].Missing, []string{"mcp-central-gateway"}) {
		t.Fatalf("gaps = %+v", gaps)
	}
	for _, action := range cs.Actions() {
		if verb := action.GetVerb(); verb != "get" && verb != "list" {
			t.Fatalf("gap planning must be read-only, got %s %s", verb, action.GetResource().Resource)
		}
	}
}
