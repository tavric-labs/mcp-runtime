package resourcehistory

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

const rhEgressNS = "mcp-platform"

func rhEgressNode(name, uid, ip string) *corev1.Node {
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID(uid)}, Status: corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: ip}}}}
}

func rhEgressTrust(t *testing.T, targets ...Target) *corev1.ConfigMap {
	t.Helper()
	cert := string(rhTrustCertPEM(t, "kubelet"))
	for i := range targets {
		targets[i].ServerName, targets[i].CertificatePEM = "kubelet.local", cert
	}
	encoded, err := EncodeTargets(targets)
	if err != nil {
		t.Fatal(err)
	}
	return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: TrustConfigMap, Namespace: rhEgressNS}, Data: map[string]string{"targets.json": encoded}}
}

func TestResourceNodeEgressRules(t *testing.T) {
	tests := []struct {
		name  string
		nodes []*corev1.Node
		trust []Target
		want  []string
	}{
		{name: "ipv4 is a /32", nodes: []*corev1.Node{rhEgressNode("a", "ua", "10.0.0.1")}, trust: []Target{{Name: "a", UID: "ua", Address: "10.0.0.1"}}, want: []string{"10.0.0.1/32"}},
		{name: "ipv6 is a /128", nodes: []*corev1.Node{rhEgressNode("a", "ua", "fd00::1")}, trust: []Target{{Name: "a", UID: "ua", Address: "fd00::1"}}, want: []string{"fd00::1/128"}},
		{
			name:  "sorted regardless of node order",
			nodes: []*corev1.Node{rhEgressNode("b", "ub", "10.0.0.9"), rhEgressNode("a", "ua", "10.0.0.10"), rhEgressNode("c", "uc", "10.0.0.2")},
			trust: []Target{{Name: "a", UID: "ua", Address: "10.0.0.10"}, {Name: "b", UID: "ub", Address: "10.0.0.9"}, {Name: "c", UID: "uc", Address: "10.0.0.2"}},
			want:  []string{"10.0.0.10/32", "10.0.0.2/32", "10.0.0.9/32"},
		},
		{
			name:  "duplicate destinations collapse",
			nodes: []*corev1.Node{rhEgressNode("a", "ua", "10.0.0.1"), rhEgressNode("b", "ub", "10.0.0.1")},
			trust: []Target{{Name: "a", UID: "ua", Address: "10.0.0.1"}, {Name: "b", UID: "ub", Address: "10.0.0.1"}},
			want:  []string{"10.0.0.1/32"},
		},
		{name: "drifted uid yields no rule", nodes: []*corev1.Node{rhEgressNode("a", "replaced", "10.0.0.1")}, trust: []Target{{Name: "a", UID: "ua", Address: "10.0.0.1"}}},
		{name: "drifted address yields no rule", nodes: []*corev1.Node{rhEgressNode("a", "ua", "10.0.0.5")}, trust: []Target{{Name: "a", UID: "ua", Address: "10.0.0.1"}}},
		{name: "node absent from trust yields no rule", nodes: []*corev1.Node{rhEgressNode("a", "ua", "10.0.0.1"), rhEgressNode("rogue", "ur", "10.0.0.66")}, trust: []Target{{Name: "a", UID: "ua", Address: "10.0.0.1"}}, want: []string{"10.0.0.1/32"}},
		{name: "trusted node no longer in cluster yields no rule", trust: []Target{{Name: "gone", UID: "ug", Address: "10.0.0.1"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			objs := []runtime.Object{rhEgressTrust(t, tc.trust...)}
			for _, n := range tc.nodes {
				objs = append(objs, n)
			}
			client := fake.NewSimpleClientset(objs...)
			rules, err := NodeEgress(context.Background(), client, rhEgressNS)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, rule := range rules {
				if len(rule.To) != 1 || rule.To[0].IPBlock == nil || len(rule.To[0].IPBlock.Except) != 0 {
					t.Fatalf("rule must have exactly one plain IPBlock peer: %+v", rule.To)
				}
				if len(rule.Ports) != 1 || *rule.Ports[0].Protocol != corev1.ProtocolTCP || rule.Ports[0].Port.IntValue() != 10250 {
					t.Fatalf("rule must allow only TCP/10250: %+v", rule.Ports)
				}
				got = append(got, rule.To[0].IPBlock.CIDR)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("cidrs=%v want %v", got, tc.want)
			}
			for _, action := range client.Actions() {
				if verb := action.GetVerb(); verb != "get" && verb != "list" {
					t.Fatalf("discovery must be read-only, saw %s %s", verb, action.GetResource().Resource)
				}
			}
		})
	}
}

func TestResourceNodeEgressFailures(t *testing.T) {
	boom := errors.New("boom")
	failOn := func(verb, resource string) func(*fake.Clientset) {
		return func(c *fake.Clientset) {
			c.PrependReactor(verb, resource, func(ktesting.Action) (bool, runtime.Object, error) { return true, nil, boom })
		}
	}
	manyNodes := func(t *testing.T) []runtime.Object {
		objs := []runtime.Object{rhEgressTrust(t, Target{Name: "a", UID: "ua", Address: "10.0.0.1"})}
		for i := 0; i < 65; i++ {
			objs = append(objs, rhEgressNode("n"+string(rune('a'+i%26))+string(rune('a'+i/26)), "u", "10.0.1.1"))
		}
		return objs
	}
	tests := []struct {
		name    string
		objs    func(*testing.T) []runtime.Object
		prepare func(*fake.Clientset)
		wantErr string // empty means success with no rules
	}{
		{name: "trust missing permits nothing", objs: func(*testing.T) []runtime.Object { return []runtime.Object{rhEgressNode("a", "ua", "10.0.0.1")} }},
		{name: "trust read error", prepare: failOn("get", "configmaps"), wantErr: "read resource history trust: boom"},
		{name: "invalid trust stops reconciliation", objs: func(*testing.T) []runtime.Object {
			return []runtime.Object{&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: TrustConfigMap, Namespace: rhEgressNS}, Data: map[string]string{"targets.json": "{"}}}
		}, wantErr: "invalid resource trust configuration"},
		{name: "node list error", objs: func(t *testing.T) []runtime.Object {
			return []runtime.Object{rhEgressTrust(t, Target{Name: "a", UID: "ua", Address: "10.0.0.1"})}
		}, prepare: failOn("list", "nodes"), wantErr: "list resource history egress nodes: boom"},
		{name: "more than 64 nodes", objs: manyNodes, wantErr: "resource history supports at most 64 nodes"},
		{name: "continue token", objs: func(t *testing.T) []runtime.Object {
			return []runtime.Object{rhEgressTrust(t, Target{Name: "a", UID: "ua", Address: "10.0.0.1"})}
		}, prepare: func(c *fake.Clientset) {
			c.PrependReactor("list", "nodes", func(ktesting.Action) (bool, runtime.Object, error) {
				return true, &corev1.NodeList{ListMeta: metav1.ListMeta{Continue: "more"}}, nil
			})
		}, wantErr: "resource history supports at most 64 nodes"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client := fake.NewSimpleClientset(rhObjs(t, tc.objs)...)
			if tc.prepare != nil {
				tc.prepare(client)
			}
			rules, err := NodeEgress(context.Background(), client, rhEgressNS)
			if tc.wantErr == "" {
				if err != nil || len(rules) != 0 {
					t.Fatalf("rules=%v err=%v", rules, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || rules != nil {
				t.Fatalf("rules=%v err=%v want %q", rules, err, tc.wantErr)
			}
		})
	}
}

func rhObjs(t *testing.T, f func(*testing.T) []runtime.Object) []runtime.Object {
	if f == nil {
		return nil
	}
	return f(t)
}
