package credential

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"mcp-runtime/internal/cli/authfile"
)

const validSourceJSON = `{"namespace":"mcp-team-example","name":"upstream","provider":"kubernetes","resource":"upstream-token","key":"token","team_id":"11111111-1111-1111-1111-111111111111","revision":0}`

type recordedRequest struct {
	Method, Path, Query, Body string
}

// platformFake is an in-process platform API. Requests are recorded so tests
// can assert on what crossed the process boundary.
type platformFake struct {
	mu       sync.Mutex
	requests []recordedRequest
}

func (p *platformFake) all() []recordedRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]recordedRequest(nil), p.requests...)
}

func startPlatform(t *testing.T, respond func(w http.ResponseWriter, r *http.Request)) *platformFake {
	t.Helper()
	fake := &platformFake{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		fake.mu.Lock()
		fake.requests = append(fake.requests, recordedRequest{r.Method, r.URL.Path, r.URL.RawQuery, string(body)})
		fake.mu.Unlock()
		respond(w, r)
	}))
	t.Cleanup(srv.Close)
	t.Setenv(authfile.EnvAPIToken, "token-1")
	t.Setenv(authfile.EnvAPIURL, srv.URL)
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())
	return fake
}

func runCredential(t *testing.T, stdin string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cmd := New()
	var out, errb bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetArgs(args)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	err = cmd.Execute()
	return out.String(), errb.String(), err
}

func TestApplyRejectsUnsafeInputWithoutContactingPlatform(t *testing.T) {
	const marker = "sensitive-apply-marker"
	cases := map[string]struct {
		args  []string
		stdin string
		want  string
	}{
		"missing file flag":        {args: []string{"source", "apply"}, want: "--file is required"},
		"unreadable file":          {args: []string{"source", "apply", "--file", "/nonexistent/source.json"}, want: "metadata file unavailable"},
		"raw value field":          {args: []string{"source", "apply", "--file", "-"}, stdin: `{"namespace":"mcp-team-example","name":"u","value":"` + marker + `"}`, want: "invalid source metadata"},
		"raw value in binding":     {args: []string{"binding", "apply", "--file", "-"}, stdin: `{"secret":"` + marker + `"}`, want: "invalid binding metadata"},
		"trailing second object":   {args: []string{"source", "apply", "--file", "-"}, stdin: validSourceJSON + validSourceJSON, want: "exactly one metadata object"},
		"oversized payload":        {args: []string{"source", "apply", "--file", "-"}, stdin: `{"resource":"` + strings.Repeat("a", 65<<10) + `"}`, want: "exceeds 64 KiB"},
		"source without authority": {args: []string{"source", "apply", "--file", "-"}, stdin: `{"namespace":"mcp-team-example","name":"u","provider":"kubernetes","resource":"r","key":"k"}`, want: "exactly one authorized"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			platform := startPlatform(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
			stdout, stderr, err := runCredential(t, tc.stdin, tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want containing %q", err, tc.want)
			}
			if strings.Contains(err.Error()+stdout+stderr, marker) {
				t.Fatalf("raw value leaked: err=%v stdout=%q stderr=%q", err, stdout, stderr)
			}
			if got := platform.all(); len(got) != 0 {
				t.Fatalf("invalid input reached the platform: %+v", got)
			}
		})
	}
}

