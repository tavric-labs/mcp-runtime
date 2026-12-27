package adapterd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

var camelCaseKey = regexp.MustCompile(`"[a-z0-9]+[A-Z][A-Za-z0-9]*":`)

// The control API (daemon to CLI and Dock app) and the saved profiles file use
// snake_case, like the platform API.
func TestLocalFormatsAreSnakeCase(t *testing.T) {
	yes, now := true, time.Unix(1700000000, 0).UTC()
	for name, value := range map[string]any{
		"profile":        Profile{ID: "p", Slug: "s", Server: "srv", PlatformURL: "https://p", RuntimeURL: "https://r", SessionExpires: now, TrustDomain: "d", CreatedAt: now, CertExpires: now, AuthState: "enrolled", OAuthRequired: &yes, LastError: "e", RenewalError: "r"},
		"add request":    AddProfileRequest{Server: "srv", PlatformURL: "https://p", RuntimeURL: "https://r"},
		"status":         Status{Protocol: ProtocolVersion, ProcessRunning: true, ListenAddr: "127.0.0.1:1", ListenerReady: true, CheckedAt: now, StartupAtLogin: true},
		"profile status": ProfileStatus{ID: "p", PlatformURL: "https://p", RuntimeURL: "https://r", LocalURL: "http://l", UpstreamReachable: &yes, UpstreamCheckedAt: now, AuthState: "enrolled", OAuthRequired: &yes, CertExpires: &now, SessionExpires: &now, CertNotBefore: &now, CertSPIFFE: "spiffe://d/x", RenewalError: "r", LastError: "e"},
	} {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if key := camelCaseKey.Find(raw); key != nil {
			t.Errorf("%s has camelCase key %s in %s", name, key, raw)
		}
	}
	raw, _ := json.Marshal(ProfileStatus{LocalURL: "http://l", AuthState: "enrolled"})
	if !strings.Contains(string(raw), `"local_url":"http://l"`) || !strings.Contains(string(raw), `"auth_state":"enrolled"`) {
		t.Errorf("profile status = %s", raw)
	}
}

// A profiles file in the earlier camelCase format must be refused with a
// message that says so. Reading it leniently would load profiles with no
// endpoint and then save them back, destroying the originals.
func TestStoreRefusesEarlierProfileFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profiles.json")
	earlier := `[{"id":"p1","slug":"demo","server":"demo","runtimeUrl":"https://mcp.example.com","createdAt":"2026-01-01T00:00:00Z","authState":"enrolled"}]`
	if err := os.WriteFile(path, []byte(earlier), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := NewStore(path).List()
	if err == nil || !strings.Contains(err.Error(), "earlier format") || !strings.Contains(err.Error(), "runtimeUrl") {
		t.Fatalf("err = %v, want an earlier-format error naming runtimeUrl", err)
	}
	after, _ := os.ReadFile(path)
	if string(after) != earlier {
		t.Fatalf("the earlier file was modified: %s", after)
	}
	current := `[{"id":"p1","slug":"demo","server":"demo","runtime_url":"https://mcp.example.com","created_at":"2026-01-01T00:00:00Z","auth_state":"enrolled"}]`
	if err := os.WriteFile(path, []byte(current), 0o600); err != nil {
		t.Fatal(err)
	}
	items, err := NewStore(path).List()
	if err != nil || len(items) != 1 || items[0].RuntimeURL != "https://mcp.example.com" || items[0].AuthState != "enrolled" {
		t.Fatalf("items=%+v err=%v", items, err)
	}
}
