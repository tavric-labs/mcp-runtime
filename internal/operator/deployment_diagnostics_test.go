package operator

import (
	"context"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
)

func TestDeploymentFailureDetailsReportsNewCrashLoopPodAndEvent(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := appsv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{LabelApp: "demo", LabelManagedBy: LabelManagedByValue, "mcpruntime.org/rollout-track": "stable"}
	oldReadyPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "demo-old", Namespace: "team", Labels: labels, CreationTimestamp: metav1.NewTime(time.Now().Add(-time.Minute))},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}},
	}
	newCrashLoopPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "demo-new", Namespace: "team", UID: types.UID("pod-new"), Labels: labels, CreationTimestamp: metav1.NewTime(time.Now())},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{Name: "server", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff", Message: "back-off restarting failed container"}}}}},
	}
	event := &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "demo-new-warning", Namespace: "team"},
		InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: newCrashLoopPod.Name, UID: newCrashLoopPod.UID},
		Type:           corev1.EventTypeWarning, Reason: "BackOff", Message: "Back-off restarting failed container", LastTimestamp: metav1.NewTime(time.Now()),
	}
	// The cached client must never list Events: their RBAC is namespace-scoped.
	client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(oldReadyPod, newCrashLoopPod).Build()
	reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(event).Build()
	r := &MCPServerReconciler{Client: client, APIReader: reader}
	server := &mcpv1alpha1.MCPServer{ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "team"}}
	one := int32(1)
	deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "team", Generation: 2}, Spec: appsv1.DeploymentSpec{Replicas: &one}, Status: appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 1, ReadyReplicas: 1, AvailableReplicas: 1}}
	if deploymentRevisionReady(deployment, 1) {
		t.Fatal("previous ready replica must not satisfy the requested deployment revision")
	}

	got := r.deploymentFailureDetails(context.Background(), server)
	for _, want := range []string{"pod=demo-new", "container=server", "reason=CrashLoopBackOff", "recentEvent=\"Back-off restarting failed container\""} {
		if !strings.Contains(got, want) {
			t.Fatalf("deploymentFailureDetails() = %q, missing %q", got, want)
		}
	}
	if strings.Contains(got, "demo-old") {
		t.Fatalf("diagnostics selected the previous Ready pod: %q", got)
	}
}

func TestDeploymentWarningEventRejectsReusedPodName(t *testing.T) {
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "demo", UID: "current-pod"}}
	for _, tc := range []struct {
		uid  types.UID
		want bool
	}{
		{"current-pod", true},
		{"previous-pod", false},
		{"", false},
	} {
		event := &corev1.Event{InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "demo", UID: tc.uid}}
		if got := eventMatchesPod(event, pod); got != tc.want {
			t.Errorf("event UID %q: matched=%v, want %v", tc.uid, got, tc.want)
		}
	}
}

