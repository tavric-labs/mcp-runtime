package doctor

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"mcp-runtime/internal/cli/core"
)

// testCentralRoute is the IngressRoute the operator writes in the platform
// namespace for a server routed through the central gateway.
func testCentralRoute(namespace, name, uid string, mtls bool) map[string]any {
	service := map[string]any{"name": "mcp-central-gateway", "port": 8092}
	rule := map[string]any{"kind": "Rule", "match": "Host(`mcp.example.com`) && PathPrefix(`/" + name + "/mcp`)", "services": []any{service}}
	spec := map[string]any{"entryPoints": []any{"web"}, "routes": []any{rule}}
	if mtls {
		service["scheme"] = "https"
		service["serversTransport"] = "mcp-central-gateway"
		rule["middlewares"] = []any{map[string]any{"name": "mcp-central-spiffe-identity"}}
		spec["tls"] = map[string]any{"options": map[string]any{"name": "mcp-central-gateway-mtls", "namespace": "mcp-platform"}}
	}
	return map[string]any{
		"apiVersion": "traefik.io/v1alpha1", "kind": "IngressRoute",
		"metadata": map[string]any{"name": "mcp-route-" + namespace + "-" + name + "-0a1b2c3d", "namespace": "mcp-platform", "labels": map[string]any{
			"mcpruntime.org/central-route":    "true",
			"mcpruntime.org/server-name":      name,
			"mcpruntime.org/server-namespace": namespace,
			"mcpruntime.org/server-uid":       uid,
		}},
		"spec": spec,
	}
}

func testJSONList(t *testing.T, items ...map[string]any) *core.MockCommand {
	t.Helper()
	if items == nil {
		items = []map[string]any{}
	}
	data, err := json.Marshal(map[string]any{"items": items})
	if err != nil {
		t.Fatal(err)
	}
	return &core.MockCommand{OutputData: data}
}

// isCentralRouteList matches the labelled read of central routes in the
// platform namespace, and nothing that reads a per-server object by name.
func isCentralRouteList(args []string) bool {
	joined := strings.Join(args, " ")
	return strings.HasPrefix(joined, "get ingressroute.traefik.io -n mcp-platform -l ") && strings.Contains(joined, "mcpruntime.org/central-route=true")
}

func TestWaitForDoctorSmokeRouteAcceptsCentralRoute(t *testing.T) {
	client := func(routeUID string, selectors *[]string) core.KubectlRunner {
		return core.NewTestKubectlClient(&core.MockExecutor{CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			switch {
			case isCentralRouteList(spec.Args):
				*selectors = append(*selectors, argAfter(spec.Args, "-l"))
				return testJSONList(t, testCentralRoute("ns", "s", routeUID, false))
			case contains(spec.Args, "mcpserver"):
				return &core.MockCommand{OutputData: []byte("uid-new")}
			}
			return &core.MockCommand{OutputErr: errors.New("not found")}
		}})
	}
	t.Run("central route in the platform namespace", func(t *testing.T) {
		var selectors []string
		kind, _, routeErr := waitForDoctorSmokeRoute(client("uid-new", &selectors), "s", "ns", time.Hour, time.Hour, time.Hour)
		if kind != "central IngressRoute" || routeErr != nil {
			t.Fatalf("got kind=%q routeErr=%v", kind, routeErr)
		}
		for _, want := range []string{"mcpruntime.org/server-name=s", "mcpruntime.org/server-namespace=ns"} {
			if len(selectors) == 0 || !strings.Contains(selectors[0], want) {
				t.Fatalf("selector %v does not scope the read to the server (%s)", selectors, want)
			}
		}
	})
	t.Run("central route of an earlier server with the same name is not accepted", func(t *testing.T) {
		var selectors []string
		kind, _, routeErr := waitForDoctorSmokeRoute(client("uid-old", &selectors), "s", "ns", 5*time.Millisecond, 5*time.Millisecond, time.Millisecond)
		if kind != "" || routeErr == nil || !strings.Contains(routeErr.Error(), "uid-old") || !strings.Contains(routeErr.Error(), "uid-new") {
			t.Fatalf("got kind=%q routeErr=%v, want a server UID mismatch", kind, routeErr)
		}
	})
}

