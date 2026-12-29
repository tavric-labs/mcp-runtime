package doctor

import (
	"errors"
	"strings"
	"testing"

	"mcp-runtime/internal/cli/core"
)

func TestCheckRuntimeAPIIngressControllerEgress(t *testing.T) {
	const withRule = `{"spec":{"egress":[{"to":[{"namespaceSelector":{"matchLabels":{"kubernetes.io/metadata.name":"kube-system"}},"podSelector":{"matchLabels":{"app.kubernetes.io/name":"traefik"}}}],"ports":[{"port":8443}]}]}}`
	notFound := &core.MockCommand{OutputData: []byte(`Error from server (NotFound): networkpolicies.networking.k8s.io not found`), OutputErr: errors.New("exit status 1")}
	for name, tc := range map[string]struct {
		namespaceMissing bool
		static, live     *core.MockCommand
		wantOK           bool
		detailHas        string
	}{
		"platform not installed":      {namespaceMissing: true, wantOK: true, detailHas: "skipping"},
		"release policy present":      {static: &core.MockCommand{OutputData: []byte(withRule)}, live: notFound, wantOK: true, detailHas: "mcp-runtime-api-ingress-egress"},
		"only the setup-owned policy": {static: notFound, live: &core.MockCommand{OutputData: []byte(withRule)}, wantOK: true, detailHas: "mcp-runtime-api-ingress-controller-egress"},
		"install predates the policy": {static: notFound, live: notFound, wantOK: false, detailHas: "unreachable"},
		"policy without a pod peer":   {static: &core.MockCommand{OutputData: []byte(`{"spec":{"egress":[{"to":[{"ipBlock":{"cidr":"0.0.0.0/0"}}],"ports":[{"port":443}]}]}}`)}, live: notFound, wantOK: false, detailHas: "unreachable"},
		"policy could not be read":    {static: &core.MockCommand{OutputData: []byte("forbidden"), OutputErr: errors.New("exit status 1")}, live: notFound, wantOK: false, detailHas: "failed reading"},
	} {
		t.Run(name, func(t *testing.T) {
			mock := &core.MockExecutor{CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
				switch {
				case contains(spec.Args, "namespace"):
					if tc.namespaceMissing {
						return &core.MockCommand{OutputErr: errors.New("not found")}
					}
					return &core.MockCommand{OutputData: []byte(componentNamespace("platform-api"))}
				case contains(spec.Args, "mcp-runtime-api-ingress-egress"):
					return tc.static
				case contains(spec.Args, "mcp-runtime-api-ingress-controller-egress"):
					return tc.live
				}
				return &core.MockCommand{}
			}}
			check := checkRuntimeAPIIngressControllerEgress(core.NewTestKubectlClient(mock))
			if check.Name != "runtime API ingress controller egress" || check.OK != tc.wantOK || !strings.Contains(check.Detail, tc.detailHas) {
				t.Fatalf("check = %+v, want OK=%v with %q", check, tc.wantOK, tc.detailHas)
			}
			if !check.OK && check.Remedy == "" {
				t.Fatal("a failing check needs a remedy")
			}
		})
	}
}
