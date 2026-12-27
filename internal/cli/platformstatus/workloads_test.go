package platformstatus_test

import (
	"errors"
	"strings"
	"testing"

	"mcp-runtime/internal/cli/core"
	"mcp-runtime/internal/cli/platformstatus"
)

// kubectlReturning builds a kubectl client whose every command yields the
// given combined output and error. The executor is the process boundary.
func kubectlReturning(output string, err error) core.KubectlRunner {
	return core.NewTestKubectlClient(&core.MockExecutor{
		DefaultOutput: []byte(output),
		DefaultErr:    err,
	})
}

func TestAnalyticsNamespaceInstalled(t *testing.T) {
	ns := core.ComponentNamespace("analytics-api")
	tests := []struct {
		name      string
		reachable bool
		output    string
		execErr   error
		want      bool
		wantErr   string // substring; empty means no error
	}{
		{name: "cluster unreachable is not an error", reachable: false, execErr: errors.New("boom"), want: false},
		{name: "namespace present", reachable: true, output: ns, want: true},
		{name: "success with mismatched output", reachable: true, output: "other", want: false},
		{name: "not found text", reachable: true, output: `Error from server (NotFound): namespaces "x" not found`, execErr: errors.New("exit 1"), want: false},
		{name: "NotFound code only", reachable: true, output: "Error from server (NotFound)", execErr: errors.New("exit 1"), want: false},
		{name: "empty output with error", reachable: true, output: "", execErr: errors.New("exit 1"), wantErr: "empty output from namespace probe"},
		{name: "other failure carries detail", reachable: true, output: "first\nforbidden: cannot get namespaces", execErr: errors.New("exit 1"), wantErr: "forbidden: cannot get namespaces"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := platformstatus.AnalyticsNamespaceInstalled(kubectlReturning(tc.output, tc.execErr), tc.reachable)
			if tc.wantErr == "" && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("error = %v, want containing %q", err, tc.wantErr)
			}
			if got != tc.want {
				t.Fatalf("installed = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestWorkloadStatusRow(t *testing.T) {
	deploy := platformstatus.PlatformWorkload{Component: "API", Namespace: "ns1", Kind: "deployment", Name: "api"}
	ds := platformstatus.PlatformWorkload{Component: "Agent", Namespace: "ns2", Kind: "daemonset", Name: "agent"}
	job := platformstatus.PlatformWorkload{Component: "Job", Namespace: "ns3", Kind: "job", Name: "j"}

	tests := []struct {
		name        string
		workload    platformstatus.PlatformWorkload
		unreachable bool
		output      string
		execErr     error
		wantResrc   string
		wantStatus  string
		wantDetail  string
	}{
		{name: "unreachable cluster", workload: deploy, unreachable: true, wantResrc: "deployment/api", wantStatus: core.Red("ERROR"), wantDetail: "Cluster unavailable"},
		{name: "deployment fully ready", workload: deploy, output: "3/3", wantResrc: "deployment/api", wantStatus: core.Green("OK"), wantDetail: "Ready: 3/3"},
		{name: "deployment over-ready", workload: deploy, output: "4/3", wantResrc: "deployment/api", wantStatus: core.Green("OK"), wantDetail: "Ready: 4/3"},
		{name: "deployment partially ready", workload: deploy, output: "1/3", wantResrc: "deployment/api", wantStatus: core.Yellow("PENDING"), wantDetail: "Ready: 1/3"},
		{name: "ready count unset", workload: deploy, output: "/3", wantResrc: "deployment/api", wantStatus: core.Yellow("PENDING"), wantDetail: "Ready: /3"},
		{name: "non numeric", workload: deploy, output: "x/y", wantResrc: "deployment/api", wantStatus: core.Yellow("PENDING"), wantDetail: "Ready: x/y"},
		{name: "zero desired is never ready", workload: deploy, output: "0/0", wantResrc: "deployment/api", wantStatus: core.Yellow("PENDING"), wantDetail: "Ready: 0/0"},
		{name: "no slash", workload: deploy, output: "3", wantResrc: "deployment/api", wantStatus: core.Yellow("PENDING"), wantDetail: "Ready: 3"},
		{name: "daemonset ready", workload: ds, output: "2/2", wantResrc: "daemonset/agent", wantStatus: core.Green("OK"), wantDetail: "Ready: 2/2"},
		{name: "unsupported kind", workload: job, wantResrc: "job/j", wantStatus: core.Red("ERROR"), wantDetail: `unsupported workload kind "job"`},
		{name: "kubectl error", workload: deploy, output: "Error from server (NotFound): deployments.apps \"api\" not found", execErr: errors.New("exit 1"), wantResrc: "deployment/api", wantStatus: core.Red("ERROR"), wantDetail: `Error from server (NotFound): deployments.apps "api" not found`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			row := platformstatus.WorkloadStatusRow(kubectlReturning(tc.output, tc.execErr), tc.workload, !tc.unreachable)
			want := []string{tc.workload.Component, tc.workload.Namespace, tc.wantResrc, tc.wantStatus, tc.wantDetail}
			if len(row) != len(want) {
				t.Fatalf("row = %q, want %q", row, want)
			}
			for i := range want {
				if row[i] != want[i] {
					t.Fatalf("row[%d] = %q, want %q (row %q)", i, row[i], want[i], row)
				}
			}
		})
	}
}

func TestAnalyticsStackRow(t *testing.T) {
	ns := core.ComponentNamespace("analytics-api")
	row := platformstatus.AnalyticsStackRow("OK", "fine")
	want := []string{"Analytics Stack", ns, "namespace/" + ns, "OK", "fine"}
	if strings.Join(row, "|") != strings.Join(want, "|") {
		t.Fatalf("row = %q, want %q", row, want)
	}
}

func TestDefaultPlatformStatusWorkloads(t *testing.T) {
	ws := platformstatus.DefaultPlatformStatusWorkloads
	if len(ws) == 0 {
		t.Fatal("default workload list is empty")
	}
	if ws[0].Name != "clickhouse" {
		t.Fatalf("first workload = %q, want clickhouse", ws[0].Name)
	}
	seen := map[string]bool{}
	for _, w := range ws {
		key := w.Namespace + "/" + w.Kind + "/" + w.Name
		if seen[key] {
			t.Errorf("duplicate workload %s", key)
		}
		seen[key] = true
		// Every default workload must be renderable: the readiness path
		// must not report an unsupported kind for it.
		row := platformstatus.WorkloadStatusRow(kubectlReturning("1/1", nil), w, true)
		if strings.Contains(row[4], "unsupported workload kind") {
			t.Errorf("%s: kind %q is not supported by the readiness path", key, w.Kind)
		}
	}
}

func TestCheckClusterStatusQuiet(t *testing.T) {
	t.Run("reachable", func(t *testing.T) {
		if err := platformstatus.CheckClusterStatusQuiet(kubectlReturning("Kubernetes control plane is running", nil)); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
	tests := []struct {
		name       string
		output     string
		wantDetail string
	}{
		{name: "unreachable API gets setup hint", output: "Unable to connect to the server: dial tcp", wantDetail: "no Kubernetes API reachable"},
		{name: "unknown failure includes detail", output: "something odd happened", wantDetail: "cluster not accessible: something odd happened"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := platformstatus.CheckClusterStatusQuiet(kubectlReturning(tc.output, errors.New("exit 1")))
			if !errors.Is(err, core.ErrClusterNotAccessible) {
				t.Fatalf("error = %v, want ErrClusterNotAccessible", err)
			}
			if !strings.Contains(err.Error(), tc.wantDetail) {
				t.Fatalf("error = %q, want containing %q", err.Error(), tc.wantDetail)
			}
		})
	}
}
