package runtimeapi

import (
	"bytes"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"

	"mcp-runtime/pkg/k8sclient"
	"mcp-runtime/pkg/topology"
)

var shellHostilePushTargets = map[string]string{
	"semicolon":            "registry.example.com/acme/a;id>&2;#",
	"command substitution": "registry.example.com/acme/$(id)",
	"backticks":            "registry.example.com/acme/`id`",
	"spaces":               "registry.example.com/acme/a b",
	"double quote":         "registry.example.com/acme/a\"b",
	"single quote":         "registry.example.com/acme/a'b",
	"newline":              "registry.example.com/acme/a\nid",
	"pipe":                 "registry.example.com/acme/a|id",
	"variable":             "registry.example.com/acme/${HOME}",
}

// registryPushHandlerRequest builds an authenticated multipart push request.
func registryPushHandlerRequest(t *testing.T, p principal, target string, scope topology.Scope) *http.Request {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	if err := w.WriteField("target", target); err != nil {
		t.Fatal(err)
	}
	if err := w.WriteField("scope", string(scope)); err != nil {
		t.Fatal(err)
	}
	part, err := w.CreateFormFile("image_tar", "image.tar")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte(strings.Repeat("x", 4096))); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/runtime/registry/push", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	return req.WithContext(withPrincipal(req.Context(), p))
}

func registryPushServiceWithClient(client kubernetes.Interface) *RegistryPushService {
	return &RegistryPushService{k8sClients: &k8sclient.Clients{Clientset: client, Config: &rest.Config{Host: "https://example.invalid"}}}
}

func assertRegistryPushLeftNothingBehind(t *testing.T, tmpDir string) {
	t.Helper()
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected no spooled archives, found %d", len(entries))
	}
	if held := len(defaultRegistryPushLimiter()); held != 0 {
		t.Fatalf("upload slots still held: %d", held)
	}
}

func TestAdmitRegistryPushRejectsMalformedTargetsWithBadRequest(t *testing.T) {
	t.Setenv("PLATFORM_MODE", "org")
	member := principal{Role: roleUser, Teams: []principalTeam{{Slug: "acme", Namespace: "mcp-team-acme", Role: "owner"}}}
	for name, target := range shellHostilePushTargets {
		for role, p := range map[string]principal{"member": member, "admin": {Role: roleAdmin}} {
			t.Run(name+"/"+role, func(t *testing.T) {
				lim := newRegistryPushLimiter(1)
				release, err := admitRegistryPush(p, target, topology.ScopeTenant, lim)
				if release != nil {
					release()
				}
				var reqErr *registryPushRequestError
				if !errors.As(err, &reqErr) || reqErr.status != http.StatusBadRequest {
					t.Fatalf("err = %v, want 400", err)
				}
				if len(lim) != 0 {
					t.Fatal("a rejected push must not hold an upload slot")
				}
			})
		}
	}
}

func TestAdmitRegistryPushAcceptsWellFormedTargets(t *testing.T) {
	t.Setenv("PLATFORM_MODE", "org")
	t.Setenv("APPROVED_REGISTRIES", "")
	p := principal{Role: roleUser, Teams: []principalTeam{{Slug: "acme", Namespace: "mcp-team-acme", Role: "owner"}}}
	for _, target := range []string{
		"registry.example.com/acme/demo:v1",
		"registry.example.com:5000/acme/demo:v1",
		"localhost:5000/acme/nested/path/demo:1.2.3-rc.1",
		"10.43.209.245:5000/acme/demo",
		"registry.example.com/acme/demo@sha256:" + strings.Repeat("a", 64),
		"registry.example.com/acme/demo:v1@sha256:" + strings.Repeat("a", 64),
	} {
		lim := newRegistryPushLimiter(1)
		release, err := admitRegistryPush(p, target, topology.ScopeTenant, lim)
		if err != nil {
			t.Errorf("admitRegistryPush(%q) = %v, want admitted", target, err)
			continue
		}
		release()
	}
}

func TestRegistryPushHandlerRejectsShellHostileTargetBeforeSpooling(t *testing.T) {
	t.Setenv("PLATFORM_MODE", "org")
	tmpDir := t.TempDir()
	t.Setenv(registryPushTempDirEnv, tmpDir)
	client := fake.NewSimpleClientset()
	svc := registryPushServiceWithClient(client)

	for name, target := range shellHostilePushTargets {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			svc.HandleRuntimeRegistryPush(rec, registryPushHandlerRequest(t, principal{Role: roleAdmin}, target, topology.ScopeTenant))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
			}
			assertRegistryPushLeftNothingBehind(t, tmpDir)
		})
	}
	if actions := client.Actions(); len(actions) != 0 {
		t.Fatalf("rejected targets must not reach Kubernetes; saw %d action(s)", len(actions))
	}
}
