package registrypush

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// hostileTargets are push targets that a shell would interpret. Each one tries
// to create a file named "pwned" in the working directory.
var hostileTargets = map[string]string{
	"semicolon":            "r.example.com/team/a;touch pwned;#",
	"command substitution": "r.example.com/team/$(touch pwned)",
	"backticks":            "r.example.com/team/`touch pwned`",
	"spaces":               "r.example.com/team/a --dest-authfile=/dev/null x",
	"double quote":         "r.example.com/team/a\";touch pwned;\"",
	"single quote":         "r.example.com/team/a';touch pwned;'",
	"newline":              "r.example.com/team/a\ntouch pwned\n",
	"pipe and redirect":    "r.example.com/team/a|touch pwned>&2",
	"variable expansion":   "r.example.com/team/$HOME${PATH}",
	"and list":             "r.example.com/team/a&&touch pwned",
}

// runHelperCommand executes the helper pod command under sh with fake curl and
// skopeo binaries and returns the arguments each one received.
func runHelperCommand(t *testing.T, cfg Config, pushTarget string) (curlArgs, skopeoArgs []string, workDir string) {
	t.Helper()
	binDir := t.TempDir()
	workDir = t.TempDir()
	record := func(name string) string {
		path := filepath.Join(binDir, name+".args")
		script := "#!/bin/sh\nprintf '%s\\0' \"$@\" > '" + path + "'\n"
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(script), 0o755); err != nil {
			t.Fatalf("write fake %s: %v", name, err)
		}
		return path
	}
	curlFile, skopeoFile := record("curl"), record("skopeo")

	argv := helperCommand(cfg, pushTarget)
	if len(argv) < 3 || argv[0] != "sh" || argv[1] != "-c" {
		t.Fatalf("unexpected helper command: %q", argv)
	}
	tarOut := filepath.Join(workDir, "image.tar")
	for i := range argv {
		argv[i] = strings.ReplaceAll(argv[i], defaultImageTarPath, tarOut)
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = workDir
	cmd.Env = []string{"PATH=" + binDir + ":/usr/bin:/bin", "HOME=/home/injected"}
	// The exit status is not asserted: a hostile target may make the old
	// interpolated script fail to parse, which is still a failure of this test
	// through the argument checks below.
	out, _ := cmd.CombinedOutput()

	read := func(path string) []string {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("fake binary was not invoked (%v); helper output: %s", err, out)
		}
		return strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
	}
	return read(curlFile), read(skopeoFile), workDir
}

func assertNoSideEffects(t *testing.T, workDir string) {
	t.Helper()
	entries, err := os.ReadDir(workDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		t.Errorf("helper script created unexpected file %q", entry.Name())
	}
}

func TestHelperCommandPassesHostileTargetAsOneLiteralArgument(t *testing.T) {
	for name, target := range hostileTargets {
		t.Run(name, func(t *testing.T) {
			cfg := Config{AuthSecretName: "mcp-registry-publisher", TarFetchURL: "http://10.0.0.5:8080/internal/registry-push/tar", TarFetchToken: "one-time-token"}
			_, skopeoArgs, workDir := runHelperCommand(t, cfg, target)

			want := "docker://" + target
			matches := 0
			for _, arg := range skopeoArgs {
				if arg == want {
					matches++
				}
			}
			if matches != 1 {
				t.Fatalf("skopeo args = %q, want exactly one %q", skopeoArgs, want)
			}
			if got := skopeoArgs[len(skopeoArgs)-1]; got != want {
				t.Fatalf("skopeo destination = %q, want %q", got, want)
			}
			wantArgs := []string{"copy", "--retry-times=5", "--dest-tls-verify=false", "--dest-authfile=/registry-publisher/config.json", "docker-archive:" + filepath.Join(workDir, "image.tar"), want}
			if strings.Join(skopeoArgs, "\x00") != strings.Join(wantArgs, "\x00") {
				t.Fatalf("skopeo args = %q, want %q", skopeoArgs, wantArgs)
			}
			assertNoSideEffects(t, workDir)
		})
	}
}

