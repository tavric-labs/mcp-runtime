package doctor

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"mcp-runtime/internal/cli/core"
)

// kubectlReply scripts one kubectl answer. The first reply whose match is a
// substring of the space-joined arguments wins; an unscripted call fails loudly.
type kubectlReply struct {
	match string
	out   string
	err   error
}

func scriptedKubectl(replies ...kubectlReply) core.KubectlRunner {
	return core.NewTestKubectlClient(&core.MockExecutor{CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
		joined := strings.Join(spec.Args, " ")
		for _, r := range replies {
			if strings.Contains(joined, r.match) {
				return &core.MockCommand{OutputData: []byte(r.out), OutputErr: r.err}
			}
		}
		return &core.MockCommand{OutputErr: fmt.Errorf("unscripted kubectl call: %s", joined)}
	}})
}

func nodeJSON(name, runtime string, conditions ...[2]string) string {
	conds := make([]string, 0, len(conditions))
	for _, c := range conditions {
		conds = append(conds, fmt.Sprintf(`{"type":%q,"status":%q,"reason":"KubeletNotReady"}`, c[0], c[1]))
	}
	return fmt.Sprintf(`{"metadata":{"name":%q},"status":{"nodeInfo":{"containerRuntimeVersion":%q,"architecture":"amd64"},"conditions":[%s]}}`,
		name, runtime, strings.Join(conds, ","))
}

func nodeList(nodes ...string) string {
	return `{"items":[` + strings.Join(nodes, ",") + `]}`
}

func assertVerdict(t *testing.T, got DoctorCheck, wantName string, wantOK bool, detailHas, remedyHas string) {
	t.Helper()
	if got.Name != wantName {
		t.Errorf("Name = %q, want %q", got.Name, wantName)
	}
	if got.OK != wantOK {
		t.Errorf("OK = %v, want %v (detail %q)", got.OK, wantOK, got.Detail)
	}
	if !strings.Contains(got.Detail, detailHas) {
		t.Errorf("Detail = %q, want it to contain %q", got.Detail, detailHas)
	}
	if !strings.Contains(got.Remedy, remedyHas) {
		t.Errorf("Remedy = %q, want it to contain %q", got.Remedy, remedyHas)
	}
	if got.OK && got.Remedy != "" {
		t.Errorf("a passing check must not carry a Remedy, got %q", got.Remedy)
	}
}

func TestCheckNodeRuntimeHealthVerdicts(t *testing.T) {
	ready := [2]string{"Ready", "True"}
	const containerd = "containerd://2.0.0"
	many := make([]string, 0, 8)
	for i := 0; i < 8; i++ {
		many = append(many, nodeJSON(fmt.Sprintf("n%d", i), containerd, ready, [2]string{"DiskPressure", "True"}))
	}
	cases := []struct {
		name      string
		reply     kubectlReply
		wantOK    bool
		detailHas string
		remedyHas string
	}{
		{"kubectl error", kubectlReply{match: "get nodes", err: errors.New("connection refused")}, false, "failed listing nodes: connection refused", "kubeconfig access"},
		{"malformed JSON", kubectlReply{match: "get nodes", out: "not json"}, false, "failed parsing node status", "kubectl get nodes -o json"},
		{"zero nodes", kubectlReply{match: "get nodes", out: nodeList()}, false, "returned no nodes", "node registration"},
		{"node not ready", kubectlReply{match: "get nodes", out: nodeList(nodeJSON("cp", containerd, [2]string{"Ready", "False"}))}, false, "cp Ready=False (KubeletNotReady)", "kubectl describe node"},
		{"disk pressure", kubectlReply{match: "get nodes", out: nodeList(nodeJSON("cp", containerd, ready, [2]string{"DiskPressure", "True"}))}, false, "cp DiskPressure", "kubelet/container-runtime logs"},
		{"memory pressure", kubectlReply{match: "get nodes", out: nodeList(nodeJSON("cp", containerd, ready, [2]string{"MemoryPressure", "True"}))}, false, "cp MemoryPressure", "kubectl describe node"},
		{"pressure condition false is healthy", kubectlReply{match: "get nodes", out: nodeList(nodeJSON("cp", containerd, ready, [2]string{"DiskPressure", "False"}))}, true, "1 node(s) Ready; container runtimes: cp=containerd://2.0.0", ""},
		{"missing runtime version", kubectlReply{match: "get nodes", out: nodeList(nodeJSON("cp", "", ready))}, false, "cp has no container runtime version", "kubectl describe node"},
		{"no conditions", kubectlReply{match: "get nodes", out: nodeList(nodeJSON("cp", containerd))}, false, "cp has no node conditions", "kubectl describe node"},
		{"problems are limited to six plus a count", kubectlReply{match: "get nodes", out: nodeList(many...)}, false, "n5 DiskPressure; 2 more", "kubectl describe node"},
		{"all nodes ready", kubectlReply{match: "get nodes", out: nodeList(nodeJSON("a", containerd, ready), nodeJSON("b", "cri-o://1.30", ready))}, true, "2 node(s) Ready; container runtimes: a=containerd://2.0.0, b=cri-o://1.30", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkNodeRuntimeHealth(scriptedKubectl(tc.reply))
			assertVerdict(t, got, "node kubelet/runtime health", tc.wantOK, tc.detailHas, tc.remedyHas)
		})
	}
}

