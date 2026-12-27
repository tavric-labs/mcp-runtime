package operator

import (
	"context"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
)

// convergeCase is one representative MCPServer shape and the operator
// configuration it is reconciled with.
type convergeCase struct {
	name       string
	server     func() *mcpv1alpha1.MCPServer
	reconciler MCPServerReconciler
}

func convergeCases() []convergeCase {
	base := func(mutate func(*mcpv1alpha1.MCPServer)) func() *mcpv1alpha1.MCPServer {
		return func() *mcpv1alpha1.MCPServer {
			server := &mcpv1alpha1.MCPServer{
				ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "team", UID: types.UID("uid-demo")},
				Spec: mcpv1alpha1.MCPServerSpec{
					Image: "example.com/org/demo", ImageTag: "v1", Port: 8088, ServicePort: 80,
					Replicas: int32Ptr(3),
					EnvVars:  []mcpv1alpha1.EnvVar{{Name: "MODE", Value: "test"}},
					SecretEnvVars: []mcpv1alpha1.SecretEnvVar{{
						Name: "TOKEN", SecretKeyRef: &mcpv1alpha1.SecretKeyRef{Name: "demo-secret", Key: "token"},
					}},
					ImagePullSecrets: []string{"team-pull"},
					Gateway:          &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(false)},
				},
			}
			mutate(server)
			return server
		}
	}
	gateway := MCPServerReconciler{
		GatewayProxyImage:         "example.com/mcp-gateway:test",
		GatewayOTLPEndpoint:       "http://otel-collector.example.svc:4318",
		DefaultAnalyticsIngestURL: "https://ingest.example.com/events",
		AnalyticsCAConfigMap:      "analytics-ca",
	}
	adapter := gateway
	adapter.AdapterCertificatesEnabled = true
	adapter.AdapterTrustDomain = "example.org"
	adapter.MTLSClusterIssuer = "mcp-runtime-ca"
	enableGateway := func(server *mcpv1alpha1.MCPServer) {
		server.Spec.Gateway = &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(true)}
	}
	return []convergeCase{
		{name: "plain", server: base(func(*mcpv1alpha1.MCPServer) {})},
		{name: "gateway sidecar", server: base(enableGateway), reconciler: gateway},
		{name: "canary", reconciler: gateway, server: base(func(server *mcpv1alpha1.MCPServer) {
			enableGateway(server)
			server.Spec.Rollout = &mcpv1alpha1.RolloutConfig{Strategy: mcpv1alpha1.RolloutStrategyCanary, CanaryReplicas: int32Ptr(1)}
		})},
		{name: "adapter certificates", reconciler: adapter, server: base(func(server *mcpv1alpha1.MCPServer) {
			enableGateway(server)
			server.Spec.Auth = &mcpv1alpha1.AuthConfig{}
		})},
		{name: "recreate strategy", server: base(func(server *mcpv1alpha1.MCPServer) {
			server.Spec.Rollout = &mcpv1alpha1.RolloutConfig{Strategy: mcpv1alpha1.RolloutStrategyRecreate}
		})},
	}
}

// convergeHarness reconciles one case against a fake client and counts the
// Deployment Update requests the reconciler sends. controllerutil.CreateOrUpdate
// sends an Update exactly when its result is not OperationResultNone.
type convergeHarness struct {
	t       *testing.T
	r       *MCPServerReconciler
	c       client.Client
	updates int
}

func newConvergeHarness(t *testing.T, tc convergeCase) *convergeHarness {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{mcpv1alpha1.AddToScheme, appsv1.AddToScheme, corev1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatalf("scheme: %v", err)
		}
	}
	h := &convergeHarness{t: t}
	h.c = fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if _, ok := obj.(*appsv1.Deployment); ok {
				h.updates++
			}
			return c.Update(ctx, obj, opts...)
		},
	}).Build()
	r := tc.reconciler
	r.Client = h.c
	r.Scheme = scheme
	h.r = &r
	return h
}

// reconcile runs the stable and canary Deployment reconcilers and returns how
// many Deployment updates they sent.
func (h *convergeHarness) reconcile(server *mcpv1alpha1.MCPServer) int {
	h.t.Helper()
	before := h.updates
	// The reconciler fills gateway defaults into the server it is given.
	if err := h.r.reconcileDeployment(context.Background(), server.DeepCopy()); err != nil {
		h.t.Fatalf("reconcileDeployment: %v", err)
	}
	if err := h.r.reconcileCanaryDeployment(context.Background(), server.DeepCopy()); err != nil {
		h.t.Fatalf("reconcileCanaryDeployment: %v", err)
	}
	return h.updates - before
}

