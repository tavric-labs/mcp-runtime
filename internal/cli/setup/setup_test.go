package setup

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go.uber.org/zap"

	"mcp-runtime/internal/cli/cluster"
	"mcp-runtime/internal/cli/core"
)

// recordingClusterManager is the boundary stub for the cluster operator. Any
// call fails the command, and tests assert that validation rejected the
// invocation before the stub was reached.
type recordingClusterManager struct {
	calls []string
}

func (r *recordingClusterManager) InitCluster(kubeconfig, context string) error {
	r.calls = append(r.calls, "InitCluster")
	return errors.New("cluster manager must not be reached")
}

func (r *recordingClusterManager) ConfigureCluster(opts cluster.IngressOptions) error {
	r.calls = append(r.calls, "ConfigureCluster")
	return errors.New("cluster manager must not be reached")
}

// isolateSetupEnv blanks every MCP_* variable (setup treats empty as unset),
// and pre-registers the two variables the command writes so they are restored.
func isolateSetupEnv(t *testing.T) {
	t.Helper()
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "kubeconfig"))
	for _, kv := range os.Environ() {
		if key, _, _ := strings.Cut(kv, "="); strings.HasPrefix(key, "MCP_") {
			t.Setenv(key, "")
		}
	}
	t.Setenv("MCP_POD_EGRESS_CIDRS", "")
	t.Setenv("MCP_POD_EGRESS_EXCEPT_CIDRS", "")
}

func TestSetupCommandRejectsInvalidFlagsBeforeAnyClusterAction(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"test-multi-replica needs test-mode", []string{"--test-multi-replica"}, "--test-multi-replica requires --test-mode"},
		{"mcp-auth needs bundled platform stack", []string{"--test-mode", "--with-mcp-auth-server", "--without-platform-stack"}, "requires the bundled platform stack"},
		{"production mcp-auth needs TLS", []string{"--with-mcp-auth-server"}, "requires --with-tls outside --test-mode"},
		{"production mcp-auth issuer must be https", []string{"--with-mcp-auth-server", "--with-tls", "--mcp-auth-issuer-url", "http://auth.example.test"}, "must be an absolute HTTPS URL"},
		{"production mcp-auth needs connector", []string{"--with-mcp-auth-server", "--with-tls", "--mcp-auth-issuer-url", "https://auth.example.test"}, "requires --mcp-auth-connectors-file and --mcp-auth-connector"},
		{"production mcp-auth needs signing key", []string{"--with-mcp-auth-server", "--with-tls", "--mcp-auth-issuer-url", "https://auth.example.test", "--mcp-auth-connectors-file", "c.yaml", "--mcp-auth-connector", "corp"}, "requires --mcp-auth-signing-key-secret"},
		{"production mcp-auth resource urls must be https", []string{"--with-mcp-auth-server", "--with-tls", "--mcp-auth-issuer-url", "https://auth.example.test", "--mcp-auth-connectors-file", "c.yaml", "--mcp-auth-connector", "corp", "--mcp-auth-signing-key-secret", "key", "--mcp-auth-resource-url", "http://mcp.example.test"}, "--mcp-auth-resource-url must be absolute HTTPS URLs"},
		{"connector needs connectors file", []string{"--mcp-auth-connector", "corp"}, "--mcp-auth-connector requires --mcp-auth-connectors-file"},
		{"connectors file needs mcp-auth server", []string{"--mcp-auth-connectors-file", "c.yaml"}, "--mcp-auth-connectors-file requires --with-mcp-auth-server"},
		{"invalid storage mode", []string{"--storage-mode", "nfs"}, "invalid --storage-mode"},
		{"invalid registry mode", []string{"--registry-mode", "bogus"}, "invalid --registry-mode"},
		{"invalid platform mode", []string{"--platform-mode", "tenant"}, "invalid --platform-mode"},
		{"invalid pod egress CIDR", []string{"--pod-egress-cidrs", "not-a-cidr"}, ""},
		{"provided TLS secrets conflict with ACME", []string{"--with-tls", "--provided-tls-secrets", "--acme-email", "ops@example.test"}, "cannot be combined"},
		{"ACME email conflicts with cluster issuer", []string{"--with-tls", "--acme-email", "ops@example.test", "--tls-cluster-issuer", "corp"}, "not both"},
		{"TLS options require with-tls", []string{"--acme-email", "ops@example.test"}, "--with-tls is required"},
		{"bundled workload CA is test-only in production", []string{"--with-tls", "--acme-email", "ops@example.test", "--mtls-cluster-issuer", "mcp-runtime-ca"}, "test-only"},
		{"mtls issuer requires TLS", []string{"--mtls-cluster-issuer", "corp-issuer"}, "--mtls-cluster-issuer requires --with-tls"},
		{"missing env file", []string{"--env-file", "does-not-exist.env"}, "--env-file"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateSetupEnv(t)
			mgr := &recordingClusterManager{}
			cmd := New(core.NewRuntime(zap.NewNop()), mgr)
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SilenceUsage = true
			cmd.SilenceErrors = true
			cmd.SetArgs(tc.args)

			_, err := cmd.ExecuteC()
			if err == nil {
				t.Fatalf("setup %v succeeded, want a validation error", tc.args)
			}
			if tc.wantErr != "" && !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %q, want containing %q", err, tc.wantErr)
			}
			if len(mgr.calls) != 0 {
				t.Fatalf("cluster manager was reached (%v) although flags are invalid", mgr.calls)
			}
		})
	}
}