func TestCheckRuntimeClassCompatibilityVerdicts(t *testing.T) {
	classes := `{"items":[{"metadata":{"name":"gvisor"}}]}`
	server := func(ns, name, class string) string {
		return fmt.Sprintf(`{"metadata":{"namespace":%q,"name":%q},"spec":{"runtimeClassName":%q}}`, ns, name, class)
	}
	cases := []struct {
		name      string
		replies   []kubectlReply
		wantOK    bool
		detailHas string
		remedyHas string
	}{
		{"malformed RuntimeClass JSON", []kubectlReply{{match: "get runtimeclass", out: "{"}}, false, "failed parsing RuntimeClass objects", "get runtimeclass"},
		{"CRD not installed passes", []kubectlReply{{match: "get runtimeclass", out: classes}, {match: "get mcpservers", err: errors.New("no matches for kind")}}, true, "MCPServer CRD is not installed yet", ""},
		{"malformed MCPServer JSON", []kubectlReply{{match: "get runtimeclass", out: classes}, {match: "get mcpservers", out: "{"}}, false, "failed parsing MCPServers", "MCPServer JSON"},
		{"missing class is reported", []kubectlReply{{match: "get runtimeclass", out: classes}, {match: "get mcpservers", out: `{"items":[` + server("team-a", "api", "kata") + `]}`}}, false, "team-a/api requires kata", "install the requested RuntimeClass"},
		{"RuntimeClass listing failure is optional", []kubectlReply{{match: "get runtimeclass", err: errors.New("forbidden")}, {match: "get mcpservers", out: `{"items":[` + server("team-a", "api", "") + `]}`}}, true, "0 RuntimeClass object(s)", ""},
		{"RuntimeClass listing failure still fails a server that needs one", []kubectlReply{{match: "get runtimeclass", err: errors.New("forbidden")}, {match: "get mcpservers", out: `{"items":[` + server("team-a", "api", "gvisor") + `]}`}}, false, "team-a/api requires gvisor", "install the requested RuntimeClass"},
		{"resolved class passes", []kubectlReply{{match: "get runtimeclass", out: classes}, {match: "get mcpservers", out: `{"items":[` + server("team-a", "api", "gvisor") + `]}`}}, true, "1 RuntimeClass object(s); all configured MCPServer runtime classes resolve", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkRuntimeClassCompatibility(scriptedKubectl(tc.replies...))
			assertVerdict(t, got, "runtime class compatibility", tc.wantOK, tc.detailHas, tc.remedyHas)
		})
	}
}