func TestApplySendsMetadataVerbatimAndPrintsIndentedResult(t *testing.T) {
	platform := startPlatform(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"name":"upstream","revision":1}`))
	})
	stdout, _, err := runCredential(t, validSourceJSON, "source", "apply", "--file", "-")
	if err != nil {
		t.Fatal(err)
	}
	got := platform.all()
	if len(got) != 1 || got[0].Method != http.MethodPut || got[0].Path != "/api/v1/credentials/mcp-team-example/sources/upstream" || got[0].Body != validSourceJSON {
		t.Fatalf("platform request = %+v", got)
	}
	if want := "{\n  \"name\": \"upstream\",\n  \"revision\": 1\n}\n"; stdout != want {
		t.Fatalf("stdout = %q, want %q", stdout, want)
	}
}

func TestReadCommandsRequestMetadataAndHintWhenEmpty(t *testing.T) {
	respond := `[]`
	platform := startPlatform(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(respond)) })

	stdout, stderr, err := runCredential(t, "", "binding", "list", "--namespace", "mcp-team-example")
	if err != nil {
		t.Fatal(err)
	}
	if got := platform.all(); len(got) != 1 || got[0].Method != http.MethodGet || got[0].Path != "/api/v1/credentials/mcp-team-example/bindings" {
		t.Fatalf("list request = %+v", got)
	}
	if strings.TrimSpace(stdout) != "[]" || !strings.Contains(stderr, "No credential bindings in namespace mcp-team-example yet") {
		t.Fatalf("empty list: stdout=%q stderr=%q", stdout, stderr)
	}

	respond = `{"name":"upstream","revision":3}`
	_, stderr, err = runCredential(t, "", "source", "get", "upstream", "--namespace", "mcp-team-example")
	if err != nil {
		t.Fatal(err)
	}
	if got := platform.all(); len(got) != 2 || got[1].Path != "/api/v1/credentials/mcp-team-example/sources/upstream" {
		t.Fatalf("get request = %+v", got)
	}
	if stderr != "" {
		t.Fatalf("non-empty get printed hint: %q", stderr)
	}
}

func TestDeleteRequiresConfirmationAndRevisionBeforeContactingPlatform(t *testing.T) {
	for name, args := range map[string][]string{
		"no yes":      {"--namespace", "mcp-team-example", "--revision", "2"},
		"no revision": {"--namespace", "mcp-team-example", "--yes"},
	} {
		t.Run(name, func(t *testing.T) {
			platform := startPlatform(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
			_, _, err := runCredential(t, "", append([]string{"source", "delete", "upstream"}, args...)...)
			if err == nil || !strings.Contains(err.Error(), "--yes and --revision are required") {
				t.Fatalf("error = %v", err)
			}
			if got := platform.all(); len(got) != 0 {
				t.Fatalf("unconfirmed delete reached platform: %+v", got)
			}
		})
	}

	platform := startPlatform(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	stdout, _, err := runCredential(t, "", "binding", "delete", "upstream-token", "--namespace", "mcp-team-example", "--revision", "2", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	got := platform.all()
	if len(got) != 1 || got[0].Method != http.MethodDelete || got[0].Path != "/api/v1/credentials/mcp-team-example/bindings/upstream-token" || got[0].Query != "revision=2" {
		t.Fatalf("delete request = %+v", got)
	}
	if !strings.Contains(stdout, `"deleted": true`) {
		t.Fatalf("stdout = %q", stdout)
	}
}

func TestMetadataCommandsSurfaceAPIAndAuthErrorsWithoutPrintingResults(t *testing.T) {
	t.Run("api error", func(t *testing.T) {
		startPlatform(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"revision conflict"}`))
		})
		stdout, _, err := runCredential(t, validSourceJSON, "source", "apply", "--file", "-")
		if err == nil || !strings.Contains(err.Error(), "API 409: revision conflict") || stdout != "" {
			t.Fatalf("err=%v stdout=%q", err, stdout)
		}
	})
	t.Run("malformed response body is not echoed", func(t *testing.T) {
		const marker = "sensitive-response-marker"
		startPlatform(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("not json " + marker)) })
		stdout, stderr, err := runCredential(t, "", "source", "get", "upstream", "--namespace", "mcp-team-example")
		if err == nil || !strings.Contains(err.Error(), "invalid credential metadata response") {
			t.Fatalf("err = %v", err)
		}
		if strings.Contains(err.Error()+stdout+stderr, marker) {
			t.Fatal("malformed response body was echoed")
		}
	})
	t.Run("not logged in", func(t *testing.T) {
		t.Setenv(authfile.EnvAPIToken, "")
		t.Setenv(authfile.EnvAPIURL, "")
		t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())
		_, _, err := runCredential(t, "", "source", "list", "--namespace", "mcp-team-example")
		if err == nil {
			t.Fatal("expected authentication error")
		}
	})
	t.Run("invalid namespace rejected client-side", func(t *testing.T) {
		platform := startPlatform(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`[]`)) })
		_, _, err := runCredential(t, "", "source", "list", "--namespace", "../etc")
		if err == nil || len(platform.all()) != 0 {
			t.Fatalf("err=%v requests=%+v", err, platform.all())
		}
	})
}

func TestCredentialReadAndDeleteRequireNamespaceFlag(t *testing.T) {
	for _, args := range [][]string{
		{"source", "list"}, {"binding", "list"}, {"source", "get", "x"}, {"binding", "delete", "x", "--yes", "--revision", "1"},
	} {
		cmd := New()
		cmd.SetArgs(args)
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), `"namespace"`) || !strings.Contains(err.Error(), "not set") {
			t.Errorf("%v: err = %v, want cobra's required --namespace error", args, err)
		}
	}
}
