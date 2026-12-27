package manifest

import (
	"strings"
	"testing"
)

const b1manTwoContainers = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
spec:
  template:
    spec:
      containers:
      - name: app
        image: app:1
        args: ["--old"]
        env:
        - name: KEEP
          value: "1"
      - name: sidecar
        image: side:1
        args: ["--side"]
`

func b1manContainer(t *testing.T, m *Mutator, name string) map[string]any {
	t.Helper()
	spec := getMap(m.FindDeployment("web", ""), "spec", "template", "spec")
	for _, c := range spec["containers"].([]any) {
		if cm := c.(map[string]any); cm["name"] == name {
			return cm
		}
	}
	t.Fatalf("container %s missing", name)
	return nil
}

func TestDeploymentContainerSettersTargetOneContainer(t *testing.T) {
	for _, tc := range []struct {
		name      string
		mutate    func(*Mutator) error
		container string
		check     func(t *testing.T, c map[string]any)
		untouched string
		wantErr   string
	}{
		{
			name:      "pull policy set on named container only",
			mutate:    func(m *Mutator) error { return m.SetDeploymentImagePullPolicy("web", "sidecar", "Always") },
			container: "sidecar",
			check: func(t *testing.T, c map[string]any) {
				if c["imagePullPolicy"] != "Always" {
					t.Fatalf("imagePullPolicy = %v", c["imagePullPolicy"])
				}
			},
			untouched: "app",
		},
		{
			name:      "empty container name targets the first container",
			mutate:    func(m *Mutator) error { return m.SetDeploymentImagePullPolicy("web", "", "Never") },
			container: "app",
			check: func(t *testing.T, c map[string]any) {
				if c["imagePullPolicy"] != "Never" {
					t.Fatalf("imagePullPolicy = %v", c["imagePullPolicy"])
				}
			},
			untouched: "sidecar",
		},
		{
			name:      "args replace existing args",
			mutate:    func(m *Mutator) error { return m.SetDeploymentArgs("web", "app", []string{"--a", "--b=1"}) },
			container: "app",
			check: func(t *testing.T, c map[string]any) {
				got, _ := c["args"].([]string)
				if strings.Join(got, " ") != "--a --b=1" {
					t.Fatalf("args = %v", c["args"])
				}
			},
			untouched: "sidecar",
		},
		{
			name:      "env replaces existing env sorted by name",
			mutate:    func(m *Mutator) error { return m.SetDeploymentEnv("web", "app", map[string]string{"B": "2", "A": "1"}) },
			container: "app",
			check: func(t *testing.T, c map[string]any) {
				env := c["env"].([]any)
				if len(env) != 2 || env[0].(map[string]any)["name"] != "A" || env[1].(map[string]any)["name"] != "B" {
					t.Fatalf("env = %v", env)
				}
			},
			untouched: "sidecar",
		},
		{name: "unknown container errors", mutate: func(m *Mutator) error { return m.SetDeploymentArgs("web", "ghost", nil) }, wantErr: "container ghost not found in deployment web"},
		{name: "unknown deployment errors", mutate: func(m *Mutator) error { return m.SetDeploymentEnv("nope", "", nil) }, wantErr: "deployment nope not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := NewMutator([]byte(b1manTwoContainers))
			if err != nil {
				t.Fatal(err)
			}
			err = tc.mutate(m)
			if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			tc.check(t, b1manContainer(t, m, tc.container))
			other := b1manContainer(t, m, tc.untouched)
			if _, ok := other["imagePullPolicy"]; ok {
				t.Fatalf("%s was modified", tc.untouched)
			}
			if tc.untouched == "sidecar" {
				if got, _ := other["args"].([]any); len(got) != 1 || got[0] != "--side" {
					t.Fatalf("sidecar args changed: %v", other["args"])
				}
			}
		})
	}
}

func TestDeploymentSettersRejectMissingPodSpecAndContainers(t *testing.T) {
	for _, tc := range []struct {
		name, yaml, wantErr string
	}{
		{"no pod spec", "kind: Deployment\nmetadata:\n  name: web\nspec: {}\n", "deployment web has no pod spec"},
		{"no containers", "kind: Deployment\nmetadata:\n  name: web\nspec:\n  template:\n    spec: {}\n", "deployment web has no containers"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := NewMutator([]byte(tc.yaml))
			if err != nil {
				t.Fatal(err)
			}
			if err := m.SetDeploymentImagePullPolicy("web", "", "Always"); err == nil || err.Error() != tc.wantErr {
				t.Fatalf("error = %v, want %q", err, tc.wantErr)
			}
		})
	}
}