func TestHelperCommandPassesTransferValuesToCurlLiterally(t *testing.T) {
	cfg := Config{
		TarFetchURL:   "http://10.0.0.5:8080/tar?a=$(touch pwned)&b=`touch pwned`",
		TarFetchToken: "tok\"; touch pwned; \"$(touch pwned)",
	}
	curlArgs, skopeoArgs, workDir := runHelperCommand(t, cfg, "registry.example.com/acme/demo:v1")

	wantCurl := []string{"-fsSL", "--retry", "5", "--retry-delay", "1", "--retry-connrefused", "-H", TransferTokenHeader + ": " + cfg.TarFetchToken, "-o", filepath.Join(workDir, "image.tar"), cfg.TarFetchURL}
	if strings.Join(curlArgs, "\x00") != strings.Join(wantCurl, "\x00") {
		t.Fatalf("curl args = %q, want %q", curlArgs, wantCurl)
	}
	wantSkopeo := []string{"copy", "--retry-times=5", "--dest-tls-verify=false", "docker-archive:" + filepath.Join(workDir, "image.tar"), "docker://registry.example.com/acme/demo:v1"}
	if strings.Join(skopeoArgs, "\x00") != strings.Join(wantSkopeo, "\x00") {
		t.Fatalf("skopeo args = %q, want %q", skopeoArgs, wantSkopeo)
	}
	assertNoSideEffects(t, workDir)
}

func TestHelperCommandScriptIsIndependentOfRequestValues(t *testing.T) {
	a := helperCommand(Config{TarFetchURL: "http://a/tar", TarFetchToken: "one"}, "r.example.com/team/a:v1")
	b := helperCommand(Config{TarFetchURL: "http://b/tar", TarFetchToken: "two", AuthSecretName: "s"}, "r.example.com/team/$(id)")
	if a[2] != b[2] {
		t.Fatalf("helper script must be constant:\n%q\n%q", a[2], b[2])
	}
}

func TestValidateTarget(t *testing.T) {
	valid := []string{
		"registry.example.com/acme/demo:v1",
		"registry.example.com:5000/acme/demo:v1",
		"localhost:5000/acme/demo",
		"localhost/acme/demo:latest",
		"10.43.209.245:5000/acme/demo:v0.1.0",
		"[fd00::1]:5000/acme/demo:v1",
		"registry.registry.svc.cluster.local:5000/mcp-team-acme/nested/path/tools_v2.server:1.2.3-rc.1_build",
		"registry.example.com/demo:v1",
		"registry.example.com/acme/demo@sha256:" + strings.Repeat("a", 64),
		"registry.example.com:5000/acme/demo:v1@sha256:" + strings.Repeat("0", 64),
		"Registry.Example.com/acme/demo:V1.0",
		"registry.example.com/acme/a__b/c--d:tag",
	}
	for _, target := range valid {
		if err := ValidateTarget(target); err != nil {
			t.Errorf("ValidateTarget(%q) = %v, want nil", target, err)
		}
	}

	invalid := map[string]string{
		"empty":             "",
		"no registry":       "demo:v1",
		"uppercase path":    "registry.example.com/Acme/demo:v1",
		"empty component":   "registry.example.com//demo:v1",
		"trailing slash":    "registry.example.com/acme/",
		"leading dash tag":  "registry.example.com/acme/demo:-v1",
		"empty tag":         "registry.example.com/acme/demo:",
		"bad digest":        "registry.example.com/acme/demo@sha256:xyz",
		"scheme":            "docker://registry.example.com/acme/demo:v1",
		"userinfo":          "user@registry.example.com/acme/demo:v1",
		"wildcard":          "registry.example.com/acme/*",
		"trailing newline":  "registry.example.com/acme/demo:v1\n",
		"leading space":     " registry.example.com/acme/demo:v1",
		"nul":               "registry.example.com/acme/demo\x00:v1",
		"non-numeric port":  "registry.example.com:port/acme/demo",
		"too long":          "registry.example.com/acme/" + strings.Repeat("a", 300),
		"long tag":          "registry.example.com/acme/demo:" + strings.Repeat("a", 129),
		"leading separator": "registry.example.com/acme/-demo",
	}
	for name, target := range hostileTargets {
		invalid[name] = target
	}
	for name, target := range invalid {
		if err := ValidateTarget(target); err == nil {
			t.Errorf("%s: ValidateTarget(%q) = nil, want error", name, target)
		}
	}
}