func TestDeploymentFailureDetailsTable(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, appsv1.AddToScheme, mcpv1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	stable := map[string]string{LabelApp: "demo", LabelManagedBy: LabelManagedByValue, "mcpruntime.org/rollout-track": "stable"}
	canary := map[string]string{LabelApp: "demo", LabelManagedBy: LabelManagedByValue, "mcpruntime.org/rollout-track": "canary"}
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	unreadyPod := func(name string, labels map[string]string, status corev1.PodStatus) *corev1.Pod {
		return &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "team", Labels: labels, CreationTimestamp: metav1.NewTime(base)},
			Status:     status,
		}
	}
	long := strings.Repeat("é", maxDeploymentDiagnosticText+88)

	tests := []struct {
		name      string
		pods      []client.Object
		events    []client.Object
		want      []string
		notWant   []string
		wantEmpty bool
	}{
		{name: "no pods", wantEmpty: true},
		{
			name:      "ready pod is healthy",
			pods:      []client.Object{unreadyPod("demo-ok", stable, corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}})},
			wantEmpty: true,
		},
		{
			name:      "canary track pods are not diagnosed",
			pods:      []client.Object{unreadyPod("demo-canary-x", canary, corev1.PodStatus{Phase: corev1.PodPending})},
			wantEmpty: true,
		},
		{
			name: "unready pod without container detail reports phase only",
			pods: []client.Object{unreadyPod("demo-a", stable, corev1.PodStatus{Phase: corev1.PodPending})},
			want: []string{"Deployment is not ready; pod=demo-a phase=Pending"}, notWant: []string{"container=", "podReason="},
		},
		{
			name: "init container waiting is reported before the app container",
			pods: []client.Object{unreadyPod("demo-b", stable, corev1.PodStatus{
				Phase:                 corev1.PodPending,
				InitContainerStatuses: []corev1.ContainerStatus{{Name: "fetch", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff", Message: "pull denied"}}}},
				ContainerStatuses:     []corev1.ContainerStatus{{Name: "server", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "PodInitializing"}}}},
			})},
			want: []string{"container=fetch reason=ImagePullBackOff", `message="pull denied"`}, notWant: []string{"PodInitializing"},
		},
		{
			name: "terminated without reason falls back to exit code",
			pods: []client.Object{unreadyPod("demo-c", stable, corev1.PodStatus{
				Phase:             corev1.PodRunning,
				ContainerStatuses: []corev1.ContainerStatus{{Name: "server", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 137}}}},
			})},
			want: []string{"container=server reason=ExitCode137"}, notWant: []string{"message="},
		},
		{
			name: "terminated reason and message are kept",
			pods: []client.Object{unreadyPod("demo-d", stable, corev1.PodStatus{
				Phase:             corev1.PodRunning,
				ContainerStatuses: []corev1.ContainerStatus{{Name: "server", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1, Reason: "Error", Message: "boom"}}}},
			})},
			want: []string{"container=server reason=Error", `message="boom"`},
		},
		{
			name: "last termination state alone is reported",
			pods: []client.Object{unreadyPod("demo-e", stable, corev1.PodStatus{
				Phase:             corev1.PodRunning,
				ContainerStatuses: []corev1.ContainerStatus{{Name: "server", LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled", ExitCode: 137}}}},
			})},
			want: []string{"container=server reason=OOMKilled"},
		},
		{
			name: "last termination state without reason uses exit code",
			pods: []client.Object{unreadyPod("demo-f", stable, corev1.PodStatus{
				Phase:             corev1.PodRunning,
				ContainerStatuses: []corev1.ContainerStatus{{Name: "server", LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 2}}}},
			})},
			want: []string{"container=server reason=ExitCode2"},
		},
		{
			name: "pod-level reason is used when no container failed",
			pods: []client.Object{unreadyPod("demo-g", stable, corev1.PodStatus{Phase: corev1.PodFailed, Reason: "Evicted", Message: "node pressure"})},
			want: []string{"podReason=Evicted", `message="node pressure"`}, notWant: []string{"container="},
		},
		{
			name: "control characters become spaces",
			pods: []client.Object{unreadyPod("demo-h", stable, corev1.PodStatus{
				Phase:             corev1.PodRunning,
				ContainerStatuses: []corev1.ContainerStatus{{Name: "server", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff", Message: "line1\nline2\ttab\x7fdel\x00nul"}}}},
			})},
			want: []string{`message="line1 line2 tab del nul"`},
		},
		{
			name: "long message is truncated on a rune boundary",
			pods: []client.Object{unreadyPod("demo-i", stable, corev1.PodStatus{
				Phase:             corev1.PodRunning,
				ContainerStatuses: []corev1.ContainerStatus{{Name: "server", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "Err", Message: long}}}},
			})},
			want: []string{`message="` + strings.Repeat("é", maxDeploymentDiagnosticText) + `..."`}, notWant: []string{strings.Repeat("é", maxDeploymentDiagnosticText+1)},
		},
		{
			name: "newest unready pod wins",
			pods: []client.Object{
				unreadyPod("demo-old", stable, corev1.PodStatus{Phase: corev1.PodPending}),
				func() client.Object {
					p := unreadyPod("demo-new", stable, corev1.PodStatus{Phase: corev1.PodPending})
					p.CreationTimestamp = metav1.NewTime(base.Add(time.Minute))
					return p
				}(),
			},
			want: []string{"pod=demo-new"}, notWant: []string{"demo-old"},
		},
		{
			name: "latest warning event for the pod is reported, other pods and Normal events ignored",
			pods: []client.Object{unreadyPod("demo-j", stable, corev1.PodStatus{Phase: corev1.PodPending})},
			events: []client.Object{
				&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "e1", Namespace: "team"}, InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "demo-j"}, Type: corev1.EventTypeWarning, Message: "older warning", LastTimestamp: metav1.NewTime(base)},
				&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "e2", Namespace: "team"}, InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "demo-j"}, Type: corev1.EventTypeWarning, Message: "newer warning", LastTimestamp: metav1.NewTime(base.Add(time.Minute))},
				&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "e3", Namespace: "team"}, InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "demo-j"}, Type: corev1.EventTypeNormal, Message: "normal newest", LastTimestamp: metav1.NewTime(base.Add(time.Hour))},
				&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "e4", Namespace: "team"}, InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "other"}, Type: corev1.EventTypeWarning, Message: "other pod warning", LastTimestamp: metav1.NewTime(base.Add(time.Hour))},
				&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "e5", Namespace: "team"}, InvolvedObject: corev1.ObjectReference{Kind: "Deployment", Name: "demo-j"}, Type: corev1.EventTypeWarning, Message: "wrong kind", LastTimestamp: metav1.NewTime(base.Add(time.Hour))},
			},
			want: []string{`recentEvent="newer warning"`}, notWant: []string{"older warning", "normal newest", "other pod warning", "wrong kind"},
		},
		{
			name: "event series and eventTime order events that lack lastTimestamp",
			pods: []client.Object{unreadyPod("demo-k", stable, corev1.PodStatus{Phase: corev1.PodPending})},
			events: []client.Object{
				&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "s1", Namespace: "team"}, InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "demo-k"}, Type: corev1.EventTypeWarning, Message: "series event", Series: &corev1.EventSeries{LastObservedTime: metav1.NewMicroTime(base.Add(2 * time.Minute))}},
				&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "s2", Namespace: "team"}, InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "demo-k"}, Type: corev1.EventTypeWarning, Message: "plain event", EventTime: metav1.NewMicroTime(base.Add(time.Minute))},
			},
			want: []string{`recentEvent="series event"`}, notWant: []string{"plain event"},
		},
		{
			name:   "empty event message adds no recentEvent",
			pods:   []client.Object{unreadyPod("demo-l", stable, corev1.PodStatus{Phase: corev1.PodPending})},
			events: []client.Object{&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "m", Namespace: "team"}, InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "demo-l"}, Type: corev1.EventTypeWarning, Message: "  ", LastTimestamp: metav1.NewTime(base)}},
			want:   []string{"pod=demo-l"}, notWant: []string{"recentEvent"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(tc.pods...).Build()
			reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(tc.events...).Build()
			r := &MCPServerReconciler{Client: c, APIReader: reader}
			server := &mcpv1alpha1.MCPServer{ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "team"}}
			got := r.deploymentFailureDetails(context.Background(), server)
			if tc.wantEmpty {
				if got != "" {
					t.Fatalf("deploymentFailureDetails() = %q, want empty", got)
				}
				return
			}
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("deploymentFailureDetails() = %q, missing %q", got, want)
				}
			}
			for _, bad := range tc.notWant {
				if strings.Contains(got, bad) {
					t.Errorf("deploymentFailureDetails() = %q, must not contain %q", got, bad)
				}
			}
		})
	}
}

