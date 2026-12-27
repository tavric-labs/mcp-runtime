package doctor

import (
	"errors"
	"testing"

	"mcp-runtime/pkg/topology"
)

func TestCheckClusterImageArchitectureVerdicts(t *testing.T) {
	cases := []struct {
		name      string
		platform  string
		reply     kubectlReply
		wantOK    bool
		detailHas string
		remedyHas string
	}{
		{"unset is not enforced", "", kubectlReply{match: "get nodes"}, true, "MCP_IMAGE_PLATFORM is unset", ""},
		{"platform without architecture", "linux/", kubectlReply{match: "get nodes"}, false, `"linux/" has no architecture`, "linux/amd64 or linux/arm64"},
		{"node listing fails", "linux/amd64", kubectlReply{match: "get nodes", err: errors.New("forbidden")}, false, "failed reading node architectures: forbidden", "check kubectl access"},
		{"architecture mismatch", "linux/amd64", kubectlReply{match: "get nodes", out: "arm64\n"}, false, "image architecture amd64 does not match node architecture arm64", "multi-architecture images"},
		{"one mismatched node in a mixed cluster", "linux/amd64", kubectlReply{match: "get nodes", out: "amd64\narm64\n"}, false, "does not match node architecture arm64", "multi-architecture images"},
		{"match with duplicate and blank lines", "linux/arm64", kubectlReply{match: "get nodes", out: "\n arm64 \n\narm64\n"}, true, "MCP_IMAGE_PLATFORM=linux/arm64 matches node architecture(s) arm64", ""},
		{"bare architecture value", "amd64", kubectlReply{match: "get nodes", out: "amd64\n"}, true, "matches node architecture(s) amd64", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MCP_IMAGE_PLATFORM", tc.platform)
			assertVerdict(t, checkClusterImageArchitecture(scriptedKubectl(tc.reply)), "cluster image architecture", tc.wantOK, tc.detailHas, tc.remedyHas)
		})
	}
}

func TestCheckStorageClassReadinessLocalClassNeedsSingleNode(t *testing.T) {
	cases := []struct {
		name      string
		nodes     string
		wantOK    bool
		detailHas string
	}{
		{"two nodes", "n1\nn2\n", false, `local StorageClass "local-path" is configured on a multi-node cluster`},
		{"one node listed twice with blank lines", "n1\n\nn1\n", true, `StorageClass "local-path" is available`},
		{"single node", "n1\n", true, `StorageClass "local-path" is available`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MCP_STORAGE_CLASS", "local-path")
			got := checkStorageClassReadiness(scriptedKubectl(
				kubectlReply{match: "get storageclass local-path", out: "local-path"},
				kubectlReply{match: "get nodes", out: tc.nodes},
			))
			remedy := ""
			if !tc.wantOK {
				remedy = "replicated/dynamic StorageClass"
			}
			assertVerdict(t, got, "storage class readiness", tc.wantOK, tc.detailHas, remedy)
		})
	}
}