func TestCheckStorageReadinessVerdicts(t *testing.T) {
	defaultClass := `{"items":[{"metadata":{"name":"standard","annotations":{"storageclass.kubernetes.io/is-default-class":"true"}}},{"metadata":{"name":"fast"}}]}`
	betaDefault := `{"items":[{"metadata":{"name":"old","annotations":{"storageclass.beta.kubernetes.io/is-default-class":"true"}}}]}`
	pvcs := func(phases ...string) string {
		items := make([]string, 0, len(phases))
		for i, p := range phases {
			items = append(items, fmt.Sprintf(`{"metadata":{"namespace":"ns","name":"pvc%d"},"status":{"phase":%q}}`, i, p))
		}
		return `{"items":[` + strings.Join(items, ",") + `]}`
	}
	cases := []struct {
		name      string
		replies   []kubectlReply
		wantOK    bool
		detailHas string
		remedyHas string
	}{
		{"StorageClass listing fails", []kubectlReply{{match: "get storageclass", err: errors.New("forbidden")}}, false, "failed listing StorageClasses: forbidden", "install a default StorageClass"},
		{"malformed StorageClass JSON", []kubectlReply{{match: "get storageclass", out: "x"}}, false, "failed parsing StorageClasses", "get storageclass -o json"},
		{"PVC listing fails", []kubectlReply{{match: "get storageclass", out: defaultClass}, {match: "get pvc", err: errors.New("forbidden")}}, false, "failed checking PVCs: forbidden", "PVC list permissions"},
		{"malformed PVC JSON", []kubectlReply{{match: "get storageclass", out: defaultClass}, {match: "get pvc", out: "x"}}, false, "failed parsing PVC status", "provisioner events"},
		{"no StorageClass installed", []kubectlReply{{match: "get storageclass", out: `{"items":[]}`}, {match: "get pvc", out: pvcs()}}, false, "no StorageClass is installed", "install a StorageClass"},
		{"pending PVC fails", []kubectlReply{{match: "get storageclass", out: defaultClass}, {match: "get pvc", out: pvcs("Bound", "Pending", "Pending")}}, false, "2 PVC(s) are Pending", "node affinity"},
		{"healthy with default", []kubectlReply{{match: "get storageclass", out: defaultClass}, {match: "get pvc", out: pvcs("Bound")}}, true, "2 StorageClass(es), 1 default, no Pending PVCs", ""},
		{"beta default annotation counts", []kubectlReply{{match: "get storageclass", out: betaDefault}, {match: "get pvc", out: pvcs()}}, true, "1 StorageClass(es), 1 default", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkStorageReadiness(scriptedKubectl(tc.replies...))
			assertVerdict(t, got, "storage readiness", tc.wantOK, tc.detailHas, tc.remedyHas)
		})
	}
}

func TestCheckNodeArchitectureCompatibilityVerdicts(t *testing.T) {
	node := func(arch string) string {
		return fmt.Sprintf(`{"metadata":{"name":"n"},"status":{"nodeInfo":{"architecture":%q}}}`, arch)
	}
	cases := []struct {
		name      string
		reply     kubectlReply
		wantOK    bool
		detailHas string
		remedyHas string
	}{
		{"kubectl error", kubectlReply{match: "get nodes", err: errors.New("refused")}, false, "failed listing node architectures: refused", "Kubernetes API access"},
		{"malformed JSON", kubectlReply{match: "get nodes", out: "x"}, false, "failed parsing node architectures", "kubectl get nodes -o json"},
		{"no nodes", kubectlReply{match: "get nodes", out: nodeList()}, false, "architecture missing on 0 node(s)", "status.nodeInfo.architecture"},
		{"one node missing architecture", kubectlReply{match: "get nodes", out: nodeList(node("amd64"), node(""))}, false, "architecture missing on 1 node(s)", "build images for the cluster architecture"},
		{"uniform cluster", kubectlReply{match: "get nodes", out: nodeList(node("arm64"), node("arm64"))}, true, "arm64=2", ""},
		{"mixed cluster is sorted and flagged", kubectlReply{match: "get nodes", out: nodeList(node("arm64"), node("amd64"), node("arm64"))}, true, "amd64=1, arm64=2; mixed-architecture cluster", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkNodeArchitectureCompatibility(scriptedKubectl(tc.reply))
			assertVerdict(t, got, "node architecture compatibility", tc.wantOK, tc.detailHas, tc.remedyHas)
		})
	}
}