func (h *convergeHarness) deployments() []appsv1.Deployment {
	h.t.Helper()
	var list appsv1.DeploymentList
	if err := h.c.List(context.Background(), &list); err != nil {
		h.t.Fatalf("list deployments: %v", err)
	}
	if len(list.Items) == 0 {
		h.t.Fatal("no deployments were reconciled")
	}
	return list.Items
}

func (h *convergeHarness) get(name string) *appsv1.Deployment {
	h.t.Helper()
	var d appsv1.Deployment
	if err := h.c.Get(context.Background(), types.NamespacedName{Namespace: "team", Name: name}, &d); err != nil {
		h.t.Fatalf("get deployment %s: %v", name, err)
	}
	return &d
}

// edit applies mutate to every stored Deployment, the way another actor or the
// API server would change the stored object. It does not count as a reconciler
// update.
func (h *convergeHarness) edit(mutate func(*appsv1.Deployment)) {
	h.t.Helper()
	before := h.updates
	for _, d := range h.deployments() {
		mutate(&d)
		if err := h.c.Update(context.Background(), &d); err != nil {
			h.t.Fatalf("update deployment %s: %v", d.Name, err)
		}
	}
	h.updates = before
}

// simulateAPIServerDefaults fills in what the API server defaults when it
// stores a Deployment. The fake client applies no defaults. The field list was
// taken from a Deployment this operator created on a real API server (see
// TestDeploymentReconcileConvergesAgainstAPIServerDefaults in test/integration),
// and is written out here independently of the production code under test.
func simulateAPIServerDefaults(d *appsv1.Deployment) {
	if d.Spec.RevisionHistoryLimit == nil {
		d.Spec.RevisionHistoryLimit = int32Ptr(10)
	}
	if d.Spec.ProgressDeadlineSeconds == nil {
		d.Spec.ProgressDeadlineSeconds = int32Ptr(600)
	}
	pod := &d.Spec.Template.Spec
	if pod.RestartPolicy == "" {
		pod.RestartPolicy = corev1.RestartPolicyAlways
	}
	if pod.TerminationGracePeriodSeconds == nil {
		grace := int64(30)
		pod.TerminationGracePeriodSeconds = &grace
	}
	if pod.DNSPolicy == "" {
		pod.DNSPolicy = corev1.DNSClusterFirst
	}
	if pod.SchedulerName == "" {
		pod.SchedulerName = "default-scheduler"
	}
	if pod.SecurityContext == nil {
		pod.SecurityContext = &corev1.PodSecurityContext{}
	}
	pod.DeprecatedServiceAccount = pod.ServiceAccountName
	mode := int32(420)
	for i := range pod.Volumes {
		source := &pod.Volumes[i].VolumeSource
		if source.ConfigMap != nil && source.ConfigMap.DefaultMode == nil {
			source.ConfigMap.DefaultMode = &mode
		}
		if source.Secret != nil && source.Secret.DefaultMode == nil {
			source.Secret.DefaultMode = &mode
		}
		if source.Projected != nil && source.Projected.DefaultMode == nil {
			source.Projected.DefaultMode = &mode
		}
	}
	defaultProbe := func(probe *corev1.Probe) {
		if probe == nil {
			return
		}
		if probe.TimeoutSeconds == 0 {
			probe.TimeoutSeconds = 1
		}
		if probe.PeriodSeconds == 0 {
			probe.PeriodSeconds = 10
		}
		if probe.SuccessThreshold == 0 {
			probe.SuccessThreshold = 1
		}
		if probe.FailureThreshold == 0 {
			probe.FailureThreshold = 3
		}
		if probe.HTTPGet != nil && probe.HTTPGet.Scheme == "" {
			probe.HTTPGet.Scheme = corev1.URISchemeHTTP
		}
	}
	for _, containers := range [][]corev1.Container{pod.InitContainers, pod.Containers} {
		for i := range containers {
			container := &containers[i]
			if container.TerminationMessagePath == "" {
				container.TerminationMessagePath = "/dev/termination-log"
			}
			if container.TerminationMessagePolicy == "" {
				container.TerminationMessagePolicy = corev1.TerminationMessageReadFile
			}
			if container.ImagePullPolicy == "" {
				container.ImagePullPolicy = corev1.PullIfNotPresent
			}
			for j := range container.Ports {
				if container.Ports[j].Protocol == "" {
					container.Ports[j].Protocol = corev1.ProtocolTCP
				}
			}
			defaultProbe(container.LivenessProbe)
			defaultProbe(container.ReadinessProbe)
			defaultProbe(container.StartupProbe)
		}
	}
}

