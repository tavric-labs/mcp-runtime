package platform

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8syaml "k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	"mcp-runtime/pkg/k8sclient"
)

// runtime-api reads live inventory through the server's public URL. Where that
// host resolves in-cluster to the ingress controller Service, policy is
// evaluated after DNAT against the Traefik pod and its TLS listener, which the
// 0.0.0.0/0:443 rule does not match (#1118).
func TestRuntimeAPIEgressManifestAdmitsStandardIngressControllerTLS(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "k8s", "22-split-api-networkpolicy.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var policy *networkingv1.NetworkPolicy
	decoder := k8syaml.NewYAMLOrJSONDecoder(strings.NewReader(string(raw)), 4096)
	for {
		var document networkingv1.NetworkPolicy
		if err := decoder.Decode(&document); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if document.Name == runtimeAPIIngressEgressPolicy {
			policy = &document
		}
	}
	if policy == nil {
		t.Fatalf("k8s/22-split-api-networkpolicy.yaml has no %s policy", runtimeAPIIngressEgressPolicy)
	}
	if policy.Namespace != "mcp-platform" || !reflect.DeepEqual(policy.Spec.PodSelector.MatchLabels, map[string]string{"app": "mcp-runtime-api"}) {
		t.Fatalf("policy must select only runtime-api: %+v", policy.Spec.PodSelector)
	}
	if !reflect.DeepEqual(policy.Spec.PolicyTypes, []networkingv1.PolicyType{networkingv1.PolicyTypeEgress}) || len(policy.Spec.Egress) != 1 {
		t.Fatalf("unexpected policy shape: %+v", policy.Spec)
	}
	rule := policy.Spec.Egress[0]
	if len(rule.Ports) != 1 || rule.Ports[0].Port.IntValue() != defaultIngressControllerTLSPort || *rule.Ports[0].Protocol != corev1.ProtocolTCP {
		t.Fatalf("rule must allow only the TLS listener: %+v", rule.Ports)
	}
	got := map[string]bool{}
	for _, peer := range rule.To {
		if peer.IPBlock != nil || peer.NamespaceSelector == nil || peer.PodSelector == nil || len(peer.PodSelector.MatchLabels) != 1 {
			t.Fatalf("every peer must name one namespace and one pod label: %+v", peer)
		}
		for key, value := range peer.PodSelector.MatchLabels {
			got[peer.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"]+"/"+key+"="+value] = true
		}
	}
	want := map[string]bool{
		"traefik/app=traefik": true, "traefik/app.kubernetes.io/name=traefik": true,
		"kube-system/app=traefik": true, "kube-system/app.kubernetes.io/name=traefik": true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("peers = %v, want the supported Traefik placements %v", got, want)
	}
}

func TestIngressControllerIdentityReadsTLSListenerPort(t *testing.T) {
	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "traefik", Namespace: "edge"},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app.kubernetes.io/instance": "edge"}},
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "traefik", Ports: []corev1.ContainerPort{
				{Name: "web", ContainerPort: 8000}, {Name: "websecure", ContainerPort: 9443},
			}}}}},
		},
	}
	if got := ingressControllerIdentityFromDeployment(deployment).TLSPort; got != 9443 {
		t.Fatalf("TLSPort = %d, want the websecure container port 9443", got)
	}
	deployment.Spec.Template.Spec.Containers[0].Ports = nil
	if got := ingressControllerIdentityFromDeployment(deployment).TLSPort; got != 0 {
		t.Fatalf("TLSPort = %d, want 0 when the Deployment names no websecure port", got)
	}
}

