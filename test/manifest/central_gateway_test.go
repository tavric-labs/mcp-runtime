package manifest_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	"sigs.k8s.io/yaml"
)

const centralGatewayManifest = "25-mcp-central-gateway.yaml"

// centralGatewayObject decodes the one object of the given kind and name from
// the central gateway manifest into out.
func centralGatewayObject(t *testing.T, kind, name string, out any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "k8s", centralGatewayManifest))
	if err != nil {
		t.Fatal(err)
	}
	for _, doc := range strings.Split(string(raw), "\n---\n") {
		var head struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name      string `json:"name"`
				Namespace string `json:"namespace"`
			} `json:"metadata"`
		}
		if err := yaml.Unmarshal([]byte(doc), &head); err != nil {
			t.Fatalf("decode %s: %v", centralGatewayManifest, err)
		}
		if head.Kind != kind || head.Metadata.Name != name {
			continue
		}
		if head.Metadata.Namespace != "mcp-platform" {
			t.Fatalf("%s/%s is in namespace %q, want mcp-platform", kind, name, head.Metadata.Namespace)
		}
		if err := yaml.UnmarshalStrict([]byte(doc), out); err != nil {
			t.Fatalf("decode %s/%s: %v", kind, name, err)
		}
		return
	}
	t.Fatalf("%s/%s not found in %s", kind, name, centralGatewayManifest)
}

func centralGatewayContainer(t *testing.T) (appsv1.Deployment, corev1.Container) {
	t.Helper()
	var deployment appsv1.Deployment
	centralGatewayObject(t, "Deployment", "mcp-central-gateway", &deployment)
	containers := deployment.Spec.Template.Spec.Containers
	if len(containers) != 1 || containers[0].Name != "central-gateway" {
		t.Fatalf("want exactly the central-gateway container, got %+v", containers)
	}
	return deployment, containers[0]
}

func centralGatewayEnv(container corev1.Container) map[string]string {
	env := map[string]string{}
	for _, variable := range container.Env {
		env[variable.Name] = variable.Value
	}
	return env
}

// Each replica enforces ceil(limit / REPLICA_COUNT). A REPLICA_COUNT that
// drifts from spec.replicas silently changes every tenant's effective limit.
func TestCentralGatewayReplicaCountEnvMatchesReplicas(t *testing.T) {
	deployment, container := centralGatewayContainer(t)
	if deployment.Spec.Replicas == nil || *deployment.Spec.Replicas < 2 {
		t.Fatalf("the central gateway carries every server's traffic and must run more than one replica, got %v", deployment.Spec.Replicas)
	}
	env := centralGatewayEnv(container)
	if env["REPLICA_COUNT"] != strconv.Itoa(int(*deployment.Spec.Replicas)) {
		t.Fatalf("REPLICA_COUNT=%q must equal spec.replicas=%d", env["REPLICA_COUNT"], *deployment.Spec.Replicas)
	}
	for name, want := range map[string]string{
		"PORT": "8092", "METRICS_PORT": "9104",
		"TENANT_MAX_IN_FLIGHT": "256", "TENANT_RATE_PER_SECOND": "200", "TENANT_RATE_BURST": "400",
		"OTEL_SERVICE_NAME": "mcp-central-gateway",
	} {
		if env[name] != want {
			t.Errorf("%s=%q, want %q", name, env[name], want)
		}
	}
	var pdb policyv1.PodDisruptionBudget
	centralGatewayObject(t, "PodDisruptionBudget", "mcp-central-gateway", &pdb)
	if pdb.Spec.MinAvailable == nil || pdb.Spec.MinAvailable.IntValue() != 1 || pdb.Spec.Selector.MatchLabels["app"] != "mcp-central-gateway" {
		t.Fatalf("PodDisruptionBudget must keep one gateway replica available, got %+v", pdb.Spec)
	}
}

// A subPath ConfigMap mount is never refreshed by the kubelet, so the gateway
// would serve its start-up route table forever.
func TestCentralGatewayMountsRouteTableAsDirectory(t *testing.T) {
	deployment, container := centralGatewayContainer(t)
	const directory = "/etc/mcp-central-gateway/routes"
	if got := centralGatewayEnv(container)["ROUTES_FILE"]; got != directory+"/routes.json" {
		t.Fatalf("ROUTES_FILE=%q, want %s/routes.json", got, directory)
	}
	volume := ""
	for _, mount := range container.VolumeMounts {
		if mount.MountPath != directory {
			continue
		}
		if mount.SubPath != "" || mount.SubPathExpr != "" {
			t.Fatalf("route table mount must not use subPath: %+v", mount)
		}
		if !mount.ReadOnly {
			t.Fatalf("route table mount must be read-only: %+v", mount)
		}
		volume = mount.Name
	}
	if volume == "" {
		t.Fatalf("no volume is mounted at %s", directory)
	}
	for _, candidate := range deployment.Spec.Template.Spec.Volumes {
		if candidate.Name != volume {
			continue
		}
		if candidate.ConfigMap == nil || candidate.ConfigMap.Name != "mcp-central-gateway-routes" {
			t.Fatalf("route table volume must project the mcp-central-gateway-routes ConfigMap, got %+v", candidate.VolumeSource)
		}
		if len(candidate.ConfigMap.Items) != 0 {
			t.Fatalf("route table volume must project the whole ConfigMap, got items %+v", candidate.ConfigMap.Items)
		}
		return
	}
	t.Fatalf("volume %q is not defined", volume)
}