func TestDeploymentFailureDetailsMatchesEventsByPodUID(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, mcpv1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	labels := map[string]string{LabelApp: "demo", LabelManagedBy: LabelManagedByValue, "mcpruntime.org/rollout-track": "stable"}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "demo-uid", Namespace: "team", UID: types.UID("uid-current"), Labels: labels},
		Status:     corev1.PodStatus{Phase: corev1.PodPending},
	}
	// A recycled pod name with a different UID must not leak its old event.
	events := []client.Object{
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "old", Namespace: "team"}, InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "demo-uid", UID: "uid-previous"}, Type: corev1.EventTypeWarning, Message: "from previous incarnation", LastTimestamp: metav1.NewTime(time.Now())},
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "cur", Namespace: "team"}, InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "demo-uid", UID: "uid-current"}, Type: corev1.EventTypeWarning, Message: "from current pod", LastTimestamp: metav1.NewTime(time.Now().Add(-time.Hour))},
	}
	r := &MCPServerReconciler{
		Client:    fake.NewClientBuilder().WithScheme(scheme).WithObjects(pod).Build(),
		APIReader: fake.NewClientBuilder().WithScheme(scheme).WithObjects(events...).Build(),
	}
	got := r.deploymentFailureDetails(context.Background(), &mcpv1alpha1.MCPServer{ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "team"}})
	if !strings.Contains(got, `recentEvent="from current pod"`) || strings.Contains(got, "previous incarnation") {
		t.Fatalf("deploymentFailureDetails() = %q, want only the current pod UID's event", got)
	}
}
