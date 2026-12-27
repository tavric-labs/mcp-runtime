package kubeworkload

import (
	"reflect"
	"testing"

	networkingv1 "k8s.io/api/networking/v1"
)

func peerNames(peers []networkingv1.NetworkPolicyPeer) []string {
	var names []string
	for _, peer := range peers {
		names = append(names, peer.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"]+"/"+peer.PodSelector.MatchLabels["app"])
	}
	return names
}

func TestServerIngressPolicyForProxiesAdmitsEachProxy(t *testing.T) {
	traefik := ProxyPeer{Namespace: "traefik", PodLabels: map[string]string{"app": "traefik"}}
	central := ProxyPeer{Namespace: "mcp-platform", PodLabels: map[string]string{"app": "mcp-central-gateway"}}

	spec := ServerIngressPolicyForProxies("team", "server", "uid", true, true, []ProxyPeer{central})
	if got := peerNames(spec.Ingress[0].From); !reflect.DeepEqual(got, []string{"mcp-platform/mcp-central-gateway"}) {
		t.Fatalf("mTLS gateway listener peers = %v, want only the central gateway", got)
	}

	spec = ServerIngressPolicyForProxies("team", "server", "uid", true, true, []ProxyPeer{traefik, central})
	if got := peerNames(spec.Ingress[0].From); !reflect.DeepEqual(got, []string{"traefik/traefik", "mcp-platform/mcp-central-gateway"}) {
		t.Fatalf("peers during a switch = %v, want both proxies", got)
	}

	// A peer without a namespace or labels would select too much; skip it.
	spec = ServerIngressPolicyForProxies("team", "server", "uid", true, true, []ProxyPeer{{Namespace: "traefik"}, {PodLabels: map[string]string{"app": "x"}}})
	if len(spec.Ingress) != 1 {
		t.Fatalf("incomplete proxy peers must not open the gateway listener: %+v", spec.Ingress)
	}
}

func TestServerIngressPolicyKeepsSingleIngressControllerForm(t *testing.T) {
	labels := map[string]string{"app": "traefik"}
	for _, mode := range []struct{ gateway, mtls bool }{{true, true}, {true, false}, {false, false}} {
		got := ServerIngressPolicy("team", "server", "uid", mode.gateway, mode.mtls, "traefik", labels)
		want := ServerIngressPolicyForProxies("team", "server", "uid", mode.gateway, mode.mtls, []ProxyPeer{{Namespace: "traefik", PodLabels: labels}})
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("gateway=%v mtls=%v: single-controller form differs from the proxy list form", mode.gateway, mode.mtls)
		}
		if peerNames(got.Ingress[0].From)[0] != "traefik/traefik" {
			t.Fatalf("gateway=%v mtls=%v: first peer = %v, want the ingress controller", mode.gateway, mode.mtls, peerNames(got.Ingress[0].From))
		}
	}
	if spec := ServerIngressPolicy("team", "server", "", true, true, "traefik", labels); spec.Ingress != nil {
		t.Fatalf("a server without a UID must admit nobody: %+v", spec.Ingress)
	}
}