func argAfter(args []string, flag string) string {
	for i := range args {
		if args[i] == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func TestIngressRouteProbeUsesCentralRoute(t *testing.T) {
	run := func(t *testing.T, routes []map[string]any, serverUID, ingresses, status string) (DoctorCheck, string) {
		t.Helper()
		var overrides string
		mock := &core.MockExecutor{CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			switch {
			case isCentralRouteList(spec.Args):
				if !strings.Contains(argAfter(spec.Args, "-l"), "mcpruntime.org/server-namespace=mcp-servers-org") {
					t.Fatalf("central routes are not scoped to the server namespace: %v", spec.Args)
				}
				return testJSONList(t, routes...)
			case contains(spec.Args, "get") && contains(spec.Args, "mcpserver"):
				return &core.MockCommand{OutputData: []byte(serverUID)}
			case contains(spec.Args, "get") && contains(spec.Args, "ingress"):
				return &core.MockCommand{OutputData: []byte(ingresses)}
			case contains(spec.Args, "get") && contains(spec.Args, "svc"):
				return &core.MockCommand{OutputData: []byte("web:8000:0\nwebsecure:8443:0")}
			case contains(spec.Args, "run"):
				overrides = argValueWithPrefix(spec.Args, "--overrides=")
				return &core.MockCommand{OutputData: []byte("pod created")}
			case contains(spec.Args, "get") && contains(spec.Args, "pod"):
				return &core.MockCommand{OutputData: []byte("Succeeded")}
			case contains(spec.Args, "logs"):
				return &core.MockCommand{OutputData: []byte(status)}
			}
			return &core.MockCommand{}
		}}
		return checkIngressRouteProbe(core.NewTestKubectlClient(mock), "mcp-servers-org", DistroK3s), overrides
	}
	smoke := testCentralRoute("mcp-servers-org", "doctor-smoke-1", "uid-smoke", false)
	t.Run("probes the central route host and path", func(t *testing.T) {
		check, overrides := run(t, []map[string]any{smoke, testCentralRoute("mcp-servers-org", "buddy", "uid-1", false)}, "uid-1", "", "401")
		if !check.OK || !strings.Contains(check.Detail, "mcp-route-mcp-servers-org-buddy-0a1b2c3d") || !strings.Contains(check.Detail, "HTTP 401") {
			t.Fatalf("check=%+v", check)
		}
		for _, want := range []string{"Host: mcp.example.com", ":8000/buddy/mcp"} {
			if !strings.Contains(overrides, want) {
				t.Fatalf("probe is missing %q: %s", want, overrides)
			}
		}
	})
	t.Run("a 404 names the central gateway route table", func(t *testing.T) {
		check, _ := run(t, []map[string]any{testCentralRoute("mcp-servers-org", "buddy", "uid-1", false)}, "uid-1", "", "404")
		if check.OK || !strings.Contains(check.Remedy, "CentralRouteReady") {
			t.Fatalf("check=%+v", check)
		}
	})
	t.Run("fails on a central route left by a server with another UID", func(t *testing.T) {
		check, overrides := run(t, []map[string]any{testCentralRoute("mcp-servers-org", "buddy", "uid-old", false)}, "uid-new", "", "401")
		if check.OK || !strings.Contains(check.Detail, "uid-old") || !strings.Contains(check.Detail, "uid-new") {
			t.Fatalf("check=%+v", check)
		}
		if overrides != "" {
			t.Fatal("a stale central route must not be probed")
		}
	})
	t.Run("falls back to the per-server Ingress without a central route", func(t *testing.T) {
		check, overrides := run(t, nil, "uid-1", "buddy||/direct/mcp||", "200")
		if !check.OK || !strings.Contains(check.Detail, "ingress buddy returned HTTP 200") || !strings.Contains(overrides, "/direct/mcp") {
			t.Fatalf("check=%+v overrides=%s", check, overrides)
		}
	})
	t.Run("client-certificate central routes are not probed, like per-server IngressRoutes", func(t *testing.T) {
		check, overrides := run(t, []map[string]any{testCentralRoute("mcp-servers-org", "buddy", "uid-1", true)}, "uid-1", "", "401")
		if !check.OK || !strings.Contains(check.Detail, "skipping live route probe") || overrides != "" {
			t.Fatalf("check=%+v overrides=%s", check, overrides)
		}
	})
}

func TestCheckWorkloadIdentityCentralRoute(t *testing.T) {
	now := time.Now().UTC()
	caPEM := testIdentityCAPEM(t, now.Add(-time.Hour), now.Add(365*24*time.Hour), "workload root")
	type fixture struct {
		routeUID     string
		tlsNamespace string
		mutate       func(route map[string]any)
		bundle       string
	}
	check := func(t *testing.T, fx fixture) (DoctorCheck, []string) {
		t.Helper()
		var calls []string
		jsonOutput := func(v any) *core.MockCommand {
			data, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			return &core.MockCommand{OutputData: data}
		}
		env := []corev1.EnvVar{{Name: "MCP_ADAPTER_CERTIFICATES", Value: "true"}, {Name: "MCP_MTLS_CLUSTER_ISSUER", Value: "workload-ca"}, {Name: "MCP_TRUST_DOMAIN", Value: "example.org"}, {Name: "MCP_DEFAULT_INGRESS_TLS_SECRET_NAMESPACE", Value: fx.tlsNamespace}}
		deployment := func(container string) *core.MockCommand {
			return jsonOutput(appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: "mcp-platform"}, Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: container, Env: env}}}}}})
		}
		encodedCA := &core.MockCommand{OutputData: []byte(base64.StdEncoding.EncodeToString([]byte(caPEM)))}
		mock := &core.MockExecutor{CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			args := strings.Join(spec.Args, " ")
			calls = append(calls, args)
			switch {
			case strings.Contains(args, "get deployment mcp-runtime-operator-controller-manager"):
				return deployment("manager")
			case strings.Contains(args, "get deployment mcp-runtime-api"):
				return deployment("runtime-api")
			case strings.Contains(args, "get clusterissuer"):
				return &core.MockCommand{OutputData: []byte("True")}
			case strings.Contains(args, "get secret workload-server-gateway-mtls"):
				return encodedCA
			case isCentralRouteList(spec.Args):
				route := testCentralRoute("mcp-servers-org", "workload-server", fx.routeUID, true)
				if fx.tlsNamespace != "" {
					route["spec"].(map[string]any)["tls"] = map[string]any{}
				}
				if fx.mutate != nil {
					fx.mutate(route)
				}
				return testJSONList(t, route)
			case strings.Contains(args, "get mcpserver workload-server -n mcp-servers-org"):
				return &core.MockCommand{OutputData: []byte("uid-1")}
			case strings.Contains(args, "get ingressroute.traefik.io workload-server"):
				return &core.MockCommand{OutputErr: errors.New("not found")}
			case strings.Contains(args, "get tlsoption.traefik.io"):
				return jsonOutput(map[string]any{"apiVersion": "traefik.io/v1alpha1", "kind": "TLSOption", "spec": map[string]any{"clientAuth": map[string]any{"clientAuthType": "VerifyClientCertIfGiven", "secretNames": []string{fx.bundle}}}})
			case strings.Contains(args, "get secret "+fx.bundle) && strings.Contains(args, `ca\.crt`):
				return encodedCA
			}
			return &core.MockCommand{}
		}}
		return CheckWorkloadIdentity(core.NewTestKubectlClient(mock), "mcp-servers-org", "workload-server"), calls
	}
	hasCall := func(calls []string, want string) bool {
		for _, call := range calls {
			if strings.Contains(call, want) {
				return true
			}
		}
		return false
	}

	t.Run("central route with its own TLSOption", func(t *testing.T) {
		result, calls := check(t, fixture{routeUID: "uid-1", bundle: "mcp-central-gateway-traefik-client-mtls"})
		if !result.OK || !strings.Contains(result.Detail, "central route mcp-platform/mcp-route-mcp-servers-org-workload-server-0a1b2c3d") {
			t.Fatalf("check=%+v", result)
		}
		if !hasCall(calls, "get tlsoption.traefik.io mcp-central-gateway-mtls -n mcp-platform") || !hasCall(calls, "get secret mcp-central-gateway-traefik-client-mtls -n mcp-platform") {
			t.Fatalf("central TLSOption or trust bundle was not read: %v", calls)
		}
		if hasCall(calls, "tls.key") || hasCall(calls, `tls\.key`) {
			t.Fatalf("diagnostic requested private key material: %v", calls)
		}
	})
	t.Run("central route with the platform default TLSOption", func(t *testing.T) {
		result, calls := check(t, fixture{routeUID: "uid-1", tlsNamespace: "traefik", bundle: "mcp-adapter-client-ca"})
		if !result.OK || !hasCall(calls, "get tlsoption.traefik.io default -n traefik") {
			t.Fatalf("check=%+v calls=%v", result, calls)
		}
	})
	t.Run("central route of a server with another UID", func(t *testing.T) {
		result, _ := check(t, fixture{routeUID: "uid-old", bundle: "mcp-central-gateway-traefik-client-mtls"})
		if result.OK || !strings.Contains(result.Detail, "uid-old") || !strings.Contains(result.Detail, "uid-1") {
			t.Fatalf("check=%+v", result)
		}
	})
	t.Run("central route that bypasses the central gateway mTLS hop", func(t *testing.T) {
		result, _ := check(t, fixture{routeUID: "uid-1", bundle: "mcp-central-gateway-traefik-client-mtls", mutate: func(route map[string]any) {
			rule := route["spec"].(map[string]any)["routes"].([]any)[0].(map[string]any)
			delete(rule, "middlewares")
		}})
		if result.OK || !strings.Contains(result.Detail, "mcp-central-spiffe-identity") {
			t.Fatalf("check=%+v", result)
		}
	})
	t.Run("central route trusting another bundle", func(t *testing.T) {
		result, _ := check(t, fixture{routeUID: "uid-1", bundle: "workload-server-mtls-ca"})
		if result.OK || !strings.Contains(result.Detail, "does not trust the expected workload bundle mcp-platform/mcp-central-gateway-traefik-client-mtls") {
			t.Fatalf("check=%+v", result)
		}
	})
}