// defaulted returns the Deployment as the API server would store it.
func defaulted(d *appsv1.Deployment) *appsv1.Deployment {
	out := d.DeepCopy()
	simulateAPIServerDefaults(out)
	return out
}

func assertSameDeployment(t *testing.T, what string, got, want *appsv1.Deployment) {
	t.Helper()
	got, want = defaulted(got), defaulted(want)
	if !equality.Semantic.DeepEqual(got.Spec, want.Spec) {
		t.Errorf("%s: deployment %s spec differs\n got: %+v\nwant: %+v", what, got.Name, got.Spec, want.Spec)
	}
	if !equality.Semantic.DeepEqual(got.Labels, want.Labels) {
		t.Errorf("%s: deployment %s labels = %v, want %v", what, got.Name, got.Labels, want.Labels)
	}
	if !equality.Semantic.DeepEqual(got.OwnerReferences, want.OwnerReferences) {
		t.Errorf("%s: deployment %s owner references = %v, want %v", what, got.Name, got.OwnerReferences, want.OwnerReferences)
	}
}

// A reconcile against a Deployment that already matches must be a no-op. The
// API server defaults fields the operator leaves unset, so the stored object
// never equals the rendered one field for field.
func TestDeploymentReconcileIsNoOpOnceAPIServerDefaultsAreStored(t *testing.T) {
	for _, tc := range convergeCases() {
		t.Run(tc.name, func(t *testing.T) {
			h := newConvergeHarness(t, tc)
			h.reconcile(tc.server())
			h.edit(simulateAPIServerDefaults)
			stored := h.deployments()
			if tc.name == "canary" && len(stored) != 2 {
				t.Fatalf("got %d deployments, want stable and canary", len(stored))
			}

			if got := h.reconcile(tc.server()); got != 0 {
				t.Errorf("converged reconcile sent %d Deployment updates, want 0 (OperationResultNone)", got)
			}
			for _, before := range stored {
				if after := h.get(before.Name); after.ResourceVersion != before.ResourceVersion {
					t.Errorf("deployment %s resourceVersion %s -> %s on a converged reconcile", before.Name, before.ResourceVersion, after.ResourceVersion)
				}
			}
		})
	}
}

