package platform

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubernetesfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/yaml"

	"mcp-runtime/internal/cli/core"
	setupplan "mcp-runtime/internal/cli/setup/plan"
	"mcp-runtime/pkg/k8sclient"
)

func centralGatewayManifestSource(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", centralGatewayManifestPath))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// renderedCentralGateway decodes the rendered multi-document manifest (YAML or
// the JSON documents setup's transforms emit).
func renderedCentralGateway(t *testing.T, rendered string) (appsv1.Deployment, map[string]networkingv1.NetworkPolicy) {
	t.Helper()
	var deployment appsv1.Deployment
	policies := map[string]networkingv1.NetworkPolicy{}
	for _, doc := range strings.Split(rendered, "\n---\n") {
		if strings.TrimSpace(doc) == "" {
			continue
		}
		var head metav1.TypeMeta
		if err := yaml.Unmarshal([]byte(doc), &head); err != nil {
			t.Fatalf("decode rendered document: %v\n%s", err, doc)
		}
		switch head.Kind {
		case "Deployment":
			if err := yaml.Unmarshal([]byte(doc), &deployment); err != nil {
				t.Fatal(err)
			}
		case "NetworkPolicy":
			var policy networkingv1.NetworkPolicy
			if err := yaml.Unmarshal([]byte(doc), &policy); err != nil {
				t.Fatal(err)
			}
			policies[policy.Name] = policy
		}
	}
	if deployment.Name != centralGatewayName {
		t.Fatalf("rendered manifest lost the %s Deployment", centralGatewayName)
	}
	return deployment, policies
}

func stubIngressIdentity(t *testing.T, identity ingressControllerIdentity) {
	t.Helper()
	previous := detectIngressControllerIdentity
	t.Cleanup(func() { detectIngressControllerIdentity = previous })
	detectIngressControllerIdentity = func() ingressControllerIdentity { return identity }
}

func setCentralGatewayMTLSEnv(t *testing.T, enabled, issuer, trustDomain string) {
	t.Helper()
	t.Setenv("MCP_ADAPTER_CERTIFICATES", enabled)
	t.Setenv("MCP_MTLS_CLUSTER_ISSUER", issuer)
	t.Setenv("MCP_TRUST_DOMAIN", trustDomain)
}

var bundledTraefikIdentity = ingressControllerIdentity{Namespace: "traefik", ServiceAccount: "traefik", PodLabels: map[string]string{"app": "traefik"}}

var centralGatewayTLSEnvNames = []string{"TLS_CERT_FILE", "TLS_KEY_FILE", "TLS_CLIENT_CA_FILE", "UPSTREAM_TLS_CA_FILE", "TRUSTED_PROXY_SPIFFE_ID", "VERIFIED_SPIFFE_HEADER"}

func TestSetupAppliesCentralGatewayManifestAndWaitsForIt(t *testing.T) {
	manifests := analyticsServiceManifests("k8s/20-postgres.yaml")
	if !slices.Contains(manifests, centralGatewayManifestPath) {
		t.Fatalf("setup does not apply %s: %v", centralGatewayManifestPath, manifests)
	}
	found := false
	for _, target := range analyticsRolloutTargets() {
		if target.kind == "deployment" && target.name == centralGatewayName {
			found = true
		}
	}
	if !found {
		t.Fatal("setup does not wait for the central gateway rollout")
	}
	if got := workloadNamespace(centralGatewayName); got != core.ComponentNamespace("platform-api") {
		t.Fatalf("central gateway namespace = %q, want the platform namespace", got)
	}
}

func TestCentralGatewayImageIsBuiltPublishedAndRendered(t *testing.T) {
	var component *analyticsComponent
	for i := range analyticsComponents {
		if analyticsComponents[i].Name == centralGatewayName {
			component = &analyticsComponents[i]
		}
	}
	if component == nil || component.Repository != "mcp-central-gateway" || component.Dockerfile != "services/mcp-central-gateway/Dockerfile" || component.BuildContext != "." {
		t.Fatalf("central gateway build component = %+v", component)
	}
	var images AnalyticsImageSet
	assignAnalyticsImage(&images, component.Repository, "registry.example.com/mcp-central-gateway:v1")
	if images.CentralGateway != "registry.example.com/mcp-central-gateway:v1" {
		t.Fatalf("published image was not recorded: %+v", images)
	}
	if !slices.Contains(analyticsImagePullSecretCandidates(images), images.CentralGateway) {
		t.Fatal("central gateway image is not considered for the platform pull secret")
	}

	setCentralGatewayMTLSEnv(t, "", "", "")
	stubIngressIdentity(t, bundledTraefikIdentity)
	source := centralGatewayManifestSource(t)
	for _, c := range []struct{ image, wantPolicy string }{
		{"registry.registry.svc.cluster.local:5000/mcp-central-gateway:latest", "Always"},
		{"registry.registry.svc.cluster.local:5000/mcp-central-gateway@sha256:abc123", "IfNotPresent"},
	} {
		rendered, err := renderAnalyticsManifest(source, AnalyticsImageSet{CentralGateway: c.image}, "", setupplan.PlatformModeOrg)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(rendered, "image: "+c.image+"\n          imagePullPolicy: "+c.wantPolicy) {
			t.Fatalf("image %q rendered with wrong pull policy", c.image)
		}
	}
}

func TestCentralGatewayRendersPlainWithoutAdapterCertificates(t *testing.T) {
	stubIngressIdentity(t, bundledTraefikIdentity)
	source := centralGatewayManifestSource(t)
	for name, env := range map[string][3]string{
		"nothing configured":            {"", "", ""},
		"issuer and domain but not on":  {"false", "mcp-runtime-ca", "example.org"},
		"enabled without trust domain":  {"true", "mcp-runtime-ca", ""},
		"enabled without issuer":        {"true", "", "example.org"},
		"unparseable enable flag":       {"maybe", "mcp-runtime-ca", "example.org"},
		"issuer only (test-mode issue)": {"", "mcp-runtime-ca", ""},
	} {
		t.Run(name, func(t *testing.T) {
			setCentralGatewayMTLSEnv(t, env[0], env[1], env[2])
			rendered, err := renderCentralGatewayManifest(source)
			if err != nil {
				t.Fatal(err)
			}
			if rendered != source {
				t.Fatal("plain mode must leave the manifest untouched")
			}
			deployment, _ := renderedCentralGateway(t, rendered)
			container := deployment.Spec.Template.Spec.Containers[0]
			for _, variable := range container.Env {
				if slices.Contains(centralGatewayTLSEnvNames, variable.Name) {
					t.Fatalf("plain mode rendered %s", variable.Name)
				}
			}
			for _, volume := range deployment.Spec.Template.Spec.Volumes {
				if volume.Secret != nil {
					t.Fatalf("plain mode mounted Secret %s", volume.Secret.SecretName)
				}
			}
		})
	}
}

func TestCentralGatewayRendersMTLSWithAdapterCertificates(t *testing.T) {
	setCentralGatewayMTLSEnv(t, "true", "workload-issuer", "example.org")
	stubIngressIdentity(t, ingressControllerIdentity{Namespace: "kube-system", ServiceAccount: "traefik-sa", PodLabels: map[string]string{"app.kubernetes.io/name": "traefik"}})
	rendered, err := renderAnalyticsManifest(centralGatewayManifestSource(t), AnalyticsImageSet{CentralGateway: "registry.example.com/mcp-central-gateway:v1"}, "", setupplan.PlatformModeOrg)
	if err != nil {
		t.Fatal(err)
	}
	deployment, policies := renderedCentralGateway(t, rendered)
	container := deployment.Spec.Template.Spec.Containers[0]
	if container.Image != "registry.example.com/mcp-central-gateway:v1" {
		t.Fatalf("image = %q", container.Image)
	}
	env := map[string]string{}
	for _, variable := range container.Env {
		env[variable.Name] = variable.Value
	}
	want := map[string]string{
		"TLS_CERT_FILE":           "/etc/mcp-central-gateway/tls/tls.crt",
		"TLS_KEY_FILE":            "/etc/mcp-central-gateway/tls/tls.key",
		"TLS_CLIENT_CA_FILE":      "/etc/mcp-central-gateway/tls/ca.crt",
		"UPSTREAM_TLS_CA_FILE":    "/etc/mcp-central-gateway/tls/ca.crt",
		"TRUSTED_PROXY_SPIFFE_ID": "spiffe://example.org/ns/kube-system/sa/traefik-sa",
		"VERIFIED_SPIFFE_HEADER":  "X-MCP-Verified-SPIFFE-ID",
	}
	for name, value := range want {
		if env[name] != value {
			t.Errorf("%s=%q, want %q", name, env[name], value)
		}
	}
	// The plain settings survive the transform.
	if env["ROUTES_FILE"] != "/etc/mcp-central-gateway/routes/routes.json" || env["REPLICA_COUNT"] != "2" || env["PORT"] != "8092" {
		t.Fatalf("mTLS rendering lost base settings: %v", env)
	}
	mounted := ""
	for _, mount := range container.VolumeMounts {
		if mount.MountPath == "/etc/mcp-central-gateway/tls" {
			if !mount.ReadOnly || mount.SubPath != "" {
				t.Fatalf("certificate mount must be a read-only directory: %+v", mount)
			}
			mounted = mount.Name
		}
		if mount.MountPath == "/etc/mcp-central-gateway/routes" && mount.SubPath != "" {
			t.Fatal("route table mount gained a subPath")
		}
	}
	secret := ""
	for _, volume := range deployment.Spec.Template.Spec.Volumes {
		if volume.Name == mounted && volume.Secret != nil {
			secret = volume.Secret.SecretName
		}
	}
	if mounted == "" || secret != "mcp-central-gateway-tls" {
		t.Fatalf("certificate volume = %q from Secret %q, want mcp-central-gateway-tls", mounted, secret)
	}
	if len(policies) != 2 {
		t.Fatalf("a covered Traefik identity needs no extra policy, got %v", policies)
	}

	// Rendering twice (setup re-run) must not duplicate anything.
	again, err := renderCentralGatewayManifest(rendered)
	if err != nil {
		t.Fatal(err)
	}
	second, _ := renderedCentralGateway(t, again)
	if !reflect.DeepEqual(second.Spec.Template.Spec, deployment.Spec.Template.Spec) {
		t.Fatal("rendering is not idempotent")
	}
}

// The operator pins sidecars to the gateway and routes over https whenever
// adapter certificates are on. A gateway silently left in plain mode there
// would break every route, so an unknown ingress identity stops setup.
func TestCentralGatewayMTLSRequiresIngressIdentity(t *testing.T) {
	setCentralGatewayMTLSEnv(t, "true", "workload-issuer", "example.org")
	for name, identity := range map[string]ingressControllerIdentity{
		"unknown":            {},
		"no service account": {Namespace: "traefik", PodLabels: map[string]string{"app": "traefik"}},
	} {
		t.Run(name, func(t *testing.T) {
			stubIngressIdentity(t, identity)
			if _, err := renderCentralGatewayManifest(centralGatewayManifestSource(t)); err == nil || !strings.Contains(err.Error(), "Traefik") {
				t.Fatalf("want an ingress identity error, got %v", err)
			}
		})
	}
	t.Run("invalid trust domain", func(t *testing.T) {
		t.Setenv("MCP_TRUST_DOMAIN", "not a domain")
		stubIngressIdentity(t, bundledTraefikIdentity)
		if _, err := renderCentralGatewayManifest(centralGatewayManifestSource(t)); err == nil || !strings.Contains(err.Error(), "MCP_TRUST_DOMAIN") {
			t.Fatalf("want a trust domain error, got %v", err)
		}
	})
}

// The static policy names the two supported Traefik placements. Any other
// live identity gets its own setup-owned policy, which update never rewrites.
func TestCentralGatewayAdmitsNonStandardIngressIdentity(t *testing.T) {
	setCentralGatewayMTLSEnv(t, "", "", "")
	stubIngressIdentity(t, ingressControllerIdentity{Namespace: "edge", ServiceAccount: "edge-proxy", PodLabels: map[string]string{"app.kubernetes.io/instance": "edge"}})
	rendered, err := renderCentralGatewayManifest(centralGatewayManifestSource(t))
	if err != nil {
		t.Fatal(err)
	}
	_, policies := renderedCentralGateway(t, rendered)
	policy, ok := policies["mcp-central-gateway-ingress-controller"]
	if !ok || policy.Namespace != "mcp-platform" || policy.Spec.PodSelector.MatchLabels["app"] != centralGatewayName {
		t.Fatalf("no ingress policy for the live Traefik identity: %v", policies)
	}
	if len(policy.Spec.PolicyTypes) != 1 || policy.Spec.PolicyTypes[0] != networkingv1.PolicyTypeIngress || len(policy.Spec.Ingress) != 1 {
		t.Fatalf("unexpected policy shape: %+v", policy.Spec)
	}
	rule := policy.Spec.Ingress[0]
	if len(rule.From) != 1 || len(rule.Ports) != 1 || rule.Ports[0].Port.IntValue() != 8092 ||
		rule.From[0].NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "edge" ||
		!reflect.DeepEqual(rule.From[0].PodSelector.MatchLabels, map[string]string{"app.kubernetes.io/instance": "edge"}) {
		t.Fatalf("policy must admit exactly the live identity on 8092: %+v", rule)
	}
	if _, ok := policies["mcp-central-gateway-ingress"]; !ok {
		t.Fatal("static ingress policy was dropped")
	}
}

func TestOperatorEnvTurnsCentralGatewayOnOnlyWithPlatformStack(t *testing.T) {
	orig := core.DefaultCLIConfig
	t.Cleanup(func() { core.DefaultCLIConfig = orig })
	core.DefaultCLIConfig = &core.CLIConfig{}
	previous := operatorSetupCentralGateway
	t.Cleanup(func() { operatorSetupCentralGateway = previous })

	operatorSetupCentralGateway = func() bool { return true }
	requireOperatorEnvVar(t, operatorEnvOverrides("", ""), "MCP_CENTRAL_GATEWAY", "true")

	// Without the platform stack no gateway is deployed; leaving the setting
	// unset keeps the operator on direct routing.
	operatorSetupCentralGateway = func() bool { return false }
	if envVar := findOperatorEnvVar(operatorEnvOverrides("", ""), "MCP_CENTRAL_GATEWAY"); envVar != nil {
		t.Fatalf("MCP_CENTRAL_GATEWAY=%q written without a deployed gateway", envVar.Value)
	}
}

func TestSetupCreatesRouteTableOnlyWhenAbsent(t *testing.T) {
	namespace := core.ComponentNamespace("platform-api")
	cs := kubernetesfake.NewSimpleClientset()
	if err := ensureCentralGatewayRouteTable(context.Background(), cs); err != nil {
		t.Fatal(err)
	}
	created, err := cs.CoreV1().ConfigMaps(namespace).Get(context.Background(), "mcp-central-gateway-routes", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if created.Data["routes.json"] != `{"version":1,"routes":[]}` || len(created.Data) != 1 {
		t.Fatalf("initial route table = %v", created.Data)
	}

	// The operator owns the content from here on: a setup re-run must not
	// reset live routes or the revision annotation.
	created.Data["routes.json"] = `{"version":1,"routes":[{"name":"live"}]}`
	created.Annotations = map[string]string{"mcpruntime.org/routes-revision": "sha256:abc"}
	if _, err := cs.CoreV1().ConfigMaps(namespace).Update(context.Background(), created, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	cs.ClearActions()
	if err := ensureCentralGatewayRouteTable(context.Background(), cs); err != nil {
		t.Fatal(err)
	}
	for _, action := range cs.Actions() {
		if action.GetVerb() != "get" {
			t.Fatalf("setup re-run wrote the route table: %v", action)
		}
	}
}

func fakeCentralGatewayClients(t *testing.T) *dynamicfake.FakeDynamicClient {
	t.Helper()
	dc := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
	dc.PrependReactor("create", "certificates", func(action k8stesting.Action) (bool, runtime.Object, error) {
		object := action.(k8stesting.CreateAction).GetObject().(*unstructured.Unstructured)
		object.Object["status"] = map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": "True"}}}
		return false, nil, nil
	})
	oldConfig, oldClients := platformSetupKubeconfig, newKubernetesClients
	platformSetupKubeconfig = ""
	newKubernetesClients = func() (*k8sclient.Clients, error) {
		return &k8sclient.Clients{Clientset: kubernetesfake.NewSimpleClientset(), Dynamic: dc}, nil
	}
	t.Cleanup(func() { platformSetupKubeconfig, newKubernetesClients = oldConfig, oldClients })
	return dc
}

func TestSetupIssuesCentralGatewayCertificatesOnlyWithAdapterCertificates(t *testing.T) {
	namespace := core.ComponentNamespace("platform-api")
	stubIngressIdentity(t, ingressControllerIdentity{Namespace: "kube-system", ServiceAccount: "traefik", PodLabels: map[string]string{"app.kubernetes.io/name": "traefik"}})

	t.Run("plain", func(t *testing.T) {
		setCentralGatewayMTLSEnv(t, "", "mcp-runtime-ca", "")
		dc := fakeCentralGatewayClients(t)
		if err := ensureCentralGatewayCertificatesClientGo(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(dc.Actions()) != 0 {
			t.Fatalf("plain mode touched certificates: %v", dc.Actions())
		}
	})

	t.Run("mtls", func(t *testing.T) {
		setCentralGatewayMTLSEnv(t, "true", "workload-issuer", "example.org")
		dc := fakeCentralGatewayClients(t)
		for run := 0; run < 2; run++ { // a setup re-run reconciles, never fails
			if err := ensureCentralGatewayCertificatesClientGo(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		get := func(name string) map[string]any {
			t.Helper()
			certificate, err := dc.Resource(analyticsCertificateGVR).Namespace(namespace).Get(context.Background(), name, metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if certificate.GetLabels()["app.kubernetes.io/managed-by"] != "mcp-runtime" {
				t.Fatalf("%s is not labelled as managed", name)
			}
			spec, _, _ := unstructured.NestedMap(certificate.Object, "spec")
			return spec
		}
		gateway := get("mcp-central-gateway-tls")
		if gateway["secretName"] != "mcp-central-gateway-tls" ||
			!reflect.DeepEqual(gateway["uris"], []any{"spiffe://example.org/ns/" + namespace + "/sa/mcp-central-gateway"}) ||
			!reflect.DeepEqual(gateway["usages"], []any{"digital signature", "key encipherment", "server auth", "client auth"}) ||
			!reflect.DeepEqual(gateway["issuerRef"], map[string]any{"group": "cert-manager.io", "kind": "ClusterIssuer", "name": "workload-issuer"}) {
			t.Fatalf("gateway certificate spec = %v", gateway)
		}
		// Traefik verifies the gateway by its Service name.
		if !slices.Contains(gateway["dnsNames"].([]any), any("mcp-central-gateway."+namespace+".svc.cluster.local")) {
			t.Fatalf("gateway certificate dnsNames = %v", gateway["dnsNames"])
		}
		client := get("mcp-central-gateway-traefik-client-mtls")
		if client["secretName"] != "mcp-central-gateway-traefik-client-mtls" ||
			!reflect.DeepEqual(client["uris"], []any{"spiffe://example.org/ns/kube-system/sa/traefik"}) ||
			!reflect.DeepEqual(client["usages"], []any{"digital signature", "key encipherment", "client auth"}) ||
			!reflect.DeepEqual(client["issuerRef"], gateway["issuerRef"]) || client["dnsNames"] != nil {
			t.Fatalf("Traefik client certificate spec = %v", client)
		}
	})

	t.Run("refuses an unmanaged certificate of the same name", func(t *testing.T) {
		setCentralGatewayMTLSEnv(t, "true", "workload-issuer", "example.org")
		dc := fakeCentralGatewayClients(t)
		foreign := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "cert-manager.io/v1", "kind": "Certificate", "metadata": map[string]any{"name": "mcp-central-gateway-tls", "namespace": namespace}, "spec": map[string]any{"secretName": "other"}}}
		if _, err := dc.Resource(analyticsCertificateGVR).Namespace(namespace).Create(context.Background(), foreign, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		if err := ensureCentralGatewayCertificatesClientGo(context.Background()); err == nil || !strings.Contains(err.Error(), "not managed by MCP Runtime") {
			t.Fatalf("want a refusal, got %v", err)
		}
	})
}

// The gateway's own identity is what sidecars pin; it must be derived exactly
// as the operator derives it (contract: /ns/<platform ns>/sa/mcp-central-gateway).
func TestCentralGatewaySPIFFEIdentity(t *testing.T) {
	setCentralGatewayMTLSEnv(t, "true", "workload-issuer", "example.org")
	stubIngressIdentity(t, bundledTraefikIdentity)
	settings, enabled, err := centralGatewayMTLS()
	if err != nil || !enabled {
		t.Fatalf("enabled=%t err=%v", enabled, err)
	}
	if settings.gatewaySPIFFEID != "spiffe://example.org/ns/"+core.ComponentNamespace("platform-api")+"/sa/mcp-central-gateway" ||
		settings.ingressSPIFFEID != "spiffe://example.org/ns/traefik/sa/traefik" || settings.issuer != "workload-issuer" {
		t.Fatalf("settings = %+v", settings)
	}
}

// Test mode runs every workload with one replica. The gateway divides tenant
// limits by REPLICA_COUNT, so the setting must follow the replica count.
func TestCentralGatewayReplicaCountFollowsSingleReplicaTestMode(t *testing.T) {
	stubIngressIdentity(t, bundledTraefikIdentity)
	for _, mode := range []struct {
		name, test, multi, issuerOn string
		want                        int32
	}{
		{"production", "", "", "", 2},
		{"test mode", "1", "", "", 1},
		{"test mode with adapter certificates", "1", "", "true", 1},
		{"multi-replica test mode", "1", "1", "", 2},
	} {
		t.Run(mode.name, func(t *testing.T) {
			t.Setenv("MCP_RUNTIME_TEST_MODE", mode.test)
			t.Setenv("MCP_TEST_MULTI_REPLICA", mode.multi)
			setCentralGatewayMTLSEnv(t, mode.issuerOn, "mcp-runtime-ca", "example.org")
			rendered, err := renderAnalyticsManifest(centralGatewayManifestSource(t), AnalyticsImageSet{}, "", setupplan.PlatformModeOrg)
			if err != nil {
				t.Fatal(err)
			}
			if rendered, err = renderTestModeManifest(rendered); err != nil {
				t.Fatal(err)
			}
			var deployment appsv1.Deployment
			for _, doc := range strings.Split(rendered, "\n---\n") {
				var candidate appsv1.Deployment
				if err := yaml.Unmarshal([]byte(doc), &candidate); err == nil && candidate.Kind == "Deployment" {
					deployment = candidate
				}
			}
			if deployment.Spec.Replicas == nil || *deployment.Spec.Replicas != mode.want {
				t.Fatalf("replicas = %v, want %d", deployment.Spec.Replicas, mode.want)
			}
			got := ""
			for _, variable := range deployment.Spec.Template.Spec.Containers[0].Env {
				if variable.Name == "REPLICA_COUNT" {
					got = variable.Value
				}
			}
			if got != strconv.Itoa(int(mode.want)) {
				t.Fatalf("REPLICA_COUNT=%q with %d replicas", got, mode.want)
			}
		})
	}
}

// The gateway re-reads its route table and certificate files while running.
// Stamping their content into the pod template would restart the data path,
// and cut open streams, on every setup re-run after a route change or a
// certificate rotation.
func TestCentralGatewayIsNotRolledForLiveReloadedFiles(t *testing.T) {
	setCentralGatewayMTLSEnv(t, "true", "workload-issuer", "example.org")
	stubIngressIdentity(t, bundledTraefikIdentity)
	rendered, err := renderCentralGatewayManifest(centralGatewayManifestSource(t))
	if err != nil {
		t.Fatal(err)
	}
	revision := func(routes, certificate, collector string) string {
		t.Helper()
		stamped, err := stampDependencyRevisions(rendered, func(_, kind, name string) (map[string][]byte, error) {
			switch kind + "/" + name {
			case "ConfigMap/mcp-central-gateway-routes":
				return map[string][]byte{"routes.json": []byte(routes)}, nil
			case "Secret/mcp-central-gateway-tls":
				return map[string][]byte{"tls.crt": []byte(certificate)}, nil
			case "ConfigMap/mcp-shared-config":
				return map[string][]byte{"OTEL_EXPORTER_OTLP_ENDPOINT": []byte(collector)}, nil
			}
			t.Fatalf("unexpected dependency %s/%s", kind, name)
			return nil, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		deployment, _ := renderedCentralGateway(t, stamped)
		return deployment.Spec.Template.Annotations[dependencyRevisionAnnotation]
	}
	base := revision("routes-1", "cert-1", "http://collector:4318")
	if base == "" {
		t.Fatal("start-up configuration is not stamped")
	}
	if got := revision("routes-2", "cert-2", "http://collector:4318"); got != base {
		t.Fatal("a route table or certificate change would roll the gateway")
	}
	// Settings read only at start still roll it.
	if got := revision("routes-1", "cert-1", "http://other:4318"); got == base {
		t.Fatal("a collector endpoint change must roll the gateway")
	}
}
