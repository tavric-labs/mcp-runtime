package doctor

import (
	"bytes"
	"strings"
	"testing"

	"mcp-runtime/internal/cli/core"
)

// capturePrinter redirects the shared printer to a buffer. The printer is a
// process-wide global, so callers must not use t.Parallel.
func capturePrinter(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	orig := core.DefaultPrinter.Writer
	core.DefaultPrinter.Writer = &buf
	t.Cleanup(func() { core.DefaultPrinter.Writer = orig })
	return &buf
}

func TestDoctorCheckProgressMessage(t *testing.T) {
	tests := []struct {
		name  string
		event DoctorCheckProgressEvent
		want  string
	}{
		{"total and detail", DoctorCheckProgressEvent{Index: 2, Total: 9, Name: "storage", Detail: "listing PVCs"}, "Checking 2/9 storage — listing PVCs"},
		{"total without detail", DoctorCheckProgressEvent{Index: 1, Total: 3, Name: "ingress"}, "Checking 1/3 ingress"},
		{"no total with detail", DoctorCheckProgressEvent{Index: 4, Name: "dns", Detail: "resolving"}, "Checking dns — resolving"},
		{"no total no detail", DoctorCheckProgressEvent{Name: "dns"}, "Checking dns"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := doctorCheckProgressMessage(tc.event); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDoctorFailureSummary(t *testing.T) {
	tests := []struct {
		name   string
		checks []DoctorCheck
		want   string
	}{
		{"all failed", []DoctorCheck{{Name: "a"}, {Name: "b"}}, "2 of 2 checks failed: a, b"},
		{"partial keeps order", []DoctorCheck{{Name: "z"}, {Name: "ok", OK: true}, {Name: "y"}}, "2 of 3 checks failed: z, y"},
		{"none failed", []DoctorCheck{{Name: "a", OK: true}}, "0 of 1 checks failed: "},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := doctorFailureSummary(DoctorReport{Checks: tc.checks}); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReportHasRegistryOrPullFailureByCheckName(t *testing.T) {
	names := []string{
		"registry Service",
		"registry reachability (in-cluster)",
		"MCPServer registry image refs",
		"MCPServer imagePullSecrets",
		"server namespace imagePullSecrets",
		"server namespace image pull smoke",
		"registry HTTP pull mismatch",
		"registry image pull diagnostics",
	}
	for _, name := range names {
		t.Run("failing "+name, func(t *testing.T) {
			if !reportHasRegistryOrPullFailure(DoctorReport{Checks: []DoctorCheck{{Name: name, OK: false}}}) {
				t.Fatalf("failing %q should be a registry/pull failure", name)
			}
		})
		t.Run("passing "+name, func(t *testing.T) {
			if reportHasRegistryOrPullFailure(DoctorReport{Checks: []DoctorCheck{{Name: name, OK: true}}}) {
				t.Fatalf("passing %q must not be a registry/pull failure", name)
			}
		})
	}
	t.Run("unrelated failing check", func(t *testing.T) {
		if reportHasRegistryOrPullFailure(DoctorReport{Checks: []DoctorCheck{{Name: "storage", OK: false}}}) {
			t.Fatal("unrelated failure must not be a registry/pull failure")
		}
	})
	t.Run("empty report", func(t *testing.T) {
		if reportHasRegistryOrPullFailure(DoctorReport{}) {
			t.Fatal("empty report must not be a registry/pull failure")
		}
	})
}

func TestRemediationHintContent(t *testing.T) {
	tests := []struct {
		name   string
		distro Distribution
		want   string
	}{
		{"k3s", DistroK3s, "/etc/rancher/k3s/registries.yaml"},
		{"kind", DistroKind, "containerdConfigPatches"},
		{"minikube", DistroMinikube, "--insecure-registry=registry.local"},
		{"docker desktop", DistroDockerDesktop, "insecure-registries"},
		{"generic", DistroGeneric, "/etc/containerd/config.toml"},
		{"unknown falls back to generic", Distribution("something-else"), "/etc/containerd/config.toml"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := remediationHint(tc.distro); !strings.Contains(got, tc.want) {
				t.Fatalf("hint %q missing %q", got, tc.want)
			}
		})
	}
}

func TestPrintDoctorReportRendering(t *testing.T) {
	const mirrorNote = "These mirror steps apply to HTTP registry installs"
	tests := []struct {
		name    string
		report  DoctorReport
		want    []string
		notWant []string
	}{
		{
			name:    "passing check shows name and detail without remedy or footer",
			report:  DoctorReport{Distribution: DistroKind, Checks: []DoctorCheck{{Name: "storage", OK: true, Detail: "all PVCs bound", Remedy: "never shown"}}},
			want:    []string{"Distribution: kind", "storage — all PVCs bound"},
			notWant: []string{"Remedy:", "never shown", "checks failed", mirrorNote},
		},
		{
			name:    "failing check prints remedy",
			report:  DoctorReport{Distribution: DistroKind, Checks: []DoctorCheck{{Name: "storage", Detail: "pvc pending", Remedy: "install a StorageClass"}}},
			want:    []string{"storage — pvc pending", "  Remedy: install a StorageClass", "1 of 1 checks failed: storage"},
			notWant: []string{mirrorNote},
		},
		{
			name:    "failing check with empty remedy prints none",
			report:  DoctorReport{Distribution: DistroKind, Checks: []DoctorCheck{{Name: "storage", Detail: "pvc pending"}}},
			want:    []string{"storage — pvc pending", "1 of 1 checks failed: storage"},
			notWant: []string{"Remedy:"},
		},
		{
			name:   "registry failure adds mirror note and distro hint",
			report: DoctorReport{Distribution: DistroK3s, Checks: []DoctorCheck{{Name: "registry HTTP pull mismatch", Detail: "x"}}},
			want:   []string{"1 of 1 checks failed: registry HTTP pull mismatch", "/etc/rancher/k3s/registries.yaml", mirrorNote},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			buf := capturePrinter(t)
			PrintDoctorReport(tc.report)
			out := buf.String()
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("output missing %q:\n%s", w, out)
				}
			}
			for _, w := range tc.notWant {
				if strings.Contains(out, w) {
					t.Errorf("output must not contain %q:\n%s", w, out)
				}
			}
		})
	}
}

func TestPrintDoctorTarget(t *testing.T) {
	tests := []struct {
		name        string
		kubeContext string
		wantContext bool
	}{
		{"with context", "kind-mcp-runtime", true},
		{"without context", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			buf := capturePrinter(t)
			printDoctorTarget(tc.kubeContext, DistroKind)
			out := buf.String()
			if !strings.Contains(out, "Distribution: kind") {
				t.Errorf("missing distribution line:\n%s", out)
			}
			if has := strings.Contains(out, "Context:"); has != tc.wantContext {
				t.Errorf("Context line present=%v, want %v:\n%s", has, tc.wantContext, out)
			}
			if tc.wantContext && !strings.Contains(out, "Context: kind-mcp-runtime") {
				t.Errorf("missing context value:\n%s", out)
			}
		})
	}
}
