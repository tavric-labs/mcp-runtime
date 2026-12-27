package regression

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Check compiled dependency graphs, including transitive imports and the
// gateway's separate module. A directory layout alone cannot enforce ownership.
func TestSharedInfrastructureDependencyBoundaries(t *testing.T) {
	root := repoRoot(t)
	for _, tc := range []struct {
		name      string
		dir       string
		packages  []string
		allowed   map[string]bool
		forbidden []string
	}{
		{
			// The one exception is go-spiffe's spiffeid package, a dependency-free
			// leaf that pkg/identity uses to parse and validate SPIFFE IDs
			// instead of hand-rolled URI handling. Any other module (including
			// spiffeid's own imports) still fails this check.
			name:     "foundational helpers use only the standard library and go-spiffe spiffeid",
			dir:      root,
			packages: []string{"./pkg/envcfg", "./pkg/identity", "./pkg/httpx", "./pkg/transport/tlsconfig"},
			allowed: map[string]bool{
				"mcp-runtime/pkg/envcfg":                  true,
				"mcp-runtime/pkg/httpx":                   true,
				"mcp-runtime/pkg/identity":                true,
				"mcp-runtime/pkg/transport/tlsconfig":     true,
				"github.com/spiffe/go-spiffe/v2/spiffeid": true,
			},
		},
		{
			// x509svid is go-spiffe's certificate-identity package. It stays out
			// of pkg/identity and lives here, limited to go-spiffe's own
			// dependency-free packages (no gRPC, no workload API client).
			name:     "SPIFFE certificate helpers use only the standard library and go-spiffe leaf packages",
			dir:      root,
			packages: []string{"./pkg/spiffecert"},
			allowed: map[string]bool{
				"mcp-runtime/pkg/spiffecert":                       true,
				"github.com/spiffe/go-spiffe/v2/spiffeid":          true,
				"github.com/spiffe/go-spiffe/v2/svid/x509svid":     true,
				"github.com/spiffe/go-spiffe/v2/bundle/x509bundle": true,
				"github.com/spiffe/go-spiffe/v2/internal/pemutil":  true,
				"github.com/spiffe/go-spiffe/v2/internal/x509util": true,
			},
		},
		{
			name:     "HTTP authentication does not initialize service telemetry or Kafka",
			dir:      root,
			packages: []string{"./pkg/passport", "./pkg/transport/httptrace", "./pkg/apikit"},
			forbidden: []string{
				"github.com/segmentio/kafka-go", "github.com/prometheus/",
				"go.opentelemetry.io/otel/exporters/", "go.opentelemetry.io/otel/sdk/",
				"k8s.io/", "sigs.k8s.io/",
			},
		},
		{
			name:     "policy does not depend on service infrastructure",
			dir:      root,
			packages: []string{"./pkg/policy"},
			forbidden: []string{
				"mcp-runtime/pkg/transport/", "mcp-runtime/pkg/telemetry",
				"mcp-runtime/pkg/envcfg", "k8s.io/", "sigs.k8s.io/",
			},
		},
		{
			name:     "gateway does not depend on Kubernetes clients, adapters or Kafka",
			dir:      filepath.Join(root, "services/mcp-gateway"),
			packages: []string{"."},
			forbidden: []string{
				"github.com/segmentio/kafka-go", "k8s.io/", "sigs.k8s.io/",
				"mcp-runtime/pkg/controlplane", "mcp-runtime/pkg/k8sclient", "mcp-runtime/pkg/kubeworkload",
				"mcp-runtime/pkg/registrypush",
				"mcp-runtime/pkg/resourcehistory",
			},
		},
		{
			// The central gateway only forwards requests from a mounted route
			// table: no Kubernetes API, no Kafka, no database, and nothing from
			// the root module beyond its shared pkg/ helpers.
			name:     "central gateway does not depend on Kubernetes clients, Kafka, databases or root internals",
			dir:      filepath.Join(root, "services/mcp-central-gateway"),
			packages: []string{"."},
			forbidden: []string{
				"github.com/segmentio/kafka-go", "k8s.io/", "sigs.k8s.io/",
				"github.com/lib/pq", "github.com/jackc/", "github.com/ClickHouse/", "github.com/riverqueue/",
				"mcp-runtime/internal/", "mcp-runtime/api/", "mcp-runtime/cmd/",
				"mcp-runtime/pkg/controlplane", "mcp-runtime/pkg/k8sclient", "mcp-runtime/pkg/kubeworkload",
				"mcp-runtime/pkg/registrypush",
				"mcp-runtime/pkg/resourcehistory",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}"}, tc.packages...)
			cmd := exec.CommandContext(t.Context(), "go", args...)
			cmd.Dir = tc.dir
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("resolve dependencies: %v\n%s", err, output)
			}
			for dependency := range strings.FieldsSeq(string(output)) {
				if tc.allowed != nil && !tc.allowed[dependency] {
					t.Errorf("unexpected dependency %s", dependency)
				}
				for _, prefix := range tc.forbidden {
					if strings.HasPrefix(dependency, prefix) {
						t.Errorf("forbidden dependency %s", dependency)
					}
				}
			}
		})
	}
}