func TestCheckMCPServerCentralRoutes(t *testing.T) {
	server := func(name, uid string, conditions ...map[string]any) map[string]any {
		if conditions == nil {
			conditions = []map[string]any{}
		}
		return map[string]any{"metadata": map[string]any{"namespace": "team-a", "name": name, "uid": uid}, "status": map[string]any{"conditions": conditions}}
	}
	condition := func(status, reason, message string) map[string]any {
		return map[string]any{"type": "CentralRouteReady", "status": status, "reason": reason, "message": message}
	}
	egress := func(name string) map[string]any {
		return map[string]any{
			"metadata": map[string]any{"name": "mcp-central-egress-team-a-" + name + "-0a1b2c3d", "namespace": "mcp-platform", "labels": map[string]any{
				"mcpruntime.org/component": "central-gateway-egress", "mcpruntime.org/server": name, "mcpruntime.org/server-namespace": "team-a",
			}},
			"spec": map[string]any{"podSelector": map[string]any{"matchLabels": map[string]any{"app": "mcp-central-gateway"}}, "policyTypes": []any{"Egress"}},
		}
	}
	// The release's own policy: the gateway may reach DNS and telemetry only.
	isolating := map[string]any{
		"metadata": map[string]any{"name": "mcp-central-gateway-egress", "namespace": "mcp-platform"},
		"spec":     map[string]any{"podSelector": map[string]any{"matchLabels": map[string]any{"app": "mcp-central-gateway"}}, "policyTypes": []any{"Egress"}},
	}
	unrelated := map[string]any{
		"metadata": map[string]any{"name": "other", "namespace": "mcp-platform"},
		"spec":     map[string]any{"podSelector": map[string]any{"matchLabels": map[string]any{"app": "mcp-runtime-api"}}, "policyTypes": []any{"Egress"}},
	}
	run := func(t *testing.T, servers, routes, policies []map[string]any) DoctorCheck {
		t.Helper()
		return checkMCPServerCentralRoutes(core.NewTestKubectlClient(&core.MockExecutor{CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			switch {
			case contains(spec.Args, "mcpservers"):
				return testJSONList(t, servers...)
			case isCentralRouteList(spec.Args):
				return testJSONList(t, routes...)
			case contains(spec.Args, "networkpolicy") && contains(spec.Args, "mcp-platform"):
				return testJSONList(t, policies...)
			}
			return &core.MockCommand{OutputErr: fmt.Errorf("unexpected command: %v", spec.Args)}
		}}))
	}
	served := condition("True", "RouteServed", "")

	t.Run("direct routing reports nothing to check", func(t *testing.T) {
		check := run(t, []map[string]any{server("demo", "uid-1")}, nil, []map[string]any{isolating})
		if !check.OK || !strings.Contains(check.Detail, "no MCPServer is routed through the central gateway") {
			t.Fatalf("check=%+v", check)
		}
	})
	t.Run("switched off is healthy", func(t *testing.T) {
		check := run(t, []map[string]any{server("demo", "uid-1", condition("False", "Disabled", "switched off"))}, nil, nil)
		if !check.OK {
			t.Fatalf("check=%+v", check)
		}
	})
	t.Run("served central routes with their egress rules", func(t *testing.T) {
		check := run(t,
			[]map[string]any{server("demo", "uid-1", served), server("other", "uid-2", served)},
			[]map[string]any{testCentralRoute("team-a", "demo", "uid-1", false), testCentralRoute("team-a", "other", "uid-2", true)},
			[]map[string]any{isolating, egress("demo"), egress("other")})
		if !check.OK || !strings.Contains(check.Detail, "2 central route(s)") {
			t.Fatalf("check=%+v", check)
		}
	})
	t.Run("a route waiting for the gateway is reported", func(t *testing.T) {
		check := run(t, []map[string]any{server("demo", "uid-1", condition("False", "GatewayUnavailable", "no central gateway pod is Ready"))}, nil, nil)
		if check.OK || !strings.Contains(check.Detail, "team-a/demo GatewayUnavailable: no central gateway pod is Ready") {
			t.Fatalf("check=%+v", check)
		}
	})
	t.Run("a route left by a recreated server is reported", func(t *testing.T) {
		check := run(t, []map[string]any{server("demo", "uid-new", served)}, []map[string]any{testCentralRoute("team-a", "demo", "uid-old", false)}, nil)
		if check.OK || !strings.Contains(check.Detail, "uid-old") || !strings.Contains(check.Detail, "uid-new") {
			t.Fatalf("check=%+v", check)
		}
	})
	t.Run("a route whose server is gone is reported", func(t *testing.T) {
		check := run(t, nil, []map[string]any{testCentralRoute("team-a", "demo", "uid-old", false)}, nil)
		if check.OK || !strings.Contains(check.Detail, "team-a/demo no longer exists") {
			t.Fatalf("check=%+v", check)
		}
	})
	t.Run("a route that does not point at the central gateway is reported", func(t *testing.T) {
		route := testCentralRoute("team-a", "demo", "uid-1", false)
		route["spec"].(map[string]any)["routes"].([]any)[0].(map[string]any)["services"] = []any{map[string]any{"name": "demo", "port": 80}}
		check := run(t, []map[string]any{server("demo", "uid-1", served)}, []map[string]any{route}, nil)
		if check.OK || !strings.Contains(check.Detail, "Service mcp-central-gateway:8092") {
			t.Fatalf("check=%+v", check)
		}
	})
	t.Run("missing central egress rule under restricted gateway egress", func(t *testing.T) {
		check := run(t,
			[]map[string]any{server("demo", "uid-1", served), server("other", "uid-2", served)},
			[]map[string]any{testCentralRoute("team-a", "demo", "uid-1", false), testCentralRoute("team-a", "other", "uid-2", false)},
			[]map[string]any{isolating, egress("demo")})
		if check.OK || !strings.Contains(check.Detail, "team-a/other") || !strings.Contains(check.Detail, "mcp-central-egress-") || strings.Contains(check.Detail, "team-a/demo") {
			t.Fatalf("check=%+v", check)
		}
	})
	t.Run("no egress rule is needed while gateway egress is unrestricted", func(t *testing.T) {
		check := run(t, []map[string]any{server("demo", "uid-1", served)}, []map[string]any{testCentralRoute("team-a", "demo", "uid-1", false)}, []map[string]any{unrelated})
		if !check.OK {
			t.Fatalf("check=%+v", check)
		}
	})
	t.Run("passes before the CRD is installed", func(t *testing.T) {
		check := checkMCPServerCentralRoutes(traefikEgressDoctorKubectl("", errors.New("no matches for kind")))
		if !check.OK {
			t.Fatalf("check=%+v", check)
		}
	})
}
