package operator

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
)

const (
	// CentralRouteReadyCondition reports whether the server's public route
	// points at the central gateway.
	CentralRouteReadyCondition = "CentralRouteReady"

	centralRouteReasonServed             = "RouteServed"
	centralRouteReasonWaitingForTable    = "WaitingForRouteTable"
	centralRouteReasonWaitingForRollout  = "WaitingForSidecarRollout"
	centralRouteReasonGatewayUnavailable = "GatewayUnavailable"
	centralRouteReasonDisabled           = "Disabled"

	// centralRouteWaitRequeue is the backoff while a server waits for the
	// central gateway. The kubelet projects a nudged ConfigMap in 1-3 seconds.
	centralRouteWaitRequeue = 2 * time.Second
	// centralGatewayUnavailableRequeue is the slower check while no gateway
	// pod is Ready at all; nothing is about to change within seconds.
	centralGatewayUnavailableRequeue = 10 * time.Second
	// centralRouteSettleRequeue follows a route switch. The proxy the server
	// just left keeps its NetworkPolicy peer until Traefik has dropped the old
	// route (its provider throttle is 2 seconds by default).
	centralRouteSettleRequeue = 5 * time.Second

	centralGatewayProbeTimeout = 2 * time.Second
	maxCentralStatusBytes      = 64 << 10
)

// CentralGatewayStatusProbe returns the route table revision one central
// gateway pod currently serves. Tests inject it; nil uses HTTP GET
// /routes/status on the pod's status port.
type CentralGatewayStatusProbe func(ctx context.Context, podIP string) (revision string, err error)

// reconcilePass carries what one Reconcile call learns for its later steps. It
// lives in the context because the reconciler itself is shared by all calls.
type reconcilePass struct {
	requeueAfter   time.Duration
	routesRevision string
}

type reconcilePassKey struct{}

func withReconcilePass(ctx context.Context) (context.Context, *reconcilePass) {
	pass := &reconcilePass{}
	return context.WithValue(ctx, reconcilePassKey{}, pass), pass
}

// reconcilePassFrom returns nil outside Reconcile; every method accepts nil.
func reconcilePassFrom(ctx context.Context) *reconcilePass {
	pass, _ := ctx.Value(reconcilePassKey{}).(*reconcilePass)
	return pass
}

// requeue asks for another reconcile, keeping the earliest request.
func (p *reconcilePass) requeue(after time.Duration) {
	if p != nil && (p.requeueAfter == 0 || after < p.requeueAfter) {
		p.requeueAfter = after
	}
}

func (p *reconcilePass) setRoutesRevision(revision string) {
	if p != nil {
		p.routesRevision = revision
	}
}

// result shortens the reconcile result to the requested requeue.
func (p *reconcilePass) result(result ctrl.Result) ctrl.Result {
	if p != nil && p.requeueAfter > 0 && (result.RequeueAfter == 0 || p.requeueAfter < result.RequeueAfter) {
		result.RequeueAfter = p.requeueAfter
	}
	return result
}

// centralGatewayState is the outcome of the serving gate.
type centralGatewayState struct {
	served  bool
	reason  string
	message string
}

func centralGatewayPodLabels() map[string]string {
	return map[string]string{LabelApp: CentralGatewayName}
}

// centralGatewayPods lists the gateway pods uncached: the operator may list
// but does not watch pods in the platform namespace.
func (r *MCPServerReconciler) centralGatewayPods(ctx context.Context) ([]corev1.Pod, error) {
	reader := r.APIReader
	if reader == nil {
		reader = r.Client
	}
	pods := &corev1.PodList{}
	if err := reader.List(ctx, pods, client.InNamespace(CentralGatewayNamespace), client.MatchingLabels(centralGatewayPodLabels())); err != nil {
		return nil, err
	}
	return pods.Items, nil
}

// nudgeCentralGatewayPods lists the gateway pods and stamps the route table
// revision on them. Failures are logged: the ConfigMap is already correct and
// the kubelet's periodic sync applies it anyway.
func (r *MCPServerReconciler) nudgeCentralGatewayPods(ctx context.Context, revision string) {
	pods, err := r.centralGatewayPods(ctx)
	if err != nil {
		log.FromContext(ctx).Info("Could not list central gateway pods to refresh the route table volume; the kubelet resync will apply it", "error", err.Error())
		return
	}
	r.annotateCentralGatewayPods(ctx, pods, revision)
}

// annotateCentralGatewayPods changes a pod annotation so the kubelet syncs the
// pod now and re-projects the route table volume, instead of on its resync
// period (see nudgeGatewayPodsForPolicy for the same mechanism).
func (r *MCPServerReconciler) annotateCentralGatewayPods(ctx context.Context, pods []corev1.Pod, revision string) {
	if revision == "" {
		return
	}
	logger := log.FromContext(ctx)
	for i := range pods {
		pod := &pods[i]
		if pod.DeletionTimestamp != nil || pod.Annotations[CentralRoutesRevisionAnnotation] == revision {
			continue
		}
		base := pod.DeepCopy()
		if pod.Annotations == nil {
			pod.Annotations = map[string]string{}
		}
		pod.Annotations[CentralRoutesRevisionAnnotation] = revision
		if err := r.Patch(ctx, pod, client.MergeFrom(base)); err != nil && !apierrors.IsNotFound(err) {
			logger.Info("Could not annotate central gateway pod to refresh the route table volume; the kubelet resync will apply it", "pod", pod.Name, "error", err.Error())
		}
	}
}

