package doctor

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"mcp-runtime/internal/cli/core"
)

// routeKubectl answers `get ingress` / `get ingressroute.traefik.io` from the
// given functions and counts the calls.
type routeKubectl struct {
	ingress, route           func(call int) error
	ingressCalls, routeCalls int
}

func (r *routeKubectl) client() core.KubectlRunner {
	reply := func(err error) *core.MockCommand {
		if err != nil {
			return &core.MockCommand{OutputErr: err}
		}
		return &core.MockCommand{OutputData: []byte("doctor-smoke")}
	}
	return core.NewTestKubectlClient(&core.MockExecutor{CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
		switch {
		case contains(spec.Args, "get") && contains(spec.Args, "ingress"):
			r.ingressCalls++
			return reply(r.ingress(r.ingressCalls))
		case contains(spec.Args, "get") && contains(spec.Args, "ingressroute.traefik.io"):
			r.routeCalls++
			return reply(r.route(r.routeCalls))
		}
		return &core.MockCommand{OutputErr: fmt.Errorf("unexpected command: %v", spec.Args)}
	}})
}

func never(int) error  { return errors.New("not found") }
func always(int) error { return nil }

func TestWaitForDoctorSmokeRoute(t *testing.T) {
	const tick = time.Millisecond
	t.Run("ingress wins when both exist", func(t *testing.T) {
		k := &routeKubectl{ingress: always, route: always}
		kind, ingressErr, routeErr := waitForDoctorSmokeRoute(k.client(), "s", "ns", time.Minute, time.Minute, tick)
		if kind != "ingress" || ingressErr != nil || routeErr != nil {
			t.Fatalf("got kind=%q ingressErr=%v routeErr=%v", kind, ingressErr, routeErr)
		}
		if k.routeCalls != 0 {
			t.Fatalf("IngressRoute was read %d times although the Ingress exists", k.routeCalls)
		}
	})
	t.Run("IngressRoute is accepted without waiting out the ingress timeout", func(t *testing.T) {
		k := &routeKubectl{ingress: never, route: always}
		kind, _, routeErr := waitForDoctorSmokeRoute(k.client(), "s", "ns", time.Hour, time.Hour, time.Hour)
		if kind != "IngressRoute" || routeErr != nil {
			t.Fatalf("got kind=%q routeErr=%v", kind, routeErr)
		}
		if k.ingressCalls != 1 || k.routeCalls != 1 {
			t.Fatalf("calls ingress=%d route=%d, want one read of each", k.ingressCalls, k.routeCalls)
		}
	})
	t.Run("ingress that appears later is still reported as ingress", func(t *testing.T) {
		k := &routeKubectl{ingress: func(call int) error {
			if call < 3 {
				return errors.New("not found")
			}
			return nil
		}, route: never}
		kind, _, _ := waitForDoctorSmokeRoute(k.client(), "s", "ns", time.Minute, time.Minute, tick)
		if kind != "ingress" {
			t.Fatalf("kind = %q, want ingress", kind)
		}
	})
	t.Run("IngressRoute keeps its own window after the ingress timeout", func(t *testing.T) {
		start := time.Now()
		var ingressDone time.Time
		k := &routeKubectl{ingress: never}
		// The route appears only once the ingress window has closed.
		k.route = func(int) error {
			if time.Since(start) < 40*time.Millisecond {
				return errors.New("not found")
			}
			ingressDone = time.Now()
			return nil
		}
		kind, _, routeErr := waitForDoctorSmokeRoute(k.client(), "s", "ns", 20*time.Millisecond, time.Minute, tick)
		if kind != "IngressRoute" || routeErr != nil {
			t.Fatalf("got kind=%q routeErr=%v", kind, routeErr)
		}
		if ingressDone.IsZero() {
			t.Fatal("route was never read after the ingress window")
		}
	})
	t.Run("neither route reports both errors", func(t *testing.T) {
		k := &routeKubectl{
			ingress: func(int) error { return errors.New("ingress missing") },
			route:   func(int) error { return errors.New("route missing") },
		}
		kind, ingressErr, routeErr := waitForDoctorSmokeRoute(k.client(), "s", "ns", 5*time.Millisecond, 5*time.Millisecond, tick)
		if kind != "" || ingressErr == nil || routeErr == nil {
			t.Fatalf("got kind=%q ingressErr=%v routeErr=%v, want both errors", kind, ingressErr, routeErr)
		}
		if !strings.Contains(ingressErr.Error(), "ingress missing") || !strings.Contains(routeErr.Error(), "route missing") {
			t.Fatalf("errors lost their source: ingress=%v route=%v", ingressErr, routeErr)
		}
	})
}

// On an adapter-certificate cluster the operator publishes an IngressRoute and
// no Ingress. The smoke check used to poll for the Ingress for its whole
// 150-second timeout before looking at the IngressRoute, and then passed.
func TestReconcileSmokeAcceptsIngressRouteWithoutWaitingForIngress(t *testing.T) {
	ingressReads := 0
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			switch {
			case contains(spec.Args, "get") && contains(spec.Args, "mcpservers"):
				return &core.MockCommand{OutputData: []byte("go-example\n")}
			case argContains(spec.Args, "readyReplicas") && argContains(spec.Args, "containerPort"):
				return &core.MockCommand{OutputData: []byte("go-example|1|registry.local/go-example:dev|8088\n")}
			case contains(spec.Args, "get") && contains(spec.Args, "ingress"):
				ingressReads++
				return &core.MockCommand{OutputErr: errors.New("ingresses.networking.k8s.io not found")}
			case contains(spec.Args, "apply"), contains(spec.Args, "rollout"), contains(spec.Args, "delete"):
				return &core.MockCommand{}
			case contains(spec.Args, "get"):
				return &core.MockCommand{OutputData: []byte("doctor-smoke")}
			}
			return &core.MockCommand{OutputErr: fmt.Errorf("unexpected command: %v", spec.Args)}
		},
	}
	done := make(chan DoctorCheck, 1)
	go func() { done <- checkMCPServerReconcileSmoke(core.NewTestKubectlClient(mock), "mcp-servers-org") }()
	select {
	case check := <-done:
		if !check.OK || !strings.Contains(check.Detail, "ready deployment/service/IngressRoute") {
			t.Fatalf("expected an IngressRoute pass, got ok=%v detail=%q", check.OK, check.Detail)
		}
		if ingressReads != 1 {
			t.Fatalf("Ingress was read %d times, want 1", ingressReads)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("smoke check kept waiting for an Ingress although the IngressRoute exists")
	}
}
