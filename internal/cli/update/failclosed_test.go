package update

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"mcp-runtime/internal/cli/core"
	"mcp-runtime/internal/platformrelease"
)

func TestApplyRollbackRolloutFailureIsReportedNotHidden(t *testing.T) {
	cs := fake.NewSimpleClientset(installed("v0.4.0")...)
	plan, err := BuildPlan(context.Background(), cs, manifest(t, "v0.5.0"), Selection{Only: []string{"ui"}})
	if err != nil {
		t.Fatal(err)
	}
	waiter := func(context.Context, string, string, time.Duration) error { return errors.New("never ready") }
	res := Apply(context.Background(), cs, plan, ApplyOptions{Timeout: time.Second, RollbackOnFailure: true, Waiter: waiter})
	if !res.Failed || len(res.Workloads) == 0 {
		t.Fatalf("res = %+v", res)
	}
	var ui *WorkloadResult
	for i := range res.Workloads {
		if res.Workloads[i].Deployment == "mcp-ui" {
			ui = &res.Workloads[i]
		}
	}
	if ui == nil {
		t.Fatalf("mcp-ui missing from %+v", res.Workloads)
	}
	if ui.Status != StatusRollbackFailed {
		t.Fatalf("status = %q, want %q", ui.Status, StatusRollbackFailed)
	}
	if !strings.Contains(ui.Error, "rollout did not complete") || !strings.Contains(ui.Error, "rollback rollout: never ready") {
		t.Fatalf("error must carry both the failure and the failed rollback: %q", ui.Error)
	}
}

func TestPlanRefusesUnreadableInstallInventory(t *testing.T) {
	boom := errors.New("apiserver unavailable")
	for _, tc := range []struct {
		name     string
		resource string
	}{
		{"namespace read error", "namespaces"},
		{"operator deployment read error", "deployments"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cs := fake.NewSimpleClientset(installed("v0.4.0")...)
			cs.PrependReactor("get", tc.resource, func(k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, boom
			})
			_, err := BuildPlan(context.Background(), cs, manifest(t, "v0.5.0"), Selection{})
			if !errors.Is(err, core.ErrUpdateInventoryFailed) {
				t.Fatalf("want ErrUpdateInventoryFailed (not a NotFound install verdict), got %v", err)
			}
		})
	}
}

func TestApplyRefusesCatalogNamespaceCreatedWithOtherScopeSincePlanning(t *testing.T) {
	cs := modeInstall()
	m := manifest(t, "v0.8.1")
	m.ConfigMaps = []platformrelease.ManifestConfigMap{{Namespace: "mcp-platform", Name: "mcp-shared-config", Data: map[string]string{"PLATFORM_MODE": "public"}}}
	plan, err := BuildPlan(context.Background(), cs, m, Selection{})
	if err != nil || len(plan.namespacesToWrite) != 1 {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	name := plan.namespacesToWrite[0].Name
	// Another actor claims the name with a foreign scope between plan and apply.
	if _, err := cs.CoreV1().Namespaces().Create(context.Background(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: name, Labels: map[string]string{"mcpruntime.org/scope": "tenant", "platform.mcpruntime.org/managed": "true"},
	}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	res := Apply(context.Background(), cs, plan, ApplyOptions{Timeout: time.Second, Waiter: noopWaiter})
	if !res.Failed {
		t.Fatalf("apply must fail closed: %+v", res)
	}
	if len(res.CatalogNamespaces) != 1 || !strings.Contains(res.CatalogNamespaces[0].Error, "refusing to adopt") {
		t.Fatalf("catalog results = %+v", res.CatalogNamespaces)
	}
	ns, _ := cs.CoreV1().Namespaces().Get(context.Background(), name, metav1.GetOptions{})
	if ns.Labels["mcpruntime.org/scope"] != "tenant" {
		t.Fatalf("foreign namespace scope was rewritten: %v", ns.Labels)
	}
	cm, _ := cs.CoreV1().ConfigMaps("mcp-platform").Get(context.Background(), "mcp-shared-config", metav1.GetOptions{})
	if cm.Data["PLATFORM_MODE"] != "tenant" {
		t.Fatalf("mode config written despite failed namespace preparation: %v", cm.Data)
	}
}
