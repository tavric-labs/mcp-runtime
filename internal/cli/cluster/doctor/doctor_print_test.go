package doctor

import (
	"bytes"
	"strings"
	"testing"

	"mcp-runtime/internal/cli/core"
)

// capturePrinter redirects the shared printer for one test.
func capturePrinter(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	orig := core.DefaultPrinter.Writer
	core.DefaultPrinter.Writer = &buf
	t.Cleanup(func() { core.DefaultPrinter.Writer = orig })
	return &buf
}

const readyNodesJSON = `{"items":[{"metadata":{"name":"n1"},"status":{"conditions":[{"type":"Ready","status":"True"}]}}]}`

func TestRunAndPrintStopsAndExplainsWhenTheAPIIsUnreachable(t *testing.T) {
	cases := []struct {
		name        string
		run         func(core.KubectlRunner) DoctorReport
		wantSection string
	}{
		{"installed platform diagnostics", RunDoctorAndPrint, "Cluster Diagnostics (installed platform)"},
		{"pre-setup doctor", RunSetupDoctorAndPrint, "Cluster Doctor (pre-setup)"},
		{"post-setup smoke", RunPostSetupSmokeAndPrint, "Post-setup operational smoke"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := capturePrinter(t)
			report := tc.run(scriptedKubectl()) // every kubectl call fails

			if report.AllOK() {
				t.Fatal("report.AllOK() = true with an unreachable API")
			}
			if len(report.Checks) != 1 || report.Checks[0].Name != "Kubernetes API access" {
				t.Fatalf("checks = %+v, want only the failed Kubernetes API access check", report.Checks)
			}
			if report.Distribution != DistroGeneric {
				t.Fatalf("Distribution = %q, want %q when nothing identifies the cluster", report.Distribution, DistroGeneric)
			}
			printed := out.String()
			for _, want := range []string{
				tc.wantSection,
				"Kubernetes API access — cannot reach or read the Kubernetes API",
				"Remedy: " + report.Checks[0].Remedy,
				"1 of 1 checks failed: Kubernetes API access",
			} {
				if !strings.Contains(printed, want) {
					t.Errorf("output missing %q:\n%s", want, printed)
				}
			}
			if strings.Contains(printed, "mirror steps apply to HTTP registry installs") {
				t.Error("a non-registry failure must not print registry mirror guidance")
			}
		})
	}
}

func TestRunPostSetupSmokeAndPrintContinuesPastReachableAPI(t *testing.T) {
	out := capturePrinter(t)
	// Only the node listing is scripted; every other kubectl call fails.
	kubectl := scriptedKubectl(kubectlReply{match: "get nodes -o json", out: readyNodesJSON})
	report := RunPostSetupSmokeAndPrint(kubectl)

	if len(report.Checks) != 8 {
		t.Fatalf("ran %d checks, want all 8 post-setup checks once the API answers", len(report.Checks))
	}
	if !report.Checks[0].OK {
		t.Fatalf("Kubernetes nodes ready = %+v, want OK with one Ready node", report.Checks[0])
	}
	if report.AllOK() {
		t.Fatal("report must fail: pending pods and PVC reads are unscripted")
	}
	printed := out.String()
	for _, want := range []string{"Checking 2/8 persistent volume claims", "Remedy: ", "checks failed: "} {
		if !strings.Contains(printed, want) {
			t.Errorf("output missing %q:\n%s", want, printed)
		}
	}
	if strings.Contains(printed, "Stopped after") {
		t.Error("checks must not be skipped when the API is reachable")
	}
}

func TestPrintDoctorReportShowsRegistryMirrorGuidanceForPullFailures(t *testing.T) {
	cases := []struct {
		name         string
		failingCheck string
		wantHint     bool
	}{
		{"registry failure", "registry HTTP pull mismatch", true},
		{"unrelated failure", "platform secrets", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := capturePrinter(t)
			PrintDoctorReport(DoctorReport{Distribution: DistroKind, Checks: []DoctorCheck{
				{Name: "ok check", OK: true, Detail: "fine"},
				{Name: tc.failingCheck, OK: false, Detail: "broken", Remedy: "do the thing"},
			}})
			printed := out.String()
			for _, want := range []string{"Distribution: kind", "ok check — fine", tc.failingCheck + " — broken", "Remedy: do the thing", "1 of 2 checks failed: " + tc.failingCheck} {
				if !strings.Contains(printed, want) {
					t.Errorf("output missing %q:\n%s", want, printed)
				}
			}
			if got := strings.Contains(printed, remediationHint(DistroKind)); got != tc.wantHint {
				t.Errorf("distribution remediation hint printed = %v, want %v", got, tc.wantHint)
			}
		})
	}
}

func TestDoctorSetupCheckSpecsAreThePreSetupGate(t *testing.T) {
	specs := doctorSetupCheckSpecs(scriptedKubectl(), DistroGeneric)
	want := []string{
		"Kubernetes nodes ready",
		"node capacity",
		"node kubelet/runtime health",
		"node architecture compatibility",
		"runtime class compatibility",
		"storage class readiness",
		"traefik ingressClass",
		"traefik deployment readiness",
		"traefik web entrypoint",
		"traefik service exposure",
		"public ingress host config",
		"public ingress DNS",
		"cert-manager compatibility",
		"cert-manager readiness",
		"TLS ClusterIssuer",
		"ACME HTTP-01 exposure",
	}
	got := make([]string, len(specs))
	for i, spec := range specs {
		got[i] = spec.Name
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("pre-setup checks = %v, want %v", got, want)
	}
}