func TestSetupCommandAppliesEnvFallbackForValidation(t *testing.T) {
	isolateSetupEnv(t)
	t.Setenv("MCP_SETUP_REGISTRY_MODE", "bogus")
	mgr := &recordingClusterManager{}
	cmd := New(core.NewRuntime(zap.NewNop()), mgr)
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetArgs(nil)

	_, err := cmd.ExecuteC()
	if err == nil || !strings.Contains(err.Error(), "invalid --registry-mode") {
		t.Fatalf("err = %v, want invalid --registry-mode from env fallback", err)
	}
	if len(mgr.calls) != 0 {
		t.Fatalf("cluster manager reached: %v", mgr.calls)
	}
}

func TestLoadEnvFileErrors(t *testing.T) {
	t.Run("missing file", func(t *testing.T) {
		err := loadEnvFile(filepath.Join(t.TempDir(), "absent.env"))
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("err = %v, want os.ErrNotExist", err)
		}
	})
	t.Run("unparsable line", func(t *testing.T) {
		path := writeEnvFile(t, "ENVFILE_TEST_BAD='unterminated\n")
		if err := loadEnvFile(path); err == nil {
			t.Fatal("loadEnvFile accepted an unterminated quote")
		}
	})
}

func TestLoadEnvFileParsing(t *testing.T) {
	cases := []struct {
		name string
		body string
		want map[string]string
	}{
		{"comments and blank lines ignored", "# comment\n\nENVFILE_TEST_A=1\n  # indented comment\n", map[string]string{"ENVFILE_TEST_A": "1"}},
		{"double quoted value", "ENVFILE_TEST_A=\"hello world\"\n", map[string]string{"ENVFILE_TEST_A": "hello world"}},
		{"single quoted value is literal", "ENVFILE_TEST_A='a $B'\n", map[string]string{"ENVFILE_TEST_A": "a $B"}},
		{"export prefix", "export ENVFILE_TEST_A=1\n", map[string]string{"ENVFILE_TEST_A": "1"}},
		{"empty value is set", "ENVFILE_TEST_A=\n", map[string]string{"ENVFILE_TEST_A": ""}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			os.Unsetenv("ENVFILE_TEST_A")
			t.Cleanup(func() { os.Unsetenv("ENVFILE_TEST_A") })
			if err := loadEnvFile(writeEnvFile(t, tc.body)); err != nil {
				t.Fatal(err)
			}
			for key, want := range tc.want {
				got, ok := os.LookupEnv(key)
				if !ok || got != want {
					t.Fatalf("%s = (%q, set=%v), want %q", key, got, ok, want)
				}
			}
		})
	}
}

func TestSplitUnsetLines(t *testing.T) {
	cases := []struct {
		name      string
		in        string
		wantKept  string
		wantNames []string
	}{
		{"no unset lines", "A=1\nB=2", "A=1\nB=2", nil},
		{"unset line removed", "A=1\nunset A\nB=2", "A=1\nB=2", []string{"A"}},
		{"several unsets with indentation", "  unset   X \nunset Y", "", []string{"X", "Y"}},
		{"unset with extra operand is kept", "unset A B", "unset A B", nil},
		{"bare unset is kept", "unset", "unset", nil},
		{"value mentioning unset is kept", "A=unset", "A=unset", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kept, names := splitUnsetLines(tc.in)
			if kept != tc.wantKept {
				t.Fatalf("kept = %q, want %q", kept, tc.wantKept)
			}
			if !reflect.DeepEqual(names, tc.wantNames) {
				t.Fatalf("names = %#v, want %#v", names, tc.wantNames)
			}
		})
	}
}
