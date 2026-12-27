package main_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	buildOnce sync.Once
	builtBin  string
	buildErr  error
)

// buildSmokeServer compiles the doctor smoke server once per test binary so
// the characterization runs against the real process boundary.
func buildSmokeServer(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "doctor-smoke-bin")
		if err != nil {
			buildErr = err
			return
		}
		builtBin = filepath.Join(dir, "doctor-smoke")
		if out, err := exec.Command("go", "build", "-o", builtBin, ".").CombinedOutput(); err != nil {
			buildErr = fmt.Errorf("go build failed: %w\n%s", err, out)
		}
	})
	if buildErr != nil {
		t.Fatal(buildErr)
	}
	return builtBin
}

func TestMain(m *testing.M) {
	code := m.Run()
	if builtBin != "" {
		_ = os.RemoveAll(filepath.Dir(builtBin))
	}
	os.Exit(code)
}

func smokeEnv(port string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "PORT=") {
			env = append(env, kv)
		}
	}
	return append(env, "PORT="+port)
}

func TestSmokeServerRejectsInvalidPort(t *testing.T) {
	bin := buildSmokeServer(t)
	for _, tc := range []struct {
		name string
		port string
	}{
		{"not a number", "abc"},
		{"above the TCP range", "70000"},
		{"one above the maximum", "65536"},
		{"zero", "0"},
		{"negative", "-1"},
		{"padded with spaces", " 8080 "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bin)
			cmd.Env = smokeEnv(tc.port)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			err := cmd.Run()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() == 0 {
				t.Fatalf("PORT=%q: err = %v, want a non-zero exit", tc.port, err)
			}
			if !strings.Contains(stderr.String(), "PORT must be a valid TCP port") {
				t.Fatalf("PORT=%q: stderr = %q, want the invalid PORT message", tc.port, stderr.String())
			}
		})
	}
}

func TestSmokeServerAnswersOKOnProbePaths(t *testing.T) {
	bin := buildSmokeServer(t)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, bin)
	cmd.Env = smokeEnv(fmt.Sprint(port))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		_ = cmd.Wait()
	})

	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	// Poll with a ticker and a hard deadline; the child process gives no
	// readiness signal other than accepting connections.
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	timeout := time.After(20 * time.Second)
	for ready := false; !ready; {
		resp, err := http.Get(base + "/health")
		if err == nil {
			_ = resp.Body.Close()
			ready = true
			continue
		}
		select {
		case <-timeout:
			t.Fatalf("server never became reachable: %v\nstderr: %s", err, stderr.String())
		case <-ticker.C:
		}
	}

	for _, path := range []string{"/health", "/ready", "/", "/anything-else"} {
		resp, err := http.Get(base + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s status = %d, want 200", path, resp.StatusCode)
		}
	}
}