func TestCheckDNSNetworkPolicyPortabilityVerdicts(t *testing.T) {
	const policyCompact = `{"spec":{"egress":[{"to":[{"podSelector":{"matchLabels":{"k8s-app":"coredns"}}}]}]}}`
	const policySpaced = `{"spec": {"egress": [{"to": [{"podSelector": {"matchLabels": {"k8s-app": "kube-dns"}}}]}]}}`
	nsOK := kubectlReply{match: "get namespace", out: "mcp-platform"}
	cases := []struct {
		name      string
		replies   []kubectlReply
		wantOK    bool
		detailHas string
		remedyHas string
	}{
		{"platform namespace absent skips the check", []kubectlReply{{match: "get namespace", err: errors.New("NotFound")}}, true, "skipping runtime API DNS policy check", ""},
		{"no DNS pod label matches", []kubectlReply{nsOK, {match: "get pods -n kube-system", out: ""}}, false, "no supported CoreDNS/kube-dns pod label was found", "MCP_DNS_LABEL_KEY"},
		{"policy cannot be read", []kubectlReply{nsOK, {match: "-l k8s-app=kube-dns", out: "kube-dns-1"}, {match: "get networkpolicy", err: errors.New("NotFound")}}, false, "failed reading runtime API NetworkPolicy", "apply the runtime API NetworkPolicy"},
		{"policy lacks the detected selector", []kubectlReply{nsOK, {match: "-l k8s-app=kube-dns", out: "kube-dns-1"}, {match: "get networkpolicy", out: policyCompact}}, false, "does not allow detected DNS selector k8s-app=kube-dns", "re-render the NetworkPolicies"},
		{"selector falls back to coredns label", []kubectlReply{nsOK, {match: "-l k8s-app=kube-dns", out: ""}, {match: "-l k8s-app=coredns", out: "coredns-1"}, {match: "get networkpolicy", out: policyCompact}}, true, "includes detected DNS selector k8s-app=coredns", ""},
		{"pretty-printed policy JSON is accepted", []kubectlReply{nsOK, {match: "-l k8s-app=kube-dns", out: "kube-dns-1"}, {match: "get networkpolicy", out: policySpaced}}, true, "includes detected DNS selector k8s-app=kube-dns", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertVerdict(t, checkDNSNetworkPolicyPortability(scriptedKubectl(tc.replies...)), "DNS NetworkPolicy portability", tc.wantOK, tc.detailHas, tc.remedyHas)
		})
	}
}

func TestCheckPlatformSecretConsumerFreshnessVerdicts(t *testing.T) {
	if _, _, ok := topology.CredentialPlacement("API_KEYS"); !ok {
		t.Fatal("API_KEYS must have a credential owner for this check to run")
	}
	// The newest managedFields entry (2026-01-03) is not the first one listed.
	const secret = `{"metadata":{"managedFields":[{"time":"2026-01-01T00:00:00Z"},{"time":"2026-01-03T00:00:00Z"},{"time":"2026-01-02T00:00:00Z"},{}]}}`
	secretReply := kubectlReply{match: "get secret", out: secret}
	cases := []struct {
		name      string
		replies   []kubectlReply
		wantOK    bool
		detailHas string
		remedyHas string
	}{
		{"secret not installed", []kubectlReply{{match: "get secret", err: errors.New("NotFound")}}, true, "is not installed; skipping freshness check", ""},
		{"malformed secret JSON", []kubectlReply{{match: "get secret", out: "{"}}, false, "failed parsing", "redeploy platform"},
		{"no timestamps", []kubectlReply{{match: "get secret", out: `{"metadata":{"managedFields":[{}]}}`}}, true, "Secret update timestamp is unavailable", ""},
		{"pod listing fails", []kubectlReply{secretReply, {match: "get pods", err: errors.New("forbidden")}}, false, "failed reading runtime-api pod start times: forbidden", "restart them after Secret changes"},
		{"pod started before the newest update", []kubectlReply{secretReply, {match: "get pods", out: "api-1|2026-01-02T12:00:00Z\n"}}, false, "runtime-api pod api-1 started before the latest Secret update", "roll out deployment/mcp-runtime-api"},
		{"one stale pod among fresh ones", []kubectlReply{secretReply, {match: "get pods", out: "api-new|2026-01-04T00:00:00Z\napi-old|2025-12-31T00:00:00Z\n"}}, false, "pod api-old started before", "roll out deployment/mcp-runtime-api"},
		{"pod started after the update", []kubectlReply{secretReply, {match: "get pods", out: "api-1|2026-01-03T00:00:01Z\n"}}, true, "not older than the latest Secret update", ""},
		{"pending pod without start time and garbage time are ignored", []kubectlReply{secretReply, {match: "get pods", out: "api-pending|\napi-bad|yesterday\nnopipe\n"}}, true, "not older than the latest Secret update", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertVerdict(t, checkPlatformSecretConsumerFreshness(scriptedKubectl(tc.replies...)), "platform secret consumer freshness", tc.wantOK, tc.detailHas, tc.remedyHas)
		})
	}
}