// centralGatewayServes is the serving gate: a server's public route may point
// at the central gateway only once every Ready gateway pod reports the given
// route table revision, so a new server or a switch never opens a window of
// 404 route_not_found. A pod that is not Ready receives no traffic from the
// Service and loads the current table when it starts.
func (r *MCPServerReconciler) centralGatewayServes(ctx context.Context, revision string) centralGatewayState {
	if revision == "" {
		return centralGatewayState{reason: centralRouteReasonWaitingForTable, message: "the central gateway route table has not been written yet"}
	}
	pods, err := r.centralGatewayPods(ctx)
	if err != nil {
		return centralGatewayState{reason: centralRouteReasonGatewayUnavailable, message: fmt.Sprintf("cannot list central gateway pods: %v", err)}
	}
	r.annotateCentralGatewayPods(ctx, pods, revision)
	probe := r.CentralGatewayProbe
	if probe == nil {
		probe = defaultCentralGatewayProbe
	}
	ready := 0
	for i := range pods {
		pod := &pods[i]
		if pod.DeletionTimestamp != nil || pod.Status.PodIP == "" || !podReady(pod) {
			continue
		}
		ready++
		served, err := probe(ctx, pod.Status.PodIP)
		if err != nil {
			return centralGatewayState{reason: centralRouteReasonWaitingForTable,
				message: fmt.Sprintf("central gateway pod %s did not report its route table: %v", pod.Name, err)}
		}
		if served != revision {
			return centralGatewayState{reason: centralRouteReasonWaitingForTable,
				message: fmt.Sprintf("central gateway pod %s serves route table %s, waiting for %s", pod.Name, served, revision)}
		}
	}
	if ready == 0 {
		return centralGatewayState{reason: centralRouteReasonGatewayUnavailable,
			message: fmt.Sprintf("no Ready %s pod in namespace %s; the server keeps its direct route", CentralGatewayName, CentralGatewayNamespace)}
	}
	return centralGatewayState{served: true, reason: centralRouteReasonServed,
		message: fmt.Sprintf("%d central gateway pod(s) serve route table %s", ready, revision)}
}

func podReady(pod *corev1.Pod) bool {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady {
			return condition.Status == corev1.ConditionTrue
		}
	}
	return false
}

var centralGatewayProbeClient = &http.Client{Timeout: centralGatewayProbeTimeout}

func defaultCentralGatewayProbe(ctx context.Context, podIP string) (string, error) {
	return probeCentralGatewayRoutesStatus(ctx, centralGatewayProbeClient, podIP, CentralGatewayStatusPort)
}

// probeCentralGatewayRoutesStatus reads GET /routes/status from one pod.
func probeCentralGatewayRoutesStatus(ctx context.Context, httpClient *http.Client, podIP string, port int) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, centralGatewayProbeTimeout)
	defer cancel()
	url := "http://" + net.JoinHostPort(podIP, strconv.Itoa(port)) + "/routes/status"
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	// #nosec G107 G704 -- the address is a central gateway pod IP read from the Kubernetes API, never request input.
	response, err := httpClient.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("routes status returned HTTP %d", response.StatusCode)
	}
	var status struct {
		Revision string `json:"revision"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, maxCentralStatusBytes)).Decode(&status); err != nil {
		return "", fmt.Errorf("decode routes status: %w", err)
	}
	if status.Revision == "" {
		return "", fmt.Errorf("routes status carries no revision")
	}
	return status.Revision, nil
}

// currentRoutesRevision is the revision this reconcile rendered, or the stored
// ConfigMap's when the table was not rebuilt in this call.
func (r *MCPServerReconciler) currentRoutesRevision(ctx context.Context) (string, error) {
	if pass := reconcilePassFrom(ctx); pass != nil && pass.routesRevision != "" {
		return pass.routesRevision, nil
	}
	configMap := &corev1.ConfigMap{}
	if err := r.Get(ctx, centralRouteTableKey.NamespacedName, configMap); err != nil {
		return "", client.IgnoreNotFound(err)
	}
	return configMap.Annotations[CentralRoutesRevisionAnnotation], nil
}

// setCentralRouteCondition writes the CentralRouteReady condition when it
// changes, on the stored object and on the reconcile's working copy. Failures
// are logged, not returned: the condition is diagnostic.
func (r *MCPServerReconciler) setCentralRouteCondition(ctx context.Context, mcpServer *mcpv1alpha1.MCPServer, reason, message string) {
	logger := log.FromContext(ctx)
	status := metav1.ConditionFalse
	if reason == centralRouteReasonServed {
		status = metav1.ConditionTrue
	}
	condition := metav1.Condition{
		Type: CentralRouteReadyCondition, Status: status, Reason: reason, Message: message, ObservedGeneration: mcpServer.Generation,
	}
	meta.SetStatusCondition(&mcpServer.Status.Conditions, condition)
	latest := &mcpv1alpha1.MCPServer{}
	if err := r.Get(ctx, types.NamespacedName{Namespace: mcpServer.Namespace, Name: mcpServer.Name}, latest); err != nil {
		logger.V(1).Info("Skipping CentralRouteReady condition update", "error", err.Error())
		return
	}
	existing := meta.FindStatusCondition(latest.Status.Conditions, CentralRouteReadyCondition)
	if existing != nil && existing.Status == status && existing.Reason == reason && existing.Message == message && existing.ObservedGeneration == condition.ObservedGeneration {
		return
	}
	if existing == nil || existing.Reason != reason {
		logger.Info("Central route state changed", "reason", reason, "message", message)
	}
	meta.SetStatusCondition(&latest.Status.Conditions, condition)
	if err := r.Status().Update(ctx, latest); err != nil {
		logger.V(1).Info("CentralRouteReady condition update failed; retrying on next reconcile", "error", err.Error())
	}
}