// The operator owns the route table content. Shipping the ConfigMap in the
// manifest would let a setup re-run or update overwrite live routes.
func TestCentralGatewayManifestDoesNotShipRouteTable(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "k8s", centralGatewayManifest))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "kind: ConfigMap") {
		t.Fatal("the route-table ConfigMap must be created by setup only when absent, not applied from the manifest")
	}
}

func TestCentralGatewayHasNoKubernetesAPIAccessAndRunsRestricted(t *testing.T) {
	var account corev1.ServiceAccount
	centralGatewayObject(t, "ServiceAccount", "mcp-central-gateway", &account)
	if account.AutomountServiceAccountToken == nil || *account.AutomountServiceAccountToken {
		t.Fatal("ServiceAccount must not automount a token")
	}
	deployment, container := centralGatewayContainer(t)
	pod := deployment.Spec.Template.Spec
	if pod.ServiceAccountName != "mcp-central-gateway" || pod.AutomountServiceAccountToken == nil || *pod.AutomountServiceAccountToken {
		t.Fatalf("pod must run as mcp-central-gateway without a token, got account=%q automount=%v", pod.ServiceAccountName, pod.AutomountServiceAccountToken)
	}
	if pod.SecurityContext == nil || pod.SecurityContext.RunAsNonRoot == nil || !*pod.SecurityContext.RunAsNonRoot ||
		pod.SecurityContext.SeccompProfile == nil || pod.SecurityContext.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Fatalf("pod security context is not restricted: %+v", pod.SecurityContext)
	}
	sc := container.SecurityContext
	if sc == nil || sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation ||
		sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem ||
		sc.Capabilities == nil || len(sc.Capabilities.Drop) != 1 || sc.Capabilities.Drop[0] != "ALL" || len(sc.Capabilities.Add) != 0 {
		t.Fatalf("container security context is not restricted: %+v", sc)
	}
	if container.Resources.Requests.Cpu().IsZero() || container.Resources.Requests.Memory().IsZero() || container.Resources.Limits.Memory().IsZero() {
		t.Fatalf("container must declare CPU/memory requests and a memory limit: %+v", container.Resources)
	}
	// Without adapter certificates the gateway runs in plain mode; setup adds
	// every TLS setting together, and only for mTLS installs.
	env := centralGatewayEnv(container)
	for _, name := range []string{"TLS_CERT_FILE", "TLS_KEY_FILE", "TLS_CLIENT_CA_FILE", "UPSTREAM_TLS_CA_FILE", "TRUSTED_PROXY_SPIFFE_ID", "VERIFIED_SPIFFE_HEADER"} {
		if _, set := env[name]; set {
			t.Errorf("base manifest must not set %s", name)
		}
	}
	// In mTLS mode the data port requires a client certificate, which the
	// kubelet cannot present; probes use the plain metrics port in both modes.
	for name, probe := range map[string]*corev1.Probe{"readiness": container.ReadinessProbe, "liveness": container.LivenessProbe} {
		want := map[string]string{"readiness": "/ready", "liveness": "/health"}[name]
		if probe == nil || probe.HTTPGet == nil || probe.HTTPGet.Path != want || probe.HTTPGet.Port.IntValue() != 9104 {
			t.Errorf("%s probe must GET %s on 9104, got %+v", name, want, probe)
		}
	}
	var service corev1.Service
	centralGatewayObject(t, "Service", "mcp-central-gateway", &service)
	ports := map[string]int32{}
	for _, port := range service.Spec.Ports {
		ports[port.Name] = port.Port
	}
	if ports["http"] != 8092 || ports["metrics"] != 9104 || len(ports) != 2 || service.Spec.Selector["app"] != "mcp-central-gateway" {
		t.Fatalf("Service must expose http 8092 and metrics 9104 for app=mcp-central-gateway, got %+v", service.Spec)
	}
}