func TestSetupAdmitsRuntimeAPIToNonStandardIngressController(t *testing.T) {
	client := fake.NewSimpleClientset()
	previous := newKubernetesClients
	newKubernetesClients = func() (*k8sclient.Clients, error) {
		return &k8sclient.Clients{Clientset: client, Config: &rest.Config{Host: "https://127.0.0.1:45678"}}, nil
	}
	t.Cleanup(func() { newKubernetesClients = previous })
	read := func() (*networkingv1.NetworkPolicy, error) {
		return client.NetworkingV1().NetworkPolicies("mcp-platform").Get(context.Background(), runtimeAPIIngressControllerEgressPolicy, metav1.GetOptions{})
	}
	expectRule := func(namespace string, labels map[string]string, port int) {
		t.Helper()
		policy, err := read()
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(policy.Spec.PodSelector.MatchLabels, map[string]string{"app": "mcp-runtime-api"}) ||
			!reflect.DeepEqual(policy.Spec.PolicyTypes, []networkingv1.PolicyType{networkingv1.PolicyTypeEgress}) || len(policy.Spec.Egress) != 1 {
			t.Fatalf("unexpected policy shape: %+v", policy.Spec)
		}
		rule := policy.Spec.Egress[0]
		if len(rule.To) != 1 || len(rule.Ports) != 1 || rule.Ports[0].Port.IntValue() != port || *rule.Ports[0].Protocol != corev1.ProtocolTCP ||
			rule.To[0].IPBlock != nil ||
			rule.To[0].NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != namespace ||
			!reflect.DeepEqual(rule.To[0].PodSelector.MatchLabels, labels) {
			t.Fatalf("policy must admit exactly %s %v on %d: %+v", namespace, labels, port, rule)
		}
	}

	edge := map[string]string{"app.kubernetes.io/instance": "edge"}
	stubIngressIdentity(t, ingressControllerIdentity{Namespace: "edge", ServiceAccount: "edge-proxy", PodLabels: edge, TLSPort: 9443})
	for range 2 {
		if err := ensureRuntimeAPIIngressControllerEgressClientGo(); err != nil {
			t.Fatal(err)
		}
	}
	expectRule("edge", edge, 9443)

	// A standard placement on a non-default TLS port is not covered by the
	// static policy either.
	k3s := map[string]string{"app.kubernetes.io/name": "traefik", "app.kubernetes.io/instance": "traefik-kube-system"}
	stubIngressIdentity(t, ingressControllerIdentity{Namespace: "kube-system", ServiceAccount: "traefik", PodLabels: k3s, TLSPort: 10443})
	if err := ensureRuntimeAPIIngressControllerEgressClientGo(); err != nil {
		t.Fatal(err)
	}
	expectRule("kube-system", k3s, 10443)

	// Once the static policy covers the live identity, the extra allowance goes.
	for name, identity := range map[string]ingressControllerIdentity{
		"k3s Traefik on the default port": {Namespace: "kube-system", ServiceAccount: "traefik", PodLabels: k3s, TLSPort: 8443},
		"bundled Traefik, port not read":  bundledTraefikIdentity,
	} {
		stubIngressIdentity(t, ingressControllerIdentity{Namespace: "edge", PodLabels: edge, TLSPort: 9443})
		if err := ensureRuntimeAPIIngressControllerEgressClientGo(); err != nil {
			t.Fatal(err)
		}
		stubIngressIdentity(t, identity)
		if err := ensureRuntimeAPIIngressControllerEgressClientGo(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := read(); !apierrors.IsNotFound(err) {
			t.Fatalf("%s: stale extra policy left behind (err=%v)", name, err)
		}
	}

	// A failed discovery says nothing about where Traefik runs: keep what works.
	stubIngressIdentity(t, ingressControllerIdentity{Namespace: "edge", PodLabels: edge, TLSPort: 9443})
	if err := ensureRuntimeAPIIngressControllerEgressClientGo(); err != nil {
		t.Fatal(err)
	}
	stubIngressIdentity(t, ingressControllerIdentity{Namespace: "edge"})
	if err := ensureRuntimeAPIIngressControllerEgressClientGo(); err != nil {
		t.Fatal(err)
	}
	expectRule("edge", edge, 9443)
}