// Everything the operator renders stays enforced: a Deployment changed out of
// band comes back to exactly what a fresh reconcile produces.
func TestDeploymentReconcileRevertsOutOfBandChanges(t *testing.T) {
	privileged := true
	tamper := func(d *appsv1.Deployment) {
		d.Labels = map[string]string{"app": "other", "extra": "label"}
		d.Spec.Replicas = int32Ptr(9)
		d.Spec.Strategy = appsv1.DeploymentStrategy{Type: appsv1.RollingUpdateDeploymentStrategyType, RollingUpdate: &appsv1.RollingUpdateDeployment{
			MaxUnavailable: &intstr.IntOrString{Type: intstr.String, StrVal: "100%"},
		}}
		d.Spec.Template.Labels = map[string]string{"app": d.Labels["app"], "extra": "label"}
		pod := &d.Spec.Template.Spec
		pod.HostNetwork = true
		pod.HostPID = true
		pod.ServiceAccountName = "other"
		pod.DeprecatedServiceAccount = "other"
		pod.AutomountServiceAccountToken = &privileged
		pod.SecurityContext = &corev1.PodSecurityContext{}
		pod.NodeSelector = map[string]string{"node": "special"}
		pod.Tolerations = []corev1.Toleration{{Operator: corev1.TolerationOpExists}}
		pod.ImagePullSecrets = append(pod.ImagePullSecrets, corev1.LocalObjectReference{Name: "other-pull"})
		pod.InitContainers = []corev1.Container{{Name: "init", Image: "example.com/init"}}
		pod.Volumes = append(pod.Volumes, corev1.Volume{Name: "host", VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/"}}})
		for i := range pod.Containers {
			container := &pod.Containers[i]
			container.Image = "example.com/other:v9"
			container.ImagePullPolicy = corev1.PullAlways
			container.Command = []string{"/bin/sh"}
			container.Env = append(container.Env[:1:1], corev1.EnvVar{Name: "INJECTED", Value: "1"})
			container.Ports = nil
			container.SecurityContext = &corev1.SecurityContext{Privileged: &privileged}
			container.Resources = corev1.ResourceRequirements{}
			container.LivenessProbe = nil
			container.ReadinessProbe.InitialDelaySeconds = 99
			container.VolumeMounts = append(container.VolumeMounts, corev1.VolumeMount{Name: "host", MountPath: "/host"})
		}
		pod.Containers = append(pod.Containers, corev1.Container{Name: "extra", Image: "example.com/extra"})
	}
	for _, tc := range convergeCases() {
		for _, stored := range []struct {
			name     string
			defaults func(*appsv1.Deployment)
		}{
			{"as rendered", func(*appsv1.Deployment) {}},
			{"with API server defaults", simulateAPIServerDefaults},
		} {
			t.Run(tc.name+"/"+stored.name, func(t *testing.T) {
				h := newConvergeHarness(t, tc)
				h.reconcile(tc.server())
				h.edit(stored.defaults)
				rendered := h.deployments()

				h.edit(tamper)
				if got := h.reconcile(tc.server()); got != len(rendered) {
					t.Errorf("reconcile sent %d Deployment updates, want %d", got, len(rendered))
				}
				for i := range rendered {
					assertSameDeployment(t, "after out-of-band changes", h.get(rendered[i].Name), &rendered[i])
				}
			})
		}
	}
}

// A field the API server defaults is still reverted when someone sets it to
// something other than that default.
func TestDeploymentReconcileRevertsNonDefaultValuesOfDefaultedFields(t *testing.T) {
	tc := convergeCases()[3] // adapter certificates: ConfigMap, Secret and projected volumes
	edits := map[string]func(*corev1.PodSpec){
		"dnsPolicy":                     func(pod *corev1.PodSpec) { pod.DNSPolicy = corev1.DNSDefault },
		"restartPolicy":                 func(pod *corev1.PodSpec) { pod.RestartPolicy = corev1.RestartPolicyNever },
		"schedulerName":                 func(pod *corev1.PodSpec) { pod.SchedulerName = "other-scheduler" },
		"terminationGracePeriodSeconds": func(pod *corev1.PodSpec) { *pod.TerminationGracePeriodSeconds = 0 },
		"deprecated serviceAccount":     func(pod *corev1.PodSpec) { pod.DeprecatedServiceAccount = "other" },
		"terminationMessagePath":        func(pod *corev1.PodSpec) { pod.Containers[1].TerminationMessagePath = "/tmp/log" },
		"terminationMessagePolicy": func(pod *corev1.PodSpec) {
			pod.Containers[0].TerminationMessagePolicy = corev1.TerminationMessageFallbackToLogsOnError
		},
		"probe timeout":          func(pod *corev1.PodSpec) { pod.Containers[0].LivenessProbe.TimeoutSeconds = 30 },
		"probe failureThreshold": func(pod *corev1.PodSpec) { pod.Containers[1].ReadinessProbe.FailureThreshold = 99 },
		"probe successThreshold": func(pod *corev1.PodSpec) { pod.Containers[1].ReadinessProbe.SuccessThreshold = 2 },
		"volume defaultMode": func(pod *corev1.PodSpec) {
			open := int32(0o777)
			for i := range pod.Volumes {
				if pod.Volumes[i].Secret != nil {
					pod.Volumes[i].Secret.DefaultMode = &open
				}
			}
		},
	}
	for name, edit := range edits {
		t.Run(name, func(t *testing.T) {
			h := newConvergeHarness(t, tc)
			h.reconcile(tc.server())
			h.edit(simulateAPIServerDefaults)
			rendered := h.get("demo")
			if len(rendered.Spec.Template.Spec.Containers) != 2 {
				t.Fatalf("got %d containers, want the server and its gateway", len(rendered.Spec.Template.Spec.Containers))
			}

			h.edit(func(d *appsv1.Deployment) { edit(&d.Spec.Template.Spec) })
			if equality.Semantic.DeepEqual(h.get("demo").Spec, rendered.Spec) {
				t.Fatal("the edit changed nothing; the case proves nothing")
			}
			if got := h.reconcile(tc.server()); got != 1 {
				t.Errorf("reconcile sent %d Deployment updates, want 1", got)
			}
			assertSameDeployment(t, "after the edit", h.get("demo"), rendered)
		})
	}
}

// Removing something from the MCPServer removes it from the Deployment.
func TestDeploymentReconcileRemovesWhatTheSpecNoLongerAsksFor(t *testing.T) {
	tc := convergeCases()[3]
	removals := map[string]func(*mcpv1alpha1.MCPServer){
		"env var":            func(server *mcpv1alpha1.MCPServer) { server.Spec.EnvVars = nil },
		"secret env var":     func(server *mcpv1alpha1.MCPServer) { server.Spec.SecretEnvVars = nil },
		"image pull secrets": func(server *mcpv1alpha1.MCPServer) { server.Spec.ImagePullSecrets = nil },
		"gateway container and its volumes": func(server *mcpv1alpha1.MCPServer) {
			server.Spec.Gateway = &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(false)}
		},
		"analytics volumes": func(server *mcpv1alpha1.MCPServer) {
			server.Spec.Analytics = &mcpv1alpha1.AnalyticsConfig{Disabled: true}
		},
		"adapter certificate volume": func(server *mcpv1alpha1.MCPServer) {
			server.Spec.Auth = &mcpv1alpha1.AuthConfig{Mode: "header"}
		},
		"canary track": func(server *mcpv1alpha1.MCPServer) { server.Spec.Rollout = nil },
	}
	for name, remove := range removals {
		t.Run(name, func(t *testing.T) {
			before := tc.server()
			before.Spec.Rollout = &mcpv1alpha1.RolloutConfig{Strategy: mcpv1alpha1.RolloutStrategyCanary, CanaryReplicas: int32Ptr(1)}
			after := before.DeepCopy()
			remove(after)

			h := newConvergeHarness(t, tc)
			h.reconcile(before)
			h.edit(simulateAPIServerDefaults)
			previous := h.get("demo")
			if got := h.reconcile(after); got == 0 {
				t.Error("reconcile sent no Deployment update after the spec changed")
			}

			fresh := newConvergeHarness(t, tc)
			fresh.reconcile(after)
			want := fresh.deployments()
			got := h.deployments()
			if len(got) != len(want) {
				t.Fatalf("got %d deployments, want %d", len(got), len(want))
			}
			for i := range want {
				assertSameDeployment(t, "after the removal", h.get(want[i].Name), &want[i])
			}
			if equality.Semantic.DeepEqual(defaulted(h.get("demo")).Spec, previous.Spec) {
				t.Fatal("the removal changed nothing; the case proves nothing")
			}
		})
	}
}

// Fields the operator does not own survive: the template annotation written by
// kubectl rollout restart, and the Deployment's own rollout controls.
func TestDeploymentReconcileKeepsFieldsItDoesNotOwn(t *testing.T) {
	const restartedAt = "kubectl.kubernetes.io/restartedAt"
	for _, tc := range convergeCases() {
		t.Run(tc.name, func(t *testing.T) {
			h := newConvergeHarness(t, tc)
			server := tc.server()
			h.reconcile(server)
			h.edit(simulateAPIServerDefaults)
			h.edit(func(d *appsv1.Deployment) {
				d.Spec.Template.Annotations = map[string]string{restartedAt: "2026-12-28T00:00:00Z"}
				d.Spec.Paused = true
				d.Spec.RevisionHistoryLimit = int32Ptr(3)
			})
			stored := h.deployments()
			assertKept := func(what string) {
				t.Helper()
				for _, before := range stored {
					after := h.get(before.Name)
					if got := after.Spec.Template.Annotations[restartedAt]; got != "2026-12-28T00:00:00Z" {
						t.Errorf("%s: deployment %s template annotation %s = %q, want it kept", what, before.Name, restartedAt, got)
					}
					if !after.Spec.Paused {
						t.Errorf("%s: deployment %s was unpaused", what, before.Name)
					}
					if after.Spec.RevisionHistoryLimit == nil || *after.Spec.RevisionHistoryLimit != 3 {
						t.Errorf("%s: deployment %s revisionHistoryLimit = %v, want 3", what, before.Name, after.Spec.RevisionHistoryLimit)
					}
				}
			}

			if got := h.reconcile(server); got != 0 {
				t.Errorf("reconcile sent %d Deployment updates, want 0", got)
			}
			assertKept("converged reconcile")

			// An operator-owned change is still written, and keeps them too.
			server.Spec.ImageTag = "v2"
			if got := h.reconcile(server); got != len(stored) {
				t.Errorf("reconcile after an image change sent %d Deployment updates, want %d", got, len(stored))
			}
			for _, before := range stored {
				if got := h.get(before.Name).Spec.Template.Spec.Containers[0].Image; got != "example.com/org/demo:v2" {
					t.Errorf("deployment %s image = %q, want example.com/org/demo:v2", before.Name, got)
				}
			}
			assertKept("after an image change")
		})
	}
}