// The static policies admit only the ingress controller on the data port and
// only Prometheus and the operator on the metrics port, and let the gateway
// reach nothing but DNS and the trace collector. The operator adds one narrow
// egress policy per server at runtime.
func TestCentralGatewayNetworkPoliciesIsolateItsPods(t *testing.T) {
	var ingress, egress networkingv1.NetworkPolicy
	centralGatewayObject(t, "NetworkPolicy", "mcp-central-gateway-ingress", &ingress)
	centralGatewayObject(t, "NetworkPolicy", "mcp-central-gateway-egress", &egress)
	for _, policy := range []networkingv1.NetworkPolicy{ingress, egress} {
		if len(policy.Spec.PodSelector.MatchLabels) != 1 || policy.Spec.PodSelector.MatchLabels["app"] != "mcp-central-gateway" {
			t.Fatalf("%s must select exactly app=mcp-central-gateway, got %+v", policy.Name, policy.Spec.PodSelector)
		}
	}
	if len(ingress.Spec.PolicyTypes) != 1 || ingress.Spec.PolicyTypes[0] != networkingv1.PolicyTypeIngress ||
		len(egress.Spec.PolicyTypes) != 1 || egress.Spec.PolicyTypes[0] != networkingv1.PolicyTypeEgress {
		t.Fatalf("policies must deny by default in both directions: %v %v", ingress.Spec.PolicyTypes, egress.Spec.PolicyTypes)
	}

	admitted := map[int][]string{}
	for _, rule := range ingress.Spec.Ingress {
		if len(rule.From) == 0 || len(rule.Ports) == 0 {
			t.Fatalf("ingress rule admits every peer or every port: %+v", rule)
		}
		for _, port := range rule.Ports {
			for _, peer := range rule.From {
				if peer.IPBlock != nil || peer.NamespaceSelector == nil || peer.PodSelector == nil ||
					len(peer.NamespaceSelector.MatchLabels) != 1 || len(peer.PodSelector.MatchLabels) != 1 {
					t.Fatalf("ingress peer must name one namespace and one pod label: %+v", peer)
				}
				namespace := peer.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"]
				for key, value := range peer.PodSelector.MatchLabels {
					admitted[port.Port.IntValue()] = append(admitted[port.Port.IntValue()], namespace+"/"+key+"="+value)
				}
			}
		}
	}
	wantData := []string{
		"traefik/app=traefik", "traefik/app.kubernetes.io/name=traefik",
		"kube-system/app=traefik", "kube-system/app.kubernetes.io/name=traefik",
	}
	wantMetrics := []string{"mcp-observability/app=prometheus", "mcp-runtime/control-plane=controller-manager"}
	if !sameStrings(admitted[8092], wantData) || !sameStrings(admitted[9104], wantMetrics) || len(admitted) != 2 {
		t.Fatalf("ingress admits %v, want 8092 from %v and 9104 from %v", admitted, wantData, wantMetrics)
	}

	reached := map[string]bool{}
	for _, rule := range egress.Spec.Egress {
		if len(rule.To) != 1 || rule.To[0].IPBlock != nil || rule.To[0].NamespaceSelector == nil || rule.To[0].PodSelector == nil {
			t.Fatalf("egress rule must name one namespaced pod peer: %+v", rule)
		}
		namespace := rule.To[0].NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"]
		for key, value := range rule.To[0].PodSelector.MatchLabels {
			for _, port := range rule.Ports {
				reached[namespace+"/"+key+"="+value+":"+port.Port.String()] = true
			}
		}
	}
	for _, want := range []string{"kube-system/k8s-app=kube-dns:53", "mcp-observability/app=otel-collector:4318"} {
		if !reached[want] {
			t.Errorf("egress must allow %s, got %v", want, reached)
		}
		delete(reached, want)
	}
	delete(reached, "mcp-observability/app=otel-collector:4317")
	if len(reached) != 0 {
		t.Fatalf("static egress must reach only DNS and the trace collector; also reaches %v", reached)
	}
}

func sameStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	seen := map[string]int{}
	for _, value := range got {
		seen[value]++
	}
	for _, value := range want {
		seen[value]--
	}
	for _, count := range seen {
		if count != 0 {
			return false
		}
	}
	return true
}

// Every server route points at the central gateway, so the repo-managed
// Traefik must be able to reach its data port.
func TestTraefikStaticEgressReachesCentralGateway(t *testing.T) {
	egress, ok := loadTraefikNetworkPolicies(t)["traefik-allow-egress"]
	if !ok {
		t.Fatal("traefik-allow-egress policy not found")
	}
	if !hasEgressPort(egress, 8092) {
		t.Fatal("traefik egress must allow the central gateway port 8092")
	}
}
